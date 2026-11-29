package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/usage"
)

func (s *Server) handleEntrySubscription(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	presented := r.URL.Query().Get("key")
	if presented == "" {
		presented = r.Header.Get("X-API-Key")
	}
	s.cfgMu.RLock()
	var client *config.APIKeyConfig
	keys, scope, keyErr := clientKeys(s.cfg, r.URL.Query().Get("profile"))
	if keyErr != nil {
		s.cfgMu.RUnlock()
		writeError(w, 401, errors.New("invalid entry client"))
		return
	}
	for _, k := range *keys {
		if k.Matches(presented) {
			copy := k
			client = &copy
			break
		}
	}
	s.cfgMu.RUnlock()
	if client == nil || !client.Policy.Allows("entry", time.Now()) {
		writeError(w, 401, errors.New("entry client key is invalid, expired or disabled"))
		return
	}
	u, err := url.Parse(r.URL.Query().Get("entry"))
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || (u.Scheme != "socks5" && u.Scheme != "http" && u.Scheme != "https") {
		writeError(w, 400, errors.New("entry must be a reachable HTTP, HTTPS or SOCKS5 listener URL without credentials"))
		return
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 {
		writeError(w, 400, errors.New("entry needs an explicit listener port"))
		return
	}
	format := r.URL.Query().Get("format")
	if format == "" {
		format = "clash"
	}
	account, err := (&usage.Ledger{Store: s.store}).Read(r.Context(), client.ClientID(scope), client.Policy)
	if err != nil {
		writeError(w, 503, errors.New("usage ledger is unavailable"))
		return
	}
	nodes := []model.Proxy{{ID: "entry", Name: client.Name, Scheme: u.Scheme, Host: u.Hostname(), Port: port, Username: "astroxy", Password: presented, Enabled: true, Alive: true, LastCheck: time.Now()}}
	wrapped := &entrySubscriptionWriter{ResponseWriter: w, account: account, policy: client.Policy}
	if !s.nativeSubscription(wrapped, r, nodes, format) {
		writeSubscriptionFormat(wrapped, r, nodes, format, client.Name, s.subscriptionMetadata())
	}
}

type entrySubscriptionWriter struct {
	http.ResponseWriter
	account usage.Account
	policy  *config.ClientPolicy
}

func (w *entrySubscriptionWriter) WriteHeader(code int) {
	if code == 200 {
		fields := []string{fmt.Sprintf("upload=%d", w.account.Upload), fmt.Sprintf("download=%d", w.account.Download)}
		if w.account.Quota != nil {
			fields = append(fields, fmt.Sprintf("total=%d", *w.account.Quota))
		}
		if w.policy != nil && w.policy.ExpiresAt != nil {
			fields = append(fields, fmt.Sprintf("expire=%d", w.policy.ExpiresAt.Unix()))
		}
		w.Header().Set("Subscription-Userinfo", strings.Join(fields, "; "))
		w.Header().Set("X-Astroxy-Reserved-Bytes", strconv.FormatUint(w.account.Reserved, 10))
	}
	w.ResponseWriter.WriteHeader(code)
}
