package ipquality

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --- safeAtoi boundary tests (B1 fix) ---------------------------------------

// TestSafeAtoi exercises safeAtoi at the boundaries that the old 1<<31 cap got
// wrong: ASN values are uint32 (max 4294967295), so values > 2^31 must survive.
func TestSafeAtoi(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want int
	}{
		{"zero", "0", 0},
		{"one", "1", 1},
		{"small", "42", 42},
		{"int32_max", "2147483647", 2147483647},  // 2^31 - 1
		{"two_pow_31", "2147483648", 2147483648}, // 2^31 — old code zeroed this
		{"uint32_max", "4294967295", 4294967295}, // 2^32 - 1 — legal uint32 ASN
		{"empty", "", 0},
		{"non_digit", "abc", 0},
		{"mixed", "12a3", 0},
		{"negative", "-5", 0}, // '-' is not 0-9
		{"leading_zero", "007", 7},
		{"huge_overflow", "99999999999999999999", 0}, // far beyond int range
		{"whitespace", " 5 ", 0},                     // space is not 0-9
		{"plus_sign", "+5", 0},                       // '+' is not 0-9
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, safeAtoi(tc.in))
		})
	}
}

// --- Evaluator boundary tests -----------------------------------------------

// TestEvaluateInvalidIP confirms a non-IP string returns Unknown without
// touching any source.
func TestEvaluateInvalidIP(t *testing.T) {
	e := New()
	e.SetVPN(parsePrefixSet(strings.NewReader("10.0.0.0/8\n")))
	q := e.Evaluate(context.Background(), "not-an-ip")
	assert.Equal(t, 0, q.Score)
	assert.Equal(t, TypeUnknown, q.Type)
}

// TestEvaluateEmptyIP confirms an empty string returns Unknown.
func TestEvaluateEmptyIP(t *testing.T) {
	e := New()
	e.SetVPN(parsePrefixSet(strings.NewReader("10.0.0.0/8\n")))
	q := e.Evaluate(context.Background(), "")
	assert.Equal(t, 0, q.Score)
	assert.Equal(t, TypeUnknown, q.Type)
}

// TestEvaluatorSetNilClears confirms SetASN/VPN/Tor/IP2(nil) clears the source
// and degrades Enabled when no other source is loaded.
func TestEvaluatorSetNilClears(t *testing.T) {
	e := New()
	// Load a VPN set → enabled.
	e.SetVPN(parsePrefixSet(strings.NewReader("10.0.0.0/8\n")))
	assert.True(t, e.Enabled())

	// Clear it → disabled.
	e.SetVPN(nil)
	assert.False(t, e.Enabled())

	// Load a Tor set → enabled.
	e.SetTor(parsePrefixSet(strings.NewReader("203.0.113.5\n")))
	assert.True(t, e.Enabled())

	// Clear it → disabled.
	e.SetTor(nil)
	assert.False(t, e.Enabled())
}

// TestEvaluatorSetIP2Nil confirms SetIP2(nil) clears the IP2 reader.
func TestEvaluatorSetIP2NilClears(t *testing.T) {
	data := qualityTestBIN(false, false)

	r, err := NewFromBytes(data)
	require.NoError(t, err)

	e := New()
	e.SetIP2(r)
	assert.True(t, e.Enabled())

	e.SetIP2(nil)
	assert.False(t, e.Enabled())
}

// TestEvaluatorEnabledWhenAnySourceLoaded confirms Enabled tracks the union of
// loaded sources.
func TestEvaluatorEnabledWhenAnySourceLoaded(t *testing.T) {
	e := New()
	assert.False(t, e.Enabled())

	e.SetVPN(parsePrefixSet(strings.NewReader("10.0.0.0/8\n")))
	assert.True(t, e.Enabled())

	// IP2 loaded in addition → still enabled.
	data := qualityTestBIN(false, false)
	r, err := NewFromBytes(data)
	require.NoError(t, err)
	e.SetIP2(r)
	assert.True(t, e.Enabled())

	// Clear VPN, keep IP2 → still enabled.
	e.SetVPN(nil)
	assert.True(t, e.Enabled())

	// Clear IP2 → disabled.
	e.SetIP2(nil)
	assert.False(t, e.Enabled())
}

