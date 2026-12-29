package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"ebcache/internal/cache"
	"ebcache/internal/config"
	"ebcache/internal/httprange"
	"ebcache/internal/prefetch"
)

// Session is one playback cache session bound to a stable media identity.
type Session struct {
	id       string
	key      string
	mgr      *Manager
	cfg      *config.Config
	src      *prefetch.Source
	info     prefetch.MediaInfo
	path     string
	rawQuery string

	total         int64
	capacity      int64
	backBytes     int64
	blockSize     int64
	forwardCap    int64
	highBytes     int64
	lowBytes      int64
	chunkBytes    int64
	probeBytes    int64
	hotBytes      int64 // per-session in-memory hot cache budget (global hot_mib / max sessions)
	tempBudget    int64 // global hybrid temp-file budget copied from Manager (0 = memory mode)
	pauseTimeout  time.Duration
	noDataTimeout time.Duration

	mu                sync.Mutex
	headers           http.Header
	closed            bool
	invalid           bool
	degraded          bool
	degradedReason    string
	authAbnormal      bool
	mediaInvalid      bool
	gen               uint64
	win               *cache.Window
	genCtx            context.Context
	genCancel         context.CancelFunc
	cacheStart        int64
	readOffset        int64
	fetchOffset       int64
	prefetchRunning   bool
	upstreamConnected bool
	mainSeq           uint64
	activeMain        uint64
	mainActive        bool
	hadPlayback       bool
	feedbackEnded     bool
	lastMainAt        time.Time
	lastAccess        time.Time
	lastProgress      time.Time
	lastDelivered     time.Time
	stoppedAt         time.Time
	lastErr           string
	wake              chan struct{}
	wg                sync.WaitGroup

	// v0.4.0 per-session feedback counters (exported read-only via Feedback).
	starvations       atomic.Int64
	starvationNanos   atomic.Int64 // accumulated completed starvation wait durations
	starvingSinceNano atomic.Int64 // unix nanos while main reader waits at frontier (0 = none)
	reconnects        atomic.Int64
}

// starvationThreshold filters brief internal waits (for example a prefetch
// chunk arriving a few milliseconds after the reader reaches the frontier) so
// only real playback starvation episodes increment starvation_count.
const starvationThreshold = 150 * time.Millisecond

func (s *Session) Total() int64 { return s.total }
func (s *Session) Key() string  { return s.key }
func (s *Session) ID() string   { return s.id }

func cloneHeader(h http.Header) http.Header {
	if h == nil {
		return nil
	}
	cp := make(http.Header, len(h))
	for k, vv := range h {
		vals := make([]string, len(vv))
		copy(vals, vv)
		cp[k] = vals
	}
	return cp
}

func (s *Session) notifyLocked() {
	close(s.wake)
	s.wake = make(chan struct{})
}

func (s *Session) headersSnapshot() http.Header {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneHeader(s.headers)
}

