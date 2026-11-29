package api

import (
	"errors"
	"net/http"

	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
	"github.com/Stargazing-Studio/Astroxy/internal/proxyrequest"
	"github.com/go-chi/chi/v5"
)

func (s *Server) handlePlayground(w http.ResponseWriter, r *http.Request) {
	var in proxyrequest.Input
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := in.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	select {
	case s.playgroundSlots <- struct{}{}:
		defer func() { <-s.playgroundSlots }()
	default:
		writeError(w, http.StatusTooManyRequests, errors.New("four proxy requests are running; retry when one completes"))
		return
	}
	p, err := s.store.Get(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, statusForErr(err), err)
		return
	}
	proxyPolicy, _ := netguard.NewWithDNS(s.startupConfig.Outbound.ProxyAllowedCIDRs, s.startupConfig.Outbound.ProxyDNS)
	defer proxyPolicy.CloseIdleConnections()
	fetchPolicy, _ := netguard.New(s.startupConfig.Outbound.FetchAllowedCIDRs)
	ctx := proxydial.WithTLSVerification(netguard.WithPolicy(r.Context(), proxyPolicy), !s.startupConfig.Outbound.AllowInsecureProxyTLS)
	if s.engine != nil {
		ctx = proxydial.WithEngine(ctx, s.engine)
	}
	writeJSON(w, http.StatusOK, proxyrequest.Run(ctx, p, in, fetchPolicy))
}
