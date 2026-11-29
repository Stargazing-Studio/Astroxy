package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestClientProcessTreeHelper(t *testing.T) {
	path := os.Getenv("ASTROXY_TREE_TEST")
	if path == "" {
		return
	}
	if os.Getenv("ASTROXY_TREE_LEAF") == "1" {
		time.Sleep(time.Minute)
		return
	}
	child := exec.Command(os.Args[0], "-test.run=^TestClientProcessTreeHelper$")
	child.Env = append(os.Environ(), "ASTROXY_TREE_LEAF=1")
	if child.Start() != nil {
		os.Exit(2)
	}
	_ = os.WriteFile(path, []byte(strconv.Itoa(child.Process.Pid)), 0600)
	_ = child.Wait()
}
func TestClientCancellationStopsWindowsProcessTree(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pid")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestClientProcessTreeHelper$")
	command.Env = append(os.Environ(), "ASTROXY_TREE_TEST="+path)
	configureClientCommand(command)
	require.NoError(t, command.Start())
	defer command.Process.Kill()
	var raw []byte
	require.Eventually(t, func() bool { raw, _ = os.ReadFile(path); return len(raw) > 0 }, 3*time.Second, 10*time.Millisecond)
	pid, err := strconv.Atoi(string(raw))
	require.NoError(t, err)
	handle, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(pid))
	require.NoError(t, err)
	defer syscall.CloseHandle(handle)
	cancel()
	require.Error(t, command.Wait())
	status, err := syscall.WaitForSingleObject(handle, 3000)
	require.NoError(t, err)
	require.EqualValues(t, syscall.WAIT_OBJECT_0, status)
}
