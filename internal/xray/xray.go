package xray

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/google/uuid"
)

const Version = "26.11.9"

func Outbound(p model.Proxy) (map[string]any, error) {
	if len(p.Relays) > 0 {
		return nil, errors.New("Xray relay mapping is unavailable")
	}
	if p.Host == "" || p.Port < 1 || p.Port > 65535 {
		return nil, errors.New("invalid proxy address")
	}
	t := model.Transport{}
	if p.Transport != nil {
		t = *p.Transport
	}
	network := t.Network
	switch network {
	case "", "tcp", "none":
		network = "raw"
	case "ws":
		network = "websocket"
	case "splithttp":
		network = "xhttp"
	}
	stream := map[string]any{"network": network}
	switch network {
	case "raw":
	case "websocket", "httpupgrade":
		field := "wsSettings"
		if network == "httpupgrade" {
			field = "httpupgradeSettings"
		}
		stream[field] = map[string]any{"path": t.WSPath, "host": t.WSHeaders["Host"], "headers": t.WSHeaders}
	case "grpc":
		stream["grpcSettings"] = map[string]any{"serviceName": t.GRPCService}
	case "xhttp":
		opts := map[string]any{"path": t.WSPath, "host": t.WSHeaders["Host"], "mode": "auto"}
		for k, v := range t.XHTTPOpts {
			switch k {
			case "path", "host", "mode", "extra":
				opts[k] = v
			default:
				return nil, fmt.Errorf("unsupported XHTTP field %s", k)
			}
		}
		if extra, ok := opts["extra"].(map[string]any); ok {
			for k := range extra {
				switch k {
				case "headers", "xPaddingBytes", "noGRPCHeader", "noSSEHeader", "scMaxEachPostBytes", "scMinPostsIntervalMs", "scMaxBufferedPosts", "scStreamUpServerSecs", "xmux":
				default:
					return nil, fmt.Errorf("unsupported XHTTP extra field %s", k)
				}
			}
		}
		stream["xhttpSettings"] = opts
	default:
		return nil, errors.New("unsupported Xray transport")
	}
	if t.PublicKey != "" {
		fingerprint := t.Fingerprint
		if fingerprint == "" {
			fingerprint = "chrome"
		}
		stream["security"] = "reality"
		stream["realitySettings"] = map[string]any{"serverName": t.SNI, "fingerprint": fingerprint, "publicKey": t.PublicKey, "shortId": t.ShortID, "spiderX": t.SPX}
	} else if t.TLS || p.Scheme == model.SchemeTrojan {
		sni := t.SNI
		if sni == "" {
			sni = p.Host
		}
		stream["security"] = "tls"
		stream["tlsSettings"] = map[string]any{"serverName": sni, "allowInsecure": t.SkipCert, "alpn": t.ALPN, "fingerprint": t.Fingerprint}
	}
	var settings map[string]any
	switch p.Scheme {
	case model.SchemeVLESS, model.SchemeVMess:
		if _, err := uuid.Parse(p.Password); err != nil && (p.Scheme != model.SchemeVLESS || len(p.Password) == 0 || len(p.Password) > 30) {
			return nil, errors.New("invalid proxy user ID")
		}
		user := map[string]any{"id": p.Password}
		if p.Scheme == model.SchemeVLESS {
			encryption := t.Encryption
			if encryption == "" {
				encryption = "none"
			}
			user["encryption"] = encryption
			if t.Flow != "" && t.Flow != "xtls-rprx-vision" && t.Flow != "xtls-rprx-vision-udp443" {
				return nil, errors.New("unsupported VLESS flow")
			}
			user["flow"] = t.Flow
		} else {
			security := t.Cipher
			if security == "" {
				security = "auto"
			}
			user["security"] = security
		}
		settings = map[string]any{"vnext": []any{map[string]any{"address": p.Host, "port": p.Port, "users": []any{user}}}}
	case model.SchemeTrojan:
		if strings.TrimSpace(p.Password) == "" {
			return nil, errors.New("missing proxy credential")
		}
		settings = map[string]any{"servers": []any{map[string]any{"address": p.Host, "port": p.Port, "password": p.Password}}}
	default:
		return nil, errors.New("unsupported Xray protocol")
	}
	return map[string]any{"protocol": p.Scheme, "settings": settings, "streamSettings": stream}, nil
}

func Renderable(p model.Proxy) bool { _, err := Outbound(p); return err == nil }