// --- prefixSet boundary tests -----------------------------------------------

// TestPrefixSetNilContains confirms contains/len on a nil set are safe.
func TestPrefixSetNilContains(t *testing.T) {
	var s *prefixSet
	assert.Equal(t, 0, s.len())
	assert.False(t, s.contains(netipMustParseAddr("1.2.3.4")))
}

// TestParsePrefixSetCommentsWithLeadingSpaces verifies lines with leading
// whitespace before a comment are handled.
func TestParsePrefixSetCommentsWithLeadingSpaces(t *testing.T) {
	body := strings.NewReader(
		"   # a comment with leading spaces\n" +
			"\t# tab-indented comment\n" +
			"10.0.0.0/8\n" +
			"   192.168.1.0/24   # inline comment\n")
	s := parsePrefixSet(body)
	assert.Equal(t, 2, s.len())
}

// TestParsePrefixSetLongLine verifies the scanner buffer handles a long line
// (with a large trailing comment) without truncating the prefix. The scanner
// buffer grows to 1MiB max, so a line well within that limit must parse.
func TestParsePrefixSetLongLine(t *testing.T) {
	// Build a line: "10.0.0.0/8" + 500KiB of trailing comment text (under 1MiB).
	prefix := "10.0.0.0/8"
	var sb strings.Builder
	sb.WriteString(prefix)
	sb.WriteString(" #")
	sb.WriteString(strings.Repeat("x", 512*1024))
	body := strings.NewReader(sb.String())
	s := parsePrefixSet(body)
	require.Equal(t, 1, s.len())
	assert.True(t, s.contains(netipMustParseAddr("10.1.2.3")))
}

// TestParsePrefixSetHugeLineNoPanic verifies a line exceeding the 1MiB scanner
// buffer does not panic. The scanner stops at the over-long line (its documented
// behavior); lines before it are parsed correctly.
func TestParsePrefixSetHugeLineNoPanic(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("10.0.0.0/8\n")     // this line parses fine
	sb.WriteString("192.168.1.0/24 #") // second line with a 2MiB comment
	sb.WriteString(strings.Repeat("x", 2*1024*1024))
	body := strings.NewReader(sb.String())
	s := parsePrefixSet(body)
	// The first line is parsed; the over-long second line halts the scanner.
	assert.Equal(t, 1, s.len())
	assert.True(t, s.contains(netipMustParseAddr("10.1.2.3")))
}

// --- Updater tests (completely untested) ------------------------------------

// TestUpdaterDownloadSHA256Skip verifies a content-identical re-download is a
// no-op (the .tmp is removed, the original is untouched).
func TestUpdaterDownloadSHA256Skip(t *testing.T) {
	dir := t.TempDir()
	payload := []byte("fake-mmdb-bytes")
	// Pre-seed the final file with the same content the server will serve.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "asn.mmdb"), payload, 0o644))

	srv := newTestServer(payload, 200)
	defer srv.Close()

	u := NewUpdater(dir, []string{srv.URL}, nil, nil, nil, time.Hour, New())
	path, ok := u.download(context.Background(), srv.URL, "asn.mmdb")
	require.True(t, ok)
	assert.Equal(t, filepath.Join(dir, "asn.mmdb"), path)
	// The .tmp must not exist (skipped the write).
	_, err := os.Stat(filepath.Join(dir, "asn.mmdb.tmp"))
	assert.True(t, os.IsNotExist(err))
}

