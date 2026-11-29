package sub

import (
	"fmt"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"net"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var nameField = regexp.MustCompile(`\{\{([^{}]+)\}\}`)

func ValidateNameTemplate(template string) error {
	if utf8.RuneCountInString(template) > 240 || strings.IndexFunc(template, unicode.IsControl) >= 0 {
		return fmt.Errorf("name template must be at most 240 characters without control characters")
	}
	for _, m := range nameField.FindAllStringSubmatch(template, -1) {
		switch m[1] {
		case "flag", "cc", "ip_type", "latency", "seq", "name":
		default:
			return fmt.Errorf("unknown name placeholder %q", m[1])
		}
	}
	if strings.ContainsAny(nameField.ReplaceAllString(template, ""), "{}") {
		return fmt.Errorf("unclosed name placeholder")
	}
	return nil
}

func NamedNodes(nodes []model.Proxy, template string) ([]model.Proxy, error) {
	if err := ValidateNameTemplate(template); err != nil {
		return nil, err
	}
	if template == "" {
		return nodes, nil
	}
	out := append([]model.Proxy(nil), nodes...)
	used := map[string]bool{}
	for i, p := range out {
		cc := strings.ToUpper(p.Country)
		if cc == "" {
			cc = "??"
		}
		flag := ""
		if len(cc) == 2 && cc[0] >= 'A' && cc[0] <= 'Z' && cc[1] >= 'A' && cc[1] <= 'Z' {
			flag = string([]rune{0x1f1e6 + rune(cc[0]-'A'), 0x1f1e6 + rune(cc[1]-'A')})
		}
		latency := "?"
		if p.LatencyMs > 0 {
			latency = strconv.Itoa(p.LatencyMs)
		}
		kind := p.IPQualityType
		if kind == "" {
			kind = "unknown"
		}
		name := p.DisplayName()
		if strings.Contains(name, "://") {
			name = net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
		}
		values := map[string]string{"flag": flag, "cc": cc, "ip_type": kind, "latency": latency, "seq": strconv.Itoa(i + 1), "name": name}
		name = nameField.ReplaceAllStringFunc(template, func(key string) string { return values[key[2:len(key)-2]] })
		name = strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || strings.ContainsRune(",=;\"", r) {
				return ' '
			}
			return r
		}, name))
		runes := []rune(name)
		if len(runes) > 220 {
			name = string(runes[:220])
		}
		if name == "" {
			name = "Proxy"
		}
		base := name
		for n := 2; used[name]; n++ {
			name = fmt.Sprintf("%s (%d)", base, n)
		}
		used[name] = true
		out[i].Name = name
		out[i].Raw = name
	}
	return out, nil
}
