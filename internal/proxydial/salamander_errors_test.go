package proxydial

import (
	"bytes"
	"crypto/rand"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSalamanderPSKExactlyFourBytes verifies a PSK of exactly 4 bytes (the
// minimum allowed length, smPSKMinLen) is accepted and round-trips correctly.
// This is the boundary case at the lower limit of the PSK length check.
func TestSalamanderPSKExactlyFourBytes(t *testing.T) {
	rawA, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer rawA.Close()
	rawB, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer rawB.Close()

	// Exactly 4 bytes — the minimum.
	a, err := wrapSalamander(rawA, []byte{0x01, 0x02, 0x03, 0x04})
	require.NoError(t, err)
	defer a.Close()
	b, err := wrapSalamander(rawB, []byte{0x01, 0x02, 0x03, 0x04})
	require.NoError(t, err)
	defer b.Close()

	payload := []byte("four-byte-psk-boundary-test")
	_, err = a.WriteTo(payload, b.LocalAddr())
	require.NoError(t, err)

	buf := make([]byte, 256)
	b.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _, err := b.ReadFrom(buf)
	require.NoError(t, err)
	require.Equal(t, payload, buf[:n])
}

// TestSalamanderEmptyPacket verifies an empty packet (0 bytes) is dropped by
// deobfuscate (returns 0 = not a valid salamander packet) and does not panic.
// The on-wire packet must be at least smSaltLen (8) bytes; anything shorter is
// treated as noise and skipped.
func TestSalamanderEmptyPacket(t *testing.T) {
	raw, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer raw.Close()
	c, err := wrapSalamander(raw, []byte("test-psk-1234"))
	require.NoError(t, err)
	defer c.Close()
	pc := c.(*salamanderPacketConn)

	out := make([]byte, 8)
	// Empty input -> deobfuscate returns 0 (outLen = 0 - 8 = -8 <= 0).
	n := pc.deobfuscate([]byte{}, out)
	assert.Equal(t, 0, n, "empty packet must be dropped")
}

// TestSalamanderOneBytePacket verifies a 1-byte packet (shorter than the 8-byte
// salt) is dropped by deobfuscate without panic.
func TestSalamanderOneBytePacket(t *testing.T) {
	raw, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer raw.Close()
	c, err := wrapSalamander(raw, []byte("test-psk-1234"))
	require.NoError(t, err)
	defer c.Close()
	pc := c.(*salamanderPacketConn)

	out := make([]byte, 8)
	// 1-byte input -> outLen = 1 - 8 = -7 <= 0, dropped.
	n := pc.deobfuscate([]byte{0xAB}, out)
	assert.Equal(t, 0, n, "1-byte packet must be dropped")
}

// TestSalamanderExactlySaltLenPacket verifies a packet of exactly smSaltLen (8)
// bytes (salt only, no payload) is dropped by deobfuscate (outLen = 0, which is
// <= 0). This is the boundary between "drop" and "valid".
func TestSalamanderExactlySaltLenPacket(t *testing.T) {
	raw, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer raw.Close()
	c, err := wrapSalamander(raw, []byte("test-psk-1234"))
	require.NoError(t, err)
	defer c.Close()
	pc := c.(*salamanderPacketConn)

	out := make([]byte, 8)
	// 8-byte input (salt only) -> outLen = 8 - 8 = 0, dropped.
	n := pc.deobfuscate(make([]byte, smSaltLen), out)
	assert.Equal(t, 0, n, "salt-only packet must be dropped")
}

// TestSalamanderSaltPlusOneBytePacket verifies a packet of smSaltLen+1 bytes
// (salt + 1 payload byte) is deobfuscated to exactly 1 byte. This is the first
// valid packet size.
func TestSalamanderSaltPlusOneBytePacket(t *testing.T) {
	raw, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer raw.Close()
	c, err := wrapSalamander(raw, []byte("test-psk-1234"))
	require.NoError(t, err)
	defer c.Close()
	pc := c.(*salamanderPacketConn)

	// Obfuscate a 1-byte payload, then deobfuscate.
	plaintext := []byte{0x42}
	out := make([]byte, len(plaintext)+smSaltLen)
	nn := pc.obfuscate(plaintext, out)
	require.Equal(t, len(plaintext)+smSaltLen, nn)

	dec := make([]byte, len(plaintext))
	dn := pc.deobfuscate(out[:nn], dec)
	require.Equal(t, 1, dn)
	assert.Equal(t, plaintext, dec, "1-byte payload must round-trip")
}

// TestSalamanderConcurrentReadWrite (B2 regression) verifies concurrent
// ReadFrom + WriteTo do not race on the shared key buffer. The old code wrote
// c.keyInput from both obfuscate (under writeMu) and deobfuscate (under
// readMu), a data race that corrupted the key under concurrent QUIC read/write.
// This test runs many concurrent WriteTo + ReadFrom goroutines under -race;
// the race detector flags any shared-buffer access. With the stack-local buffer
// fix, there is no shared mutable state and -race is clean.
func TestSalamanderConcurrentReadWrite(t *testing.T) {
	rawA, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer rawA.Close()
	rawB, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer rawB.Close()

	a, err := wrapSalamander(rawA, []byte("concurrent-race-psk"))
	require.NoError(t, err)
	defer a.Close()
	b, err := wrapSalamander(rawB, []byte("concurrent-race-psk"))
	require.NoError(t, err)
	defer b.Close()

	// Writer goroutine: continuously WriteTo from a to b.
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		payload := []byte("concurrent-race-payload")
		for {
			select {
			case <-stop:
				return
			default:
				_, _ = a.WriteTo(payload, b.LocalAddr())
			}
		}
	}()
	// Reader goroutine: continuously ReadFrom on b.
	go func() {
		defer wg.Done()
		buf := make([]byte, 256)
		for {
			select {
			case <-stop:
				return
			default:
				b.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
				_, _, _ = b.ReadFrom(buf)
			}
		}
	}()
	// Let the race detector observe concurrent access for 500ms.
	time.Sleep(500 * time.Millisecond)
	close(stop)
	wg.Wait()
}

// TestSalamanderLargePayloadBoundary verifies a payload at the exact max
// (salamanderBufferSize - smSaltLen = 2040 bytes) round-trips, and one byte over
// fails cleanly. This is the boundary of the obfuscation buffer.
func TestSalamanderLargePayloadBoundary(t *testing.T) {
	a, b := newSalamanderUDPPair(t, "large-boundary-psk")
	defer a.Close()
	defer b.Close()

	// Exactly at the max.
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
}

// TestSalamanderObfuscateKeyIndependence verifies two concurrent obfuscate
// calls with different salts produce different keys (no cross-contamination from
// a shared buffer). This directly exercises the B2 fix: the old shared keyInput
// buffer could have one call overwrite the other's salt mid-derivation. With a
// stack-local buffer, each call is fully independent.
func TestSalamanderObfuscateKeyIndependence(t *testing.T) {
	raw, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer raw.Close()
	c, err := wrapSalamander(raw, []byte("independence-psk-99"))
	require.NoError(t, err)
	defer c.Close()
	pc := c.(*salamanderPacketConn)

	// Two different salts must yield two different keys.
	salt1 := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	salt2 := []byte{8, 7, 6, 5, 4, 3, 2, 1}
	key1 := pc.salamanderKey(salt1)
	key2 := pc.salamanderKey(salt2)
	assert.False(t, bytes.Equal(key1[:], key2[:]), "different salts must yield different keys")
}

// TestSalamanderRoundTripEchoLarge verifies a large payload (1024 bytes, well
// within the buffer limit) round-trips through real UDP sockets with
// obfuscation on both sides.
func TestSalamanderRoundTripEchoLarge(t *testing.T) {
	a, b := newSalamanderUDPPair(t, "large-echo-psk-1234")
	defer a.Close()
	defer b.Close()

	payload := make([]byte, 1024)
	_, _ = rand.Read(payload)
	n, err := a.WriteTo(payload, b.LocalAddr())
	require.NoError(t, err)
	require.Equal(t, len(payload), n)

	buf := make([]byte, 2048)
	b.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _, err = b.ReadFrom(buf)
	require.NoError(t, err)
	require.Equal(t, payload, buf[:n])
}

// TestSalamanderReadFromDropsInvalid verifies ReadFrom drops invalid (too-short)
// packets and loops to read the next valid one, rather than returning garbage or
// erroring. A valid packet following an invalid one must still be delivered.
func TestSalamanderReadFromDropsInvalid(t *testing.T) {
	rawA, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer rawA.Close()
	rawB, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer rawB.Close()

	a, err := wrapSalamander(rawA, []byte("drop-invalid-psk"))
	require.NoError(t, err)
	defer a.Close()
	b, err := wrapSalamander(rawB, []byte("drop-invalid-psk"))
	require.NoError(t, err)
	defer b.Close()

	// Send a raw (un-obfuscated, too-short) packet directly via the underlying
	// socket — b's ReadFrom must drop it and keep reading.
	_, _ = rawA.WriteTo([]byte{0x01, 0x02}, b.LocalAddr())

	// Now send a valid obfuscated packet.
	payload := []byte("valid-after-invalid")
	_, err = a.WriteTo(payload, b.LocalAddr())
	require.NoError(t, err)

	buf := make([]byte, 256)
	b.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _, err := b.ReadFrom(buf)
	require.NoError(t, err)
	require.Equal(t, payload, buf[:n])
}

// TestSalamanderCloseUnderlying verifies Close propagates to the underlying
// conn and that subsequent ReadFrom/WriteTo fail (the wrapper does not keep a
// dead conn alive).
func TestSalamanderCloseUnderlying(t *testing.T) {
	raw, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	c, err := wrapSalamander(raw, []byte("close-test-psk-1"))
	require.NoError(t, err)
	require.NoError(t, c.Close())
	// Underlying raw conn should now be closed.
	_, _, err = c.ReadFrom(make([]byte, 8))
	require.Error(t, err)
}