// TestUpdaterDownloadNewContent verifies a changed payload is written via rename.
func TestUpdaterDownloadNewContent(t *testing.T) {
	dir := t.TempDir()
	// Pre-seed old content.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "vpn.txt"), []byte("old"), 0o644))

	srv := newTestServer([]byte("10.0.0.0/8\n"), 200)
	defer srv.Close()

	u := NewUpdater(dir, nil, []string{srv.URL}, nil, nil, time.Hour, New())
	path, ok := u.download(context.Background(), srv.URL, "vpn.txt")
	require.True(t, ok)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "10.0.0.0/8\n", string(got))
}

// TestUpdaterDownloadHTTPError verifies a >=400 status returns ok=false and
// leaves no file behind.
func TestUpdaterDownloadHTTPError(t *testing.T) {
	dir := t.TempDir()
	srv := newTestServer(nil, 404)
	defer srv.Close()

	u := NewUpdater(dir, nil, nil, nil, []string{srv.URL}, time.Hour, New())
	_, ok := u.download(context.Background(), srv.URL, "ip2proxy.bin")
	assert.False(t, ok)
	_, err := os.Stat(filepath.Join(dir, "ip2proxy.bin"))
	assert.True(t, os.IsNotExist(err))
	_, err = os.Stat(filepath.Join(dir, "ip2proxy.bin.tmp"))
	assert.True(t, os.IsNotExist(err))
}

// TestUpdaterRefreshList verifies refreshList downloads and parses a CIDR list
// into a prefixSet, then swaps it into the evaluator.
func TestUpdaterRefreshList(t *testing.T) {
	dir := t.TempDir()
	srv := newTestServer([]byte("10.0.0.0/8\n192.168.1.0/24\n"), 200)
	defer srv.Close()

	e := New()
	u := NewUpdater(dir, nil, []string{srv.URL}, nil, nil, time.Hour, e)

	s, ok := u.refreshList(context.Background(), "vpn", []string{srv.URL})
	require.True(t, ok)
	assert.Equal(t, 2, s.len())

	u.target.SetVPN(s)
	assert.True(t, e.Enabled())
}

// TestUpdaterRefreshASN verifies refreshASN downloads a file and returns ok=true
// even when the content is not a valid MMDB (we only check the download; the
// geoip2.Open is exercised by the real path). Here we confirm a 404 yields false.
func TestUpdaterRefreshASNFailure(t *testing.T) {
	dir := t.TempDir()
	srv := newTestServer(nil, 500)
	defer srv.Close()

	u := NewUpdater(dir, []string{srv.URL}, nil, nil, nil, time.Hour, New())
	r, ok := u.refreshASN(context.Background())
	assert.False(t, ok)
	assert.Nil(t, r)
}

// TestUpdaterLoadListFromDisk verifies a pre-staged list file is loaded.
func TestUpdaterLoadListFromDisk(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "vpn.txt"), []byte("10.0.0.0/8\n"), 0o644))

	u := NewUpdater(dir, nil, nil, nil, nil, time.Hour, New())
	s, ok := u.loadListFromDisk("vpn")
	require.True(t, ok)
	assert.Equal(t, 1, s.len())
}

// TestUpdaterLoadListFromDiskMissing verifies a missing file returns false.
func TestUpdaterLoadListFromDiskMissing(t *testing.T) {
	dir := t.TempDir()
	u := NewUpdater(dir, nil, nil, nil, nil, time.Hour, New())
	_, ok := u.loadListFromDisk("vpn")
	assert.False(t, ok)
}

// TestUpdaterLoadASNFromDiskMissing verifies a missing dir returns false.
func TestUpdaterLoadASNFromDiskMissing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nope")
	u := NewUpdater(dir, nil, nil, nil, nil, time.Hour, New())
	_, ok := u.loadASNFromDisk()
	assert.False(t, ok)
}

// TestUpdaterLoadIP2FromDiskMissing verifies a missing BIN returns false.
func TestUpdaterLoadIP2FromDiskMissing(t *testing.T) {
	dir := t.TempDir()
	u := NewUpdater(dir, nil, nil, nil, nil, time.Hour, New())
	_, ok := u.loadIP2FromDisk()
	assert.False(t, ok)
}

