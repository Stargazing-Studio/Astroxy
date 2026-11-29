// Package importer parses pasted subscription content (the Import page,
// API_CONTRACT.md §5) in the formats raw / base64 / clash / json / csv, detects
// the format when "auto", classifies lines into valid / invalid / duplicate,
// and (on Import) persists the parsed nodes as a manual source.
//
// It reuses the pure parsers from internal/source (ParseList, ParseV2Base64,
// ParseClashYAML, ParseGeoNode) so format detection stays consistent with the
// fetch sources.
package importer

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/source"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

// Format constants matching the contract.
const (
	FormatAuto   = "auto"
	FormatRaw    = "raw"
	FormatBase64 = "base64"
	FormatClash  = "clash"
	FormatJSON   = "json"
	FormatCSV    = "csv"
)

// ParseError describes one rejected input line.
type ParseError struct {
	Line    int    `json:"line"`
	Content string `json:"content"`
	Reason  string `json:"reason"`
}

// ParseResult is the dry-run output of Parse.
type ParseResult struct {
	DetectedFormat string        `json:"detectedFormat"`
	Valid          []model.Proxy `json:"valid"`
	Invalid        int           `json:"invalid"`
	Duplicate      int           `json:"duplicate"`
	Errors         []ParseError  `json:"errors"`
}

// ImportResult is the output of Import.
type ImportResult struct {
	Existing  int      `json:"existing"`
	NodeIDs   []string `json:"nodeIDs"`
	Imported  int      `json:"imported"`
	Valid     int      `json:"valid"`
	Invalid   int      `json:"invalid"`
	Duplicate int      `json:"duplicate"`
}

// Parse parses content using the requested format (or auto-detect when "auto").
// It does NOT persist; it classifies each parsed node. Duplicates are detected
// within the input set (same ID) and reported but not added to Valid twice.
func Parse(content, format string, options ...Options) ParseResult {
	if strings.TrimSpace(content) == "" {
		return ParseResult{DetectedFormat: detectFormat(content, format)}
	}
	detected := format
	if format == "" || format == FormatAuto {
		detected = detectFormat(content, FormatAuto)
	}

	var opt Options
	if len(options) > 0 {
		opt = options[0]
	}
	var raws []model.RawProxy
	var parseErrs []ParseError
	var err error
	if detected == FormatFreeText {
		raws, parseErrs, err = parseFreeText(content, opt)
	} else {
		raws, parseErrs, err = parseWith(detected, content)
	}
	res := ParseResult{DetectedFormat: detected, Errors: []ParseError{}}
	if err != nil {
		// A hard parse failure (e.g. invalid JSON/YAML) is one error covering the
		// whole content.
		res.Errors = append(res.Errors, ParseError{Line: 1, Content: truncate(content), Reason: err.Error()})
		res.Invalid = countLines(content)
		return res
	}
	// Per-line invalids reported by the raw/csv parsers.
	res.Invalid = len(parseErrs)
	res.Errors = append(res.Errors, parseErrs...)

	seen := map[string]struct{}{}
	for _, rp := range raws {
		p := rawToProxy(rp, "manual")
		if p.ID == "" || p.Host == "" || p.Port <= 0 {
			res.Invalid++
			res.Errors = append(res.Errors, ParseError{
				Line:    lineOf(content, rp.Raw),
				Content: truncate(rp.Raw),
				Reason:  "invalid host or port",
			})
			continue
		}
		if _, dup := seen[p.ID]; dup {
			res.Duplicate++
			continue
		}
		seen[p.ID] = struct{}{}
		res.Valid = append(res.Valid, p)
	}
	return res
}

