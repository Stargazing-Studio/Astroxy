package api

import (
	"encoding/base64"
	"github.com/Stargazing-Studio/Astroxy/internal/config"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

func (s *Server) subscriptionMetadata() config.SubscriptionConfig {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg.Subscription
}

func subscriptionHeaders(w http.ResponseWriter, name, filename string, opts config.SubscriptionConfig) {
	title := strings.TrimSpace(opts.Title)
	if title == "" {
		title = name
	}
	title = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, title)
	suffix := filepath.Ext(filename)
	download := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`/\:`, r) {
			return '-'
		}
		return r
	}, title) + suffix
	if strings.TrimSpace(opts.Title) == "" {
		download = filename
	}
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": download})
	if strings.Contains(disposition, "filename*=") {
		disposition = "attachment; filename=" + strconv.Quote(filename) + "; " + strings.TrimPrefix(disposition, "attachment; ")
	}
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("Profile-Title", "base64:"+base64.StdEncoding.EncodeToString([]byte(title)))
	w.Header().Set("Profile-Update-Interval", strconv.Itoa(opts.IntervalHours()))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Del("Subscription-Userinfo")
}
