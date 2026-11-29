package outboundengine

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/stretchr/testify/require"
)

func TestRealCoreTransports(t *testing.T) {
	for _, kind := range []string{"ws", "ws-strict", "xray-strict", "grpc", "h2", "vision", "vision-udp443", "xray-reality", "reality", "xhttp"} {
		t.Run(kind, func(t *testing.T) {
			binary := os.Getenv("ASTROXY_TEST_SINGBOX")
			if kind == "xhttp" {
				binary = os.Getenv("ASTROXY_TEST_XRAY")
			}
			if binary == "" {
				t.Skip("set core binary paths for integration")
			}
			binary, _ = filepath.Abs(binary)
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			port := ln.Addr().(*net.TCPAddr).Port
			ln.Close()
			user := "11111111-1111-4111-8111-111111111111"
			transport := map[string]any{"type": kind}
			tr := &model.Transport{Network: kind}
			strict := kind == "ws-strict" || kind == "xray-strict"
			if strict {
				transport["type"], tr.Network = "ws", "ws"
			}
			if kind == "xray-strict" {
				tr.Fingerprint = "unsafe"
			}
			switch kind {
			case "ws":
				transport["path"] = "/ws"
				tr.WSPath = "/ws"
			case "grpc":
				transport["service_name"] = "test"
				tr.GRPCService = "test"
			case "h2":
				transport["type"] = "http"
				transport["path"] = "/h2"
				tr.H2Opts = map[string]any{"path": "/h2"}
			}
			cfg := map[string]any{"log": map[string]any{"disabled": true}, "inbounds": []any{map[string]any{"type": "vless", "listen": "127.0.0.1", "listen_port": port, "users": []any{map[string]any{"uuid": user}}, "transport": transport}}, "outbounds": []any{map[string]any{"type": "direct", "tag": "direct"}}, "route": map[string]any{"final": "direct"}}
			if kind == "reality" || kind == "vision-udp443" || kind == "xray-reality" {
				handshake := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
				handshake.EnableHTTP2 = true
				handshake.TLS = &tls.Config{MinVersion: tls.VersionTLS13}
				handshake.StartTLS()
				defer handshake.Close()
				key, err := ecdh.X25519().GenerateKey(rand.Reader)
				require.NoError(t, err)
				inbound := cfg["inbounds"].([]any)[0].(map[string]any)
				delete(inbound, "transport")
				inbound["users"].([]any)[0].(map[string]any)["flow"] = "xtls-rprx-vision"
				inbound["tls"] = map[string]any{"enabled": true, "server_name": "example.com", "reality": map[string]any{
					"enabled": true, "handshake": map[string]any{"server": "127.0.0.1", "server_port": handshake.Listener.Addr().(*net.TCPAddr).Port},
					"private_key": base64.RawURLEncoding.EncodeToString(key.Bytes()), "short_id": []string{"0123456789abcdef"},
				}}
				tr.Network, tr.Flow, tr.TLS, tr.SNI = "tcp", "xtls-rprx-vision", true, "example.com"
				tr.PublicKey = base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes())
				tr.ShortID = "0123456789abcdef"
				if kind == "vision-udp443" {
					tr.Flow += "-udp443"
				}
				if kind == "xray-reality" {
					tr.Fingerprint = "hellochrome_auto"
				}
			}
			if kind == "ws" || strict || kind == "h2" || kind == "vision" {
				tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
				defer tlsServer.Close()
				cert := tlsServer.TLS.Certificates[0]
				key, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
				require.NoError(t, err)
				dir := t.TempDir()
				certPath, keyPath := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
				require.NoError(t, os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}), 0600))
				require.NoError(t, os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0600))
				inbound := cfg["inbounds"].([]any)[0].(map[string]any)
				inbound["tls"] = map[string]any{"enabled": true, "certificate_path": certPath, "key_path": keyPath}
				tr.TLS, tr.SkipCert = true, true
				if kind == "vision" {
					delete(inbound, "transport")
					inbound["users"].([]any)[0].(map[string]any)["flow"] = "xtls-rprx-vision"
					tr.Network = "tcp"
					tr.Flow = "xtls-rprx-vision"
				}
			}
			args := []string{"run", "-c", "stdin"}
			ec := Config{Enabled: true, Path: binary, MaxProcesses: 2, BatchSize: 16}
			if kind == "vision-udp443" || kind == "xray-reality" || kind == "xray-strict" {
				ec.XrayPath = os.Getenv("ASTROXY_TEST_XRAY")
				if ec.XrayPath == "" {
					t.Skip("set ASTROXY_TEST_XRAY for integration")
				}
			}
			if kind == "xhttp" {
				user = "custom-test-user"
				tr.WSPath = "/split"
				tr.XHTTPOpts = map[string]any{"mode": "packet-up"}
				cfg = map[string]any{"log": map[string]any{"loglevel": "none"}, "inbounds": []any{map[string]any{"protocol": "vless", "listen": "127.0.0.1", "port": port, "settings": map[string]any{"clients": []any{map[string]any{"id": user}}, "decryption": "none"}, "streamSettings": map[string]any{"network": "xhttp", "xhttpSettings": map[string]any{"path": "/split"}}}}, "outbounds": []any{map[string]any{"protocol": "freedom", "tag": "direct"}}}
				args = []string{"run", "-config", "stdin:", "-format", "json"}
				ec.Path = ""
				ec.XrayPath = binary
			}
			raw, _ := json.Marshal(cfg)
			if kind == "xhttp" {
				cfg["outbounds"].([]any)[0].(map[string]any)["settings"] = map[string]any{"finalRules": []any{map[string]any{"action": "allow", "ip": []string{"127.0.0.1/32"}}}}
				raw, _ = json.Marshal(cfg)
			}
			cmd := exec.Command(binary, args...)
			hideWindow(cmd)
			cmd.Stdin = bytes.NewReader(raw)
			cmd.Stderr = io.Discard
			require.NoError(t, cmd.Start())
			defer func() { cmd.Process.Kill(); cmd.Wait() }()
			require.Eventually(t, func() bool {
				c, e := net.DialTimeout("tcp", ln.Addr().String(), 20*time.Millisecond)
				if e != nil {
					return false
				}
				c.Close()
				return true
			}, 3*time.Second, 20*time.Millisecond)
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "through-"+kind) }))
			defer target.Close()
			policy, _ := netguard.New([]string{"127.0.0.1/32"})
			p := model.Proxy{ID: kind, Scheme: "vless", Host: "127.0.0.1", Port: port, Password: user, Transport: tr}
			if kind == "reality" {
				tr.SkipCert = true
			}
			e, err := New(context.Background(), ec, policy, strict || kind == "reality" || !tr.SkipCert, nil)
			require.NoError(t, err)
			defer e.Close()
			require.True(t, e.Supports(p))
			if kind == "vision-udp443" || kind == "xray-reality" {
				require.Equal(t, "xray", e.backend(p))
			}
			prepared, ready, release := e.PrepareChecks(context.Background(), []model.Proxy{p})
			require.Len(t, ready, 1)
			defer release()
			require.Len(t, e.batches, 1)
			require.Equal(t, 1, e.batches[0].refs)
			transportHTTP := &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				return e.Dial(context.WithValue(ctx, preparedCheckKey{}, prepared.Value(preparedCheckKey{})), p, address)
			}}
			defer transportHTTP.CloseIdleConnections()
			client := http.Client{Transport: transportHTTP, Timeout: 8 * time.Second}
			r, err := client.Get(target.URL)
			if strict {
				require.Error(t, err)
				require.True(t, p.Transport.SkipCert)
				require.Contains(t, e.batches[0].nodes, model.ConfigHashOf(p))
				return
			}
			require.NoError(t, err)
			defer r.Body.Close()
			b, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.Equal(t, "through-"+kind, string(b))
			if kind == "reality" {
				require.True(t, p.Transport.SkipCert, "successful verified connection preserves imported setting")
			}
		})
	}
}
