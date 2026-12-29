// Package stats holds lightweight, lock-minimal metrics for EBCache's local
// status interface.
package stats

import (
	"sync"
	"sync/atomic"
)

// Cache state values reported to the local UI and protocol v1 feedback.
const (
	CacheStateServiceStopped        = "service_stopped"
	CacheStateWaitingPlayback       = "waiting_playback"
	CacheStateBuilding              = "building"
	CacheStateAccelerating          = "accelerating"
	CacheStateSufficient            = "sufficient"
	CacheStateUpstreamErrorUseCache = "upstream_error_using_cache"
	CacheStateUpstreamReconnecting  = "upstream_reconnecting"
	CacheStateNotUsingCache         = "not_using_cache"

	// v0.4.0 cache states. These are deliberately distinct from the legacy
	// aggregate states so feedback consumers can tell "no data yet" apart from
	// "upstream reconnecting" and real downstream starvation.
	CacheStateNormalPrefetch   = "normal_prefetch"
	CacheStateCacheSufficient  = "cache_sufficient"
	CacheStateWaitingUpstream  = "waiting_upstream"
	CacheStateDownstreamPaused = "downstream_paused"
	CacheStateCacheStarving    = "cache_starving"
	CacheStatePlaybackEnded    = "playback_ended"
)

// Snapshot is the JSON shape consumed by the local Android TV UI or CLI.
// estimatedBitrateMbps and estimatedProtectionSeconds are pointers because the
// media bitrate is unknown unless it can be derived honestly; unknown is
// reported as null rather than fabricated.
type Snapshot struct {
	ServiceRunning             bool     `json:"serviceRunning"`
	UpstreamConnected          bool     `json:"upstreamConnected"`
	ActiveSessions             int      `json:"activeSessions"`
	CacheCapacityBytes         int64    `json:"cacheCapacityBytes"`
	CacheUsedBytes             int64    `json:"cacheUsedBytes"`
	ContiguousForwardBytes     int64    `json:"contiguousForwardBytes"`
	UpstreamMbps               float64  `json:"upstreamMbps"`
	DownstreamMbps             float64  `json:"downstreamMbps"`
	EstimatedBitrateMbps       *float64 `json:"estimatedBitrateMbps"`
	EstimatedProtectionSeconds *float64 `json:"estimatedProtectionSeconds"`
	CacheHitBytes              int64    `json:"cacheHitBytes"`
	DiscardedBytes             int64    `json:"discardedBytes"`
	ReconnectCount             int64    `json:"reconnectCount"`
	LastError                  string   `json:"lastError"`
	// v0.3.0 cache effectiveness state for the status page.
	CacheState           string `json:"cacheState"`
	CacheStateReason     string `json:"cacheStateReason,omitempty"`
	PlaybackUsingCache   bool   `json:"playbackUsingCache"`
	MainPlaybackActive   bool   `json:"mainPlaybackActive"`
	UpstreamReconnecting bool   `json:"upstreamReconnecting"`
	AuthAbnormal         bool   `json:"authAbnormal"`
	MediaAddressInvalid  bool   `json:"mediaAddressInvalid"`

	// v0.4.0 global fixed-capacity pool accounting. Each quantity is kept
	// separate and must not be presented as another one:
	//   - cacheCapacityBytes:     configured global shared cache budget;
	//   - cacheUsedBytes:         valid bytes retained in live blocks;
	//   - cacheReservedBytes:     window capacities reserved across sessions;
	//   - contiguousForwardBytes: bytes ahead of the current read position;
	//   - tempFileLogicalBytes:   logical size of active temp files;
	//   - hotCacheBytes:          bytes held in the in-memory hot cache;
	//   - tempDirUsedBytes:       all ebcache-*.dat files including residuals;
	//   - tempBudgetBytes:        global temp-file budget (0 = not hybrid);
	//   - tempResidualBytes:      tempDirUsedBytes minus active temp files.
	CacheReservedBytes   int64 `json:"cacheReservedBytes"`
	TempFileLogicalBytes int64 `json:"tempFileLogicalBytes"`
	HotCacheBytes        int64 `json:"hotCacheBytes"`
	TempDirUsedBytes     int64 `json:"tempDirUsedBytes"`
	TempBudgetBytes      int64 `json:"tempBudgetBytes"`
	TempResidualBytes    int64 `json:"tempResidualBytes"`

	// v0.4.0 starvation and session diagnostics.
	StarvationCount      int64 `json:"starvationCount"`
	StarvationDurationMs int64 `json:"starvationDurationMs"`

	// v0.4.0 optional EmbyBond co-scheduling state (never carries tokens).
	FeedbackEnabled       bool   `json:"feedbackEnabled"`
	FeedbackState         string `json:"feedbackState"`
	FeedbackLastError     string `json:"feedbackLastError,omitempty"`
	FeedbackLastSuccessAt int64  `json:"feedbackLastSuccessAt,omitempty"`
	FeedbackDeviceID      string `json:"feedbackDeviceId,omitempty"`
	FeedbackEndpoint      string `json:"feedbackEndpoint,omitempty"`

	// v0.4.0 session/path details for the Android diagnostics page.
	SessionID      string   `json:"sessionId,omitempty"`
	MediaSessionID string   `json:"mediaSessionId,omitempty"`
	TempDir        string   `json:"tempDir,omitempty"`
	RecentLogs     []string `json:"recentLogs,omitempty"`
}

// Meter tracks cumulative byte counters and a 1-second rate sample.
type Meter struct {
	upBytes    atomic.Int64
	downBytes  atomic.Int64
	cacheHit   atomic.Int64
	discarded  atomic.Int64
	reconnects atomic.Int64

	mu       sync.Mutex
	prevUp   int64
	prevDown int64
	upMbps   float64
	downMbps float64
}

func NewMeter() *Meter { return &Meter{} }

func (m *Meter) AddUpstream(n int64) {
	if n > 0 {
		m.upBytes.Add(n)
	}
}
func (m *Meter) AddDownstream(n int64) {
	if n > 0 {
		m.downBytes.Add(n)
	}
}
func (m *Meter) AddCacheHit(n int64) {
	if n > 0 {
		m.cacheHit.Add(n)
	}
}
func (m *Meter) AddDiscarded(n int64) {
	if n > 0 {
		m.discarded.Add(n)
	}
}
func (m *Meter) AddReconnect() { m.reconnects.Add(1) }

func (m *Meter) UpstreamBytes() int64   { return m.upBytes.Load() }
func (m *Meter) DownstreamBytes() int64 { return m.downBytes.Load() }
func (m *Meter) CacheHitBytes() int64   { return m.cacheHit.Load() }
func (m *Meter) DiscardedBytes() int64  { return m.discarded.Load() }
func (m *Meter) ReconnectCount() int64  { return m.reconnects.Load() }

// Sample computes transfer rates over the elapsed interval. Call it once per
// second from the manager ticker.
func (m *Meter) Sample() {
	up := m.upBytes.Load()
	down := m.downBytes.Load()
	m.mu.Lock()
	du := up - m.prevUp
	dd := down - m.prevDown
	if du < 0 {
		du = 0
	}
	if dd < 0 {
		dd = 0
	}
	m.prevUp, m.prevDown = up, down
	m.upMbps = float64(du) * 8 / 1e6
	m.downMbps = float64(dd) * 8 / 1e6
	m.mu.Unlock()
}

func (m *Meter) Rates() (upMbps, downMbps float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.upMbps, m.downMbps
}
