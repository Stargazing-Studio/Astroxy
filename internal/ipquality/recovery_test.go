package ipquality

import (
	"archive/zip"
	"bytes"
	"context"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestInvalidListKeepsDiskDataAndRefreshNotifies(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vpn.txt")
	original := []byte("203.0.113.0/24\n")
	require.NoError(t, os.WriteFile(path, original, 0o600))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("<html>upstream error</html>")) }))
	defer srv.Close()
	e := New()
	calls := 0
	u := NewUpdater(dir, nil, []string{srv.URL}, nil, nil, time.Hour, e, WithAfterRefresh(func(context.Context) { calls++ }))
	u.InitialBuild()
	u.refresh(context.Background())
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, original, data)
	require.Equal(t, TypeVPN, e.Evaluate(context.Background(), "203.0.113.42").Type)
	require.Equal(t, 1, calls)
}

func TestCountryDatabaseCannotSupplyASNQuality(t *testing.T) {
	_, err := openASN(filepath.Join("..", "geo", "testdata", "GeoIP2-Country-Test.mmdb"))
	require.ErrorContains(t, err, "not an ASN")
}

func TestIP2DownloadAcceptsOfficialZIPAndKeepsGoodData(t *testing.T) {
	dir := t.TempDir()
	good := qualityTestBIN(false, false)
	var body bytes.Buffer
	archive := zip.NewWriter(&body)
	f, err := archive.Create("IP2PROXY-PX11.BIN")
	require.NoError(t, err)
	_, err = f.Write(good)
	require.NoError(t, err)
	require.NoError(t, archive.Close())
	srv := newTestServer(body.Bytes(), http.StatusOK)
	defer srv.Close()
	u := NewUpdater(dir, nil, nil, nil, []string{srv.URL}, time.Hour, New())
	r, ok := u.refreshIP2(context.Background())
	require.True(t, ok)
	defer r.Close()
	rec, err := r.Lookup("1.0.0.1")
	require.NoError(t, err)
	require.Equal(t, "VPN", rec.ProxyType)
	onDisk, err := os.ReadFile(filepath.Join(dir, "ip2proxy.bin"))
	require.NoError(t, err)
	require.Equal(t, good, onDisk)

	var invalid bytes.Buffer
	archive = zip.NewWriter(&invalid)
	f, err = archive.Create("broken.bin")
	require.NoError(t, err)
	_, err = f.Write([]byte("invalid BIN"))
	require.NoError(t, err)
	require.NoError(t, archive.Close())
	bad := newTestServer(invalid.Bytes(), http.StatusOK)
	defer bad.Close()
	u.ip2URLs = []string{bad.URL}
	_, ok = u.refreshIP2(context.Background())
	require.False(t, ok)
	onDisk, err = os.ReadFile(filepath.Join(dir, "ip2proxy.bin"))
	require.NoError(t, err)
	require.Equal(t, good, onDisk)
}
