// Package session owns EBCache's media playback sessions: cache windows,
// forward prefetch scheduling, seek/generation handling, a global fixed-size
// cache budget and optional Cache Feedback Protocol v1 reporting.
package session

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"ebcache/internal/cache"
	"ebcache/internal/config"
	"ebcache/internal/feedback"
	"ebcache/internal/prefetch"
	"ebcache/internal/stats"
)

const (
	feedbackInitialInterval = time.Second
	feedbackUrgentMinGap    = 500 * time.Millisecond
	managerLogLimit         = 80
)

// Manager owns all playback sessions and global cache accounting.
type Manager struct {
	cfg   *config.Config
	src   *prefetch.Source
	meter *stats.Meter

	// createMu serializes cache-window creation and old-session release. It is
	// always acquired BEFORE m.mu and never held while waiting for anything
	// that needs m.mu. Releasing an evicted session (waiting for its prefetch
	// goroutine, in-flight disk I/O, closing and deleting its temp file) is done
	// under createMu but WITHOUT m.mu, so old temp files are fully deleted before
	// a new window is created.
	createMu      sync.Mutex
	tempBudget    int64
	maxSessions   int
	shareCapacity int64
	hotPerSession int64
	deviceID      string

	feedbackSender   *feedback.Sender
	feedbackWake     chan struct{}
	feedbackEndpoint string

	mu               sync.Mutex
	sessions         map[string]*Session
	closed           bool
	lastErr          string
	lastUnusedReason string
	lastUnusedAt     time.Time
	probeAuth        bool
	probeGone        bool
	feedbackSeq      map[string]uint64
	lastUrgentOffer  time.Time
	logs             []string

	stopCh chan struct{}
	wg     sync.WaitGroup
}

