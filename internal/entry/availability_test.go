package entry

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

func TestEstablishedTunnelDoesNotRetryOrQuarantine(t *testing.T) {
	src := &stubSource{nodes: []model.Proxy{{ID: "node", Scheme: model.SchemeHTTP}}}
	fw := &stubForwarder{up: 10, down: 5, err: errors.New("client reset")}
	rec, bl := newStubRecorder(), &stubBlacklister{}
	s := newTestService(t, Config{MaxRetries: 3, AutoBlacklist: true, UnhealthyThreshold: 1}, src, fw, rec, bl)
	s.handleConnection(context.Background(), &fakeConn{}, "target:443", "", nil)
	assert.Equal(t, 1, fw.Calls())
	assert.Zero(t, rec.Failures("node"))
	assert.Empty(t, bl.hits)
	assert.Equal(t, [2]uint64{10, 5}, rec.Traffic("node"))
}

func TestPipeBoundsBlockedWrite(t *testing.T) {
	a, aPeer := net.Pipe()
	b, bPeer := net.Pipe()
	defer aPeer.Close()
	defer bPeer.Close()
	defer a.Close()
	defer b.Close()
	done := make(chan struct{})
	go func() { _, _, _ = pipeContext(context.Background(), a, b, 30*time.Millisecond); close(done) }()
	_, err := aPeer.Write([]byte("blocked destination"))
	require.NoError(t, err)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("pipe write exceeded idle timeout")
	}
}
