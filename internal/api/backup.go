package api

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

const backupBodyLimit = 256 << 20 // 256 MiB

// Finish the snapshot before sending headers; store errors must not look like downloads.
func (s *Server) handleBackup(w http.ResponseWriter, r *http.Request) {
	ts := s.nowT().Format("20060102-150405")
	filename := "astroxy-" + ts + ".db"
	snapshot, err := os.CreateTemp("", "astroxy-backup-*.db")
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Errorf("create backup file: %w", err))
		return
	}
	defer func() {
		_ = snapshot.Close()
		_ = os.Remove(snapshot.Name())
	}()
	if err := s.store.Backup(r.Context(), snapshot); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Errorf("create backup: %w", err))
		return
	}
	if _, err := snapshot.Seek(0, io.SeekStart); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Errorf("read backup file: %w", err))
		return
	}

	s.cfgMu.RLock()
	backupDir := s.cfg.Store.BackupDir
	s.cfgMu.RUnlock()
	if backupDir != "" {
		err := writeBackupFile(backupDir, "astroxy-"+ts+"-*.db", func(w io.Writer) error {
			_, err := io.Copy(w, snapshot)
			return err
		})
		if err != nil && s.logs != nil {
			s.logs.AppendWith("warn", "backup: could not save on-disk copy: "+err.Error(), actorFromContext(r.Context()), ipFromContext(r.Context(), r), s.nowT())
		}
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, filename, time.Time{}, snapshot)
}

func writeBackupFile(dir, pattern string, write func(io.Writer) error) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return err
	}
	err = write(f)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	return nil
}

// Restart also reloads in-memory state outside the restored store.
func (s *Server) handleRestore(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength > backupBodyLimit {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Errorf("backup exceeds the 256 MiB restore limit"))
		return
	}
	upload, err := os.CreateTemp("", "astroxy-upload-*.db")
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Errorf("create restore upload file: %w", err))
		return
	}
	defer func() {
		_ = upload.Close()
		_ = os.Remove(upload.Name())
	}()
	limited := http.MaxBytesReader(w, r.Body, backupBodyLimit)
	if _, err := io.Copy(upload, limited); err != nil {
		status := http.StatusBadRequest
		var sizeErr *http.MaxBytesError
		if errors.As(err, &sizeErr) {
			status = http.StatusRequestEntityTooLarge
		}
		writeError(w, status, fmt.Errorf("read restore upload: %w", err))
		return
	}
	if _, err := upload.Seek(0, io.SeekStart); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Errorf("read restore upload file: %w", err))
		return
	}

	// Upload latency must not hold the shared node write lock.
	s.userManageMu.Lock()
	defer s.userManageMu.Unlock()
	s.nodeWriteGuard.Lock()
	defer s.nodeWriteGuard.Unlock()
	s.cfgMu.RLock()
	backupDir := s.cfg.Store.BackupDir
	s.cfgMu.RUnlock()
	if backupDir != "" {
		ts := s.nowT().Format("20060102-150405")
		if err := writeBackupFile(backupDir, "pre-restore-"+ts+"-*.db", func(w io.Writer) error {
			return s.store.Backup(r.Context(), w)
		}); err != nil {
			if s.logs != nil {
				s.logs.AppendWith("warn", "restore: pre-restore safety copy failed: "+err.Error(), actorFromContext(r.Context()), ipFromContext(r.Context(), r), s.nowT())
			}
			writeError(w, http.StatusInternalServerError, fmt.Errorf("restore stopped: could not save the safety copy; current data is unchanged: %w", err))
			return
		}
	}

	if err := s.store.Restore(r.Context(), upload); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("restore failed: %w", err))
		return
	}

	// Revalidate cached sessions against the restored tokens; keep persisted sessions.
	if s.onRestored != nil {
		s.onRestored()
	}
	if s.auth != nil {
		s.auth.InvalidateAllTokens()
	}
	s.cfgMu.Lock()
	s.restartPending = true
	s.cfgMu.Unlock()

	if s.logs != nil {
		s.logs.AppendWith("audit", "POST /api/restore -> store rebuilt from uploaded snapshot", actorFromContext(r.Context()), ipFromContext(r.Context(), r), s.nowT())
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"reloadRequired": true,
		"restoredAt":     s.nowT().UTC().Format(time.RFC3339),
	})
}
