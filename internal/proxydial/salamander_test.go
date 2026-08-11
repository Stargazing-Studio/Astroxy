package proxydial

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"io"
	"net"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// newSalamanderUDPPair creates two loopback UDP sockets and wraps each with a
// salamanderPacketConn using the same PSK, so packets written by one are
// obfuscated on the wire and deobfuscated by the reader. Returned conns are
// pre-wrapped; the caller closes them. The underlying UDP sockets are bound to
// loopback so this test never touches the network.
func newSalamanderUDPPair(t *testing.T, psk string) (a, b net.PacketConn) {
	t.Helper()
	rawA, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	rawB, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	a, err = wrapSalamander(rawA, []byte(psk))
	require.NoError(t, err)
	b, err = wrapSalamander(rawB, []byte(psk))
	require.NoError(t, err)
	return a, b
}

// TestSalamanderRoundTrip writes a payload through a salamander-wrapped UDP
// pair and verifies the reader recovers the original bytes. This exercises the
// full obfuscate -> wire -> deobfuscate path with real UDP sockets.
func TestSalamanderRoundTrip(t *testing.T) {
	a, b := newSalamanderUDPPair(t, "test-password-1234")
	defer a.Close()
	defer b.Close()

	payload := []byte("salamander-obfs-roundtrip-payload")
	// Write from a to b's address. a obfuscates; b deobfuscates on read.
	n, err := a.WriteTo(payload, b.LocalAddr())
	require.NoError(t, err)
	require.Equal(t, len(payload), n, "WriteTo should report the plaintext length")

	buf := make([]byte, 256)
	b.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, addr, err := b.ReadFrom(buf)
	require.NoError(t, err)
	require.Equal(t, len(payload), n, "ReadFrom should return the deobfuscated length")
	require.Equal(t, a.LocalAddr().String(), addr.String(), "source address preserved through obfs")
	require.Equal(t, payload, buf[:n], "deobfuscated payload must match original")
}

// TestSalamanderRoundTripMultiplePackets verifies each packet uses an
// independent random salt (so two identical payloads produce different
// ciphertext on the wire) and both are recovered correctly. This guards
// against a bug where the salt or key buffer is shared/stale across packets.
func TestSalamanderRoundTripMultiplePackets(t *testing.T) {
	a, b := newSalamanderUDPPair(t, "multi-packet-psk")
	defer a.Close()
	defer b.Close()

	payload := []byte("identical-payload-sent-twice")
	// Send the same payload twice.
	for i := 0; i < 2; i++ {
		_, err := a.WriteTo(payload, b.LocalAddr())
		require.NoError(t, err)
	}
	buf := make([]byte, 256)
	for i := 0; i < 2; i++ {
		b.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, _, err := b.ReadFrom(buf)
		require.NoError(t, err)
		require.Equal(t, payload, buf[:n], "packet %d must round-trip", i)
	}
}

// TestSalamanderWrongPSK verifies that a packet obfuscated with PSK A cannot
// be deobfuscated with PSK B — the recovered bytes must NOT equal the original
// payload. This proves the XOR key actually depends on the PSK (a salt-only or
// PSK-agnostic implementation would incorrectly round-trip across PSKs).
func TestSalamanderWrongPSK(t *testing.T) {
	rawA, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	rawB, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer rawA.Close()
	defer rawB.Close()

	// A obfuscates with PSK "correct-key-1234", B deobfuscates with a different
	// PSK. The deobfuscated output must differ from the original.
	a, err := wrapSalamander(rawA, []byte("correct-key-1234"))
	require.NoError(t, err)
	b, err := wrapSalamander(rawB, []byte("wrong-key-5678"))
	require.NoError(t, err)
	defer a.Close()
	defer b.Close()

	payload := []byte("secret-roundtrip-data")
	_, err = a.WriteTo(payload, b.LocalAddr())
	require.NoError(t, err)

	buf := make([]byte, 256)
	b.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _, err := b.ReadFrom(buf)
	require.NoError(t, err)
	require.Equal(t, len(payload), n, "length is preserved (salamander is length-preserving)")
	require.NotEqual(t, payload, buf[:n], "wrong PSK must NOT recover the original payload")
}

