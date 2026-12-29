// Package session owns EBCache's media playback sessions: cache windows,
// forward prefetch scheduling, seek/generation handling and resource limits.
package session

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"sync"
	"time"

	"ebcache/internal/cache"
	"ebcache/internal/config"
	"ebcache/internal/prefetch"
	"ebcache/internal/stats"
)

// Manager owns all playback sessions and global cache accounting.
type Manager struct {
	cfg   *config.Config
	src   *prefetch.Source
	meter *stats.Meter

	mu               sync.Mutex
	sessions         map[string]*Session
	closed           bool
	lastErr          string
	lastUnusedReason string
	lastUnusedAt     time.Time
	probeAuth        bool
	probeGone        bool

	stopCh chan struct{}
	wg     sync.WaitGroup
}

func NewManager(cfg *config.Config, src *prefetch.Source) *Manager {
	m := &Manager{
		cfg:      cfg,
		src:      src,
		meter:    stats.NewMeter(),
		sessions: make(map[string]*Session),
		stopCh:   make(chan struct{}),
	}
	if cfg.Cache.Mode == config.ModeHybrid {
		cache.CleanupTempDir(cfg.Cache.TempDir)
	}
	m.wg.Add(1)
	go m.loop()
	return m
}

func (m *Manager) loop() {
	defer m.wg.Done()
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-m.stopCh:
			return
		case now := <-t.C:
			m.meter.Sample()
			m.cleanupOnce(now)
		}
	}
}

func (m *Manager) Config() *config.Config   { return m.cfg }
func (m *Manager) Source() *prefetch.Source { return m.src }
func (m *Manager) Meter() *stats.Meter      { return m.meter }

// Lock order is always Manager.mu -> Session.mu -> cache.Window internals.
// Session code never calls Manager methods while holding Session.mu.

func (m *Manager) noteError(msg string) {
	m.mu.Lock()
	if msg != "" {
		m.lastErr = msg
	}
	m.mu.Unlock()
}

func (m *Manager) clearError() {
	m.mu.Lock()
	m.lastErr = ""
	m.mu.Unlock()
}

// NoteUnused records why a media request was transparently passed through
// instead of using the cache, for display on the status page.
func (m *Manager) NoteUnused(reason string) {
	if reason == "" {
		return
	}
	m.mu.Lock()
	m.lastUnusedReason = reason
	m.lastUnusedAt = time.Now()
	m.mu.Unlock()
}

// NoteProbeFailure records a transparently passed media probe failure and any
// permanent-class upstream status it carried.
func (m *Manager) NoteProbeFailure(reason string, auth, gone bool) {
	m.mu.Lock()
	if reason != "" {
		m.lastUnusedReason = reason
		m.lastUnusedAt = time.Now()
	}
	m.probeAuth = auth
	m.probeGone = gone
	m.mu.Unlock()
}

func (m *Manager) cleanupOnce(now time.Time) {
	var toClose []*Session
	m.mu.Lock()
	for k, s := range m.sessions {
		s.mu.Lock()
		remove := false
		if s.closed || s.invalid {
			remove = true
		} else if !s.stoppedAt.IsZero() && now.Sub(s.stoppedAt) >= m.cfg.StopGrace() {
			remove = true
		} else if now.Sub(s.lastAccess) >= m.cfg.IdleTimeout() {
			remove = true
		}
		s.mu.Unlock()
		if remove {
			delete(m.sessions, k)
			toClose = append(toClose, s)
		}
	}
	m.mu.Unlock()
	for _, s := range toClose {
		s.Close()
	}
}

// Get returns the live session for key, if any.
func (m *Manager) Get(key string) *Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[key]
}

// RemoveIfSame removes s from the map when it is still the session for key.
func (m *Manager) RemoveIfSame(key string, s *Session) {
	m.mu.Lock()
	if m.sessions[key] == s {
		delete(m.sessions, key)
	}
	m.mu.Unlock()
	s.Close()
}

// removeAsync is used on paths where the caller cannot block on Close.
func (m *Manager) removeAsync(key string, s *Session) {
	removed := false
	m.mu.Lock()
	if m.sessions[key] == s {
		delete(m.sessions, key)
		removed = true
	}
	m.mu.Unlock()
	if removed {
		go s.Close()
	}
}

func newSessionID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return hex.EncodeToString([]byte(time.Now().Format("150405.000")))
	}
	return hex.EncodeToString(b[:])
}

