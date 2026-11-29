package api

import (
	"github.com/Stargazing-Studio/Astroxy/internal/geo"
	"github.com/Stargazing-Studio/Astroxy/internal/metrics"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/Stargazing-Studio/Astroxy/internal/sub"
	"time"
)

// nodeDTO is the JSON shape for a proxy node (API_CONTRACT.md §3). Field names
// are camelCase and match the contract exactly. Nullable timestamps use
// omitempty + pointer helpers.
type nodeDTO struct {
	AllowedClientIDs []string                `json:"allowedClientIds,omitempty"`
	Pinned           bool                    `json:"pinned"`
	Retained         bool                    `json:"retained"`
	Asset            model.AssetMetadata     `json:"asset"`
	RelayPath        []string                `json:"relayPath,omitempty"`
	Discoveries      []model.SourceDiscovery `json:"discoveries,omitempty"`
	Scenarios        []model.ScenarioResult  `json:"scenarios,omitempty"`
	Stability        model.StabilitySummary  `json:"stability"`
	HealthView       string                  `json:"healthView,omitempty"`
	Capabilities     nodeCapabilities        `json:"capabilities"`
	StatusReason     string                  `json:"statusReason"`
	RecentForward    *metrics.RecentOutcomes `json:"recentForward,omitempty"`
	Observation      *model.ProbeObservation `json:"observation,omitempty"`
	LastCheck        *string                 `json:"lastCheck"`
	HealthExpiresAt  *string                 `json:"healthExpiresAt"`
	EgressIP         string                  `json:"egressIP"`

	Enabled             bool    `json:"enabled"`
	ID                  string  `json:"id"`
	Name                string  `json:"name"`
	Protocol            string  `json:"protocol"`
	Host                string  `json:"host"`
	Port                int     `json:"port"`
	Region              string  `json:"region"`
	Country             string  `json:"country"`
	CountryCode         string  `json:"countryCode"`
	Status              string  `json:"status"`
	Latency             int     `json:"latency"`
	ActiveConns         int     `json:"activeConnections"`
	SuccessCount        int     `json:"successCount"`
	FailureCount        int     `json:"failureCount"`
	ForwardSuccessCount int     `json:"forwardSuccessCount"`
	ForwardFailureCount int     `json:"forwardFailureCount"`
	Source              string  `json:"source"`
	SourceID            string  `json:"sourceId"`
	LatestError         *string `json:"latestError"`
	UploadTotal         uint64  `json:"uploadTotal"`
	DownloadTotal       uint64  `json:"downloadTotal"`
	LastSuccessAt       *string `json:"lastSuccessAt"`
	LastFailureAt       *string `json:"lastFailureAt"`
	CreatedAt           string  `json:"createdAt"`
	SpeedTier           string  `json:"speedTier"`
	Anonymity           string  `json:"anonymity"`
	IPQualityScore      int     `json:"ipQualityScore"`
	IPQualityType       string  `json:"ipQualityType"`
	IPQualityStatus     string  `json:"ipQualityStatus"`
	ASN                 int     `json:"asn"`
	ASOrg               string  `json:"asOrg"`
	Raw                 string  `json:"raw"`
	// URI is the canonical v2ray share-link for this node (ss://, vmess://,
	// trojan://, vless://, …), built server-side from the stored model.Proxy
	// credentials + transport by internal/sub.URI. It is empty for schemes
	// that have no share-link form. The frontend "copy URI" control copies this
	// verbatim instead of reconstructing a broken scheme://host:port, which
	// dropped credentials and transport for ss/vmess/trojan and so never
	// imported back into a v2ray client.
	URI string `json:"uri"`
}