// Handle decides whether this request can be served from the session window.
// It returns false when the caller should transparently proxy the request:
// invalid/closed session, or a small probe outside the cached range.
//
// Three request classes are kept distinct:
//   - small probes (rangeLen <= small_probe_kib) never move the main cursor,
//     never rebuild a generation and never disturb prefetch;
//   - main playback requests own a token so only the newest main reader can
//     advance readOffset / evict old blocks;
//   - seek requests inside the retained cached range reuse the current window;
//     only seeks outside it cancel the old generation and rebuild.
func (s *Session) Handle(w http.ResponseWriter, r *http.Request, spec httprange.Spec, headers http.Header, fullGET bool) bool {
	ctx := r.Context()
	now := time.Now()
	s.mu.Lock()
	if s.closed || s.invalid || !s.stoppedAt.IsZero() {
		s.mu.Unlock()
		s.mgr.removeAsync(s.key, s)
		s.mgr.NoteUnused("缓存会话不可用，本次媒体请求已透明转发")
		return false
	}
	total := s.total
	var start, end int64
	var ok bool
	if fullGET {
		start, end, ok = 0, total-1, true
	} else {
		start, end, ok = spec.Resolve(total)
	}
	if !ok {
		ct := s.info.ContentType
		s.lastAccess = now
		s.mu.Unlock()
		if ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", total))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return true
	}
	if headers != nil {
		s.headers = cloneHeader(headers)
	}
	s.lastAccess = now
	rangeLen := end - start + 1

	// Small probe (header/tail/index read): serve only when already cached,
	// otherwise let the caller transparently pass it through. It must not
	// change readOffset, main ownership, generation or prefetch state.
	if !fullGET && rangeLen <= s.probeBytes {
		if s.win != nil && start >= s.cacheStart && end <= s.fetchOffset {
			gen := s.gen
			win := s.win
			s.mu.Unlock()
			return s.serve(ctx, w, gen, win, start, end, 0, false, false)
		}
		s.mu.Unlock()
		return false
	}

	// Main playback or seek: only rebuild when the target is outside the
	// currently retained/written window (or no window exists after a safe
	// budget/disk failure). Inside it, reuse cached bytes.
	var discarded int64
	var resetErr error
	seeked := false
	if s.win == nil || start < s.cacheStart || start > s.fetchOffset {
		discarded, resetErr = s.resetLocked(start)
		seeked = true
		if resetErr != nil {
			msg := prefetch.SafeError(resetErr)
			s.mu.Unlock()
			if discarded > 0 {
				s.mgr.meter.AddDiscarded(discarded)
			}
			s.mgr.noteError(msg)
			s.mgr.NoteUnused("缓存窗口建立失败，已透明转发: " + msg)
			return false
		}
	} else if start != s.readOffset {
		s.readOffset = start
		s.lastProgress = now
		s.lastDelivered = now
		seeked = true
		s.notifyLocked()
	}
	if s.win == nil {
		s.mu.Unlock()
		if discarded > 0 {
			s.mgr.meter.AddDiscarded(discarded)
		}
		return false
	}
	// Replace any previous main reader: stale readers can still attempt to
	// finish their own response, but can no longer move readOffset or evict.
	s.mainSeq++
	token := s.mainSeq
	s.activeMain = token
	s.mainActive = true
	s.hadPlayback = true
	s.starvingSinceNano.Store(0)
	s.lastMainAt = now
	gen := s.gen
	win := s.win
	s.mu.Unlock()

	if discarded > 0 {
		s.mgr.meter.AddDiscarded(discarded)
	}
	if seeked {
		// Seek and new main playback change contiguous_forward_bytes and are
		// worth a limited-frequency immediate protocol v1 snapshot.
		s.mgr.notifyFeedbackUrgent()
	}
	return s.serve(ctx, w, gen, win, start, end, token, fullGET, true)
}