// Create registers a session for a validated media entity and starts its
// initial forward prefetch. If the session already exists it is returned.
// Creation is serialized under m.mu so concurrent requests cannot exceed
// MaxSessions or start duplicate prefetchers for the same key.
func (m *Manager) Create(key string, info prefetch.MediaInfo, headers http.Header, reqPath, rawQuery string, start int64) (*Session, error) {
	if start < 0 || start >= info.Total {
		return nil, errors.New("session: invalid start offset")
	}
	var evicted []*Session
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, errors.New("session: manager closed")
	}
	if ex := m.sessions[key]; ex != nil {
		m.mu.Unlock()
		return ex, nil
	}
	maxS := m.cfg.Session.MaxSessions
	if maxS < 1 {
		maxS = 1
	}
	for len(m.sessions) >= maxS {
		var oldestKey string
		var oldest *Session
		var oldestAt time.Time
		for k, s := range m.sessions {
			s.mu.Lock()
			at := s.lastAccess
			s.mu.Unlock()
			if oldest == nil || at.Before(oldestAt) {
				oldest, oldestKey, oldestAt = s, k, at
			}
		}
		if oldest == nil {
			break
		}
		delete(m.sessions, oldestKey)
		// Stop its prefetch immediately, but perform the blocking Close after
		// unlocking m.mu to preserve a single lock order.
		oldest.cancelPrefetch()
		evicted = append(evicted, oldest)
	}

	capacity := m.cfg.CapacityBytes() / int64(maxS)
	if capacity < m.cfg.BlockBytes()*4 {
		capacity = m.cfg.BlockBytes() * 4
	}
	back := m.cfg.BackwardBytes()
	if back >= capacity/2 {
		back = capacity / 4
	}
	block := m.cfg.BlockBytes()
	forwardCap := capacity - back - 2*block
	if forwardCap < block*2 {
		forwardCap = block * 2
	}
	high := int64(float64(forwardCap) * m.cfg.Prefetch.HighWatermark)
	if high < block {
		high = block
	}
	if high > forwardCap {
		high = forwardCap
	}
	low := int64(float64(forwardCap) * m.cfg.Prefetch.LowWatermark)
	if low >= high {
		low = high * 3 / 4
	}
	if low < 0 {
		low = 0
	}
	chunk := m.cfg.ChunkBytes()
	probe := m.cfg.SmallProbeBytes()

	hdrCopy := cloneHeader(headers)

	now := time.Now()
	s := &Session{
		id:            newSessionID(),
		key:           key,
		mgr:           m,
		cfg:           m.cfg,
		src:           m.src,
		info:          info,
		headers:       hdrCopy,
		path:          reqPath,
		rawQuery:      rawQuery,
		total:         info.Total,
		capacity:      capacity,
		backBytes:     back,
		blockSize:     block,
		forwardCap:    forwardCap,
		highBytes:     high,
		lowBytes:      low,
		chunkBytes:    chunk,
		probeBytes:    probe,
		pauseTimeout:  m.cfg.PauseTimeout(),
		noDataTimeout: m.cfg.NoDataTimeout(),
		wake:          make(chan struct{}),
		lastAccess:    now,
		lastProgress:  now,
	}
	s.mu.Lock()
	_, err := s.resetLocked(start)
	s.mu.Unlock()
	if err != nil {
		msg := prefetch.SafeError(err)
		m.mu.Unlock()
		s.Close()
		m.noteError(msg)
		return nil, err
	}
	m.sessions[key] = s
	m.lastUnusedReason = ""
	m.lastUnusedAt = time.Time{}
	m.probeAuth = false
	m.probeGone = false
	m.mu.Unlock()

	for _, old := range evicted {
		old.Close()
	}
	return s, nil
}

// NotifyStop cancels prefetch for all sessions after Emby's explicit playback
// stop event. Cache windows are released after stop_grace_sec unless a new
// playback needs the slot first.
func (m *Manager) NotifyStop() {
	m.mu.Lock()
	list := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.Unlock()
	for _, s := range list {
		s.markStopped()
	}
}

// Close stops all prefetch tasks and releases every cache window.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	list := make([]*Session, 0, len(m.sessions))
	for k, s := range m.sessions {
		list = append(list, s)
		delete(m.sessions, k)
	}
	close(m.stopCh)
	m.mu.Unlock()
	for _, s := range list {
		s.Close()
	}
	m.wg.Wait()
}

type sessionStatusSnapshot struct {
	active          bool
	used            int64
	fwd             int64
	connected       bool
	prefetchRunning bool
	degraded        bool
	authAbnormal    bool
	mediaInvalid    bool
	mainActive      bool
	lastErr         string
	lastAccess      time.Time
	highBytes       int64
	lowBytes        int64
	blockSize       int64
	total           int64
	fetchOffset     int64
}

