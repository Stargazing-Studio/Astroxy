package subgrant

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/selection"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/Stargazing-Studio/Astroxy/internal/sub"
	"github.com/google/uuid"
	"sort"
	"strings"
	"time"
)

var ErrUnauthorized = errors.New("subscription grant is invalid, expired or revoked")
var ErrConflict = errors.New("subscription grant changed; reload and retry")

type Grant struct {
	ID            string              `json:"id"`
	Name          string              `json:"name"`
	ClientID      string              `json:"clientId,omitempty"`
	GroupID       string              `json:"groupId,omitempty"`
	Spec          model.SelectionSpec `json:"spec"`
	Format        string              `json:"format"`
	Limit         int                 `json:"limit"`
	NameTemplate  string              `json:"nameTemplate,omitempty"`
	UpdateHours   int                 `json:"updateHours"`
	ExpiresAt     *time.Time          `json:"expiresAt"`
	Disabled      bool                `json:"disabled"`
	Version       uint64              `json:"version"`
	CreatedAt     time.Time           `json:"createdAt"`
	TokenHash     string              `json:"token_hash,omitempty"`
	PreviousHash  string              `json:"previous_hash,omitempty"`
	PreviousUntil time.Time           `json:"previous_until,omitempty"`
}

func (g Grant) Public() Grant {
	g.TokenHash = ""
	g.PreviousHash = ""
	g.PreviousUntil = time.Time{}
	return g
}

type Audit struct {
	Bytes     uint64    `json:"bytes"`
	Format    string    `json:"format"`
	View      string    `json:"view,omitempty"`
	At        time.Time `json:"at"`
	IP        string    `json:"ip"`
	UserAgent string    `json:"userAgent"`
	Nodes     int       `json:"nodes"`
	Status    int       `json:"status"`
}
type Service struct {
	Store store.ProbeStore
	Now   func() time.Time
}

func (s Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now().UTC()
}

const prefix = "workbench/grant/"

func token() (string, string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	raw := base64.RawURLEncoding.EncodeToString(buf)
	return raw, digest(raw), nil
}
func digest(raw string) string { sum := sha256.Sum256([]byte(raw)); return hex.EncodeToString(sum[:]) }
func read(tx store.ProbeTx, id string) (Grant, error) {
	raw, err := tx.Get(prefix + id)
	if err != nil {
		return Grant{}, err
	}
	var g Grant
	err = json.Unmarshal(raw, &g)
	return g, err
}
func write(tx store.ProbeTx, g Grant) error {
	raw, err := json.Marshal(g)
	if err != nil {
		return err
	}
	return tx.Put(prefix+g.ID, raw)
}

func (s Service) List(ctx context.Context) ([]Grant, error) {
	out := []Grant{}
	err := s.Store.ProbeTransaction(ctx, false, func(tx store.ProbeTx) error {
		return store.WalkProbes(ctx, tx, prefix, func(_ string, raw []byte) error {
			var g Grant
			if err := json.Unmarshal(raw, &g); err != nil {
				return err
			}
			out = append(out, g.Public())
			return nil
		})
	})
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, err
}

func (s Service) Create(ctx context.Context, g Grant) (Grant, string, error) {
	if strings.TrimSpace(g.Name) == "" || len(g.Name) > 160 || strings.ContainsAny(g.Name, "\x00\r\n") {
		return g, "", fmt.Errorf("grant name must be 1–160 bytes without control characters")
	}
	switch g.Format {
	case "clash", "mihomo", "sing-box", "v2ray", "plain", "surge", "loon", "quantumult":
	default:
		return g, "", fmt.Errorf("unknown subscription format")
	}
	if g.Limit < 1 || g.Limit > 10000 || g.UpdateHours < 1 || g.UpdateHours > 168 {
		return g, "", fmt.Errorf("limit must be 1–10000 and updateHours 1–168")
	}
	if err := g.Spec.Validate(); err != nil {
		return g, "", err
	}
	if err := sub.ValidateNameTemplate(g.NameTemplate); err != nil {
		return g, "", err
	}
	if g.ExpiresAt != nil && !g.ExpiresAt.After(s.now()) {
		return g, "", fmt.Errorf("expiry must be in the future")
	}
	raw, hash, err := token()
	if err != nil {
		return g, "", err
	}
	g.ID = uuid.NewString()
	g.Version = 1
	g.TokenHash = hash
	g.PreviousHash = ""
	g.PreviousUntil = time.Time{}
	g.CreatedAt = s.now()
	err = s.Store.ProbeTransaction(ctx, true, func(tx store.ProbeTx) error {
		rows, err := tx.List(prefix)
		if err != nil {
			return err
		}
		if len(rows) >= 2000 {
			return fmt.Errorf("grant limit reached (2000)")
		}
		if g.GroupID != "" {
			data, err := tx.Get("workbench/selection/" + g.GroupID)
			if err != nil {
				return err
			}
			var rec selection.Record
			if err = json.Unmarshal(data, &rec); err != nil {
				return err
			}
			if rec.Kind != "group" {
				return fmt.Errorf("grant must reference a business group")
			}
			if g.Spec.ProbeView != "" && g.Spec.ProbeView != "local" && g.Spec.ProbeView != rec.Spec.ProbeView {
				return fmt.Errorf("grant and group probe views must agree")
			}
			if err = tx.Put("workbench/reference/"+g.GroupID+"/grant/"+g.ID, []byte(`true`)); err != nil {
				return err
			}
		}
		return write(tx, g)
	})
	return g.Public(), raw, err
}

