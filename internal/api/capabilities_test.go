package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
)

func TestCapabilitySelectionAndExportAgree(t *testing.T) {
	s, st, _, _ := newServer(t)
	ps := []model.Proxy{
		{ID: "a", Scheme: model.SchemeVLESS, Host: "a.example", Port: 443},
		{ID: "b", Scheme: model.SchemeVMess, Host: "b.example", Port: 443, Transport: &model.Transport{Network: "ws"}},
		{ID: "c", Scheme: model.SchemeHTTP, Host: "c.example", Port: 80},
		{ID: "d", Scheme: model.SchemeSocks4, Host: "d.example", Port: 1080},
	}
	require.NoError(t, st.BulkSave(context.Background(), ps))
	token := loginOK(t, s)
	batch := s.importBatches.add([]string{"a", "b", "c", "d"}, s.nowT())
	for _, suffix := range []string{"", "&batch=" + batch} {
		w := do(s, "GET", "/api/nodes?capability=forward&size=1"+suffix, token)
		require.Equal(t, 200, w.Code, w.Body.String())
		var page struct {
			Items []nodeDTO `json:"items"`
			Total int       `json:"total"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
		require.Equal(t, 2, page.Total)
		require.Len(t, page.Items, 1)
		require.True(t, page.Items[0].Capabilities.Forward.Supported)
		w = do(s, "GET", "/api/nodes/export?capability=forward"+suffix, token)
		require.Equal(t, 200, w.Code)
		rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(w.Body.String(), "\xef\xbb\xbf"))).ReadAll()
		require.NoError(t, err)
		require.Len(t, rows, 3)
		require.Equal(t, "c", rows[1][0])
		require.Equal(t, "d", rows[2][0])
	}
	for _, p := range ps {
		c := capabilitiesOf(p)
		for format := range knownFormats {
			require.Equal(t, len(renderableNodes([]model.Proxy{p}, format)) == 1, c.Exports[format].Supported)
		}
	}
	require.Equal(t, "probe_only", capabilitiesOf(ps[0]).Forward.Reason)
	require.Equal(t, "unsupported_transport", capabilitiesOf(ps[1]).Probe.Reason)
	for _, path := range []string{"/api/nodes", "/api/nodes/export"} {
		require.Equal(t, 400, do(s, "GET", path+"?capability=export:invalid", token).Code)
	}
}