// resetLocked starts a new generation/window at start. Caller must hold s.mu.
// It cancels the old generation first and releases its window before creating
// the replacement. It never calls Manager methods, avoiding reversed locks.
func (s *Session) resetLocked(start int64) (discarded int64, err error) {
	if s.genCancel != nil {
		s.genCancel()
		s.genCancel = nil
	}
	s.prefetchRunning = false
	s.upstreamConnected = false
	old := s.win
	s.win = nil
	if old != nil {
		discarded = old.Close()
	}
	s.gen++
	gen := s.gen
	// Hybrid global temp-file budget: the old window was just closed and its
	// file deleted above; any residual files that could not be deleted still
	// count against the global budget. When the new window would exceed it,
	// refuse to create it and leave the session without a window so the caller
	// safely falls back to transparent pass-through. The session stays valid so
	// a later request can retry once residuals/disk space are available.
	if s.cfg.Cache.Mode == config.ModeHybrid && s.tempBudget > 0 {
		need := cache.WindowFileSize(s.capacity, s.total, s.blockSize)
		used := cache.TempDirUsage(s.cfg.Cache.TempDir)
		if used+need > s.tempBudget {
			err = fmt.Errorf("缓存临时文件预算不足：目录已占用 %.1f MiB（含未删残留），新窗口需要 %.1f MiB，预算 %.1f MiB",
				float64(used)/(1<<20), float64(need)/(1<<20), float64(s.tempBudget)/(1<<20))
			s.lastErr = prefetch.SafeError(err)
			s.prefetchRunning = false
			s.upstreamConnected = false
			s.mainActive = false
			s.activeMain = 0
			s.notifyLocked()
			return discarded, err
		}
	}
	opts := cache.Options{
		Mode:      s.cfg.Cache.Mode,
		Capacity:  s.capacity,
		BlockSize: s.blockSize,
		HotBytes:  s.hotBytes,
		TempDir:   s.cfg.Cache.TempDir,
		Name:      fmt.Sprintf("%s-g%d", s.id, gen),
	}
	win, werr := cache.NewWindow(opts, s.total, start)
	if werr != nil {
		// Disk full/permission errors degrade safely to pass-through; do not
		// permanently invalidate the session so a later request can retry.
		s.lastErr = prefetch.SafeError(werr)
		s.prefetchRunning = false
		s.upstreamConnected = false
		s.mainActive = false
		s.activeMain = 0
		s.notifyLocked()
		return discarded, werr
	}
	s.win = win
	s.genCtx, s.genCancel = context.WithCancel(context.Background())
	s.cacheStart = start
	s.readOffset = start
	s.fetchOffset = start
	s.invalid = false
	s.degraded = false
	s.degradedReason = ""
	s.authAbnormal = false
	s.mediaInvalid = false
	s.stoppedAt = time.Time{}
	s.mainActive = false
	s.activeMain = 0
	s.lastErr = ""
	s.lastProgress = time.Now()
	s.lastDelivered = time.Now()
	s.starvingSinceNano.Store(0)
	s.notifyLocked()
	s.startPrefetchLocked(gen, win, start)
	return discarded, nil
}

func (s *Session) startPrefetchLocked(gen uint64, win *cache.Window, start int64) {
	ctx := s.genCtx
	s.prefetchRunning = true
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.prefetchLoop(ctx, gen, win, start)
	}()
}