func NewManager(cfg *config.Config, src *prefetch.Source) *Manager {
	capTotal := cfg.CapacityBytes()
	block := cfg.BlockBytes()
	maxS := cfg.Session.MaxSessions
	if maxS < 1 {
		maxS = 1
	}
	// Never let per-session minimum shares stack beyond the global budget.
	minShare := block * 4
	if minShare < 1 {
		minShare = 1
	}
	maxByBudget := int(capTotal / minShare)
	if maxByBudget < 1 {
		maxByBudget = 1
	}
	if maxS > maxByBudget {
		maxS = maxByBudget
	}
	share := capTotal
	if maxS > 1 {
		share = (capTotal / int64(maxS) / block) * block
		if share < minShare {
			share = minShare
		}
	}
	hotPer := cfg.HotBytes() / int64(maxS)
	if block > 0 {
		hotPer = (hotPer / block) * block
	}
	if hotPer < 0 {
		hotPer = 0
	}

	m := &Manager{
		cfg:              cfg,
		src:              src,
		meter:            stats.NewMeter(),
		maxSessions:      maxS,
		shareCapacity:    share,
		hotPerSession:    hotPer,
		sessions:         make(map[string]*Session),
		feedbackSeq:      make(map[string]uint64),
		feedbackWake:     make(chan struct{}, 1),
		feedbackEndpoint: cfg.FeedbackEndpoint(),
		stopCh:           make(chan struct{}),
	}
	if cfg.Cache.Mode == config.ModeHybrid {
		cache.CleanupTempDir(cfg.Cache.TempDir)
		// Global temp-file budget covers all active windows plus one block of
		// slot-rounding slack per session. Residual files that could not be
		// deleted stay in TempDirUsage and count against this same budget.
		m.tempBudget = capTotal + block*int64(maxS)
	}

	// Device identity: random, persisted when feedback is enabled (or when a
	// caller supplied a device id/file). Never derived from hardware/accounts.
	if cfg.Feedback.DeviceID != "" || cfg.Feedback.DeviceIDFile != "" || cfg.Feedback.Enabled {
		id := cfg.Feedback.DeviceID
		if id == "" && cfg.Feedback.DeviceIDFile != "" {
			generated, err := feedback.LoadOrCreateDeviceID(cfg.Feedback.DeviceIDFile)
			id = generated
			if err != nil {
				m.logEvent("device id persistence failed; using random id for this run")
			}
		}
		if id == "" {
			id = feedback.RandomDeviceID()
		}
		m.deviceID = id
	}
	if cfg.Feedback.Enabled && m.feedbackEndpoint != "" {
		m.feedbackSender = feedback.NewSender(feedback.SenderOptions{
			Endpoint: m.feedbackEndpoint,
			Token:    cfg.Feedback.Token,
			DeviceID: m.deviceID,
		})
		m.logEvent("EmbyBond co-scheduling feedback enabled")
	}

	m.wg.Add(1)
	go m.loop()
	if m.feedbackSender != nil {
		m.wg.Add(1)
		go m.feedbackLoop()
	}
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

func (m *Manager) feedbackLoop() {
	defer m.wg.Done()
	t := time.NewTicker(feedbackInitialInterval)
	defer t.Stop()
	for {
		select {
		case <-m.stopCh:
			return
		case <-m.feedbackWake:
			m.offerCurrentFeedback(true)
		case <-t.C:
			m.offerCurrentFeedback(false)
		}
	}
}

func (m *Manager) Config() *config.Config   { return m.cfg }
func (m *Manager) Source() *prefetch.Source { return m.src }
func (m *Manager) Meter() *stats.Meter      { return m.meter }

// Lock order is always Manager.mu -> Session.mu -> cache.Window internals.
// Session code never calls Manager methods while holding Session.mu.

func (m *Manager) logEvent(msg string) {
	if msg == "" {
		return
	}
	if len(msg) > 240 {
		msg = msg[:240]
	}
	line := time.Now().Format("15:04:05") + " " + msg
	m.mu.Lock()
	m.logs = append(m.logs, line)
	if len(m.logs) > managerLogLimit {
		m.logs = append([]string(nil), m.logs[len(m.logs)-managerLogLimit:]...)
	}
	m.mu.Unlock()
}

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

// notifyFeedbackUrgent wakes the independent feedback goroutine. It never
// performs I/O, never blocks, and coalesces bursts via a 1-slot channel.
func (m *Manager) notifyFeedbackUrgent() {
	if m == nil || m.feedbackSender == nil {
		return
	}
	select {
	case m.feedbackWake <- struct{}{}:
	default:
	}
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
		m.offerEndedFeedback(s)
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
	removed := false
	if m.sessions[key] == s {
		delete(m.sessions, key)
		removed = true
	}
	m.mu.Unlock()
	if removed {
		m.offerEndedFeedback(s)
		s.Close()
	}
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
		m.offerEndedFeedback(s)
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

func (m *Manager) nextFeedbackSeq(sessionID string) uint64 {
	if sessionID == "" {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.feedbackSeq) > 256 {
		// Bound memory if many short sessions ever occur; the active session
		// is re-created naturally with a fresh monotonically increasing counter
		// only in this extreme case.
		m.feedbackSeq = make(map[string]uint64)
	}
	m.feedbackSeq[sessionID]++
	return m.feedbackSeq[sessionID]
}

// Create registers a session for a validated media entity and starts its
// initial forward prefetch. If the session already exists it is returned.
//
// Creation is serialized by createMu. The global cache budget is never split
// per movie: an old/stopped session is cancelled and fully released before a
// new window is created, and each active window reserves at most its share of
// the single application-wide capacity.
func (m *Manager) Create(key string, info prefetch.MediaInfo, headers http.Header, reqPath, rawQuery string, start int64) (*Session, error) {
	if start < 0 || start >= info.Total {
		return nil, errors.New("session: invalid start offset")
	}

	m.createMu.Lock()
	defer m.createMu.Unlock()

	var evicted []*Session
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, errors.New("session: manager closed")
	}
	if ex := m.sessions[key]; ex != nil {
		ex.mu.Lock()
		reusable := !ex.closed && !ex.invalid && ex.stoppedAt.IsZero()
		ex.mu.Unlock()
		if reusable {
			m.mu.Unlock()
			return ex, nil
		}
		delete(m.sessions, key)
		ex.cancelPrefetch()
		evicted = append(evicted, ex)
	}
	for len(m.sessions) >= m.maxSessions {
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
		oldest.cancelPrefetch()
		evicted = append(evicted, oldest)
	}
	m.mu.Unlock()

	for _, old := range evicted {
		m.offerEndedFeedback(old)
		old.Close()
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, errors.New("session: manager closed")
	}
	if ex := m.sessions[key]; ex != nil {
		m.mu.Unlock()
		return ex, nil
	}

	capacity := m.shareCapacity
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

	// Global temp-file budget check before any file is created.
	if m.cfg.Cache.Mode == config.ModeHybrid && m.tempBudget > 0 {
		need := cache.WindowFileSize(capacity, info.Total, block)
		used := cache.TempDirUsage(m.cfg.Cache.TempDir)
		if used+need > m.tempBudget {
			msg := fmt.Sprintf("缓存临时文件预算不足：目录已占用 %.1f MiB（含未删残留），新窗口需要 %.1f MiB，预算 %.1f MiB",
				float64(used)/(1<<20), float64(need)/(1<<20), float64(m.tempBudget)/(1<<20))
			m.lastErr = msg
			m.mu.Unlock()
			m.logEvent(msg)
			return nil, errors.New("session: " + msg)
		}
	}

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
		hotBytes:      m.hotPerSession,
		tempBudget:    m.tempBudget,
		pauseTimeout:  m.cfg.PauseTimeout(),
		noDataTimeout: m.cfg.NoDataTimeout(),
		wake:          make(chan struct{}),
		lastAccess:    now,
		lastProgress:  now,
		lastDelivered: now,
	}
	s.mu.Lock()
	_, err := s.resetLocked(start)
	s.mu.Unlock()
	if err != nil {
		msg := prefetch.SafeError(err)
		m.lastErr = msg
		m.mu.Unlock()
		s.Close()
		m.logEvent("session window creation failed: " + msg)
		return nil, err
	}
	m.sessions[key] = s
	m.lastUnusedReason = ""
	m.lastUnusedAt = time.Time{}
	m.probeAuth = false
	m.probeGone = false
	m.mu.Unlock()

	m.logEvent("session started id=" + s.id)
	m.notifyFeedbackUrgent()
	return s, nil
}

