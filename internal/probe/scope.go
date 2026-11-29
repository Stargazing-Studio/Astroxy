package probe

import (
	"fmt"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"slices"
	"strings"
)

type Scope struct {
	Mode string   `json:"mode"`
	IDs  []string `json:"ids"`
}

func (s Scope) validate() error {
	if !slices.Contains([]string{"", "all", "sources", "nodes"}, s.Mode) {
		return fmt.Errorf("unknown probe scope")
	}
	if (s.Mode == "" || s.Mode == "all") && len(s.IDs) > 0 {
		return fmt.Errorf("all-node scope cannot contain IDs")
	}
	if len(s.IDs) > 500 {
		return fmt.Errorf("probe scope accepts at most 500 IDs")
	}
	seen := map[string]bool{}
	for _, id := range s.IDs {
		if strings.TrimSpace(id) != id || id == "" || len(id) > 255 || seen[id] {
			return fmt.Errorf("probe scope IDs must be distinct nonempty IDs of at most 255 bytes")
		}
		seen[id] = true
	}
	return nil
}
func (s Scope) allows(p model.Proxy) bool {
	switch s.Mode {
	case "", "all":
		return true
	case "nodes":
		return slices.Contains(s.IDs, p.ID)
	case "sources":
		for _, id := range s.IDs {
			if p.DiscoveredBy(id) {
				return true
			}
		}
	}
	return false
}
func (s Scope) equal(other Scope) bool { return s.Mode == other.Mode && slices.Equal(s.IDs, other.IDs) }