// Import parses content and, for each valid, non-duplicate node, saves it to the
// store under a manual source record (created/updated by sourceID). It returns
// the import summary. The store is injected for tests.
func Import(ctx context.Context, st store.Store, content, format string, sourceName string, options ...Options) (ImportResult, error) {
	if st == nil {
		return ImportResult{}, errors.New("no store")
	}
	if strings.TrimSpace(sourceName) == "" {
		sourceName = "manual"
	}
	res := Parse(content, format, options...)
	out := ImportResult{
		NodeIDs:   []string{},
		Valid:     len(res.Valid),
		Invalid:   res.Invalid,
		Duplicate: res.Duplicate,
	}
	if len(res.Valid) == 0 {
		return out, nil
	}
	ps := make([]model.Proxy, 0, len(res.Valid))
	for _, p := range res.Valid {
		p.UserManaged = true
		p.Source = sourceName
		p.SourceID = store.SourceID(sourceName, "")
		p.RecordDiscovery(p.SourceID, sourceName, time.Now())
		if p.CreatedAt.IsZero() {
			p.CreatedAt = time.Now()
		}
		ps = append(ps, p)
	}
	ids := make([]string, 0, 2*len(ps))
	for _, p := range ps {
		ids = append(ids, p.ID, model.LegacyProxyID(p))
	}
	existing, err := store.GetMany(ctx, st, ids)
	if err != nil {
		return out, fmt.Errorf("read existing nodes: %w", err)
	}
	preserved := make([]model.Proxy, 0, len(ps))
	legacy := make(map[string]bool)
	for _, p := range ps {
		old, ok := existing[p.ID]
		key := model.LegacyProxyID(p)
		if previous, found := existing[key]; found && key != p.ID && model.ConfigHashOf(previous) == model.ConfigHashOf(p) {
			legacy[key] = true
			if !ok {
				old, ok = previous, true
			}
		}
		if ok {
			old.ID = p.ID
			preserved = append(preserved, old)
		}
	}
	mergePreserved(ps, preserved)
	if format == FormatFreeText {
		known := make(map[string]bool, len(preserved))
		for _, p := range preserved {
			known[p.ID] = true
		}
		fresh := ps[:0]
		for _, p := range ps {
			if known[p.ID] {
				out.Existing++
				continue
			}
			fresh = append(fresh, p)
		}
		ps = fresh
		legacy = nil
		if len(ps) == 0 {
			return out, nil
		}
	}
	if err := st.BulkSave(ctx, ps); err != nil {
		return out, fmt.Errorf("save nodes: %w", err)
	}
	for id := range legacy {
		if err := st.Delete(ctx, id); err != nil && !errors.Is(err, store.ErrNotFound) {
			return out, fmt.Errorf("remove legacy duplicate: %w", err)
		}
	}
	out.Imported = len(ps)

	// Persist a manual source record so it appears in the sources list.
	src := store.Source{
		ID:        store.SourceID(sourceName, ""),
		Name:      sourceName,
		Type:      "manual",
		Format:    res.DetectedFormat,
		Enabled:   true,
		NodeCount: out.Imported,
		Quality:   "good",
	}
	err = st.UpdateSource(ctx, src.ID, func(current *store.Source) error { current.NodeCount = src.NodeCount; return nil })
	if errors.Is(err, store.ErrSourceNotFound) {
		err = st.SaveSource(ctx, src)
	}
	if err != nil {
		return out, fmt.Errorf("save import source: %w", err)
	}
	for _, p := range ps {
		out.NodeIDs = append(out.NodeIDs, p.ID)
	}
	return out, nil
}

