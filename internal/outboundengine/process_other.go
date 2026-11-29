//go:build !windows

package outboundengine

import "os/exec"

func hideWindow(*exec.Cmd) {}