// Status builds the lightweight status snapshot for the local UI.
func (m *Manager) Status() stats.Snapshot {
	m.mu.Lock()
	sessions := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		sessions = append(sessions, s)
	}
	closed := m.closed
	mLastErr := m.lastErr
	unusedReason := m.lastUnusedReason
	unusedAt := m.lastUnusedAt
	probeAuth := m.probeAuth
	probeGone := m.probeGone
	m.mu.Unlock()

	snap := stats.Snapshot{
		ServiceRunning:     !closed,
		CacheCapacityBytes: m.cfg.CapacityBytes(),
	}
	var primary *sessionStatusSnapshot
	var primaryAccess time.Time
	anyAuth := false
	anyGone := false
	anyReconnect := false
	for _, s := range sessions {
		s.mu.Lock()
		st := sessionStatusSnapshot{
			active:          !s.closed && !s.invalid,
			connected:       s.prefetchRunning && s.upstreamConnected,
			prefetchRunning: s.prefetchRunning,
			degraded:        s.degraded,
			authAbnormal:    s.authAbnormal,
			mediaInvalid:    s.mediaInvalid,
			mainActive:      s.mainActive,
			lastErr:         s.lastErr,
			lastAccess:      s.lastAccess,
			highBytes:       s.highBytes,
			lowBytes:        s.lowBytes,
			blockSize:       s.blockSize,
			total:           s.total,
			fetchOffset:     s.fetchOffset,
		}
		fwd := s.fetchOffset - s.readOffset
		if fwd < 0 {
			fwd = 0
		}
		st.fwd = fwd
		if s.win != nil {
			st.used = s.win.UsedBytes()
		}
		s.mu.Unlock()
		if !st.active {
			continue
		}
		snap.ActiveSessions++
		snap.CacheUsedBytes += st.used
		if st.fwd > snap.ContiguousForwardBytes {
			snap.ContiguousForwardBytes = st.fwd
		}
		if st.connected {
			snap.UpstreamConnected = true
		}
		if st.lastErr != "" && snap.LastError == "" {
			snap.LastError = st.lastErr
		}
		if st.authAbnormal {
			anyAuth = true
		}
		if st.mediaInvalid {
			anyGone = true
		}
		if st.prefetchRunning && !st.connected && st.lastErr != "" && !st.degraded {
			anyReconnect = true
		}
		if primary == nil || st.lastAccess.After(primaryAccess) {
			cp := st
			primary = &cp
			primaryAccess = st.lastAccess
		}
	}
	if snap.LastError == "" {
		snap.LastError = mLastErr
	}
	snap.AuthAbnormal = anyAuth || probeAuth
	snap.MediaAddressInvalid = anyGone || probeGone
	snap.UpstreamReconnecting = anyReconnect

	now := time.Now()
	switch {
	case closed || !snap.ServiceRunning:
		snap.CacheState = stats.CacheStateServiceStopped
	case snap.ActiveSessions == 0:
		if unusedReason != "" && now.Sub(unusedAt) <= m.cfg.IdleTimeout() {
			snap.CacheState = stats.CacheStateNotUsingCache
			snap.CacheStateReason = unusedReason
		} else {
			snap.CacheState = stats.CacheStateWaitingPlayback
		}
	default:
		p := primary
		snap.MainPlaybackActive = p.mainActive
		if p == nil {
			snap.CacheState = stats.CacheStateWaitingPlayback
			break
		}
		switch {
		case p.degraded:
			if p.fwd > 0 {
				snap.CacheState = stats.CacheStateUpstreamErrorUseCache
				snap.CacheStateReason = p.lastErr
				snap.PlaybackUsingCache = true
			} else {
				snap.CacheState = stats.CacheStateNotUsingCache
				snap.CacheStateReason = p.lastErr
				snap.PlaybackUsingCache = false
			}
		case p.lastErr != "" && !p.connected:
			if p.fwd > 0 {
				snap.CacheState = stats.CacheStateUpstreamErrorUseCache
				snap.CacheStateReason = p.lastErr
				snap.PlaybackUsingCache = true
			} else if p.prefetchRunning {
				snap.CacheState = stats.CacheStateUpstreamReconnecting
				snap.CacheStateReason = p.lastErr
				snap.PlaybackUsingCache = false
			} else {
				snap.CacheState = stats.CacheStateUpstreamErrorUseCache
				snap.CacheStateReason = p.lastErr
				snap.PlaybackUsingCache = p.fwd > 0
			}
		case p.fwd >= p.highBytes*9/10 && p.highBytes > 0, p.fetchOffset >= p.total:
			snap.CacheState = stats.CacheStateSufficient
			snap.PlaybackUsingCache = true
		case p.connected || p.fwd > 0:
			if p.fwd < p.blockSize*2 {
				snap.CacheState = stats.CacheStateBuilding
			} else {
				snap.CacheState = stats.CacheStateAccelerating
			}
			snap.PlaybackUsingCache = true
		default:
			if p.prefetchRunning {
				snap.CacheState = stats.CacheStateBuilding
			} else {
				snap.CacheState = stats.CacheStateNotUsingCache
				snap.CacheStateReason = "当前播放未使用缓存"
			}
		}
	}
	if snap.CacheStateReason == "" && snap.CacheState == stats.CacheStateNotUsingCache {
		snap.CacheStateReason = unusedReason
	}

	up, down := m.meter.Rates()
	snap.UpstreamMbps = round2(up)
	snap.DownstreamMbps = round2(down)
	snap.CacheHitBytes = m.meter.CacheHitBytes()
	snap.DiscardedBytes = m.meter.DiscardedBytes()
	snap.ReconnectCount = m.meter.ReconnectCount()
	// Bitrate/duration are not reliably known from byte-range transport alone;
	// keep null instead of inventing a protection-time estimate.
	snap.EstimatedBitrateMbps = nil
	snap.EstimatedProtectionSeconds = nil
	return snap
}

