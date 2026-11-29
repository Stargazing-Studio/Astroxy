// Package probe coordinates independent measurements from remote machines.
package probe

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/proxydial"
	"github.com/Stargazing-Studio/Astroxy/internal/singbox"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
)

const BatchSize = 8
const LeaseTTL = 3 * time.Minute
const ResultTTL = 15 * time.Minute

var ErrUnauthorized = errors.New("probe credential is invalid or revoked")
var ErrDisabled = errors.New("probe is disabled; enable it on the probes page")
var ErrBusy = errors.New("this probe already has a running check")
var ErrLease = errors.New("probe assignment expired or was replaced")
var ErrSourceIP = errors.New("probe source IP does not match the configured IP")

type Agent struct {
	Scope             Scope                    `json:"scope"`
	Scenarios         []model.ScenarioTemplate `json:"scenarios"`
	EnabledSince      time.Time                `json:"enabled_since"`
	CleanupProtection string                   `json:"cleanup_protection,omitempty"`
	CleanupGraceUntil *time.Time               `json:"cleanup_grace_until,omitempty"`
	CheckTargets      []model.ProbeTarget      `json:"check_targets,omitempty"`
	ID                string                   `json:"id"`
	Name              string                   `json:"name"`
	Region            string                   `json:"region"`
	ExpectedIP        string                   `json:"expected_ip"`
	SourceIP          string                   `json:"source_ip"`
	PeerIP            string                   `json:"peer_ip"`
	Enabled           bool                     `json:"enabled"`
	IntervalS         int                      `json:"interval_s"`
	LastSeen          time.Time                `json:"last_seen"`
	Status            string                   `json:"status,omitempty"`
	Run               *Run                     `json:"run,omitempty"`
	Controller        string                   `json:"controller"`
	SourceIPURLs      []string                 `json:"source_ip_urls"`
	Targets           []string                 `json:"targets"`
	EchoURLs          []string                 `json:"echo_urls"`
	TimeoutS          int                      `json:"timeout_s"`
	Concurrency       int                      `json:"concurrency"`
}
type identity struct {
	Agent     Agent  `json:"agent"`
	TokenHash string `json:"token_hash"`
}
type Run struct {
	Pace       *RunPace  `json:"pace,omitempty"`
	ID         string    `json:"id"`
	AgentID    string    `json:"agent_id"`
	State      string    `json:"state"`
	Total      int       `json:"total"`
	Done       int       `json:"done"`
	Healthy    int       `json:"healthy"`
	Unhealthy  int       `json:"unhealthy"`
	Skipped    int       `json:"skipped"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
}
type runRecord struct {
	Scope          Scope      `json:"scope"`
	Run            Run        `json:"run"`
	LeaseID        string     `json:"lease_id"`
	LeaseUntil     time.Time  `json:"lease_until"`
	LeaseStartedAt time.Time  `json:"lease_started_at,omitempty"`
	SourceIP       string     `json:"source_ip"`
	Count          int        `json:"count"`
	Parameters     Parameters `json:"parameters"`
}
type Ref struct {
	ID   string `json:"id"`
	Hash string `json:"hash"`
}
type Work struct {
	Ref  Ref          `json:"ref"`
	Node *model.Proxy `json:"node,omitempty"`
	Skip string       `json:"skip,omitempty"`
}
type Parameters struct {
	Scenarios    []model.ScenarioTemplate `json:"scenarios"`
	CheckTargets []model.ProbeTarget      `json:"check_targets,omitempty"`
	Targets      []string                 `json:"targets"`
	EchoURLs     []string                 `json:"echo_urls"`
	TimeoutS     int                      `json:"timeout_s,omitempty"`
	Concurrency  int                      `json:"concurrency,omitempty"`
}
type Assignment struct {
	RunID      string     `json:"run_id"`
	LeaseID    string     `json:"lease_id"`
	SourceIP   string     `json:"source_ip"`
	Work       []Work     `json:"work"`
	Parameters Parameters `json:"parameters"`
}
type Measurement struct {
	Scenarios   []model.ScenarioResult  `json:"scenarios,omitempty"`
	Observation *model.ProbeObservation `json:"observation,omitempty"`
	NodeID      string                  `json:"node_id"`
	ConfigHash  string                  `json:"config_hash"`
	Alive       bool                    `json:"alive"`
	LatencyMs   int                     `json:"latency_ms"`
	EgressIP    string                  `json:"egress_ip"`
	Error       string                  `json:"error"`
	Skipped     string                  `json:"skipped,omitempty"`
}
type Report struct {
	RunID    string        `json:"run_id"`
	LeaseID  string        `json:"lease_id"`
	SourceIP string        `json:"source_ip"`
	Results  []Measurement `json:"results"`
}
type Result struct {
	StaleReason string `json:"stale_reason,omitempty"`
	Measurement
	AgentID    string     `json:"agent_id"`
	RunID      string     `json:"run_id"`
	SourceIP   string     `json:"source_ip"`
	CheckedAt  time.Time  `json:"checked_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	State      string     `json:"state"`
	Name       string     `json:"name"`
	Protocol   string     `json:"protocol"`
	Parameters Parameters `json:"parameters"`
}
type Service struct {
	OfflineCleanupGrace time.Duration
	Store               store.Store
	Now                 func() time.Time
	Parameters          Parameters
}

