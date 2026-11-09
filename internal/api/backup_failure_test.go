package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

type failedBackupStore struct{ store.Store }

func (s failedBackupStore) Backup(_ context.Context, w io.Writer) error {
	_, _ = io.WriteString(w, "partial snapshot")
	return errors.New("snapshot interrupted")
}

func TestBackupCopyFailureDoesNotBreakDownload(t *testing.T) {
	s, _, _, _ := newServer(t)
	dir := t.TempDir()
	blocked := filepath.Join(dir, "file-not-directory")
	require.NoError(t, os.WriteFile(blocked, []byte("keep"), 0600))
	s.cfg.Store.BackupDir = blocked
	w := do(s, http.MethodPost, "/api/backup", loginOK(t, s))
	require.Equal(t, http.StatusOK, w.Code)
	require.NotEmpty(t, w.Header().Get("Content-Length"))
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.NoError(t, store.NewMemStore().Restore(context.Background(), w.Body))
}

func TestBackupFilesKeepSeparateCopiesAndRemoveFailedWrites(t *testing.T) {
	dir := t.TempDir()
	for _, value := range []string{"first", "second"} {
		require.NoError(t, writeBackupFile(dir, "same-time-*.db", func(w io.Writer) error {
			_, err := io.WriteString(w, value)
			return err
		}))
	}
	require.Error(t, writeBackupFile(dir, "same-time-*.db", func(w io.Writer) error {
		_, _ = io.WriteString(w, "partial")
		return io.ErrShortWrite
	}))
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, files, 2)
	var contents []string
	for _, file := range files {
		data, err := os.ReadFile(filepath.Join(dir, file.Name()))
		require.NoError(t, err)
		contents = append(contents, string(data))
	}
	require.ElementsMatch(t, []string{"first", "second"}, contents)
}

type oversizedRestoreStore struct{ store.Store }

func (s oversizedRestoreStore) Restore(_ context.Context, r io.Reader) error {
	_, err := io.Copy(io.Discard, r)
	return err
}

type whitespaceReader struct{}

func (whitespaceReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	return len(p), nil
}

func TestRestoreEnforcesUploadLimit(t *testing.T) {
	for _, knownLength := range []bool{false, true} {
		t.Run(fmt.Sprint(knownLength), func(t *testing.T) {
			s, st, _, _ := newServer(t)
			s.store = oversizedRestoreStore{st}
			r := httptest.NewRequest(http.MethodPost, "/api/restore", io.LimitReader(whitespaceReader{}, backupBodyLimit+1))
			if knownLength {
				r.ContentLength = backupBodyLimit + 1
			}
			w := httptest.NewRecorder()
			s.handleRestore(w, r)
			require.Equal(t, http.StatusRequestEntityTooLarge, w.Code, w.Body.String())
		})
	}
}

func TestRestoreRejectsTrailingJSONAtAPI(t *testing.T) {
	s, _, _, _ := newServer(t)
	r := httptest.NewRequest(http.MethodPost, "/api/restore", strings.NewReader(`{"proxies":{},"sources":{},"users":{}} {}`))
	w := httptest.NewRecorder()
	s.handleRestore(w, r)
	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestRestoreDoesNotAllowEarlierNodeEditToResurrectData(t *testing.T) {
	s, st, _, _ := newServer(t)
	ctx := context.Background()
	require.NoError(t, st.Save(ctx, model.Proxy{ID: "before-restore"}))
	s.nodeWriteGuard.Lock()
	p, err := st.Get(ctx, "before-restore")
	require.NoError(t, err)
	done := make(chan struct{})
	w := httptest.NewRecorder()
	go func() {
		defer close(done)
		r := httptest.NewRequest(http.MethodPost, "/api/restore", strings.NewReader(`{"proxies":{},"sources":{},"users":{}}`))
		s.handleRestore(w, r)
	}()
	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
	}
	p.Name = "edited during restore"
	err = st.Save(ctx, p)
	s.nodeWriteGuard.Unlock()
	require.NoError(t, err)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("restore did not finish")
	}
	require.Equal(t, http.StatusOK, w.Code)
	_, err = st.Get(ctx, p.ID)
	require.ErrorIs(t, err, store.ErrNotFound)
}

func TestBackupFailureNeverDownloadsPartialSnapshot(t *testing.T) {
	s, st, _, _ := newServer(t)
	token := loginOK(t, s)
	s.store = failedBackupStore{st}
	dir := t.TempDir()
	s.cfg.Store.BackupDir = dir
	w := do(s, http.MethodPost, "/api/backup", token)
	require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	require.Empty(t, w.Header().Get("Content-Disposition"))
	require.NotContains(t, w.Body.String(), "partial snapshot")
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, files)
}

func TestRestoreRequiresConfiguredSafetyCopy(t *testing.T) {
	for _, failure := range []string{"directory", "snapshot"} {
		t.Run(failure, func(t *testing.T) {
			s, st, _, _ := newServer(t)
			require.NoError(t, st.Save(context.Background(), model.Proxy{ID: "keep"}))
			s.cfg.Store.BackupDir = t.TempDir()
			if failure == "directory" {
				blocked := filepath.Join(s.cfg.Store.BackupDir, "not-a-directory")
				require.NoError(t, os.WriteFile(blocked, []byte("keep"), 0600))
				s.cfg.Store.BackupDir = blocked
			} else {
				s.store = failedBackupStore{st}
			}
			w := httptest.NewRecorder()
			s.handleRestore(w, httptest.NewRequest(http.MethodPost, "/api/restore", strings.NewReader(`{"proxies":{},"sources":{},"users":{}}`)))
			require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
			_, err := st.Get(context.Background(), "keep")
			require.NoError(t, err)
			require.False(t, s.restartPending)
		})
	}
}

func TestRestoreInvalidatesPendingLoginChallenges(t *testing.T) {
	s, _, _, _ := newServer(t)
	s.cfg.Store.BackupDir = t.TempDir()
	challenge := s.auth.IssueChallenge("restored-user", "admin", false)
	w := httptest.NewRecorder()
	s.handleRestore(w, httptest.NewRequest(http.MethodPost, "/api/restore", strings.NewReader(`{"proxies":{},"sources":{},"users":{}}`)))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	_, _, _, err := s.auth.LookupChallenge(challenge)
	require.Error(t, err)
}