// toNodeDTO converts a model.Proxy to the contract DTO. Protocol is the
// upper-cased scheme (HTTP/HTTPS/SOCKS5/SS/VMess/Trojan).
func toNodeDTO(p model.Proxy) nodeDTO {
	uri, _ := sub.URI(p)
	path := make([]string, 0, len(p.Relays))
	for _, hop := range p.Relays {
		path = append(path, hop.Name)
	}
	return nodeDTO{
		AllowedClientIDs: append([]string(nil), p.AllowedClientIDs...),
		Pinned:           p.Pinned, Retained: p.Retained, Asset: p.Asset,
		RelayPath:    path,
		Scenarios:    p.Scenarios,
		Stability:    p.Stability.Summary(time.Now()),
		Capabilities: capabilitiesOf(p),
		LastCheck:    ptrTime(p.LastCheck), HealthExpiresAt: ptrTime(p.HealthExpiresAt), EgressIP: p.EgressIP,
		Enabled:         p.Enabled,
		StatusReason:    nodeStatusReason(p),
		ID:              p.ID,
		Name:            p.DisplayName(),
		Protocol:        protocolLabel(p.Scheme),
		Host:            p.Host,
		Port:            p.Port,
		Region:          regionOr(p),
		Country:         p.CountryName,
		CountryCode:     p.Country,
		Status:          string(p.CurrentStatus()),
		Latency:         p.LatencyMs,
		ActiveConns:     p.ActiveConnections,
		SuccessCount:    p.SuccessCount,
		FailureCount:    p.FailureCount,
		Source:          p.Source,
		SourceID:        p.SourceID,
		Discoveries:     p.DiscoverySources(),
		LatestError:     strPtrOrEmpty(p.LatestCheckError()),
		UploadTotal:     p.UploadTotal,
		DownloadTotal:   p.DownloadTotal,
		LastSuccessAt:   ptrTime(p.LastSuccessAt),
		LastFailureAt:   ptrTime(p.LastFailureAt),
		CreatedAt:       formatTime(p.CreatedAt),
		SpeedTier:       model.SpeedTier(p.LatencyMs),
		Anonymity:       p.AnonymityOrUnknown(),
		IPQualityScore:  p.IPQualityScore,
		IPQualityType:   p.IPQualityType,
		IPQualityStatus: p.IPQualityStatus,
		ASN:             p.ASN,
		ASOrg:           p.ASOrg,
		Raw:             p.Raw,
		URI:             uri,
	}
}

// nodeDTOWithMetrics builds a nodeDTO and overlays the real forward
// (entry-listener) success/failure counts from the metrics store when present.
// SuccessCount/FailureCount on the model are probe-survival counters (incremented
// only by the checker/scheduler probe path); the entry listener's forward outcomes
// live exclusively in the metrics store and never touch the persisted model, so
// without this overlay the API could only report probe survival, not real forward
// success. m may be nil — in that case the forward fields stay 0.
func nodeDTOWithMetrics(p model.Proxy, m *metrics.Metrics) nodeDTO {
	d := toNodeDTO(p)
	if m == nil {
		return d
	}
	snap := m.Snapshot(p.ID)
	d.ForwardSuccessCount = int(snap.SuccessCount)
	d.ForwardFailureCount = int(snap.FailureCount)
	d.ActiveConns = int(snap.Active)
	d.UploadTotal += snap.Upload
	d.DownloadTotal += snap.Download
	return d
}

// protocolLabel returns the contract protocol label (upper-case scheme).
func protocolLabel(scheme string) string {
	switch scheme {
	case model.SchemeHTTP:
		return "HTTP"
	case model.SchemeHTTPS:
		return "HTTPS"
	case model.SchemeSocks5:
		return "SOCKS5"
	case model.SchemeSocks4:
		return "SOCKS4"
	case model.SchemeSS:
		return "SS"
	case model.SchemeVMess:
		return "VMess"
	case model.SchemeTrojan:
		return "Trojan"
	case model.SchemeVLESS:
		return "VLESS"
	case model.SchemeTUIC:
		return "TUIC"
	case model.SchemeHysteria2:
		return "Hysteria2"
	case model.SchemeAnyTLS:
		return "AnyTLS"
	}
	return scheme
}

