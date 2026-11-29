package outboundengine

import (
	"context"
	"os"
	"testing"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
	"github.com/stretchr/testify/require"
)

func TestPreparationReleasesPartialBatchBeforeContinuing(t *testing.T) {
	binary := os.Getenv("ASTROXY_TEST_SINGBOX")
	if binary == "" {
		t.Skip("set ASTROXY_TEST_SINGBOX for integration")
	}
	policy, err := netguard.New([]string{"127.0.0.1/32"})
	require.NoError(t, err)
	e, err := New(context.Background(), Config{Enabled: true, Path: binary, MaxProcesses: 1, BatchSize: 64}, policy, true, nil)
	require.NoError(t, err)
	defer e.Close()
	nodes := []model.Proxy{}
	for i := 0; i < 3; i++ {
		nodes = append(nodes, model.Proxy{Scheme: "vless", Host: "127.0.0.1", Port: 10001 + i, Password: "11111111-1111-4111-8111-111111111111", Transport: &model.Transport{Network: "ws", TLS: true}})
	}
	nodes[1].Transport.Fingerprint = "invalid-test-fingerprint"
	ctx, ready, release := e.PrepareChecks(context.Background(), nodes)
	require.Len(t, ready, 1)
	require.Equal(t, nodes[0].Port, ready[0].Port)
	prepared := ctx.Value(preparedCheckKey{}).(map[string]preparedCheck)
	require.NoError(t, prepared[model.ConfigHashOf(nodes[0])].err)
	require.Len(t, e.batches, 1)
	require.Equal(t, 1, e.batches[0].refs)
	release()
	require.Zero(t, e.batches[0].refs)
	ctx, ready, release = e.PrepareChecks(context.Background(), nodes[1:])
	defer release()
	require.Len(t, ready, 2)
	prepared = ctx.Value(preparedCheckKey{}).(map[string]preparedCheck)
	require.ErrorIs(t, prepared[model.ConfigHashOf(nodes[1])].err, proxydial.ErrEngineUnavailable)
	require.NoError(t, prepared[model.ConfigHashOf(nodes[2])].err)
	require.Len(t, e.batches, 1)
}
