package alerts

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/netguard"
)

type Rule struct {
	Name       string `json:"name" yaml:"name"`
	Kind       string `json:"kind" yaml:"kind"`
	ObjectID   string `json:"objectId" yaml:"object_id"`
	Country    string `json:"country" yaml:"country"`
	Tag        string `json:"tag" yaml:"tag"`
	Threshold  int    `json:"threshold" yaml:"threshold"`
	ForSeconds int    `json:"forSeconds" yaml:"for_s"`
}

type Config struct {
	Enabled bool   `json:"enabled" yaml:"enabled"`
	URL     string `json:"url" yaml:"url"`
	Rules   []Rule `json:"rules" yaml:"rules"`
}

func (c Config) Clone() Config { c.Rules = append([]Rule{}, c.Rules...); return c }
func (c Config) Equal(other Config) bool {
	return c.Enabled == other.Enabled && c.URL == other.URL && slices.Equal(c.Rules, other.Rules)
}
func (c Config) Validate() error {
	if c.Enabled || c.URL != "" {
		u, err := url.Parse(c.URL)
		if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || len(c.URL) > 2048 || (u.Scheme != "https" && u.Scheme != "http") {
			return fmt.Errorf("webhook URL must be HTTP(S) without credentials or fragments")
		}
	}
	if len(c.Rules) > 16 {
		return fmt.Errorf("at most 16 alert rules")
	}
	names := map[string]bool{}
	for _, r := range c.Rules {
		if strings.TrimSpace(r.Name) == "" || len(r.Name) > 64 || names[r.Name] {
			return fmt.Errorf("alert names must be unique and 1–64 bytes")
		}
		names[r.Name] = true
		if r.Threshold < 1 || r.Threshold > 1000000 || r.ForSeconds < 0 || r.ForSeconds > 86400 || len(r.ObjectID) > 128 || len(r.Tag) > 128 {
			return fmt.Errorf("invalid alert threshold, duration or filter")
		}
		switch r.Kind {
		case "pool_low":
			if r.Country != "" && (len(r.Country) != 2 || strings.ToUpper(r.Country) != r.Country) {
				return fmt.Errorf("alert country must use uppercase two-letter code")
			}
		case "source_failures", "probe_offline":
			if r.ObjectID == "" {
				return fmt.Errorf("source and probe alerts need an object ID")
			}
		default:
			return fmt.Errorf("invalid alert kind")
		}
	}
	return nil
}

type Source struct {
	ID       string
	Failures int
	Enabled  bool
}
type Probe struct {
	ID                     string
	LastSeen, EnabledSince time.Time
	Enabled                bool
}
type Snapshot struct {
	Nodes   []model.Proxy
	Sources []Source
	Probes  []Probe
}
type Event struct {
	ID       string    `json:"id"`
	Rule     string    `json:"rule"`
	Kind     string    `json:"kind"`
	ObjectID string    `json:"objectId,omitempty"`
	State    string    `json:"state"`
	Value    int       `json:"value"`
	At       time.Time `json:"at"`
}
type Delivery struct {
	Event    Event     `json:"event"`
	Attempts int       `json:"attempts"`
	State    string    `json:"state"`
	Error    string    `json:"error,omitempty"`
	Next     time.Time `json:"next"`
}
type ruleState struct {
	Since  time.Time
	Active bool
}
type Monitor struct {
	mu         sync.Mutex
	config     Config
	states     map[string]ruleState
	queue      []Delivery
	history    []Delivery
	lastError  string
	generation uint64
	cancel     context.CancelFunc
	Client     *http.Client
}