// NotifyStop cancels prefetch for all sessions after Emby's explicit playback
// stop event. Cache windows are released after stop_grace_sec unless a new
// playback needs the slot first. A best-effort playback_ended feedback
// snapshot is offered immediately and periodic feedback stops.
func (m *Manager) NotifyStop() {
	m.mu.Lock()
	list := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.Unlock()
	for _, s := range list {
		s.markStopped()
		m.offerEndedFeedback(s)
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
		m.offerEndedFeedback(s)
		s.Close()
	}
	if m.feedbackSender != nil {
		m.feedbackSender.Close()
	}
	m.wg.Wait()
}

type sessionStatusSnapshot struct {
	id                   string
	mediaID              string
	alive                bool
	active               bool
	stopped              bool
	used                 int64
	reserved             int64
	hot                  int64
	fileLogical          int64
	fwd                  int64
	contiguousEnd        int64
	readOffset           int64
	capacity             int64
	connected            bool
	prefetchRunning      bool
	degraded             bool
	authAbnormal         bool
	mediaInvalid         bool
	mainActive           bool
	hadPlayback          bool
	lastErr              string
	lastAccess           time.Time
	lastProgress         time.Time
	lastDelivered        time.Time
	highBytes            int64
	lowBytes             int64
	blockSize            int64
	total                int64
	fetchOffset          int64
	starvingNow          bool
	starvationCount      int64
	starvationDurationMs int64
	reconnects           int64
}