// serve streams [start,end] from the cache window, writing headers only after
// the first bytes are available so a failed cache path can still fall back to
// transparent pass-through. Probes never advance the main cursor.
func (s *Session) serve(ctx context.Context, w http.ResponseWriter, gen uint64, win *cache.Window, start, end int64, token uint64, fullGET, isMain bool) bool {
	defer func() {
		if isMain && token != 0 {
			s.finishMain(gen, token)
		}
	}()
	readCtx, cancelRead := s.mergedReadContext(ctx)
	defer cancelRead()

	buf := make([]byte, 64<<10)
	pos := start
	wroteHeader := false
	flusher, _ := w.(http.Flusher)
	starvingEpisode := false
	var waitStart time.Time
	for pos <= end {
		want := int64(len(buf))
		if rem := end - pos + 1; rem < want {
			want = rem
		}
		// v0.4.0: real starvation means the main reader reaches the contiguous
		// frontier and has to wait for upstream data. Brief internal waits are
		// filtered by starvationThreshold, and one episode is counted once even
		// if the upstream trickles tiny chunks.
		waitingFrontier := isMain && !s.generationDegraded(gen) && pos >= win.ContiguousEnd()
		if waitingFrontier && waitStart.IsZero() {
			waitStart = time.Now()
			s.beginStarvingWait(gen, token)
		} else if !waitingFrontier && !waitStart.IsZero() {
			// Data became available before ReadAt; close the wait start only.
			waitStart = time.Time{}
			s.clearStarvingWait(gen, token)
		}
		var n int
		var err error
		if isMain {
			if s.generationDegraded(gen) {
				var ok bool
				n, ok, err = win.TryReadAt(buf[:want], pos)
				if !ok && n == 0 && err == nil {
					if !wroteHeader {
						return false
					}
					return true
				}
			} else {
				n, err = win.ReadAt(readCtx, buf[:want], pos)
				if n == 0 && err != nil && readCtx.Err() != nil && ctx.Err() == nil && s.generationDegraded(gen) {
					// The generation was cancelled by a safe degrade: serve
					// whatever already exists in cache, then stop cleanly.
					var ok bool
					n, ok, err = win.TryReadAt(buf[:want], pos)
					if !ok && n == 0 && err == nil {
						if !wroteHeader {
							return false
						}
						return true
					}
				}
			}
		} else {
			var ok bool
			n, ok, err = win.TryReadAt(buf[:want], pos)
			if !ok && n == 0 && err == nil {
				if !wroteHeader {
					return false
				}
				return true
			}
		}
		if !waitStart.IsZero() {
			waited := time.Since(waitStart)
			waitStart = time.Time{}
			var ahead int64
			if n > 0 {
				ahead = win.ContiguousEnd() - (pos + int64(n))
			}
			canceled := err != nil && (ctx.Err() != nil || readCtx.Err() != nil)
			s.endStarvingWait(gen, token, waited, ahead, canceled, &starvingEpisode)
		}
		if n > 0 {
			if !wroteHeader {
				h := w.Header()
				h.Set("Content-Type", s.info.ContentType)
				h.Set("Accept-Ranges", "bytes")
				if fullGET {
					h.Set("Content-Length", strconv.FormatInt(s.total, 10))
				} else {
					h.Set("Content-Range", httprange.FormatContentRange(start, end, s.total))
					h.Set("Content-Length", strconv.FormatInt(end-start+1, 10))
				}
				if s.info.ETag != "" {
					h.Set("ETag", s.info.ETag)
				}
				if s.info.LastModified != "" {
					h.Set("Last-Modified", s.info.LastModified)
				}
				h.Set("Cache-Control", "no-store")
				if fullGET {
					w.WriteHeader(http.StatusOK)
				} else {
					w.WriteHeader(http.StatusPartialContent)
				}
				wroteHeader = true
			}
			wn, werr := w.Write(buf[:n])
			if wn > 0 {
				pos += int64(wn)
				s.mgr.meter.AddDownstream(int64(wn))
				s.mgr.meter.AddCacheHit(int64(wn))
				if isMain {
					s.onDelivered(gen, win, token, pos)
				}
			}
			if flusher != nil {
				flusher.Flush()
			}
			if werr != nil || wn < n {
				return true
			}
			continue
		}
		if err != nil {
			if ctx.Err() != nil {
				// Client went away or the generation was cancelled; the request
				// was already handled if headers went out.
				return true
			}
			if readCtx.Err() != nil {
				return wroteHeader
			}
			if errors.Is(err, io.EOF) && pos > end {
				return true
			}
			if !wroteHeader {
				return false
			}
			return true
		}
	}
	return true
}

