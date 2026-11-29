package model

import "fmt"

type RelayHop struct {
	Name      string     `json:"name,omitempty"`
	Host      string     `json:"host"`
	Port      int        `json:"port"`
	Scheme    string     `json:"scheme"`
	Username  string     `json:"username,omitempty"`
	Password  string     `json:"password,omitempty"`
	Transport *Transport `json:"transport,omitempty"`
}

func (p Proxy) RelayHop() RelayHop {
	return RelayHop{Name: p.DisplayName(), Host: p.Host, Port: p.Port, Scheme: p.Scheme, Username: p.Username, Password: p.Password, Transport: p.Transport}
}
func (h RelayHop) Proxy() Proxy {
	return Proxy{Name: h.Name, Host: h.Host, Port: h.Port, Scheme: h.Scheme, Username: h.Username, Password: h.Password, Transport: h.Transport}
}

func canonicalRelays(hops []RelayHop) []RelayHop {
	if len(hops) == 0 {
		return nil
	}
	out := append([]RelayHop(nil), hops...)
	for i := range out {
		out[i].Name = ""
	}
	return out
}
func (p Proxy) ValidateRelay() error {
	if len(p.Relays) > 2 {
		return fmt.Errorf("relay supports at most two intermediate hops")
	}
	if len(p.Relays) == 0 {
		return nil
	}
	seen := map[string]bool{}
	hops := append([]RelayHop(nil), p.Relays...)
	hops = append(hops, p.RelayHop())
	for _, h := range hops {
		if h.Scheme == SchemeTUIC || h.Scheme == SchemeHysteria2 {
			return fmt.Errorf("relay chains currently require TCP proxy protocols")
		}
		if h.Host == "" || h.Port < 1 || h.Port > 65535 {
			return fmt.Errorf("invalid relay endpoint")
		}
		key := ConfigHashOf(h.Proxy())
		if seen[key] {
			return fmt.Errorf("relay chain contains a repeated connection")
		}
		seen[key] = true
	}
	return nil
}
