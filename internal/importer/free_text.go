package importer

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

const FormatFreeText = "free-text"
const MaxTextBytes = 2 << 20
const MaxCandidates = 10000

type Options struct{ BareScheme string }

var textCandidate = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^\s<>"` + "`" + `]+|\[[0-9a-f:.]+\]:[0-9]+|(?:[0-9]{1,3}\.){3}[0-9]{1,3}:[0-9]+`)

func parseFreeText(content string, opt Options) ([]model.RawProxy, []ParseError, error) {
	if len(content) > MaxTextBytes {
		return nil, nil, fmt.Errorf("text exceeds 2 MiB")
	}
	if opt.BareScheme == "" {
		opt.BareScheme = model.SchemeHTTP
	}
	if opt.BareScheme != model.SchemeHTTP && opt.BareScheme != model.SchemeSocks5 {
		return nil, nil, fmt.Errorf("bare address protocol must be http or socks5")
	}
	var out []model.RawProxy
	var errs []ParseError
	count := 0
	for lineNo, line := range strings.Split(content, "\n") {
		for _, pos := range textCandidate.FindAllStringIndex(line, -1) {
			if pos[0] > 0 {
				r, _ := utf8.DecodeLastRuneInString(line[:pos[0]])
				if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("./_-", r) {
					continue
				}
			}
			token := strings.TrimRight(line[pos[0]:pos[1]], ".,;!，。；！、")
			for _, pair := range [][2]string{{"(", ")"}, {"[", "]"}, {"{", "}"}} {
				for strings.HasSuffix(token, pair[1]) && strings.Count(token, pair[1]) > strings.Count(token, pair[0]) {
					token = strings.TrimSuffix(token, pair[1])
				}
			}
			bare := !strings.Contains(token, "://")
			if bare {
				host, _, err := net.SplitHostPort(token)
				if err != nil {
					continue
				}
				if _, err = netip.ParseAddr(host); err != nil {
					continue
				}
			} else {
				scheme, _, _ := strings.Cut(token, "://")
				scheme = strings.ToLower(scheme)
				switch scheme {
				case "http", "https":
					u, err := url.Parse(token)
					if err != nil || u.Port() == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
						continue
					}
				case "socks4", "socks4a", "socks5", "socks5h", "ss", "vmess", "vless", "trojan", "hysteria2", "hy2", "tuic", "anytls":
				default:
					continue
				}
				token = scheme + token[len(scheme):]
			}
			count++
			if count > MaxCandidates {
				return nil, nil, fmt.Errorf("more than 10000 proxy candidates; split the text into smaller imports")
			}
			input := token
			if bare {
				input += " " + opt.BareScheme
			}
			p, ok := parseRawLine(input)
			if !ok {
				errs = append(errs, ParseError{Line: lineNo + 1, Content: truncate(token), Reason: "invalid proxy address"})
				continue
			}
			out = append(out, p)
		}
	}
	return out, errs, nil
}