// mergedReadContext cancels cache waits when either the client request or the
// current generation is cancelled. It uses context.AfterFunc (no per-read
// goroutine) and releases the callback when the request ends.
func (s *Session) mergedReadContext(reqCtx context.Context) (context.Context, context.CancelFunc) {
	s.mu.Lock()
	genCtx := s.genCtx
	s.mu.Unlock()
	if genCtx == nil {
		return reqCtx, func() {}
	}
	ctx, cancel := context.WithCancel(reqCtx)
	stop := context.AfterFunc(genCtx, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

func (s *Session) generationDegraded(gen uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gen != gen || s.closed || s.degraded || s.invalid
}

func (s *Session) finishMain(gen uint64, token uint64) {
	s.mu.Lock()
	if s.gen == gen && s.activeMain == token {
		s.mainActive = false
		s.activeMain = 0
		s.starvingSinceNano.Store(0)
	}
	s.mu.Unlock()
}

func (s *Session) isCurrentMain(gen, token uint64) bool {
	if token == 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && s.gen == gen && s.activeMain == token && s.mainActive
}

func (s *Session) beginStarvingWait(gen, token uint64) {
	if !s.isCurrentMain(gen, token) {
		return
	}
	s.starvingSinceNano.CompareAndSwap(0, time.Now().UnixNano())
}

func (s *Session) clearStarvingWait(gen, token uint64) {
	if !s.isCurrentMain(gen, token) {
		return
	}
	s.starvingSinceNano.Store(0)
}

func (s *Session) endStarvingWait(gen, token uint64, waited time.Duration, ahead int64, canceled bool, episode *bool) {
	if !s.isCurrentMain(gen, token) {
		return
	}
	defer s.starvingSinceNano.Store(0)
	if canceled {
		return
	}
	if waited >= starvationThreshold || *episode {
		if !*episode {
			*episode = true
			s.starvations.Add(1)
			s.mgr.notifyFeedbackUrgent()
		}
		s.starvationNanos.Add(waited.Nanoseconds())
	}
	if *episode && ahead > 0 {
		*episode = false
	}
}

// onDelivered advances readOffset only for the currently valid main reader of
// the same generation, evicts blocks older than the backward reserve and wakes
// the prefetcher. Stale probe/old-playback requests never reach this path.
func (s *Session) onDelivered(gen uint64, win *cache.Window, token uint64, pos int64) {
	now := time.Now()
	s.mu.Lock()
	if s.closed || s.gen != gen || token == 0 || s.activeMain != token {
		s.mu.Unlock()
		return
	}
	s.readOffset = pos
	s.lastAccess = now
	s.lastProgress = now
	s.lastDelivered = now
	readOffset := s.readOffset
	back := s.backBytes
	s.mu.Unlock()

	evictBefore := readOffset - back
	if evictBefore < 0 {
		evictBefore = 0
	}
	disc := win.EvictBefore(evictBefore)
	if disc > 0 {
		s.mgr.meter.AddDiscarded(disc)
	}

	s.mu.Lock()
	if !s.closed && s.gen == gen {
		if ce := win.ContiguousEnd(); ce > s.fetchOffset {
			s.fetchOffset = ce
		}
		s.cacheStart = win.CacheStart()
		s.notifyLocked()
	}
	s.mu.Unlock()
}

// markStopped is invoked on Emby's explicit playback stop event: prefetch and
// active generation waits are cancelled immediately, cache release follows
// after stop_grace_sec.
func (s *Session) markStopped() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if s.stoppedAt.IsZero() {
		s.stoppedAt = time.Now()
	}
	cancel := s.genCancel
	s.genCancel = nil
	s.prefetchRunning = false
	s.upstreamConnected = false
	s.mainActive = false
	s.activeMain = 0
	s.starvingSinceNano.Store(0)
	s.notifyLocked()
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// cancelPrefetch stops background prefetch early (used when Manager evicts a
// session) without waiting for window cleanup.
func (s *Session) cancelPrefetch() {
	s.mu.Lock()
	cancel := s.genCancel
	s.genCancel = nil
	s.prefetchRunning = false
	s.upstreamConnected = false
	s.starvingSinceNano.Store(0)
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Close cancels prefetch, closes the cache window and waits briefly for the
// prefetch goroutine to exit. It never holds s.mu while waiting.
func (s *Session) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	cancel := s.genCancel
	s.genCancel = nil
	win := s.win
	s.win = nil
	s.prefetchRunning = false
	s.upstreamConnected = false
	s.mainActive = false
	s.activeMain = 0
	s.starvingSinceNano.Store(0)
	s.notifyLocked()
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if win != nil {
		disc := win.Close()
		if disc > 0 {
			s.mgr.meter.AddDiscarded(disc)
		}
	}
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
}

func isClientCancel(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.ErrClosedPipe)
}