func (m *Manager) sessionSnapshot(s *Session, now time.Time) sessionStatusSnapshot {
	var st sessionStatusSnapshot
	s.mu.Lock()
	defer s.mu.Unlock()
	st.id = s.id
	st.mediaID = s.info.MediaSessionID
	if s.closed || s.invalid {
		return st
	}
	st.alive = true
	st.stopped = !s.stoppedAt.IsZero()
	st.active = !st.stopped
	st.connected = s.prefetchRunning && s.upstreamConnected
	st.prefetchRunning = s.prefetchRunning
	st.degraded = s.degraded
	st.authAbnormal = s.authAbnormal
	st.mediaInvalid = s.mediaInvalid
	st.mainActive = s.mainActive && !st.stopped
	st.hadPlayback = s.hadPlayback
	st.reconnects = s.reconnects.Load()
	st.lastErr = s.lastErr
	st.lastAccess = s.lastAccess
	st.lastProgress = s.lastProgress
	st.lastDelivered = s.lastDelivered
	st.highBytes = s.highBytes
	st.lowBytes = s.lowBytes
	st.blockSize = s.blockSize
	st.total = s.total
	st.fetchOffset = s.fetchOffset
	st.readOffset = s.readOffset
	st.capacity = s.capacity
	ce := s.fetchOffset
	if s.win != nil {
		ws := s.win.Stats()
		st.used = ws.Used
		st.reserved = ws.Capacity
		st.hot = ws.Hot
		st.fileLogical = ws.LogicalFileSize
		ce = s.win.ContiguousEnd()
	}
	if ce > s.total {
		ce = s.total
	}
	st.contiguousEnd = ce
	fwd := ce - s.readOffset
	if fwd < 0 {
		fwd = 0
	}
	st.fwd = fwd
	if fwd > s.total-s.readOffset {
		st.fwd = s.total - s.readOffset
	}
	st.starvationCount = s.starvations.Load()
	nanos := s.starvationNanos.Load()
	if since := s.starvingSinceNano.Load(); since > 0 {
		if elapsed := now.Sub(time.Unix(0, since)); elapsed >= starvationThreshold {
			st.starvingNow = true
			nanos += elapsed.Nanoseconds()
		}
	}
	if nanos < 0 {
		nanos = 0
	}
	st.starvationDurationMs = nanos / int64(time.Millisecond)
	return st
}

func (m *Manager) currentSessionSnapshots(now time.Time) []sessionStatusSnapshot {
	m.mu.Lock()
	sessions := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		sessions = append(sessions, s)
	}
	m.mu.Unlock()
	out := make([]sessionStatusSnapshot, 0, len(sessions))
	for _, s := range sessions {
		out = append(out, m.sessionSnapshot(s, now))
	}
	return out
}

func deriveCacheState(p *sessionStatusSnapshot, now time.Time) (state, reason string, using bool) {
	if p == nil {
		return stats.CacheStateWaitingPlayback, "", false
	}
	if p.stopped {
		return stats.CacheStatePlaybackEnded, "", false
	}
	if p.degraded {
		if p.fwd > 0 {
			return stats.CacheStateUpstreamErrorUseCache, p.lastErr, true
		}
		return stats.CacheStateNotUsingCache, p.lastErr, false
	}
	if p.lastErr != "" && !p.connected && p.prefetchRunning {
		if p.fwd > 0 {
			return stats.CacheStateUpstreamErrorUseCache, p.lastErr, true
		}
		return stats.CacheStateUpstreamReconnecting, p.lastErr, false
	}
	if p.starvingNow {
		return stats.CacheStateCacheStarving, "", true
	}
	if p.prefetchRunning && !p.connected && p.lastErr == "" {
		return stats.CacheStateWaitingUpstream, "", p.fwd > 0
	}
	if p.mainActive && p.highBytes > 0 && p.fwd >= p.highBytes*9/10 &&
		!p.lastDelivered.IsZero() && now.Sub(p.lastDelivered) >= 2*time.Second {
		return stats.CacheStateDownstreamPaused, "", true
	}
	if (p.highBytes > 0 && p.fwd >= p.highBytes*9/10) ||
		(p.total > 0 && p.contiguousEnd >= p.total) {
		return stats.CacheStateCacheSufficient, "", true
	}
	if p.prefetchRunning || p.fwd > 0 {
		return stats.CacheStateNormalPrefetch, "", true
	}
	if p.mainActive {
		return stats.CacheStateWaitingUpstream, "", false
	}
	return stats.CacheStateNotUsingCache, "当前播放未使用缓存", false
}

