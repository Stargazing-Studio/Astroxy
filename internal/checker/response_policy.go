package checker

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

type targetsKey struct{}

func WithTargets(targets []model.ProbeTarget) Option {
	return func(c *Checker) { c.targets = slices.Clone(targets) }
}

func (c *Checker) SetTargets(targets []model.ProbeTarget) {
	c.timeoutMu.Lock()
	defer c.timeoutMu.Unlock()
	c.targets = slices.Clone(targets)
}

func (c *Checker) targetSnapshot() []model.ProbeTarget {
	c.timeoutMu.RLock()
	defer c.timeoutMu.RUnlock()
	return slices.Clone(c.targets)
}

func validateExpectedResponse(ctx context.Context, req *http.Request, resp *http.Response) error {
	targets, _ := ctx.Value(targetsKey{}).([]model.ProbeTarget)
	for _, target := range targets {
		if target.URL != req.URL.String() {
			continue
		}
		if target.Status != 0 && resp.StatusCode != target.Status {
			return fmt.Errorf("probe: expected status %d, received %d", target.Status, resp.StatusCode)
		}
		if target.BodyContains == "" {
			return nil
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024+1))
		if err != nil {
			return fmt.Errorf("probe: read expected response: %w", err)
		}
		if len(body) > 64*1024 {
			return fmt.Errorf("probe: response exceeds validation limit (64 KiB)")
		}
		if !strings.Contains(string(body), target.BodyContains) {
			return fmt.Errorf("probe: response does not contain expected text")
		}
		return nil
	}
	return nil
}