// TestUpdaterLoadIP2FromDiskValid verifies a valid BIN on disk is loaded.
func TestUpdaterLoadIP2FromDiskValid(t *testing.T) {
	dir := t.TempDir()
	data := qualityTestBIN(false, false)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ip2proxy.bin"), data, 0o644))

	u := NewUpdater(dir, nil, nil, nil, nil, time.Hour, New())
	r, ok := u.loadIP2FromDisk()
	require.True(t, ok)
	require.NotNil(t, r)
	rec, err := r.Lookup("1.1.1.1")
	require.NoError(t, err)
	assert.Equal(t, "US", rec.CountryCode)
}

// TestUpdaterInitialBuild verifies disk-staged sources are loaded into the
// evaluator without a network fetch.
func TestUpdaterInitialBuild(t *testing.T) {
	dir := t.TempDir()
	// Stage a VPN list and an IP2 BIN.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "vpn.txt"), []byte("10.0.0.0/8\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tor.txt"), []byte("203.0.113.5\n"), 0o644))
	data := qualityTestBIN(false, false)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ip2proxy.bin"), data, 0o644))

	e := New()
	u := NewUpdater(dir, nil, nil, nil, nil, time.Hour, e)
	u.InitialBuild()
	assert.True(t, e.Enabled())

	// The IP2 BIN should be queryable (is_proxy=0 → residential, country=US).
	q := e.Evaluate(context.Background(), "1.1.1.1")
	assert.Equal(t, TypeVPN, q.Type)
	assert.Equal(t, 30, q.Score)
}

// TestUpdaterStartStop verifies the Start/Stop lifecycle runs one refresh then
// exits cleanly on Stop.
func TestUpdaterStartStop(t *testing.T) {
	dir := t.TempDir()
	srv := newTestServer([]byte("10.0.0.0/8\n"), 200)
	defer srv.Close()

	e := New()
	u := NewUpdater(dir, nil, []string{srv.URL}, nil, nil, 100*time.Millisecond, e)

	done := make(chan struct{})
	go func() {
		u.Start(context.Background())
		close(done)
	}()

	// Wait for the evaluator to become enabled (the initial refresh ran).
	require.Eventually(t, func() bool { return e.Enabled() }, 2*time.Second, 20*time.Millisecond)

	u.Stop()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Updater did not stop")
	}
}

// TestUpdaterCorruptDownloadNoReplace verifies a corrupt download (invalid BIN)
// does not replace a working BIN on disk.
func TestUpdaterCorruptDownloadNoReplace(t *testing.T) {
	dir := t.TempDir()
	// Stage a working BIN on disk.
	goodData := qualityTestBIN(false, false)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ip2proxy.bin"), goodData, 0o644))

	// Serve corrupt bytes.
	srv := newTestServer([]byte("not a valid bin at all"), 200)
	defer srv.Close()

	e := New()
	u := NewUpdater(dir, nil, nil, nil, []string{srv.URL}, time.Hour, e)

	r, ok := u.refreshIP2(context.Background())
	assert.False(t, ok)
	assert.Nil(t, r)

	// The original good BIN must still be on disk.
	got, err := os.ReadFile(filepath.Join(dir, "ip2proxy.bin"))
	require.NoError(t, err)
	assert.Equal(t, goodData, got)
}

// --- helpers ----------------------------------------------------------------

// newTestServer builds an httptest server returning body with the given status.
func newTestServer(body []byte, status int) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		if body != nil {
			_, _ = w.Write(body)
		}
	}))
}

// netipMustParseAddr parses an IP string for test assertions.
func netipMustParseAddr(s string) netip.Addr {
	addr, err := netip.ParseAddr(s)
	if err != nil {
		panic(err)
	}
	return addr
}