// mergePreserved copies each fresh node's preserved (non-source-material)
// fields from the matching stored record. It mirrors scheduler.saveFetched's
// state-preservation block: a manual re-import refreshes only the source-
// material fields (Source, Raw, Username, Password, Transport) and keeps
// everything the node earned through checking/forwarding and operator editing.
// fresh is mutated in place; existing need not be sorted. A fresh node with no
// stored match keeps rawToProxy's defaults (genuinely new node).
func mergePreserved(fresh []model.Proxy, existing []model.Proxy) {
	if len(fresh) == 0 || len(existing) == 0 {
		return
	}
	idx := make(map[string]model.Proxy, len(existing))
	for _, p := range existing {
		idx[p.ID] = p
	}
	for i := range fresh {
		f := &fresh[i]
		old, ok := idx[f.ID]
		if !ok {
			continue // genuinely new node: keep rawToProxy's defaults
		}
		// Preserve check/lifecycle/traffic state.
		f.MergeDiscoveries(old)
		f.Observation = old.Observation
		f.Scenarios = old.Scenarios
		f.AnonymityValidUntil = old.AnonymityValidUntil
		f.Stability = old.Stability
		f.Alive = old.Alive
		f.HealthExpiresAt = old.HealthExpiresAt
		f.AutoBlacklisted = old.AutoBlacklisted
		f.QuarantinedUntil = old.QuarantinedUntil
		f.ProbeFailureStreak = old.ProbeFailureStreak
		f.ProbeFailureSince = old.ProbeFailureSince
		f.NextCheckAt = old.NextCheckAt
		f.Status = old.Status
		f.LatencyMs = old.LatencyMs
		f.SpeedKBps = old.SpeedKBps
		f.Anonymity = old.Anonymity
		f.AnonymityEvidence = old.AnonymityEvidence
		f.LastCheck = old.LastCheck
		f.LastSeen = old.LastSeen
		f.CreatedAt = old.CreatedAt
		f.SuccessCount = old.SuccessCount
		f.FailureCount = old.FailureCount
		f.LastSuccessAt = old.LastSuccessAt
		f.LastFailureAt = old.LastFailureAt
		f.LatestError = old.LatestError
		f.Country = old.Country
		f.CountryName = old.CountryName
		f.Region = old.Region
		f.UploadTotal = old.UploadTotal
		f.DownloadTotal = old.DownloadTotal
		f.ActiveConnections = old.ActiveConnections
		f.Enabled = old.Enabled
		// Offline IP-quality + identity metadata is computed/edited once and
		// must survive a re-import the same way check state does.
		f.IPQualityScore = old.IPQualityScore
		f.IPQualityType = old.IPQualityType
		f.IPQualityStatus = old.IPQualityStatus
		f.ASN = old.ASN
		f.ASOrg = old.ASOrg
		f.Name = old.Name
		f.Pinned, f.Retained, f.Asset = old.Pinned, old.Retained, old.Asset
		f.AllowedClientIDs = append([]string(nil), old.AllowedClientIDs...)
		f.Tags = old.Tags
		// EgressIP is the measured exit identity; a re-import of an unchanged
		// config must not erase it. A changed config gets a different ID (see
		// rawToProxy), so it is not matched here and the stale identity is
		// dropped deliberately.
		f.EgressIP = old.EgressIP
		// If the import brought no transport metadata, keep the previous one so
		// a Clash/v2 node doesn't lose its ws/grpc/tls options on re-import.
		if f.Transport == nil {
			f.Transport = old.Transport
		}
	}
}

// parseWith dispatches to the right source parser for the format. It returns
// parsed raws plus any per-line parse errors (for raw/csv) and a hard error
// (e.g. invalid JSON/YAML).
func parseWith(format, content string) ([]model.RawProxy, []ParseError, error) {
	body := []byte(content)
	switch format {
	case FormatBase64:
		raws, err := source.ParseV2Base64(body, "manual")
		return raws, nil, err
	case FormatClash:
		raws, err := source.ParseClashYAML(body, "manual")
		return raws, nil, err
	case FormatJSON:
		raws, err := source.ParseGeoNode(body)
		return raws, nil, err
	case FormatRaw:
		return parseRawLines(content)
	case FormatCSV:
		raws, errs := parseCSV(content)
		return raws, errs, nil
	default:
		// auto is resolved before calling here; fall back to raw.
		return parseRawLines(content)
	}
}

