package entry

import (
	"context"
	"errors"
	"reflect"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/usage"
)

type trafficControlKey struct{}
type clientTraffic struct {
	service     *Service
	id          string
	reservation *usage.Reservation
	bandwidth   *usage.Bandwidth
	policy      *config.ClientPolicy
}

func WithUsage(ledger *usage.Ledger) Option { return func(s *Service) { s.usage = ledger } }
func (t *clientTraffic) take(ctx context.Context, n int, upload bool) (int, error) {
	client, ok := t.service.clientFor(t.id)
	if !ok || !client.Policy.Allows("entry", time.Now()) || !reflect.DeepEqual(client.Policy, t.policy) {
		return 0, ErrClientPolicy
	}
	if client.Policy != nil && client.Policy.BytesPerSecond > 0 {
		if err := t.bandwidth.Wait(ctx, n, client.Policy.BytesPerSecond); err != nil {
			return 0, err
		}
	}
	reservation := t.reservation
	if reservation == nil {
		if client.Policy != nil && client.Policy.QuotaBytes != nil {
			return 0, errors.New("persistent usage ledger is unavailable")
		}
		return n, nil
	}
	return reservation.Take(ctx, n)
}
func (t *clientTraffic) record(allowed, written int, upload bool) {
	if t.reservation != nil {
		t.reservation.Record(allowed, written, upload)
	}
}