// regionOr returns the proxy's stored region, deriving from the country code
// when unset.
func regionOr(p model.Proxy) string {
	if p.Region != "" {
		return p.Region
	}
	return geo.RegionOf(p.Country)
}

// strPtrOrEmpty returns a pointer to s when non-empty, nil otherwise.
func strPtrOrEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// sourceDTO is the JSON shape for a source (API_CONTRACT.md §4).
type sourceDTO struct {
	Asset             model.AssetMetadata `json:"asset"`
	ExtractRegex      string              `json:"extractRegex"`
	LastYield         store.SourceYield   `json:"lastYield"`
	AssociatedCount   int                 `json:"associatedCount"`
	ScoredCount       int                 `json:"scoredCount"`
	HighQualityCount  int                 `json:"highQualityCount"`
	ConsecutiveErrors int                 `json:"consecutiveErrors"`
	QualityUpdatedAt  *string             `json:"qualityUpdatedAt"`
	ID                string              `json:"id"`
	Name              string              `json:"name"`
	URL               string              `json:"url"`
	Type              string              `json:"type"`
	Format            string              `json:"format"`
	Scheme            string              `json:"scheme"`
	TimeoutS          int                 `json:"timeout_s"`
	Status            string              `json:"status"`
	Enabled           bool                `json:"enabled"`
	RefreshInterval   string              `json:"refreshInterval"`
	LastRefresh       *string             `json:"lastRefresh"`
	NextRefresh       *string             `json:"nextRefresh"`
	NodeCount         int                 `json:"nodeCount"`
	CheckedCount      int                 `json:"checkedCount"`
	HealthyCount      int                 `json:"healthyCount"`
	Quality           string              `json:"quality"`
	LastError         *string             `json:"lastError"`
}

// toSourceDTO converts a store.Source to its DTO, deriving the runtime status.
func toSourceDTO(s store.Source) sourceDTO {
	return sourceDTO{
		Asset:        s.Asset,
		ExtractRegex: s.ExtractRegex, LastYield: s.LastYield, AssociatedCount: s.AssociatedCount, ScoredCount: s.ScoredCount, HighQualityCount: s.HighQualityCount, ConsecutiveErrors: s.ConsecutiveErrors, QualityUpdatedAt: ptrTime(s.QualityUpdatedAt),
		ID:              s.ID,
		Name:            s.Name,
		URL:             s.URL,
		Type:            s.Type,
		Format:          s.Format,
		Scheme:          s.Scheme,
		TimeoutS:        s.TimeoutS,
		Status:          sourceStatus(s),
		Enabled:         s.Enabled,
		RefreshInterval: s.RefreshInterval,
		LastRefresh:     ptrTime(s.LastRefresh),
		NextRefresh:     ptrTime(s.NextRefresh),
		NodeCount:       s.NodeCount,
		CheckedCount:    s.CheckedCount,
		HealthyCount:    s.HealthyCount,
		Quality:         s.Quality,
		LastError:       strPtrOrEmpty(s.LastError),
	}
}

// sourceStatus derives the runtime status (active|disabled|error|refreshing).
// With no live-refresh tracking, refreshing collapses to active when enabled.
func sourceStatus(s store.Source) string {
	if !s.Enabled {
		return "disabled"
	}
	if s.LastError != "" {
		return "error"
	}
	return "active"
}

func nodeStatusReason(p model.Proxy) string {
	switch {
	case !p.Enabled || p.Status == model.StatusDisabled:
		return "disabled"
	case p.Status == model.StatusBlacklisted && p.AutoBlacklisted:
		return "quarantined"
	case p.Status == model.StatusBlacklisted:
		return "blacklisted"
	case p.CheckBlockReason() != "":
		return p.CheckBlockReason()
	case p.LastCheck.IsZero():
		return "not_tested"
	case !p.Alive:
		return "check_failed"
	case !p.HealthFresh(time.Now()):
		return "expired"
	default:
		return "healthy"
	}
}
