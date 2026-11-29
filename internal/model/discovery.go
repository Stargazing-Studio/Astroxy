package model

import "time"

type SourceDiscovery struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	FirstSeen time.Time `json:"firstSeen"`
	LastSeen  time.Time `json:"lastSeen"`
}

func (p Proxy) DiscoverySources() []SourceDiscovery {
	out := append([]SourceDiscovery(nil), p.Discoveries...)
	if p.SourceID != "" {
		for _, d := range out {
			if d.ID == p.SourceID {
				return out
			}
		}
		out = append(out, SourceDiscovery{ID: p.SourceID, Name: p.Source})
	}
	return out
}

func (p *Proxy) MergeDiscoveries(other Proxy) {
	out := p.DiscoverySources()
	for _, d := range other.DiscoverySources() {
		found := false
		for i := range out {
			if out[i].ID != d.ID {
				continue
			}
			found = true
			if out[i].FirstSeen.IsZero() || !d.FirstSeen.IsZero() && d.FirstSeen.Before(out[i].FirstSeen) {
				out[i].FirstSeen = d.FirstSeen
			}
			if d.LastSeen.After(out[i].LastSeen) {
				out[i].LastSeen, out[i].Name = d.LastSeen, d.Name
			}
			break
		}
		if !found {
			out = append(out, d)
		}
	}
	p.Discoveries = out
}

func (p *Proxy) RecordDiscovery(id, name string, now time.Time) {
	if id == "" {
		return
	}
	p.MergeDiscoveries(Proxy{Discoveries: []SourceDiscovery{{ID: id, Name: name, FirstSeen: now, LastSeen: now}}})
}

func (p Proxy) DiscoveredBy(id string) bool {
	if p.SourceID == id {
		return true
	}
	for _, d := range p.Discoveries {
		if d.ID == id {
			return true
		}
	}
	return false
}

func (p *Proxy) RenameDiscovery(oldID, id, name string) {
	p.Discoveries = append([]SourceDiscovery(nil), p.Discoveries...)
	for i := range p.Discoveries {
		if p.Discoveries[i].ID == oldID {
			p.Discoveries[i].ID, p.Discoveries[i].Name = id, name
		}
	}
	if p.SourceID == oldID {
		p.SourceID, p.Source = id, name
	}
}