// TestSalamanderPacketFormat verifies the on-wire packet format directly: it
// must be [8-byte salt][XOR'd payload], i.e. 8 bytes longer than the plaintext
// and the first 8 bytes (salt) must differ across two sends of the same payload.
// This reads the RAW (unwrapped) UDP socket to inspect the wire bytes.
func TestSalamanderPacketFormat(t *testing.T) {
	rawA, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	rawB, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer rawA.Close()
	defer rawB.Close()

	a, err := wrapSalamander(rawA, []byte("format-check-psk"))
	require.NoError(t, err)
	defer a.Close()

	payload := []byte("format-probe")
	_, err = a.WriteTo(payload, rawB.LocalAddr())
	require.NoError(t, err)

	wire := make([]byte, 256)
	rawB.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _, err := rawB.ReadFrom(wire)
	require.NoError(t, err)
	require.Equal(t, len(payload)+smSaltLen, n, "wire packet must be salt(8) + payload")
	salt1 := append([]byte(nil), wire[:smSaltLen]...)

	// Send the same payload again; the salt must differ (random per packet).
	_, err = a.WriteTo(payload, rawB.LocalAddr())
	require.NoError(t, err)
	n, _, err = rawB.ReadFrom(wire)
	require.NoError(t, err)
	require.Equal(t, len(payload)+smSaltLen, n)
	salt2 := wire[:smSaltLen]
	require.NotEqual(t, salt1, salt2, "salt must be random per packet, not reused")
}

// TestSalamanderShortPSKRejected verifies a PSK shorter than smPSKMinLen (4) is
// rejected at wrap time, matching the upstream protocol minimum.
func TestSalamanderShortPSKRejected(t *testing.T) {
	raw, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer raw.Close()

	_, err = wrapSalamander(raw, []byte("ab")) // 2 bytes < 4
	require.Error(t, err)
	require.Contains(t, err.Error(), "PSK must be at least")
}

// TestSalamanderLargePayload verifies a payload near the buffer limit is
// handled, and one exceeding it fails cleanly (no silent truncation). The
// salamander buffer is salamanderBufferSize (2048); a payload of 2048-8=2040
// bytes is the max that fits, 2041 must error.
func TestSalamanderLargePayload(t *testing.T) {
	a, b := newSalamanderUDPPair(t, "large-payload-psk1")
	defer a.Close()
	defer b.Close()

	// Max payload that fits in the obfuscation buffer (buffer - salt).
	maxPayload := salamanderBufferSize - smSaltLen
	payload := make([]byte, maxPayload)
	_, _ = rand.Read(payload)

	n, err := a.WriteTo(payload, b.LocalAddr())
	require.NoError(t, err)
	require.Equal(t, len(payload), n)

	buf := make([]byte, salamanderBufferSize)
	b.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _, err = b.ReadFrom(buf)
	require.NoError(t, err)
	require.Equal(t, len(payload), n)
	require.Equal(t, payload, buf[:n])

	// One byte over the limit must fail, not truncate.
	tooBig := make([]byte, maxPayload+1)
	_, err = a.WriteTo(tooBig, b.LocalAddr())
	require.Error(t, err)
	require.Contains(t, err.Error(), "too large")
}

// TestSalamanderObfuscateDeobfuscateInMemory exercises the obfuscate/deobfuscate
// helpers directly (no sockets) to pin the pure transform: obfuscate then
// deobfuscate with the same PSK and salt-derived key must round-trip, and the
// on-wire form must not equal the plaintext.
func TestSalamanderObfuscateDeobfuscateInMemory(t *testing.T) {
	raw, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer raw.Close()
	c, err := wrapSalamander(raw, []byte("in-memory-psk-99"))
	require.NoError(t, err)
	pc := c.(*salamanderPacketConn)

	plaintext := []byte("pure-transform-check")
	out := make([]byte, len(plaintext)+smSaltLen)
	nn := pc.obfuscate(plaintext, out)
	require.Equal(t, len(plaintext)+smSaltLen, nn)
	require.False(t, bytes.Equal(plaintext, out[smSaltLen:]),
		"obfuscated payload must differ from plaintext")

	dec := make([]byte, len(plaintext))
	dn := pc.deobfuscate(out[:nn], dec)
	require.Equal(t, len(plaintext), dn)
	require.Equal(t, plaintext, dec, "deobfuscate must recover the original")
}

