package download

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"

	"golang.org/x/net/http/httpproxy"
)

type proxySelector func(*http.Request) (*url.URL, error)

func ParseProxy(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("download proxy must be an HTTP, HTTPS or SOCKS5 URL without a path or query")
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, errors.New("download proxy supports http, https, socks5 and socks5h")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return nil, errors.New("download proxy port must be between 1 and 65535")
		}
	}
	u.Path = ""
	return u, nil
}

func Validate(setting string) error {
	if setting == "" || setting == "auto" || setting == "direct" {
		return nil
	}
	u, err := ParseProxy(setting)
	if err != nil {
		return err
	}
	if u.User != nil {
		return errors.New("use a local unauthenticated download proxy, or supply proxy credentials through environment variables")
	}
	return nil
}

func selectProxy(setting string) (proxySelector, error) {
	if err := Validate(setting); err != nil {
		return nil, err
	}
	switch setting {
	case "direct":
		return func(*http.Request) (*url.URL, error) { return nil, nil }, nil
	case "", "auto":
		return func(r *http.Request) (*url.URL, error) {
			return automaticProxy(r, os.Getenv, systemProxy)
		}, nil
	default:
		u, _ := ParseProxy(setting)
		return http.ProxyURL(u), nil
	}
}

func automaticProxy(r *http.Request, getenv func(string) string, system proxySelector) (*url.URL, error) {
	value := func(name string) string {
		if v := getenv(name); v != "" {
			return v
		}
		return getenv(strings.ToLower(name))
	}
	httpProxy, httpsProxy, all := value("HTTP_PROXY"), value("HTTPS_PROXY"), value("ALL_PROXY")
	if httpProxy == "" {
		httpProxy = all
	}
	if httpsProxy == "" {
		httpsProxy = all
	}
	if httpProxy != "" || httpsProxy != "" {
		for _, raw := range []string{httpProxy, httpsProxy} {
			if raw != "" {
				if !strings.Contains(raw, "://") {
					raw = "http://" + raw
				}
				if _, err := ParseProxy(raw); err != nil {
					return nil, err
				}
			}
		}
		cfg := httpproxy.Config{HTTPProxy: httpProxy, HTTPSProxy: httpsProxy, NoProxy: value("NO_PROXY"), CGI: getenv("REQUEST_METHOD") != ""}
		return cfg.ProxyFunc()(r.URL)
	}
	// NO_PROXY also bypasses the Windows system proxy, without bypassing target checks.
	bypass := httpproxy.Config{HTTPProxy: "http://proxy.invalid", HTTPSProxy: "http://proxy.invalid", NoProxy: value("NO_PROXY")}
	u, err := bypass.ProxyFunc()(r.URL)
	if err != nil || u == nil {
		return nil, err
	}
	return system(r)
}

func windowsProxy(r *http.Request, server, bypass string) (*url.URL, error) {
	host := strings.ToLower(strings.TrimSuffix(r.URL.Hostname(), "."))
	for _, item := range strings.Split(bypass, ";") {
		item = strings.ToLower(strings.TrimSpace(item))
		if item == "<local>" && !strings.ContainsAny(host, ".:") {
			return nil, nil
		}
		if item == "" || item == "<local>" {
			continue
		}
		for _, candidate := range []string{host, strings.ToLower(r.URL.Host)} {
			if ok, _ := path.Match(item, candidate); ok {
				return nil, nil
			}
		}
	}
	raw := strings.TrimSpace(server)
	if raw == "" {
		return nil, errors.New("system proxy is enabled but has no address")
	}
	if strings.Contains(raw, "=") {
		values := map[string]string{}
		for _, entry := range strings.Split(raw, ";") {
			key, value, ok := strings.Cut(entry, "=")
			if ok {
				values[strings.ToLower(strings.TrimSpace(key))] = strings.TrimSpace(value)
			}
		}
		raw = values[r.URL.Scheme]
		if raw == "" && values["socks"] != "" {
			raw = values["socks"]
			if !strings.Contains(raw, "://") {
				raw = "socks5://" + raw
			}
		}
		if raw == "" {
			return nil, nil
		}
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	return ParseProxy(raw)
}
