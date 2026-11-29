package config

import (
	"fmt"
	"slices"

	"github.com/Stargazing-Studio/Astroxy/internal/download"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
)

type OutboundConfig struct {
	ProxyDNS              string   `yaml:"proxy_dns,omitempty" json:"proxyDNS,omitempty"`
	FetchProxy            string   `yaml:"fetch_proxy" json:"fetchProxy"`
	AllowInsecureProxyTLS bool     `yaml:"allow_insecure_proxy_tls" json:"allowInsecureProxyTLS"`
	ProxyAllowedCIDRs     []string `yaml:"proxy_allowed_cidrs" json:"proxyAllowedCIDRs"`
	FetchAllowedCIDRs     []string `yaml:"fetch_allowed_cidrs" json:"fetchAllowedCIDRs"`
}

func (c OutboundConfig) Clone() OutboundConfig {
	c.ProxyAllowedCIDRs = slices.Clone(c.ProxyAllowedCIDRs)
	c.FetchAllowedCIDRs = slices.Clone(c.FetchAllowedCIDRs)
	return c
}

func (c OutboundConfig) Validate() error {
	if err := netguard.ValidateDNS(c.ProxyDNS); err != nil {
		return err
	}
	if c.ProxyDNS != "" {
		p, err := netguard.NewWithDNS(c.ProxyAllowedCIDRs, c.ProxyDNS)
		if err != nil {
			return err
		}
		p.CloseIdleConnections()
	}
	if err := download.Validate(c.FetchProxy); err != nil {
		return fmt.Errorf("outbound.fetch_proxy: %w", err)
	}
	for name, values := range map[string][]string{"proxy_allowed_cidrs": c.ProxyAllowedCIDRs, "fetch_allowed_cidrs": c.FetchAllowedCIDRs} {
		if len(values) > 64 {
			return fmt.Errorf("outbound.%s accepts at most 64 CIDRs", name)
		}
		if _, err := netguard.New(values); err != nil {
			return fmt.Errorf("outbound.%s: %w", name, err)
		}
	}
	return nil
}