func New(st store.Store) *Service { return &Service{Store: st, Now: time.Now} }
func randomID() string {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}
func digest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
func read(tx store.ProbeTx, key string, out any) error {
	raw, err := tx.Get(key)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}
func put(tx store.ProbeTx, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return tx.Put(key, raw)
}
func taskKey(id string, n int) string { return fmt.Sprintf("task/%s/%010d", id, n) }
func removePrefix(tx store.ProbeTx, prefix string) error {
	rows, err := tx.List(prefix)
	if err != nil {
		return err
	}
	for key := range rows {
		if err := tx.Delete(key); err != nil {
			return err
		}
	}
	return nil
}
func (s *Service) credential(tx store.ProbeTx, id, token string) (identity, error) {
	var record identity
	if err := read(tx, "agent/"+id, &record); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return record, ErrUnauthorized
		}
		return record, err
	}
	if token == "" || subtle.ConstantTimeCompare([]byte(record.TokenHash), []byte(digest(token))) != 1 {
		return record, ErrUnauthorized
	}
	return record, nil
}
func (s *Service) auth(tx store.ProbeTx, id, token string) (identity, error) {
	r, err := s.credential(tx, id, token)
	if err != nil {
		return r, err
	}
	if !r.Agent.Enabled {
		return r, ErrDisabled
	}
	return r, nil
}

