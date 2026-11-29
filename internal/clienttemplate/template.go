package clienttemplate

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

type Templates struct {
	SingBox string `json:"singBox" yaml:"sing_box"`
	Mihomo  string `json:"mihomo" yaml:"mihomo"`
}

func (t Templates) Validate() error {
	for format, raw := range map[string]string{"sing-box": t.SingBox, "mihomo": t.Mihomo} {
		if _, err := Parse(format, raw); err != nil {
			return err
		}
	}
	return nil
}

func Parse(format, raw string) (map[string]any, error) {
	if len(raw) > 128<<10 {
		return nil, errors.New("client template exceeds 128 KiB")
	}
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(raw), &root); err != nil {
		return nil, fmt.Errorf("invalid %s template: %w", format, err)
	}
	count := 0
	var inspect func(*yaml.Node, int) error
	inspect = func(n *yaml.Node, depth int) error {
		count++
		if count > 10000 || depth > 20 || n.Kind == yaml.AliasNode {
			return errors.New("template aliases or excessive nesting are not allowed")
		}
		for _, child := range n.Content {
			if err := inspect(child, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := inspect(&root, 0); err != nil {
		return nil, err
	}
	out := map[string]any{}
	if format == "sing-box" {
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return nil, errors.New("sing-box template must be a JSON object")
		}
	} else if err := root.Decode(&out); err != nil {
		return nil, errors.New("mihomo template must be a YAML mapping")
	}
	allowed := map[string]bool{"rules": true, "dns": true, "mixed-port": true, "port": true, "socks-port": true, "mode": true, "log-level": true, "allow-lan": true, "bind-address": true}
	if format == "sing-box" {
		allowed = map[string]bool{"log": true, "dns": true, "inbounds": true, "route": true}
	}
	for key := range out {
		if !allowed[key] {
			return nil, fmt.Errorf("%s template cannot set %s; generated proxy definitions are managed by Astroxy", format, key)
		}
	}
	if out == nil {
		return nil, errors.New("template must be an object")
	}
	for _, key := range []string{"dns", "log", "route"} {
		if v, ok := out[key]; ok {
			if _, ok := v.(map[string]any); !ok {
				return nil, fmt.Errorf("%s must be an object", key)
			}
		}
	}
	if v, ok := out["inbounds"]; ok {
		if _, ok := v.([]any); !ok {
			return nil, errors.New("inbounds must be an array")
		}
	}
	if v, ok := out["rules"]; ok {
		rules, ok := v.([]any)
		if !ok {
			return nil, errors.New("rules must be an array")
		}
		for _, rule := range rules {
			raw, ok := rule.(string)
			if !ok {
				return nil, errors.New("Mihomo rules must be strings")
			}
			parts := strings.Split(raw, ",")
			last := len(parts) - 1
			if parts[last] == "no-resolve" {
				last--
			}
			if last < 1 || parts[last] != "ASTROXY" && parts[last] != "DIRECT" && parts[last] != "REJECT" {
				return nil, errors.New("Mihomo rule target must be ASTROXY, DIRECT or REJECT")
			}
		}
	}
	if format == "sing-box" {
		if route, ok := out["route"].(map[string]any); ok {
			if rules, exists := route["rules"]; exists {
				if _, ok := rules.([]any); !ok {
					return nil, errors.New("route.rules must be an array")
				}
			}
			var targets func(any) error
			targets = func(v any) error {
				switch v := v.(type) {
				case map[string]any:
					for k, value := range v {
						if k == "outbound" && value != "ASTROXY" && value != "DIRECT" {
							return errors.New("route rule outbound must be ASTROXY or DIRECT")
						}
						if err := targets(value); err != nil {
							return err
						}
					}
				case []any:
					for _, value := range v {
						if err := targets(value); err != nil {
							return err
						}
					}
				}
				return nil
			}
			if err := targets(route["rules"]); err != nil {
				return nil, err
			}
			if value, ok := route["final"]; ok && value != "ASTROXY" && value != "DIRECT" {
				return nil, errors.New("route.final must be ASTROXY or DIRECT")
			}
			if _, ok := route["final"]; !ok {
				route["final"] = "ASTROXY"
			}
			if _, ok := route["default_domain_resolver"]; !ok {
				route["default_domain_resolver"] = "local"
			}
		}
	}
	return out, nil
}
