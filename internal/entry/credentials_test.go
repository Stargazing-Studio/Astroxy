package entry

import (
	"context"
	"encoding/base64"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestHTTPBasicAndLegacyEntryCredentials(t *testing.T) {
	cfg := Config{AuthToken: "global:token", APIKeys: []APIKey{{Name: "client", Key: "named-token"}}}
	for _, tc := range []struct {
		header, account string
		valid           bool
	}{
		{"global:token", "token", true},
		{"Basic " + base64.StdEncoding.EncodeToString([]byte("user:global:token")), "token", true},
		{"basic " + base64.StdEncoding.EncodeToString([]byte(":named-token")), "client", true},
		{"Basic " + base64.StdEncoding.EncodeToString([]byte("named-token")), "", false},
		{"Basic " + base64.StdEncoding.EncodeToString([]byte("named-token:wrong")), "", false},
		{"Basic malformed", "", false},
		{"", "", false},
	} {
		account, ok := cfg.checkHTTPAuth(tc.header)
		require.Equal(t, tc.valid, ok)
		require.Equal(t, tc.account, account)
	}
}

func TestSOCKSHandshakeKeepsCredentialSnapshot(t *testing.T) {
	for _, clear := range []bool{false, true} {
		t.Run(map[bool]string{false: "rotate", true: "clear"}[clear], func(t *testing.T) {
			s := New(Config{AuthToken: "old"}, nil)
			client, server := net.Pipe()
			defer client.Close()
			defer server.Close()
			done := make(chan struct{})
			go func() { defer close(done); s.serveSOCKSConn(context.Background(), server) }()
			require.NoError(t, client.SetDeadline(time.Now().Add(2*time.Second)))
			_, err := client.Write([]byte{5, 1, 2})
			require.NoError(t, err)
			response := make([]byte, 2)
			_, err = io.ReadFull(client, response)
			require.NoError(t, err)
			require.Equal(t, []byte{5, 2}, response)
			s.UpdateConfig(Config{AuthToken: "new"})
			presented, expected := "old", byte(0)
			if clear {
				s.UpdateConfig(Config{})
				presented, expected = "bad", 1
			}
			_, err = client.Write(append([]byte{1, 1, 'u', byte(len(presented))}, []byte(presented)...))
			require.NoError(t, err)
			_, err = io.ReadFull(client, response)
			require.NoError(t, err)
			require.Equal(t, []byte{1, expected}, response)
			client.Close()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("handshake did not stop")
			}
		})
	}
}

func TestConfigCredentialRotation(t *testing.T) {
	s := New(Config{AuthToken: "global-old"}, nil)
	cfg := Config{APIKeys: []APIKey{{Name: "client", Key: "client-new"}}}
	s.UpdateConfig(cfg)
	_, ok := s.checkAuth("invalid")
	require.False(t, ok, "switching to client keys must not open the listener")
	_, ok = s.checkAuth("global-old")
	require.False(t, ok)
	name, ok := s.ValidateAPIKey("client-new")
	require.True(t, ok)
	require.Equal(t, "client", name)
	cfg.APIKeys[0].Key = "caller-mutated"
	_, ok = s.ValidateAPIKey("client-new")
	require.True(t, ok)
	s.UpdateConfig(Config{AuthToken: "global-new"})
	_, ok = s.ValidateAPIKey("client-new")
	require.False(t, ok)
	_, ok = s.checkAuth("global-new")
	require.True(t, ok)
}

func TestConcurrentCredentialModeSwitchStaysAuthenticated(t *testing.T) {
	global := Config{AuthToken: "global-value"}
	keys := Config{APIKeys: []APIKey{{Name: "client", Key: "client-value"}}}
	s := New(global, nil)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 5000 {
			s.UpdateConfig(keys)
			s.UpdateConfig(global)
		}
	}()
	defer wg.Wait()
	for range 10000 {
		_, ok := s.checkAuth("invalid")
		require.False(t, ok)
	}
}
