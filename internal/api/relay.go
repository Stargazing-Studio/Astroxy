package api

import (
	"context"
	"fmt"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/singbox"
)

func (s *Server) applyRelayPatch(ctx context.Context, p *model.Proxy, body map[string]any) error {
	value, present := body["relayIds"]
	if !present {
		return nil
	}
	ids, ok := value.([]any)
	if !ok || len(ids) > 2 {
		return fmt.Errorf("relayIds must contain at most two node IDs")
	}
	relays := []model.RelayHop{}
	for _, value := range ids {
		id, ok := value.(string)
		if !ok {
			return fmt.Errorf("relay IDs must be strings")
		}
		if id == p.ID {
			return fmt.Errorf("a node cannot relay through itself")
		}
		hop, err := s.store.Get(ctx, id)
		if err != nil {
			return fmt.Errorf("relay node not found")
		}
		if len(hop.Relays) > 0 {
			return fmt.Errorf("select individual relay nodes; nested chains are not supported")
		}
		if !hop.Enabled {
			return fmt.Errorf("relay node is disabled")
		}
		relays = append(relays, hop.RelayHop())
	}
	p.Relays = relays
	if err := p.ValidateRelay(); err != nil {
		return err
	}
	if len(p.Relays) > 0 && !singbox.Renderable(*p) {
		return fmt.Errorf("relay configuration is not supported by sing-box")
	}
	return nil
}