// parseRawLines parses "host:port [scheme]" lines one at a time, returning the
// valid raws plus per-line errors for invalid entries. It mirrors
// source.ParseList but surfaces per-line failures for the contract's errors[]
// array.
func parseRawLines(content string) ([]model.RawProxy, []ParseError, error) {
	var out []model.RawProxy
	var errs []ParseError
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		rp, ok := parseRawLine(line)
		if !ok {
			errs = append(errs, ParseError{Line: i + 1, Content: truncate(line), Reason: "invalid host:port entry"})
			continue
		}
		out = append(out, rp)
	}
	return out, errs, nil
}

// parseRawLine parses one "host:port [scheme]" entry.
func parseRawLine(line string) (model.RawProxy, bool) {
	if strings.Contains(line, "://") {
		parsed := source.ParseList(line, model.SchemeHTTP, "manual")
		if len(parsed) != 1 {
			return model.RawProxy{}, false
		}
		return parsed[0], true
	}
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return model.RawProxy{}, false
	}
	host, portStr, err := splitHostPort(fields[0])
	if err != nil {
		return model.RawProxy{}, false
	}
	port := atoiSafe(portStr)
	if port <= 0 || port > 65535 || host == "" {
		return model.RawProxy{}, false
	}
	scheme := model.SchemeHTTP
	if len(fields) >= 2 {
		if s := normalizeScheme(fields[1]); s != "" {
			scheme = s
		}
	}
	return model.RawProxy{Host: host, Port: port, Scheme: scheme, Raw: line}, true
}

// parseCSV parses "host,port,scheme" CSV rows (with an optional header). It
// returns the valid raws plus per-line errors for invalid rows.
func parseCSV(content string) ([]model.RawProxy, []ParseError) {
	var out []model.RawProxy
	var errs []ParseError
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, ",")
		if i == 0 && isCSVHeader(fields) {
			continue
		}
		if len(fields) < 2 {
			errs = append(errs, ParseError{Line: i + 1, Content: truncate(line), Reason: "need at least host,port"})
			continue
		}
		host := strings.TrimSpace(fields[0])
		port := atoiSafe(fields[1])
		scheme := model.SchemeHTTP
		if len(fields) >= 3 {
			if s := strings.TrimSpace(fields[2]); s != "" {
				scheme = normalizeScheme(s)
			}
		}
		if host == "" || port <= 0 {
			errs = append(errs, ParseError{Line: i + 1, Content: truncate(line), Reason: "invalid host or port"})
			continue
		}
		out = append(out, model.RawProxy{Host: host, Port: port, Scheme: scheme, Raw: line})
	}
	return out, errs
}

// isCSVHeader detects a header row like host,port,scheme.
func isCSVHeader(fields []string) bool {
	if len(fields) < 2 {
		return false
	}
	low := strings.ToLower(strings.TrimSpace(fields[0]))
	return low == "host" || low == "ip"
}

// detectFormat guesses the format from the content shape. The precedence is:
// clash YAML (starts with "proxies:" or has a "---" + proxies), JSON object
// with "data", base64 v2 subscription (decodes to URI lines), then raw list.
func detectFormat(content, requested string) string {
	trimmed := strings.TrimSpace(content)
	if requested != "" && requested != FormatAuto {
		return requested
	}
	if trimmed == "" {
		return FormatRaw
	}
	// Clash YAML: contains "proxies:" key.
	if strings.Contains(trimmed, "proxies:") {
		return FormatClash
	}
	// JSON object/array starting with { or [.
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		return FormatJSON
	}
	// Base64 v2 subscription: a single blob (no whitespace) decoding to URI
	// lines, OR multiple ss/vmess/trojan:// lines.
	if looksBase64(trimmed) {
		return FormatBase64
	}
	// Heuristic: lines with scheme:// => base64-style v2 (raw uri list).
	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "ss://") || strings.HasPrefix(line, "vmess://") || strings.HasPrefix(line, "trojan://") {
			return FormatBase64
		}
	}
	return FormatRaw
}

