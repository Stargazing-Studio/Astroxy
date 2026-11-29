package xray

import (
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestXHTTPAndCustomVLESSIDPreserved(t *testing.T) {
	p := model.Proxy{Scheme: "vless", Host: "proxy.example", Port: 443, Password: "custom-user", Transport: &model.Transport{Network: "xhttp", TLS: true, WSPath: "/split", WSHeaders: map[string]string{"Host": "front.example"}, XHTTPOpts: map[string]any{"mode": "packet-up"}}}
	o, err := Outbound(p)
	require.NoError(t, err)
	s := o["streamSettings"].(map[string]any)
	require.Equal(t, "packet-up", s["xhttpSettings"].(map[string]any)["mode"])
	require.Equal(t, "/split", s["xhttpSettings"].(map[string]any)["path"])
	require.Equal(t, "custom-user", o["settings"].(map[string]any)["vnext"].([]any)[0].(map[string]any)["users"].([]any)[0].(map[string]any)["id"])
	p.Transport.XHTTPOpts["extra"] = map[string]any{"downloadSettings": map[string]any{"address": "127.0.0.1"}}
	require.False(t, Renderable(p), "separate download endpoints need their own address policy")
}