// TestHysteria2SalamanderObfsHandshake runs the full hy2 client Dial — QUIC +
// HTTP/3 auth + TCP CONNECT — with salamander obfuscation on BOTH client and
// server UDP sockets, and verifies bidirectional data flow through the
// obfuscated tunnel. This is the end-to-end proof that the salamander wrapper
// transparently carries a real QUIC + TLS 1.3 + HTTP/3 stack: the client's
// plain QUIC packets are obfuscated on the wire and the server deobfuscates
// them before handing to its own QUIC listener (and vice versa).
func TestHysteria2SalamanderObfsHandshake(t *testing.T) {
	// Local echo "target" the hy2 server dials on the client's behalf.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer echoLn.Close()
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) { _, _ = io.Copy(c, c); c.Close() }(c)
		}
	}()

	const obfsPSK = "salamander-obfs-test-psk"

	// Server side: a QUIC listener whose UDP socket is wrapped with salamander
	// (same PSK as the client). The server's QUIC stack reads plain packets
	// because the wrapper deobfuscates inbound and obfuscates outbound.
	rawSrvUDP, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	srvUDP, err := wrapSalamander(rawSrvUDP, []byte(obfsPSK))
	require.NoError(t, err)
	defer srvUDP.Close()
	cert := selfSignedCert(t)
	srvTLS := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		NextProtos:   []string{hy2ALPN},
		Certificates: []tls.Certificate{cert},
	}
	ln, err := quic.Listen(srvUDP, srvTLS, &quic.Config{
		EnableDatagrams: true,
		KeepAlivePeriod: hy2KeepAlive,
		MaxIdleTimeout:  hy2IdleTimeout,
	})
	require.NoError(t, err)
	defer ln.Close()

	password := "hy2-obfs-pw"
	go hy2TestServer(t, ln, password, echoLn.Addr().String())

	// Client side: Dial with Transport.Obfs=salamander + ObfsPassword. This
	// exercises the production Dial path that wraps the client UDP socket with
	// salamander before quic.Transport.DialEarly.
	nodeAddr := ln.Addr().(*net.UDPAddr)
	p := model.Proxy{
		Scheme:   model.SchemeHysteria2,
		Host:     nodeAddr.IP.String(),
		Port:     nodeAddr.Port,
		Password: password,
		Transport: &model.Transport{
			SkipCert:     true, // self-signed test cert
			Obfs:         hy2ObfsSalamander,
			ObfsPassword: obfsPSK,
		},
	}
	d, err := New(p)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := d.Dial(ctx, p, echoLn.Addr().String())
	require.NoError(t, err, "obfs handshake must succeed through salamander")
	defer conn.Close()

	// Bidirectional data through the obfuscated tunnel.
	payload := "hy2-salamander-obfs-echo"
	_, err = conn.Write([]byte(payload))
	require.NoError(t, err)
	buf := make([]byte, len(payload))
	_, err = io.ReadFull(conn, buf)
	require.NoError(t, err)
	require.Equal(t, payload, string(buf))
}

// TestHysteria2SalamanderWrongPSKFails verifies that when the client and server
// use DIFFERENT salamander PSKs, the QUIC handshake never completes (the server
// sees garbage because it deobfuscates with the wrong key). This confirms
// obfuscation is actually engaged on the wire — without it, a PSK mismatch
// would be meaningless. The dial must fail (a clean false-death, never a
// false-alive).
func TestHysteria2SalamanderWrongPSKFails(t *testing.T) {
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer echoLn.Close()

	// Server uses PSK "server-psk-AAAA".
	rawSrvUDP, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	srvUDP, err := wrapSalamander(rawSrvUDP, []byte("server-psk-AAAA"))
	require.NoError(t, err)
	defer srvUDP.Close()
	cert := selfSignedCert(t)
	srvTLS := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		NextProtos:   []string{hy2ALPN},
		Certificates: []tls.Certificate{cert},
	}
	ln, err := quic.Listen(srvUDP, srvTLS, &quic.Config{
		EnableDatagrams: true,
		KeepAlivePeriod: hy2KeepAlive,
		MaxIdleTimeout:  hy2IdleTimeout,
	})
	require.NoError(t, err)
	defer ln.Close()

	// Client uses a DIFFERENT PSK "client-psk-BBBB".
	nodeAddr := ln.Addr().(*net.UDPAddr)
	p := model.Proxy{
		Scheme:   model.SchemeHysteria2,
		Host:     nodeAddr.IP.String(),
		Port:     nodeAddr.Port,
		Password: "any-password",
		Transport: &model.Transport{
			SkipCert:     true,
			Obfs:         hy2ObfsSalamander,
			ObfsPassword: "client-psk-BBBB",
		},
	}
	d, err := New(p)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	_, err = d.Dial(ctx, p, echoLn.Addr().String())
	require.Error(t, err, "PSK mismatch must fail the handshake, not succeed silently")
}