// looksBase64 reports whether content is likely a base64 blob (one token, only
// base64 chars, decodes to printable text). It is best-effort; a wrong guess
// just falls through to the raw parser.
func looksBase64(s string) bool {
	if strings.ContainsAny(s, " \t\r") {
		return false
	}
	// Single line; base64 charset.
	for _, r := range s {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '+' || r == '/' || r == '=') {
			return false
		}
	}
	return len(s) >= 16
}

// rawToProxy converts a RawProxy to an unchecked Proxy with a stable ID. The ID
// is ProxyIdentity (config + scheme) — the same identity rule the scheduler
// applies — so a re-import of a credentialed node does not collide with a
// different-credential node on the same host:port, and a credential-less node
// keeps the legacy ProxyID value so existing records are matched in place.
func rawToProxy(rp model.RawProxy, sourceName string) model.Proxy {
	p := model.Proxy{
		Host:      rp.Host,
		Port:      rp.Port,
		Scheme:    rp.Scheme,
		Username:  rp.Username,
		Password:  rp.Password,
		Source:    sourceName,
		Raw:       rp.Raw,
		Transport: rp.Transport,
		Relays:    rp.Relays,
		Enabled:   true,
		Status:    model.StatusPending,
		CreatedAt: time.Now(),
		Name:      rp.Raw,
	}
	p.ConfigHash = model.ConfigHashOf(p)
	p.ID = model.ProxyIdentity(p)
	if p.Name == "" {
		p.Name = rp.Host + ":" + strconv.Itoa(rp.Port)
	}
	return p
}

// --- small helpers ---------------------------------------------------------

// maxSnippetLen caps a content snippet for the error output.
const maxSnippetLen = 120

// truncate caps a content snippet for the error output.
func truncate(s string) string {
	if len(s) > maxSnippetLen {
		return s[:maxSnippetLen] + "…"
	}
	return s
}

// countLines returns the number of non-empty lines.
func countLines(content string) int {
	n := 0
	for _, l := range strings.Split(content, "\n") {
		if strings.TrimSpace(l) != "" {
			n++
		}
	}
	return n
}

// lineOf returns the 1-based line number where needle appears in content, or 1.
func lineOf(content, needle string) int {
	if needle == "" {
		return 1
	}
	for i, line := range strings.Split(content, "\n") {
		if strings.Contains(line, needle) {
			return i + 1
		}
	}
	return 1
}

// atoiSafe parses an int, returning 0 on error.
func atoiSafe(s string) int {
	n := 0
	for _, r := range strings.TrimSpace(s) {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// splitHostPort splits "host:port" (IPv4/hostname); returns an error on a
// missing port. IPv6 [::1]:port is supported.
func splitHostPort(s string) (string, string, error) {
	if strings.HasPrefix(s, "[") {
		idx := strings.Index(s, "]")
		if idx < 0 {
			return "", "", errors.New("bad ipv6")
		}
		host := s[1:idx]
		rest := s[idx+1:]
		if !strings.HasPrefix(rest, ":") {
			return "", "", errors.New("missing port")
		}
		return host, rest[1:], nil
	}
	idx := strings.LastIndex(s, ":")
	if idx < 0 {
		return "", "", errors.New("missing port")
	}
	return s[:idx], s[idx+1:], nil
}

// normalizeScheme maps loose tokens to canonical schemes. Returns "" for
// unknown so the caller keeps the default.
func normalizeScheme(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "http":
		return model.SchemeHTTP
	case "https":
		return model.SchemeHTTPS
	case "socks4":
		return model.SchemeSocks4
	case "socks5", "socks":
		return model.SchemeSocks5
	case "ss":
		return model.SchemeSS
	case "vmess":
		return model.SchemeVMess
	case "trojan":
		return model.SchemeTrojan
	default:
		return ""
	}
}
