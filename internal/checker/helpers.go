package checker

import (
	"net/url"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// urlURL is an alias to net/url.URL used to keep checker.go readable.
type urlURL = url.URL

// buildProxyURL constructs a *url.URL for the given proxy, embedding the
// credentials when present. Only HTTP/HTTPS/SOCKS5 reach here — SOCKS4 is
// handled by proxydial via a real handshake (net/http can't speak socks4://).
func buildProxyURL(p model.Proxy) *urlURL {
	scheme := p.Scheme
	if p.Scheme == model.SchemeSocks5 {
		scheme = "socks5"
	}
	u := &urlURL{
		Scheme: scheme,
		Host:   p.Host + ":" + itoaP(p.Port),
	}
	if p.Username != "" || p.Password != "" {
		u.User = url.UserPassword(p.Username, p.Password)
	}
	return u
}

// itoaP is a small int → string helper.
func itoaP(n int) string {
	if n == 0 {
		return "0"
	}
	negative := false
	if n < 0 {
		negative = true
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if negative {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
