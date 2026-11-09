package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/auth"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

var (
	errSessionUnauthorized = errors.New("unauthorized")
	errAccountDisabled     = errors.New("account disabled")
	errAccountUnavailable  = errors.New("account lookup unavailable; try again")
	errAccountRole         = errors.New("invalid account role")
)

// Resolve identity once; all callers use the account's current permissions.
func (s *Server) resolveSession(r *http.Request) (auth.SessionInfo, error) {
	if s.auth == nil {
		return auth.SessionInfo{Expiry: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC), Role: string(store.RoleAdmin)}, nil
	}
	info, err := s.auth.SessionForContext(r.Context(), tokenFromRequest(r))
	if errors.Is(err, auth.ErrSessionUnavailable) {
		return auth.SessionInfo{}, auth.ErrSessionUnavailable
	}
	if err != nil {
		return auth.SessionInfo{}, errSessionUnauthorized
	}
	// Validity-only records predate managed accounts.
	if info.Username == "" && info.Role == "" {
		info.Username, info.Role, info.Bootstrap = bootstrapAdminUsername, string(store.RoleAdmin), true
	}
	if s.store == nil && !info.Bootstrap {
		return info, errAccountUnavailable
	}
	if s.store != nil && info.Username != "" {
		u, err := s.store.GetUserByUsername(r.Context(), info.Username)
		switch {
		case err == nil:
			if info.UserVersion != u.SessionVersion {
				return info, errSessionUnauthorized
			}
			if u.Disabled {
				return info, errAccountDisabled
			}
			info.Role = string(u.Role)
		case errors.Is(err, store.ErrUserNotFound):
			if !info.Bootstrap {
				return info, errSessionUnauthorized
			}
		default:
			return info, errAccountUnavailable
		}
	}
	if !store.ValidRole(store.Role(info.Role)) {
		return info, errAccountRole
	}
	return info, nil
}
