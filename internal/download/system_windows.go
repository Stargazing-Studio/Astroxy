package download

import (
	"errors"
	"net/http"
	"net/url"

	"golang.org/x/sys/windows/registry"
)

func systemProxy(r *http.Request) (*url.URL, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("cannot read Windows system proxy settings")
	}
	defer k.Close()
	enabled, _, err := k.GetIntegerValue("ProxyEnable")
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return nil, errors.New("cannot read Windows system proxy switch")
	}
	if enabled == 0 {
		pac, _, _ := k.GetStringValue("AutoConfigURL")
		if pac != "" {
			return nil, errors.New("PAC system proxy requires an explicit download proxy URL")
		}
		return nil, nil
	}
	server, _, err := k.GetStringValue("ProxyServer")
	if err != nil {
		return nil, errors.New("cannot read Windows system proxy address")
	}
	bypass, _, err := k.GetStringValue("ProxyOverride")
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return nil, errors.New("cannot read Windows system proxy exclusions")
	}
	return windowsProxy(r, server, bypass)
}
