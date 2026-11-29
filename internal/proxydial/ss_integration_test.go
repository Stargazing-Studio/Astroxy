package proxydial

import (
	"context"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	shadowsocks "github.com/shadowsocks/go-shadowsocks2/core"
	"github.com/shadowsocks/go-shadowsocks2/socks"
)

// TestMain disables go-shadowsocks2's shared salt-replay bloom filter by
// setting SHADOWSOCKS_SF_CAPACITY<0 before any cipher init. The filter is a
// process-global singleton; when the client (writer) and server (reader) live
// in the same process (as in these integration tests), the writer adding the
// salt makes the reader reject it as "repeated", which would false-fail the
// handshake. Disabling it is safe for tests; production deployments are single
// role per process and unaffected.
func TestMain(m *testing.M) {
	_ = os.Setenv("SHADOWSOCKS_SF_CAPACITY", "-1")
	os.Exit(m.Run())
}

// TestSSDialAddrReadable verifies the ss dialer writes a SOCKS address the
// go-shadowsocks2 server can decrypt and parse. This isolates the handshake
// from relay plumbing.
func TestSSDialAddrReadable(t *testing.T) {
	cipherName := "aes-256-gcm"
	password := "test-password"
	ciph, err := shadowsocks.PickCipher(cipherName, nil, password)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	gotAddr := make(chan string, 1)
	go func() {
		c, err := srv.Accept()
		if err != nil {
			gotAddr <- "accept-err:" + err.Error()
			return
		}
		sc := ciph.StreamConn(c)
		addr, err := socks.ReadAddr(sc)
		if err != nil {
			gotAddr <- "readaddr-err:" + err.Error()
			return
		}
		gotAddr <- addr.String()
		_ = c.Close()
	}()

	p := model.Proxy{
		Scheme:    model.SchemeSS,
		Host:      "127.0.0.1",
		Port:      srv.Addr().(*net.TCPAddr).Port,
		Password:  password,
		Transport: &model.Transport{Cipher: cipherName},
	}
	d, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := d.Dial(ctx, p, "example.com:443")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	// Trigger the addr write by writing a single byte (forces the AEAD writer
	// to flush the salt + addr record).
	conn.Write([]byte("x"))

	select {
	case a := <-gotAddr:
		if a != "example.com:443" {
			t.Fatalf("server saw addr %q, want example.com:443", a)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server did not read addr")
	}
}

// TestSSDialEndToEnd stands up an in-process ss server plus a plain TCP echo
// target, then dials through the ss dialer and confirms bytes flow end-to-end.
func TestSSDialEndToEnd(t *testing.T) {
	cipherName := "aes-256-gcm"
	password := "test-password"
	ciph, err := shadowsocks.PickCipher(cipherName, nil, password)
	if err != nil {
		t.Fatal(err)
	}

	// Echo target: echoes bytes back as they arrive (streaming), stays open
	// until the ss server closes it.
	target, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	go func() {
		for {
			c, err := target.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				io.Copy(c, c) // echo until peer closes
			}(c)
		}
	}()

	// ss server.
	srv, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	go func() {
		for {
			c, err := srv.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sc := ciph.StreamConn(c)
				addr, err := socks.ReadAddr(sc)
				if err != nil {
					return
				}
				rc, err := net.Dial("tcp", addr.String())
				if err != nil {
					return
				}
				defer rc.Close()
				// Relay both directions until both sides EOF.
				done := make(chan struct{}, 2)
				go func() {
					io.Copy(rc, sc)
					if cw, ok := rc.(interface{ CloseWrite() error }); ok {
						cw.CloseWrite()
					}
					done <- struct{}{}
				}()
				go func() {
					io.Copy(sc, rc)
					if cw, ok := sc.(interface{ CloseWrite() error }); ok {
						cw.CloseWrite()
					}
					done <- struct{}{}
				}()
				<-done
				<-done
			}(c)
		}
	}()

	p := model.Proxy{
		Scheme:    model.SchemeSS,
		Host:      "127.0.0.1",
		Port:      srv.Addr().(*net.TCPAddr).Port,
		Password:  password,
		Transport: &model.Transport{Cipher: cipherName},
	}
	d, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := d.Dial(ctx, p, target.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	msg := []byte("hello ss handshake\n")
	if _, err := conn.Write(msg); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(buf) != string(msg) {
		t.Fatalf("echo = %q, want %q", buf, msg)
	}
}

// TestSSDialWrongPassword verifies a wrong password fails the handshake (the
// AEAD auth tag won't match) instead of producing a false tunnel.
func TestSSDialWrongPassword(t *testing.T) {
	cipherName := "aes-256-gcm"
	ciph, err := shadowsocks.PickCipher(cipherName, nil, "real-password")
	if err != nil {
		t.Fatal(err)
	}
	srv, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	go func() {
		for {
			c, err := srv.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sc := ciph.StreamConn(c)
				_, _ = socks.ReadAddr(sc) // AEAD auth fails here
			}(c)
		}
	}()
	p := model.Proxy{
		Scheme:    model.SchemeSS,
		Host:      "127.0.0.1",
		Port:      srv.Addr().(*net.TCPAddr).Port,
		Password:  "wrong-password",
		Transport: &model.Transport{Cipher: cipherName},
	}
	d, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := d.Dial(ctx, p, "127.0.0.1:80")
	if err == nil {
		defer conn.Close()
		conn.Write([]byte("anything"))
		buf := make([]byte, 8)
		if _, rerr := conn.Read(buf); rerr == nil {
			t.Fatalf("wrong-password handshake unexpectedly succeeded")
		}
	}
}