// CacheFeedback is the lightweight read-only feedback payload consumed by
// EmbyBond's adaptive scheduler. It never carries URLs, tokens or headers.
type CacheFeedback struct {
	SessionID                 string   `json:"session_id"`
	MediaSessionID            string   `json:"media_session_id"`
	ContiguousForwardBytes    int64    `json:"contiguous_forward_bytes"`
	CacheCapacityBytes        int64    `json:"cache_capacity_bytes"`
	ForwardHighWatermarkBytes int64    `json:"forward_high_watermark_bytes"`
	ForwardLowWatermarkBytes  int64    `json:"forward_low_watermark_bytes"`
	StarvationCount           int64    `json:"starvation_count"`
	ReconnectCount            int64    `json:"reconnect_count"`
	EstimatedBitrateMbps      *float64 `json:"estimated_bitrate_mbps"`
	PlaybackActive            bool     `json:"playback_active"`
	CacheState                string   `json:"cache_state,omitempty"`
	UpdatedAt                 int64    `json:"updated_at"`
}

// Feedback returns the current primary media session's cache watermark. The
// scheduler in EmbyBond owns all bandwidth decisions; EBCache only reports
// measured cache occupancy and playback activity.
func (m *Manager) Feedback() CacheFeedback {
	fb := CacheFeedback{CacheCapacityBytes: m.cfg.CapacityBytes(), UpdatedAt: time.Now().UnixMilli()}
	snap := m.Status()
	fb.CacheState = snap.CacheState
	m.mu.Lock()
	sessions := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		sessions = append(sessions, s)
	}
	m.mu.Unlock()
	var primary *Session
	var primaryAt time.Time
	for _, s := range sessions {
		s.mu.Lock()
		active := !s.closed && !s.invalid && s.stoppedAt.IsZero()
		at := s.lastAccess
		s.mu.Unlock()
		if !active {
			continue
		}
		if primary == nil || at.After(primaryAt) {
			primary = s
			primaryAt = at
		}
	}
	if primary == nil {
		return fb
	}
	primary.mu.Lock()
	fwd := primary.fetchOffset - primary.readOffset
	if fwd < 0 {
		fwd = 0
	}
	fb.SessionID = primary.id
	fb.MediaSessionID = primary.info.MediaSessionID
	fb.ContiguousForwardBytes = fwd
	fb.ForwardHighWatermarkBytes = primary.highBytes
	fb.ForwardLowWatermarkBytes = primary.lowBytes
	if primary.capacity > 0 {
		fb.CacheCapacityBytes = primary.capacity
	}
	fb.StarvationCount = primary.starvations.Load()
	fb.ReconnectCount = primary.reconnects.Load()
	fb.PlaybackActive = primary.mainActive && primary.stoppedAt.IsZero() && !primary.closed && !primary.invalid
	primary.mu.Unlock()
	return fb
}

func round2(v float64) float64 {
	return float64(int64(v*100+0.5)) / 100
}
