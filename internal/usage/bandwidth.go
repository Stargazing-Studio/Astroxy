package usage

import (
	"context"
	"sync"
	"time"
)

type Bandwidth struct {
	mu     sync.Mutex
	tokens float64
	at     time.Time
	rate   uint64
}

func (b *Bandwidth) Wait(ctx context.Context, n int, rate uint64) error {
	if rate == 0 {
		return nil
	}
	for n > 0 {
		b.mu.Lock()
		now := time.Now()
		burst := float64(max(32768, rate))
		if b.at.IsZero() {
			b.tokens = burst
		} else {
			b.tokens = min(burst, b.tokens+now.Sub(b.at).Seconds()*float64(rate))
		}
		b.at = now
		b.rate = rate
		part := min(n, 32768)
		if b.tokens >= float64(part) {
			b.tokens -= float64(part)
			n -= part
			b.mu.Unlock()
			continue
		}
		wait := time.Duration((float64(part) - b.tokens) / float64(rate) * float64(time.Second))
		b.mu.Unlock()
		timer := time.NewTimer(max(time.Millisecond, wait))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return nil
}