func ValidateAgent(a Agent) error {
	if err := a.Scope.validate(); err != nil {
		return err
	}
	if err := model.ValidateProbeTargets(a.CheckTargets); err != nil {
		return err
	}
	if err := model.ValidateScenarios(a.Scenarios); err != nil {
		return err
	}
	if a.Controller != "" {
		if err := validateController(a.Controller); err != nil {
			return err
		}
	}
	for _, list := range []struct {
		name string
		urls []string
	}{{"source_ip_urls", a.SourceIPURLs}, {"targets", a.Targets}, {"echo_urls", a.EchoURLs}} {
		if err := validateURLs(list.name, list.urls, 6); err != nil {
			return err
		}
	}
	if a.TimeoutS < 0 || a.TimeoutS > 30 {
		return errors.New("timeout must be 1–30 seconds, or 0 for the default")
	}
	if a.Concurrency < 0 || a.Concurrency > BatchSize {
		return errors.New("concurrency must be 1–8, or 0 for the default")
	}
	if strings.TrimSpace(a.Name) == "" || utf8.RuneCountInString(a.Name) > 80 || utf8.RuneCountInString(a.Region) > 80 {
		return errors.New("name is required; name and region must be at most 80 characters")
	}
	if a.ExpectedIP != "" {
		ip, err := netip.ParseAddr(a.ExpectedIP)
		if err != nil || ip.Zone() != "" {
			return errors.New("expected source IP must be an IP literal")
		}
	}
	if a.IntervalS != 0 && (a.IntervalS < 60 || a.IntervalS > 86400) {
		return errors.New("check interval must be 0 (manual) or 60–86400 seconds")
	}
	return nil
}
func (s *Service) Create(ctx context.Context, a Agent) (Agent, string, error) {
	if err := ValidateAgent(a); err != nil {
		return a, "", err
	}
	a.ID = randomID()
	a.Enabled = true
	a.EnabledSince = s.Now()
	a.CleanupProtection = ""
	a.CleanupGraceUntil = nil
	a.SourceIP = ""
	a.LastSeen = time.Time{}
	a.Run = nil
	a.Status = ""
	a.PeerIP = ""
	if a.ExpectedIP != "" {
		a.ExpectedIP = netip.MustParseAddr(a.ExpectedIP).Unmap().String()
	}
	token := randomID()
	err := s.Store.ProbeTransaction(ctx, true, func(tx store.ProbeTx) error { return put(tx, "agent/"+a.ID, identity{a, digest(token)}) })
	return a, token, err
}
func (s *Service) List(ctx context.Context) ([]Agent, error) {
	out := []Agent{}
	err := s.Store.ProbeTransaction(ctx, false, func(tx store.ProbeTx) error {
		rows, err := tx.List("agent/")
		if err != nil {
			return err
		}
		for _, raw := range rows {
			var r identity
			if err := json.Unmarshal(raw, &r); err != nil {
				return err
			}
			a := r.Agent
			a.CleanupProtection, a.CleanupGraceUntil = s.cleanupParticipation(a)
			a.Status = "offline"
			if s.Now().Sub(a.LastSeen) < 45*time.Second {
				a.Status = "online"
			}
			if !a.Enabled {
				a.Status = "disabled"
			}
			var run runRecord
			if err := read(tx, "run/"+a.ID, &run); err == nil {
				run.Run.Pace = runPace(run.Run, a, s.Now())
				a.Run = &run.Run
			} else if !errors.Is(err, store.ErrNotFound) {
				return err
			}
			out = append(out, a)
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, err
}
func (s *Service) Update(ctx context.Context, id string, a Agent) error {
	if err := ValidateAgent(a); err != nil {
		return err
	}
	return s.Store.ProbeTransaction(ctx, true, func(tx store.ProbeTx) error {
		var r identity
		if err := read(tx, "agent/"+id, &r); err != nil {
			return err
		}
		previousIP := r.Agent.ExpectedIP
		scopeChanged := a.Scope.Mode != "" && !r.Agent.Scope.equal(a.Scope)
		if a.Scope.Mode != "" {
			r.Agent.Scope = a.Scope
		}
		if !r.Agent.Enabled && a.Enabled {
			r.Agent.EnabledSince = s.Now()
		}
		previousParameters := s.parameters(r.Agent)
		r.Agent.Name = strings.TrimSpace(a.Name)
		r.Agent.Region = strings.TrimSpace(a.Region)
		r.Agent.ExpectedIP = a.ExpectedIP
		r.Agent.Enabled = a.Enabled
		r.Agent.IntervalS = a.IntervalS
		r.Agent.Controller = a.Controller
		r.Agent.SourceIPURLs = a.SourceIPURLs
		r.Agent.Targets = a.Targets
		r.Agent.CheckTargets = a.CheckTargets
		r.Agent.Scenarios = a.Scenarios
		r.Agent.EchoURLs = a.EchoURLs
		r.Agent.TimeoutS = a.TimeoutS
		r.Agent.Concurrency = a.Concurrency
		if a.ExpectedIP != "" {
			r.Agent.ExpectedIP = netip.MustParseAddr(a.ExpectedIP).Unmap().String()
		}
		if scopeChanged || !a.Enabled || previousIP != r.Agent.ExpectedIP || !previousParameters.Equivalent(s.parameters(r.Agent)) {
			if err := cancel(tx, id, s.Now()); err != nil {
				return err
			}
		}
		return put(tx, "agent/"+id, r)
	})
}
func (s *Service) Rotate(ctx context.Context, id string) (string, error) {
	cfg, err := s.RotateConfig(ctx, id)
	return cfg.Token, err
}
func (s *Service) RotateConfig(ctx context.Context, id string) (WorkerConfig, error) {
	token := randomID()
	var cfg WorkerConfig
	err := s.Store.ProbeTransaction(ctx, true, func(tx store.ProbeTx) error {
		var r identity
		if err := read(tx, "agent/"+id, &r); err != nil {
			return err
		}
		r.TokenHash = digest(token)
		cfg = r.Agent.Deployment(token)
		if err := cancel(tx, id, s.Now()); err != nil {
			return err
		}
		return put(tx, "agent/"+id, r)
	})
	return cfg, err
}
func (s *Service) Delete(ctx context.Context, id string) error {
	return s.Store.ProbeTransaction(ctx, true, func(tx store.ProbeTx) error {
		for _, prefix := range []string{"task/" + id + "/", "result/" + id + "/"} {
			if err := removePrefix(tx, prefix); err != nil {
				return err
			}
		}
		if err := tx.Delete("run/" + id); err != nil {
			return err
		}
		return tx.Delete("agent/" + id)
	})
}
func cancel(tx store.ProbeTx, id string, now time.Time) error {
	var r runRecord
	err := read(tx, "run/"+id, &r)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if r.Run.State == "running" {
		r.Run.State = "cancelled"
		r.Run.FinishedAt = now
		r.LeaseID = ""
		return put(tx, "run/"+id, r)
	}
	return nil
}
func (s *Service) Cancel(ctx context.Context, id string) error {
	return s.Store.ProbeTransaction(ctx, true, func(tx store.ProbeTx) error { return cancel(tx, id, s.Now()) })
}

func eligibleAt(p model.Proxy, now time.Time) bool {
	return p.Enabled && p.Status != model.StatusDisabled && !(p.Status == model.StatusBlacklisted && !p.AutoBlacklisted) && (proxydial.Probeable(p) || singbox.Renderable(p)) && (p.ExpiresAt.IsZero() || now.Before(p.ExpiresAt))
}
func (s *Service) Start(ctx context.Context, id string, ids []string) (Run, error) {
	var nodes []model.Proxy
	var err error
	if len(ids) > 0 {
		var found map[string]model.Proxy
		found, err = store.GetMany(ctx, s.Store, ids)
		for _, p := range found {
			nodes = append(nodes, p)
		}
	} else {
		nodes, err = s.Store.List(ctx, store.Filter{})
	}
	if err != nil {
		return Run{}, err
	}
	refs := []Ref{}
	seen := map[string]bool{}
	for _, p := range nodes {
		if eligibleAt(p, s.Now()) && !seen[p.ID] {
			refs = append(refs, Ref{p.ID, model.ConfigHashOf(p)})
			seen[p.ID] = true
		}
	}
	run := Run{ID: randomID(), AgentID: id, State: "running", Total: len(refs), StartedAt: s.Now()}
	if len(refs) == 0 {
		run.State = "complete"
		run.FinishedAt = s.Now()
	}
	err = s.Store.ProbeTransaction(ctx, true, func(tx store.ProbeTx) error {
		var a identity
		if err := read(tx, "agent/"+id, &a); err != nil {
			return err
		}
		if !a.Agent.Enabled {
			return errors.New("probe is disabled")
		}
		allowedIDs := map[string]bool{}
		for _, p := range nodes {
			if a.Agent.Scope.allows(p) {
				allowedIDs[p.ID] = true
			}
		}
		allowed := refs[:0]
		for _, ref := range refs {
			if allowedIDs[ref.ID] {
				allowed = append(allowed, ref)
			}
		}
		refs = allowed
		run.Total = len(refs)
		if len(refs) == 0 {
			run.State = "complete"
			run.FinishedAt = s.Now()
		}
		var previous runRecord
		err := read(tx, "run/"+id, &previous)
		if err == nil && previous.Run.State == "running" {
			return ErrBusy
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err := s.orderChecks(ctx, tx, a.Agent, refs); err != nil {
			return err
		}
		if err := removePrefix(tx, "task/"+id+"/"); err != nil {
			return err
		}
		for i, ref := range refs {
			if err := put(tx, taskKey(id, i), ref); err != nil {
				return err
			}
		}
		return put(tx, "run/"+id, runRecord{Run: run, Parameters: s.parameters(a.Agent), Scope: a.Agent.Scope})
	})
	return run, err
}

func (s *Service) Heartbeat(ctx context.Context, id, token, sourceIP, peerIP string) error {
	addr, err := netip.ParseAddr(sourceIP)
	if err != nil || addr.Zone() != "" {
		return errors.New("probe must report its observed source IP")
	}
	sourceIP = addr.Unmap().String()
	return s.Store.ProbeTransaction(ctx, true, func(tx store.ProbeTx) error {
		r, err := s.auth(tx, id, token)
		if err != nil {
			return err
		}
		if r.Agent.ExpectedIP != "" && r.Agent.ExpectedIP != sourceIP {
			return ErrSourceIP
		}
		if r.Agent.SourceIP != "" && r.Agent.SourceIP != sourceIP {
			if err := cancel(tx, id, s.Now()); err != nil {
				return err
			}
		}
		r.Agent.SourceIP = sourceIP
		r.Agent.PeerIP = peerIP
		r.Agent.LastSeen = s.Now()
		return put(tx, "agent/"+id, r)
	})
}

func (s *Service) Claim(ctx context.Context, id, token string) (Assignment, error) {
	var a identity
	var current runRecord
	err := s.Store.ProbeTransaction(ctx, false, func(tx store.ProbeTx) error {
		var err error
		a, err = s.auth(tx, id, token)
		if err != nil {
			return err
		}
		err = read(tx, "run/"+id, &current)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	})
	if err != nil {
		return Assignment{}, err
	}
	if a.Agent.SourceIP == "" || s.Now().Sub(a.Agent.LastSeen) > 45*time.Second {
		return Assignment{}, errors.New("probe heartbeat required")
	}
	if a.Agent.IntervalS > 0 && current.Run.State != "running" && (current.Run.ID == "" || s.Now().Sub(current.Run.FinishedAt) >= time.Duration(a.Agent.IntervalS)*time.Second) {
		if _, err = s.Start(ctx, id, nil); err != nil && !errors.Is(err, ErrBusy) {
			return Assignment{}, err
		}
	}
	assignment := Assignment{Work: []Work{}}
	var assignedScope Scope
	err = s.Store.ProbeTransaction(ctx, true, func(tx store.ProbeTx) error {
		a, err = s.auth(tx, id, token)
		if err != nil {
			return err
		}
		var r runRecord
		if err := read(tx, "run/"+id, &r); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil
			}
			return err
		}
		if r.Run.State != "running" || r.LeaseID != "" && s.Now().Before(r.LeaseUntil) {
			return nil
		}
		r.LeaseID = randomID()
		r.LeaseStartedAt = s.Now()
		r.LeaseUntil = s.Now().Add(max(LeaseTTL, r.Parameters.budget()+time.Minute))
		r.SourceIP = a.Agent.SourceIP
		r.Count = min(r.Parameters.concurrency(), r.Run.Total-r.Run.Done)
		assignment.RunID = r.Run.ID
		assignment.LeaseID = r.LeaseID
		assignment.SourceIP = r.SourceIP
		assignment.Parameters = r.Parameters
		assignedScope = r.Scope
		for i := r.Run.Done; i < r.Run.Done+r.Count; i++ {
			var ref Ref
			if err := read(tx, taskKey(id, i), &ref); err != nil {
				return err
			}
			assignment.Work = append(assignment.Work, Work{Ref: ref})
		}
		return put(tx, "run/"+id, r)
	})
	if err != nil {
		return Assignment{}, err
	}
	for i := range assignment.Work {
		w := &assignment.Work[i]
		p, err := s.Store.Get(ctx, w.Ref.ID)
		if errors.Is(err, store.ErrNotFound) {
			w.Skip = "deleted"
			continue
		}
		if err != nil {
			return Assignment{}, err
		}
		if !eligibleAt(p, s.Now()) || model.ConfigHashOf(p) != w.Ref.Hash {
			w.Skip = "changed"
			continue
		}
		if !a.Agent.Scope.allows(p) || !assignedScope.allows(p) {
			w.Skip = "out_of_scope"
			continue
		}
		w.Node = &p
	}
	return assignment, nil
}

func (s *Service) Report(ctx context.Context, id, token string, report Report) error {
	if len(report.Results) > BatchSize {
		return errors.New("report exceeds assignment size")
	}
	ids := []string{}
	for _, m := range report.Results {
		ids = append(ids, m.NodeID)
	}
	nodes, err := store.GetMany(ctx, s.Store, ids)
	if err != nil {
		return err
	}
	current := map[string]model.Proxy{}
	for _, p := range nodes {
		current[p.ID] = p
	}
	return s.Store.ProbeTransaction(ctx, true, func(tx store.ProbeTx) error {
		a, err := s.auth(tx, id, token)
		if err != nil {
			return err
		}
		var r runRecord
		if err := read(tx, "run/"+id, &r); err != nil {
			return err
		}
		if r.Run.ID == report.RunID && r.LeaseID == report.LeaseID && r.Count == 0 {
			return nil
		}
		now := s.Now()
		if r.Run.ID != report.RunID || r.Run.State != "running" || r.LeaseID != report.LeaseID || !now.Before(r.LeaseUntil) {
			return ErrLease
		}
		if report.SourceIP != r.SourceIP || a.Agent.SourceIP != r.SourceIP || a.Agent.ExpectedIP != "" && a.Agent.ExpectedIP != r.SourceIP {
			return ErrSourceIP
		}
		if len(report.Results) != r.Count {
			return errors.New("report must include every assigned node")
		}
		expected := map[string]Ref{}
		for i := r.Run.Done; i < r.Run.Done+r.Count; i++ {
			var ref Ref
			if err := read(tx, taskKey(id, i), &ref); err != nil {
				return err
			}
			expected[ref.ID] = ref
		}
		for _, m := range report.Results {
			ref, ok := expected[m.NodeID]
			if !ok || m.ConfigHash != ref.Hash {
				return errors.New("report contains unassigned or duplicate node")
			}
			delete(expected, m.NodeID)
			if m.LatencyMs < 0 || m.LatencyMs > 300000 || len(m.Error) > 2048 || len(m.Skipped) > 80 {
				return errors.New("invalid measurement")
			}
			if m.Observation != nil {
				if len(m.Observation.Skipped) > 80 || m.Observation.Skipped != "" && m.Observation.Skipped != m.Skipped || len(m.Observation.Steps) > 32 || m.Observation.DurationMS < 0 || m.Observation.DurationMS > 3600000 {
					return errors.New("invalid probe observation")
				}
				for _, step := range m.Observation.Steps {
					if len(step.Stage) > 32 || len(step.State) > 32 || len(step.Target) > 2048 || len(step.Error) > 2048 || step.DurationMS < 0 || step.DurationMS > 3600000 || step.TimeoutMS < 0 || step.TimeoutMS > 3600000 {
						return errors.New("invalid probe observation step")
					}
				}
			}
			if len(m.Scenarios) > len(r.Parameters.Scenarios) {
				return errors.New("too many scenario results")
			}
			seenScenarios := map[string]bool{}
			for i := range m.Scenarios {
				result := &m.Scenarios[i]
				if !slices.Contains(r.Parameters.Scenarios, result.Template) || seenScenarios[result.Template.Name] || len(result.Error) > 1024 || result.DurationMS < 0 || result.DurationMS > 30000 || result.StatusCode < 0 || result.StatusCode > 599 {
					return errors.New("invalid scenario result")
				}
				seenScenarios[result.Template.Name] = true
				if !slices.Contains([]string{"", model.AnonymityUnknown, model.AnonymityElite, model.AnonymityAnonymous, model.AnonymityTransparent}, result.Anonymity) {
					return errors.New("invalid scenario anonymity")
				}
				if !slices.Contains([]string{"network_error", "reachable", "success", "auth_required", "access_denied", "rate_limited", "region_restricted", "response_mismatch", "http_error", "redirect", "unknown"}, result.State) {
					return errors.New("invalid scenario state")
				}
				result.CheckedAt = r.LeaseStartedAt
				if result.CheckedAt.IsZero() {
					result.CheckedAt = now
				}
				result.ExpiresAt = result.CheckedAt.Add(time.Duration(result.Template.TTLSeconds) * time.Second)
			}
			if m.EgressIP != "" {
				if _, err := netip.ParseAddr(m.EgressIP); err != nil {
					return errors.New("invalid proxy exit IP")
				}
			}
			checkedAt := r.LeaseStartedAt
			if checkedAt.IsZero() {
				checkedAt = now
			}
			result := Result{Measurement: m, AgentID: id, RunID: r.Run.ID, SourceIP: r.SourceIP, CheckedAt: checkedAt, ExpiresAt: checkedAt.Add(max(ResultTTL, 2*time.Duration(a.Agent.IntervalS)*time.Second)), Parameters: r.Parameters}
			p, ok := current[m.NodeID]
			if ok && (!a.Agent.Scope.allows(p) || !r.Scope.allows(p)) {
				r.Run.Skipped++
				continue
			}
			if !ok || !eligibleAt(p, s.Now()) || model.ConfigHashOf(p) != ref.Hash {
				result.Skipped = "changed"
			}
			if result.Skipped != "" {
				result.State = "skipped"
				result.Alive = false
				r.Run.Skipped++
			} else if m.Alive {
				result.State = "healthy"
				r.Run.Healthy++
			} else {
				result.State = "unavailable"
				r.Run.Unhealthy++
			}
			if err := put(tx, "result/"+id+"/"+m.NodeID, result); err != nil {
				return err
			}
		}
		r.Run.Done += r.Count
		r.Count = 0
		r.LeaseUntil = time.Time{}
		if r.Run.Done == r.Run.Total {
			r.Run.State = "complete"
			r.Run.FinishedAt = s.Now()
		}
		return put(tx, "run/"+id, r)
	})
}

func (s *Service) Results(ctx context.Context, id string) ([]Result, error) {
	return s.QueryResults(ctx, id, ResultQuery{})
}

func (s *Service) QueryResults(ctx context.Context, id string, q ResultQuery) ([]Result, error) {
	var a identity
	results := map[string]Result{}
	err := s.Store.ProbeTransaction(ctx, false, func(tx store.ProbeTx) error {
		if err := read(tx, "agent/"+id, &a); err != nil {
			return err
		}
		consume := func(_ string, raw []byte) error {
			r, err := decodeResult(raw, q.Summary)
			if err != nil {
				return err
			}
			results[r.NodeID] = r
			return nil
		}
		if q.NodeID != "" {
			raw, err := tx.Get("result/" + id + "/" + q.NodeID)
			if errors.Is(err, store.ErrNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			return consume(q.NodeID, raw)
		}
		return store.WalkProbes(ctx, tx, "result/"+id+"/", consume)
	})
	if err != nil {
		return nil, err
	}
	nodes, err := s.resultNodes(ctx, q.NodeID)
	if err != nil {
		return nil, err
	}
	out := make([]Result, 0, len(nodes))
	for _, p := range nodes {
		r, found := results[p.ID]
		if !a.Agent.Scope.allows(p) {
			continue
		}
		if !found {
			if !eligibleAt(p, s.Now()) {
				continue
			}
			r = Result{Measurement: Measurement{NodeID: p.ID, ConfigHash: model.ConfigHashOf(p)}, AgentID: id, State: "pending"}
		}
		out = append(out, s.presentResult(r, p, a.Agent))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NodeID < out[j].NodeID })
	return out, nil
}
