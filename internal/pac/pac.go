package pac

import (
	"encoding/json"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
)

var hostname = regexp.MustCompile(`(?i)^[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?$`)

func Generate(host string, port int, rules []config.RuleConfig) (string, error) {
	if len(host) > 253 || host == "" || net.ParseIP(host) == nil && !hostname.MatchString(host) || port < 1 || port > 65535 {
		return "", fmt.Errorf("PAC requires an IP or ASCII hostname and an active HTTP port")
	}
	proxy, _ := json.Marshal("PROXY " + net.JoinHostPort(host, strconv.Itoa(port)))
	var out strings.Builder
	out.WriteString("function FindProxyForURL(url, host) {\n  host = host.toLowerCase();\n  var proxy = " + string(proxy) + ";\n  if (host.indexOf(':') >= 0 || /^\\d+\\.\\d+\\.\\d+\\.\\d+$/.test(host)) return proxy;\n")
	for _, r := range rules {
		pattern := strings.ToLower(strings.TrimSpace(r.Match))
		if pattern == "" {
			continue
		}
		condition := "true"
		if pattern != "*" {
			if strings.HasPrefix(pattern, "*.") {
				suffix, _ := json.Marshal(pattern[1:])
				condition = "host.length > " + strconv.Itoa(len(pattern)-1) + " && host.slice(-" + strconv.Itoa(len(pattern)-1) + ") === " + string(suffix)
			} else {
				value, _ := json.Marshal(pattern)
				condition = "host === " + string(value)
			}
		}
		result := "proxy"
		if r.Action == "direct" {
			result = `"DIRECT"`
		}
		out.WriteString("  if (" + condition + ") return " + result + ";\n")
	}
	out.WriteString("  return proxy;\n}\n")
	return out.String(), nil
}