// Status builds the lightweight status snapshot for the local UI.
func (m *Manager) Status() stats.Snapshot {
	now := time.Now()
	m.mu.Lock()
	closed := m.closed
	mLastErr := m.lastErr
	unusedReason := m.lastUnusedReason
	unusedAt := m.lastUnusedAt
	probeAuth := m.probeAuth
	probeGone := m.probeGone
	logs := append([]string(nil), m.logs...)
	m.mu.Unlock()

	snaps := m.currentSessionSnapshots(now)
	snap := stats.Snapshot{
		ServiceRunning:     !closed,
		CacheCapacityBytes: m.cfg.CapacityBytes(),
		TempBudgetBytes:    m.tempBudget,
		TempDir:            m.cfg.Cache.TempDir,
		RecentLogs:         logs,
	}
	var primary *sessionStatusSnapshot
	var primaryAccess time.Time
	var ended *sessionStatusSnapshot
	var endedAccess time.Time
	anyAuth := false
	anyGone := false
	anyReconnect := false
	for i := range snaps {
		st := &snaps[i]
		if !st.alive {
			continue
		}
		// Pool accounting covers every alive session, including stopped
		// sessions still inside their stop grace period and windows reserved
		// but not yet fully written.
		snap.CacheUsedBytes += st.used
		snap.CacheReservedBytes += st.reserved
		snap.HotCacheBytes += st.hot
		snap.TempFileLogicalBytes += st.fileLogical
		if !st.active {
			if ended == nil || st.lastAccess.After(endedAccess) {
				cp := *st
				ended = &cp
				endedAccess = st.lastAccess
			}
			continue
		}
		snap.ActiveSessions++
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
			cp := *st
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
	if m.cfg.Cache.Mode == config.ModeHybrid {
		dirUsed := cache.TempDirUsage(m.cfg.Cache.TempDir)
		snap.TempDirUsedBytes = dirUsed
		if dirUsed > snap.TempFileLogicalBytes {
			snap.TempResidualBytes = dirUsed - snap.TempFileLogicalBytes
		}
	}

	switch {
	case closed || !snap.ServiceRunning:
		snap.CacheState = stats.CacheStateServiceStopped
	case primary != nil:
		st, reason, using := deriveCacheState(primary, now)
		snap.CacheState = st
		snap.CacheStateReason = reason
		snap.PlaybackUsingCache = using
		snap.MainPlaybackActive = primary.mainActive
		snap.ContiguousForwardBytes = primary.fwd
		snap.StarvationCount = primary.starvationCount
		snap.StarvationDurationMs = primary.starvationDurationMs
		snap.SessionID = primary.id
		snap.MediaSessionID = primary.mediaID
	case ended != nil:
		snap.CacheState = stats.CacheStatePlaybackEnded
		snap.PlaybackUsingCache = false
		snap.MainPlaybackActive = false
		snap.SessionID = ended.id
		snap.MediaSessionID = ended.mediaID
		snap.StarvationCount = ended.starvationCount
		snap.StarvationDurationMs = ended.starvationDurationMs
	case unusedReason != "" && now.Sub(unusedAt) <= m.cfg.IdleTimeout():
		snap.CacheState = stats.CacheStateNotUsingCache
		snap.CacheStateReason = unusedReason
	default:
		snap.CacheState = stats.CacheStateWaitingPlayback
	}
	if snap.CacheStateReason == "" && snap.CacheState == stats.CacheStateNotUsingCache {
		snap.CacheStateReason = unusedReason
	}

	// Feedback status is always sanitized: no token, no endpoint credentials.
	snap.FeedbackEnabled = m.cfg.Feedback.Enabled
	snap.FeedbackEndpoint = m.feedbackEndpoint
	snap.FeedbackDeviceID = m.deviceID
	if !m.cfg.Feedback.Enabled {
		snap.FeedbackState = feedback.StateDisabled
	} else if m.feedbackEndpoint == "" {
		snap.FeedbackState = "not_configured"
	} else if m.feedbackSender == nil {
		snap.FeedbackState = "not_configured"
	} else {
		fst := m.feedbackSender.Status()
		snap.FeedbackState = fst.State
		snap.FeedbackLastError = fst.LastError
		snap.FeedbackLastSuccessAt = fst.LastSuccessAt
		if fst.State == feedback.StateIdle && primary != nil && primary.mainActive && primary.mediaID == "" {
			snap.FeedbackState = "waiting_media_id"
		}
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

// CacheFeedback is the legacy local GET /__ebcache/feedback payload kept for
// EmbyBond v0.5.19 loopback polling compatibility.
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

func (m *Manager) feedbackV1FromSnapshot(p *sessionStatusSnapshot, now time.Time) feedback.Snapshot {
	out := feedback.Snapshot{
		ProtocolVersion:      feedback.ProtocolVersion,
		DeviceID:             m.deviceID,
		CacheCapacityBytes:   m.cfg.CapacityBytes(),
		PlaybackRate:         nil,
		Paused:               nil,
		EstimatedBitrateMbps: nil,
		UpdatedAt:            now.UnixMilli(),
	}
	out.CacheState = stats.CacheStateWaitingPlayback
	if p == nil {
		return out
	}
	out.SessionID = p.id
	out.MediaSessionID = p.mediaID
	out.ContiguousForwardBytes = p.fwd
	if p.capacity > 0 {
		out.CacheCapacityBytes = p.capacity
	}
	out.ForwardHighWatermarkBytes = p.highBytes
	out.ForwardLowWatermarkBytes = p.lowBytes
	out.StarvationCount = p.starvationCount
	out.StarvationDurationMs = p.starvationDurationMs
	out.ReconnectCount = p.reconnects
	if p.stopped {
		out.PlaybackActive = false
		out.CacheState = stats.CacheStatePlaybackEnded
	} else {
		out.PlaybackActive = p.mainActive
		st, _, _ := deriveCacheState(p, now)
		out.CacheState = st
	}
	if out.CacheState == "" {
		out.CacheState = stats.CacheStateWaitingPlayback
	}
	return out
}

// buildCurrentFeedback selects the primary playback session and returns its
// protocol v1 snapshot plus whether it is eligible for periodic remote sending
// (active playback with a reliable media session identifier).
func (m *Manager) buildCurrentFeedback(now time.Time, includeEnded bool) (feedback.Snapshot, bool) {
	snaps := m.currentSessionSnapshots(now)
	var primary *sessionStatusSnapshot
	var primaryAt time.Time
	var ended *sessionStatusSnapshot
	var endedAt time.Time
	for i := range snaps {
		st := &snaps[i]
		if !st.alive {
			continue
		}
		if !st.active {
			if ended == nil || st.lastAccess.After(endedAt) {
				cp := *st
				ended = &cp
				endedAt = st.lastAccess
			}
			continue
		}
		if primary == nil || st.lastAccess.After(primaryAt) {
			cp := *st
			primary = &cp
			primaryAt = st.lastAccess
		}
	}
	if primary != nil {
		out := m.feedbackV1FromSnapshot(primary, now)
		eligible := out.PlaybackActive && out.SessionID != "" && out.MediaSessionID != ""
		return out, eligible
	}
	if includeEnded && ended != nil {
		return m.feedbackV1FromSnapshot(ended, now), false
	}
	// No session: still return a protocol-valid, inactive snapshot.
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	out := m.feedbackV1FromSnapshot(nil, now)
	if closed {
		out.CacheState = stats.CacheStateServiceStopped
	}
	return out, false
}

// Feedback returns the legacy current primary media session's cache watermark
// for GET /__ebcache/feedback. It does not advance the remote seq counter.
func (m *Manager) Feedback() CacheFeedback {
	now := time.Now()
	v, _ := m.buildCurrentFeedback(now, true)
	fb := CacheFeedback{
		SessionID:                 v.SessionID,
		MediaSessionID:            v.MediaSessionID,
		ContiguousForwardBytes:    v.ContiguousForwardBytes,
		CacheCapacityBytes:        v.CacheCapacityBytes,
		ForwardHighWatermarkBytes: v.ForwardHighWatermarkBytes,
		ForwardLowWatermarkBytes:  v.ForwardLowWatermarkBytes,
		StarvationCount:           v.StarvationCount,
		ReconnectCount:            v.ReconnectCount,
		EstimatedBitrateMbps:      v.EstimatedBitrateMbps,
		PlaybackActive:            v.PlaybackActive,
		CacheState:                v.CacheState,
		UpdatedAt:                 v.UpdatedAt,
	}
	return fb
}

// FeedbackV1 returns the unified Cache Feedback Protocol v1 snapshot and
// advances the per-session seq counter. seq only increases within a session;
// dropped/replaced snapshots may create gaps, which is allowed.
func (m *Manager) FeedbackV1() feedback.Snapshot {
	now := time.Now()
	v, _ := m.buildCurrentFeedback(now, true)
	if v.SessionID != "" {
		v.Seq = m.nextFeedbackSeq(v.SessionID)
	}
	return v
}

// offerCurrentFeedback builds the latest snapshot and hands it to the
// independent sender without blocking the caller. It sends only when
// co-scheduling is enabled, playback is active and a real media session ID
// was observed in the upstream media response.
func (m *Manager) offerCurrentFeedback(urgent bool) {
	if m.feedbackSender == nil {
		return
	}
	now := time.Now()
	if urgent {
		m.mu.Lock()
		if !m.lastUrgentOffer.IsZero() && now.Sub(m.lastUrgentOffer) < feedbackUrgentMinGap {
			m.mu.Unlock()
			return
		}
		m.lastUrgentOffer = now
		m.mu.Unlock()
	}
	v, eligible := m.buildCurrentFeedback(now, false)
	if !eligible {
		return
	}
	v.Seq = m.nextFeedbackSeq(v.SessionID)
	m.feedbackSender.Offer(v)
}

// offerEndedFeedback sends a best-effort playback_ended snapshot for a
// session that actually played and had a reliable media identifier.
func (m *Manager) offerEndedFeedback(s *Session) {
	if s == nil || m.feedbackSender == nil {
		return
	}
	s.mu.Lock()
	if s.feedbackEnded || !s.hadPlayback {
		s.mu.Unlock()
		return
	}
	s.feedbackEnded = true
	s.mu.Unlock()
	p := m.sessionSnapshot(s, time.Now())
	p.stopped = true
	p.active = false
	v := m.feedbackV1FromSnapshot(&p, time.Now())
	if v.SessionID == "" || v.MediaSessionID == "" {
		return
	}
	v.Seq = m.nextFeedbackSeq(v.SessionID)
	m.feedbackSender.Offer(v)
}

func round2(v float64) float64 {
	return float64(int64(v*100+0.5)) / 100
}