func New(policy *netguard.Policy) *Monitor {
	if policy == nil {
		policy, _ = netguard.New(nil)
	}
	return &Monitor{states: map[string]ruleState{}, Client: &http.Client{Transport: policy.Transport(), Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}
func (m *Monitor) Configure(c Config) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.config.Equal(c) {
		return
	}
	if m.cancel != nil {
		m.cancel()
	}
	m.config = c.Clone()
	m.states = map[string]ruleState{}
	m.queue = nil
	m.generation++
	m.lastError = ""
}
func (m *Monitor) Status() ([]Delivery, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := append([]Delivery(nil), m.queue...)
	out = append(out, m.history...)
	return out, m.lastError
}

func condition(r Rule, s Snapshot, now time.Time) (bool, int, bool) {
	switch r.Kind {
	case "pool_low":
		n := 0
		for _, p := range s.Nodes {
			if !p.Enabled || !p.HealthFresh(now) || p.CurrentStatus() != model.StatusHealthy || r.Country != "" && p.Country != r.Country {
				continue
			}
			if r.Tag != "" {
				found := false
				for _, tag := range p.Tags {
					if tag == r.Tag {
						found = true
					}
				}
				if !found {
					continue
				}
			}
			n++
		}
		return n < r.Threshold, n, true
	case "source_failures":
		for _, src := range s.Sources {
			if src.ID == r.ObjectID {
				return src.Enabled && src.Failures >= r.Threshold, src.Failures, true
			}
		}
	case "probe_offline":
		for _, p := range s.Probes {
			if p.ID == r.ObjectID {
				seen := p.LastSeen
				if p.EnabledSince.After(seen) {
					seen = p.EnabledSince
				}
				seconds := max(0, int(now.Sub(seen).Seconds()))
				return p.Enabled && seconds >= r.Threshold, seconds, true
			}
		}
	}
	return false, 0, false
}

func (m *Monitor) Observe(s Snapshot, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.config.Enabled {
		return
	}
	for _, r := range m.config.Rules {
		bad, value, exists := condition(r, s, now)
		if !exists {
			delete(m.states, r.Name)
			continue
		}
		state := m.states[r.Name]
		if bad && state.Since.IsZero() {
			state.Since = now
		}
		fire := bad && !state.Active && now.Sub(state.Since) >= time.Duration(r.ForSeconds)*time.Second
		recover := !bad && state.Active
		if !bad {
			state.Since = time.Time{}
		}
		if fire || recover {
			if len(m.queue) >= 32 {
				m.lastError = "alert delivery queue is full"
				m.states[r.Name] = state
				continue
			}
			id := make([]byte, 16)
			if _, err := rand.Read(id); err != nil {
				m.lastError = "cannot generate alert ID"
				continue
			}
			kind := "firing"
			if recover {
				kind = "resolved"
			}
			m.queue = append(m.queue, Delivery{Event: Event{ID: hex.EncodeToString(id), Rule: r.Name, Kind: r.Kind, ObjectID: r.ObjectID, State: kind, Value: value, At: now}, State: "pending", Next: now})
			state.Active = bad
		}
		m.states[r.Name] = state
	}
}

func (m *Monitor) Deliver(ctx context.Context, now time.Time) {
	m.mu.Lock()
	if !m.config.Enabled || len(m.queue) == 0 || now.Before(m.queue[0].Next) {
		m.mu.Unlock()
		return
	}
	d := m.queue[0]
	generation := m.generation
	target := m.config.URL
	attempt, cancel := context.WithTimeout(ctx, 5*time.Second)
	m.cancel = cancel
	m.mu.Unlock()
	defer cancel()
	body, _ := json.Marshal(d.Event)
	req, err := http.NewRequestWithContext(attempt, http.MethodPost, target, bytes.NewReader(body))
	if err == nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Astroxy-Event-ID", d.Event.ID)
		var resp *http.Response
		resp, err = m.Client.Do(req)
		if err == nil {
			io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				err = fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
			}
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if generation != m.generation || ctx.Err() != nil {
		return
	}
	m.cancel = nil
	d.Attempts++
	if err == nil {
		d.State = "delivered"
		m.queue = m.queue[1:]
	} else {
		d.Error = "webhook delivery failed"
		if respErr, ok := err.(*url.Error); ok && respErr.Err != nil {
			d.Error = respErr.Err.Error()
		} else {
			d.Error = err.Error()
		}
		if len(d.Error) > 512 {
			d.Error = d.Error[:512]
		}
		if d.Attempts >= 3 {
			d.State = "failed"
			m.queue = m.queue[1:]
		} else {
			d.State = "retrying"
			d.Next = now.Add(time.Duration(d.Attempts) * 10 * time.Second)
			m.queue[0] = d
			return
		}
	}
	m.history = append([]Delivery{d}, m.history...)
	if len(m.history) > 32 {
		m.history = m.history[:32]
	}
}

func (m *Monitor) Run(ctx context.Context, snapshot func(context.Context) (Snapshot, error)) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	defer m.Client.CloseIdleConnections()
	next := time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			if !now.Before(next) {
				m.mu.Lock()
				enabled := m.config.Enabled
				m.mu.Unlock()
				if enabled {
					state, err := snapshot(ctx)
					m.mu.Lock()
					if err != nil {
						m.lastError = "cannot read alert inputs"
					} else {
						m.lastError = ""
					}
					m.mu.Unlock()
					if err == nil {
						m.Observe(state, now)
					}
				}
				next = now.Add(30 * time.Second)
			}
			m.Deliver(ctx, now)
		}
	}
}