func (s Service) Authorize(ctx context.Context, id, presented string) (Grant, error) {
	var g Grant
	err := s.Store.ProbeTransaction(ctx, false, func(tx store.ProbeTx) error { var err error; g, err = read(tx, id); return err })
	if errors.Is(err, store.ErrNotFound) {
		return Grant{}, ErrUnauthorized
	}
	if err != nil {
		return Grant{}, err
	}
	hash := digest(presented)
	current := subtle.ConstantTimeCompare([]byte(g.TokenHash), []byte(hash)) == 1
	previous := g.PreviousHash != "" && s.now().Before(g.PreviousUntil) && subtle.ConstantTimeCompare([]byte(g.PreviousHash), []byte(hash)) == 1
	if presented == "" || g.Disabled || g.ExpiresAt != nil && !s.now().Before(*g.ExpiresAt) || !current && !previous {
		return Grant{}, ErrUnauthorized
	}
	return g, nil
}

func (s Service) Rotate(ctx context.Context, id string, version uint64, graceSeconds int) (Grant, string, error) {
	if graceSeconds < 0 || graceSeconds > 3600 {
		return Grant{}, "", fmt.Errorf("graceSeconds must be 0–3600")
	}
	raw, hash, err := token()
	if err != nil {
		return Grant{}, "", err
	}
	var g Grant
	err = s.Store.ProbeTransaction(ctx, true, func(tx store.ProbeTx) error {
		var err error
		g, err = read(tx, id)
		if err != nil {
			return err
		}
		if g.Version != version {
			return ErrConflict
		}
		g.PreviousHash = ""
		g.PreviousUntil = time.Time{}
		if graceSeconds > 0 {
			g.PreviousHash = g.TokenHash
			g.PreviousUntil = s.now().Add(time.Duration(graceSeconds) * time.Second)
		}
		g.TokenHash = hash
		g.Version++
		return write(tx, g)
	})
	return g.Public(), raw, err
}

func (s Service) Revoke(ctx context.Context, id string, version uint64) error {
	return s.Store.ProbeTransaction(ctx, true, func(tx store.ProbeTx) error {
		g, err := read(tx, id)
		if err != nil {
			return err
		}
		if g.Version != version {
			return ErrConflict
		}
		g.Disabled = true
		g.Version++
		g.PreviousHash = ""
		if g.GroupID != "" {
			if err = tx.Delete("workbench/reference/" + g.GroupID + "/grant/" + g.ID); err != nil {
				return err
			}
		}
		return write(tx, g)
	})
}

func (s Service) Record(ctx context.Context, id string, a Audit) error {
	a.At = s.now()
	if len(a.UserAgent) > 256 {
		a.UserAgent = a.UserAgent[:256]
	}
	if len(a.IP) > 128 {
		a.IP = a.IP[:128]
	}
	return s.Store.ProbeTransaction(ctx, true, func(tx store.ProbeTx) error {
		if _, err := read(tx, id); err != nil {
			return err
		}
		key := "workbench/grant-audit/" + id
		rows := []Audit{}
		raw, err := tx.Get(key)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if len(raw) > 0 {
			if err = json.Unmarshal(raw, &rows); err != nil {
				return err
			}
		}
		rows = append(rows, a)
		if len(rows) > 100 {
			rows = rows[len(rows)-100:]
		}
		raw, err = json.Marshal(rows)
		if err != nil {
			return err
		}
		return tx.Put(key, raw)
	})
}

func (s Service) Audit(ctx context.Context, id string) ([]Audit, error) {
	rows := []Audit{}
	err := s.Store.ProbeTransaction(ctx, false, func(tx store.ProbeTx) error {
		if _, err := read(tx, id); err != nil {
			return err
		}
		raw, err := tx.Get("workbench/grant-audit/" + id)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, &rows)
	})
	return rows, err
}
