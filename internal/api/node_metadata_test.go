package api

import (
	"context"
	"encoding/json"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
	"net/url"
	"testing"
	"time"
)

func TestNodeMetadataDoesNotChangeHealthAndSurvivesConfigEdit(t *testing.T) {
	s, st, _, _ := newServer(t)
	token := loginOK(t, s)
	ctx := context.Background()
	p := model.Proxy{Host: "proxy.example", Port: 8080, Scheme: "http", Alive: true, Enabled: true, LastCheck: time.Now().UTC().Truncate(time.Second)}
	p.ID = model.ProxyIdentity(p)
	require.NoError(t, st.Save(ctx, p))
	body := []byte(`{"allowedClientIds":["dedicated-client"],"pinned":true,"retained":true,"asset":{"vendor":"Vendor","currency":"JPY","costMinor":100,"billingCycle":"monthly","expiresAt":"2026-01-01T00:00:00Z"}}`)
	w := do(s, "PUT", "/api/nodes/"+p.ID, token, body)
	require.Equal(t, 200, w.Code, w.Body.String())
	after, err := st.Get(ctx, p.ID)
	require.NoError(t, err)
	require.Equal(t, p.LastCheck, after.LastCheck)
	require.True(t, after.Alive)
	require.True(t, after.Retained)
	require.True(t, after.Pinned)
	require.Equal(t, model.ConfigHashOf(p), model.ConfigHashOf(after))
	w = do(s, "DELETE", "/api/nodes/"+p.ID, token)
	require.Equal(t, 409, w.Code)
	w = do(s, "GET", "/api/assets/due", token)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"total":1`)
	w = do(s, "PUT", "/api/nodes/"+p.ID, token, []byte(`{"port":8081}`))
	require.Equal(t, 200, w.Code, w.Body.String())
	var dto nodeDTO
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &dto))
	require.Equal(t, []string{"dedicated-client"}, dto.AllowedClientIDs)
	require.True(t, dto.Retained)
	require.Equal(t, "Vendor", dto.Asset.Vendor)
	require.Equal(t, "pending", dto.Status)
	w = do(s, "PUT", "/api/nodes/"+dto.ID, token, []byte(`{"retained":"false"}`))
	require.Equal(t, 400, w.Code)
	w = do(s, "PUT", "/api/nodes/"+dto.ID, token, []byte(`{"asset":{"costMinor":1.5}}`))
	require.Equal(t, 400, w.Code)
	w = do(s, "POST", "/api/nodes/bulk", token, []byte(`{"ids":["`+dto.ID+`"],"action":"unretain"}`))
	require.Equal(t, 200, w.Code)
	after, err = st.Get(ctx, dto.ID)
	require.NoError(t, err)
	require.False(t, after.Retained)
	require.True(t, after.Pinned)
}

func TestOutputTemplateDoesNotRenameStoredNodes(t *testing.T) {
	s, st, _, _ := newServer(t)
	token := loginOK(t, s)
	ctx := context.Background()
	p := model.Proxy{Host: "proxy.example", Port: 8080, Scheme: "http", Alive: true, Enabled: true, LastCheck: time.Now(), Name: "Original", Country: "JP", Username: "user", Password: "secret"}
	p.ID = model.ProxyIdentity(p)
	require.NoError(t, st.Save(ctx, p))
	for _, format := range []string{"clash", "mihomo", "sing-box", "v2ray", "plain", "surge", "quantumult", "loon"} {
		w := do(s, "GET", "/api/sub?token="+testSubToken+"&format="+format+"&name_template="+url.QueryEscape("{{cc}}-{{seq}}"), token)
		require.Equal(t, 200, w.Code, w.Body.String())
		if format != "v2ray" {
			require.Contains(t, w.Body.String(), "JP-1")
			require.NotContains(t, w.Body.String(), "Original")
		}
	}
	after, err := st.Get(ctx, p.ID)
	require.NoError(t, err)
	require.Equal(t, "Original", after.Name)
	require.Equal(t, p.Password, after.Password)
	w := do(s, "GET", "/api/sub?token="+testSubToken+"&name_template="+url.QueryEscape("{{missing}}"), token)
	require.Equal(t, 400, w.Code)
}

func TestSourceAssetPartialUpdate(t *testing.T) {
	s, _, _, _ := newServer(t)
	token := loginOK(t, s)
	w := do(s, "POST", "/api/sources", token, []byte(`{"name":"Paid","url":"https://proxy.example/sub","asset":{"vendor":"Vendor","currency":"USD","costMinor":1000}}`))
	require.Equal(t, 201, w.Code, w.Body.String())
	var src sourceDTO
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &src))
	w = do(s, "PUT", "/api/sources/"+src.ID, token, []byte(`{"enabled":false}`))
	require.Equal(t, 200, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &src))
	require.Equal(t, int64(1000), src.Asset.CostMinor)
	w = do(s, "PUT", "/api/sources/"+src.ID, token, []byte(`{"asset":{"expiresAt":"tomorrow"}}`))
	require.Equal(t, 400, w.Code)
}
