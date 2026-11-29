package importer

import (
	"context"
	"strings"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/stretchr/testify/require"
)

func TestFreeTextExtractsLinksWithoutFetchingPages(t *testing.T) {
	content := "消息 [节点](socks5://user:p%40ss@[2001:db8::1]:1080#Tokyo)\n网页 https://example.org:443/list?ip=192.0.2.1:80\n代码 `192.0.2.2:8080`\n重复 socks5://user:p%40ss@[2001:db8::1]:1080#Another\n错误 socks5://example.org:99999\n普通介绍 https://example.org/hello 2026/11/20"
	r := Parse(content, FormatFreeText, Options{BareScheme: "socks5"})
	require.Len(t, r.Valid, 2)
	require.Equal(t, 1, r.Invalid)
	require.Equal(t, 1, r.Duplicate)
	require.Equal(t, "2001:db8::1", r.Valid[0].Host)
	require.Equal(t, "p@ss", r.Valid[0].Password)
	require.Equal(t, "socks5", r.Valid[1].Scheme)
	require.Equal(t, 5, r.Errors[0].Line)
}

func TestFreeTextPreservesProtocolQueryAndNames(t *testing.T) {
	r := Parse("[vless](vless://1f08bb42-744d-4fa6-8ad8-0308f101f762@proxy.example:443?security=tls&type=ws&path=%2Ftest#Tokyo)\nss://YWVzLTEyOC1nY206cGFzcw==@192.0.2.4:8388#SS\nhttp://user:p%40ss@proxy.example:8080#Proxy", FormatFreeText)
	require.Zero(t, r.Invalid, r.Errors)
	require.Len(t, r.Valid, 3)
	require.Equal(t, "Tokyo", r.Valid[0].Name)
	require.Equal(t, "/test", r.Valid[0].Transport.WSPath)
	require.NotContains(t, r.Valid[0].Raw, "#Tokyo)")
	require.Equal(t, "p@ss", r.Valid[2].Password)
}

func TestFreeTextLimitsAndAtomicDedup(t *testing.T) {
	for _, text := range []string{strings.Repeat("x", MaxTextBytes+1), strings.Repeat("192.0.2.1:80 ", MaxCandidates+1)} {
		r := Parse(text, FormatFreeText)
		require.Empty(t, r.Valid)
		require.NotEmpty(t, r.Errors)
	}
	st := store.NewMemStore()
	ctx := context.Background()
	text := "192.0.2.1:80 192.0.2.1:80"
	first, err := Import(ctx, st, text, FormatFreeText, "test")
	require.NoError(t, err)
	require.Equal(t, 1, first.Imported)
	p, err := st.Get(ctx, first.NodeIDs[0])
	require.NoError(t, err)
	p.Enabled = false
	p.Name = "Keep"
	p.Retained = true
	p.Pinned = true
	require.NoError(t, st.Save(ctx, p))
	second, err := Import(ctx, st, text, FormatFreeText, "another")
	require.NoError(t, err)
	require.Zero(t, second.Imported)
	require.Equal(t, 1, second.Existing)
	require.Empty(t, second.NodeIDs)
	after, err := st.Get(ctx, p.ID)
	require.NoError(t, err)
	require.Equal(t, p, after)
}
