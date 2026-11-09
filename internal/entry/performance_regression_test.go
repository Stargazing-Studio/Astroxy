package entry

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

type countedNodeSource struct {
	stubSource
	poolReads atomic.Int64
	idReads   atomic.Int64
}

func (s *countedNodeSource) HealthyNodes(ctx context.Context) ([]model.Proxy, error) {
	s.poolReads.Add(1)
	return s.stubSource.HealthyNodes(ctx)
}

func (s *countedNodeSource) NodeByID(ctx context.Context, id string) (model.Proxy, error) {
	s.idReads.Add(1)
	return s.stubSource.NodeByID(ctx, id)
}

func TestEntrySelectsOnceAndFallsBackFromUnavailablePin(t *testing.T) {
	for _, protocol := range []string{"http", "socks"} {
		for _, pin := range []string{"none", "missing", "healthy"} {
			t.Run(protocol+"/"+pin, func(t *testing.T) {
				src := &countedNodeSource{stubSource: stubSource{nodes: []model.Proxy{{ID: "pool", Scheme: model.SchemeHTTP}}}}
				cfg := Config{AllowPrivateTargets: true}
				wantID := "pool"
				if pin != "none" {
					cfg.Rules = []RuleConfig{{Match: "example.com", Action: RuleActionProxy, Target: "pinned"}}
				}
				if pin == "healthy" {
					src.byID = map[string]model.Proxy{"pinned": {ID: "pinned", Scheme: model.SchemeHTTP}}
					wantID = "pinned"
				}
				fw, rec := &stubForwarder{}, newStubRecorder()
				svc := New(cfg, src, WithForwarder(fw), WithRecorder(rec))
				server, client := net.Pipe()
				defer client.Close()
				defer server.Close()
				require.NoError(t, client.SetDeadline(time.Now().Add(2*time.Second)))
				done := make(chan struct{})
				go func() {
					defer close(done)
					if protocol == "http" {
						svc.serveHTTPConn(context.Background(), server)
					} else {
						svc.serveSOCKSConn(context.Background(), server)
					}
				}()
				if protocol == "http" {
					_, err := fmt.Fprint(client, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n")
					require.NoError(t, err)
					response, err := bufio.NewReader(client).ReadString('\n')
					require.NoError(t, err)
					assert.Contains(t, response, "200 Connection Established")
				} else {
					_, err := client.Write([]byte{5, 1, 0})
					require.NoError(t, err)
					var method [2]byte
					_, err = io.ReadFull(client, method[:])
					require.NoError(t, err)
					require.Equal(t, [2]byte{5, 0}, method)
					request := append([]byte{5, 1, 0, 3, 11}, []byte("example.com")...)
					request = append(request, 1, 187)
					_, err = client.Write(request)
					require.NoError(t, err)
					var response [10]byte
					_, err = io.ReadFull(client, response[:])
					require.NoError(t, err)
					assert.Zero(t, response[1])
				}
				select {
				case <-done:
				case <-time.After(2 * time.Second):
					t.Fatal("connection handler did not finish")
				}
				assert.Equal(t, 1, rec.Successes(wantID))
				assert.Equal(t, 1, fw.Calls())
				if pin == "healthy" {
					assert.Zero(t, src.poolReads.Load())
				} else {
					assert.Equal(t, int64(1), src.poolReads.Load())
				}
				if pin != "none" {
					assert.Equal(t, int64(1), src.idReads.Load())
				}
			})
		}
	}
}

func TestConnWrapperConcurrentClose(t *testing.T) {
	c := &connWrapper{Conn: &fakeConn{}, done: make(chan struct{})}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 128; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if v := recover(); v != nil {
					t.Errorf("concurrent Close panicked: %v", v)
				}
			}()
			<-start
			_ = c.Close()
		}()
	}
	close(start)
	wg.Wait()
	select {
	case <-c.done:
	default:
		t.Fatal("Close did not signal readers")
	}
}
