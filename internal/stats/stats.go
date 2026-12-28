// Package stats holds lightweight, lock-minimal metrics for EBCache's local
// status interface.
package stats

import (
	"sync"
	"sync/atomic"
)

// Cache state values reported to the local UI.
const (
	CacheStateServiceStopped        = "service_stopped"
	CacheStateWaitingPlayback       = "waiting_playback"
	CacheStateBuilding              = "building"
	CacheStateAccelerating          = "accelerating"
	CacheStateSufficient            = "sufficient"
	CacheStateUpstreamErrorUseCache = "upstream_error_using_cache"
	CacheStateUpstreamReconnecting  = "upstream_reconnecting"
	CacheStateNotUsingCache         = "not_using_cache"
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
