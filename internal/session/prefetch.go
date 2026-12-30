package session

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"ebcache/internal/cache"
	"ebcache/internal/prefetch"
)

const (
	waitOK = iota
	waitAbort
	waitIdlePause
)

var (
	errUpstreamNoData  = errors.New("upstream data timeout (no data received)")
	errLocalCacheWrite = errors.New("local cache write failed")
)

type degradeKind int

const (
	degradeAuth degradeKind = iota
	degradeMediaGone
	degradeRangeUnsupported
	degradeProtocol
	degradeLocalWrite
	degradePermanent
)

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func nextBackoff(d time.Duration) time.Duration {
	d *= 2
	if d > 2*time.Second {
		d = 2 * time.Second
	}
	return d
}

// readWatchdog implements the per-request no-data timeout. The timer is only
// armed around an upstream open/read call (never while voluntarily paused at
// the high watermark) and cancellation is tied to the request's own context.
// It uses a runtime timer, not a goroutine per read.
type readWatchdog struct {
	timeout time.Duration
	cancel  context.CancelFunc

	mu     sync.Mutex
	timer  *time.Timer
	last   time.Time
	active bool
	fired  bool
}

func newReadWatchdog(timeout time.Duration, cancel context.CancelFunc) *readWatchdog {
	w := &readWatchdog{timeout: timeout, cancel: cancel}
	w.timer = time.AfterFunc(timeout, w.onTimer)
	w.timer.Stop()
	return w
}

func (w *readWatchdog) arm() {
	w.mu.Lock()
	if !w.fired {
		w.active = true
		w.last = time.Now()
		w.timer.Reset(w.timeout)
	}
	w.mu.Unlock()
}

func (w *readWatchdog) disarm() {
	w.mu.Lock()
	w.active = false
	w.timer.Stop()
	w.mu.Unlock()
}

func (w *readWatchdog) touch() {
	w.mu.Lock()
	w.last = time.Now()
	w.mu.Unlock()
}

func (w *readWatchdog) onTimer() {
	w.mu.Lock()
	if !w.active || w.fired {
		w.mu.Unlock()
		return
	}
	elapsed := time.Since(w.last)
	if elapsed < w.timeout {
		w.timer.Reset(w.timeout - elapsed)
		w.mu.Unlock()
		return
	}
	w.fired = true
	w.active = false
	cancel := w.cancel
	w.mu.Unlock()
	cancel()
}

func (w *readWatchdog) timedOut() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.fired
}

// prefetchLoop maintains a single continuous upstream ranged read per
// generation. It prefers one long-lived streaming Range request and throttles
// reads near the high watermark instead of issuing a new Range request per
// cache block. Each upstream request has its own cancelable context guarded by
// a no-data watchdog: a connected upstream that silently stops sending data is
// cancelled quickly and reconnected from the last contiguous cached offset.
func (s *Session) prefetchLoop(ctx context.Context, gen uint64, win *cache.Window, start int64) {
	defer func() {
		s.mu.Lock()
		if s.gen == gen && !s.closed {
			s.prefetchRunning = false
			s.upstreamConnected = false
		}
		s.mu.Unlock()
	}()
	pos := start
	backoff := 300 * time.Millisecond
	buf := make([]byte, int(s.chunkBytes))
	if len(buf) == 0 {
		buf = make([]byte, 64<<10)
	}
	for {
		if ctx.Err() != nil {
			return
		}
		if pos >= s.total {
			s.markComplete(gen)
			return
		}
		if !s.waitOpenGate(ctx, gen) {
			return
		}
		hdrs := s.headersSnapshot()

		reqCtx, reqCancel := context.WithCancel(ctx)
		// Do not arm the no-data watchdog until OpenRange returns headers.
		// Real EmbyBond streams can take several seconds to open a new range
		// (observed 3-7s on Android TV), longer than the default 3s body-stall
		// watchdog. Waiting for response headers is already bounded by the
		// transport's ResponseHeaderTimeout; the watchdog targets a connected
		// 206 body that silently stops delivering media bytes.
		watchdog := newReadWatchdog(s.noDataTimeout, reqCancel)
		stream, err := s.src.OpenRange(reqCtx, hdrs, s.path, s.rawQuery, pos, -1, s.info)
		if err != nil {
			reqCancel()
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, prefetch.ErrEntityChanged) {
				s.invalidate(gen, err)
				return
			}
			if errors.Is(err, prefetch.ErrRangeNotSupported) {
				s.degrade(gen, err, degradeRangeUnsupported)
				return
			}
			code := prefetch.StatusCode(err)
			switch {
			case prefetch.IsAuthStatus(code):
				s.degrade(gen, err, degradeAuth)
				return
			case prefetch.IsMediaGoneStatus(code):
				s.degrade(gen, err, degradeMediaGone)
				return
			case errors.Is(err, prefetch.ErrBadRangeResponse):
				s.degrade(gen, err, degradeProtocol)
				return
			case code != 0 && !prefetch.IsRetryableStatus(code):
				s.degrade(gen, err, degradePermanent)
				return
			}
			// Network errors, timeouts, HTTP 429/502/503/504 and other 5xx:
			// retry with bounded exponential backoff.
			s.setConnected(gen, false)
			s.recordRetryError(gen, err)
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = nextBackoff(backoff)
			continue
		}

		backoff = 300 * time.Millisecond
		s.setConnected(gen, true)
		if stream.MediaSessionID != "" && stream.MediaSessionID != s.info.MediaSessionID {
			s.mu.Lock()
			s.info.MediaSessionID = stream.MediaSessionID
			s.mu.Unlock()
			s.mgr.notifyFeedbackUrgent()
		}

		pausedIdle := false
		for {
			if ctx.Err() != nil {
				reqCancel()
				_ = stream.Body.Close()
				return
			}
			if pos > stream.End {
				// The declared response range was fully consumed; continue
				// with a new Range at pos (normally stream.End == total-1).
				reqCancel()
				_ = stream.Body.Close()
				break
			}
			allowed, st := s.waitWriteBudget(ctx, gen, len(buf))
			if st == waitAbort {
				reqCancel()
				_ = stream.Body.Close()
				return
			}
			if st == waitIdlePause {
				reqCancel()
				_ = stream.Body.Close()
				s.setConnected(gen, false)
				pausedIdle = true
				break
			}
			// Never read past the range declared by the current response.
			if rem := stream.End - pos + 1; rem < int64(allowed) {
				allowed = int(rem)
			}
			if allowed < 1 {
				allowed = 1
			}
			watchdog.arm()
			n, rerr := stream.Body.Read(buf[:allowed])
			watchdog.disarm()
			if n > 0 {
				watchdog.touch()
				wn, werr := win.WriteAt(buf[:n], pos)
				if wn > 0 {
					pos += int64(wn)
					s.onWritten(gen, pos, wn)
				}
				if werr != nil {
					reqCancel()
					_ = stream.Body.Close()
					s.setConnected(gen, false)
					if ctx.Err() != nil {
						return
					}
					if errors.Is(werr, cache.ErrClosed) {
						return
					}
					if errors.Is(werr, cache.ErrWindowFull) {
						s.recordNonFatalError(gen, errors.New("cache window capacity reached"))
						if !sleepCtx(ctx, 100*time.Millisecond) {
							return
						}
						break
					}
					// Local disk/cache write failure: do not retry forever.
					s.degrade(gen, errLocalCacheWrite, degradeLocalWrite)
					return
				}
				if rerr != nil {
					timedOut := watchdog.timedOut()
					reqCancel()
					_ = stream.Body.Close()
					s.setConnected(gen, false)
					if ctx.Err() != nil {
						return
					}
					if pos >= s.total {
						s.markComplete(gen)
						return
					}
					if timedOut {
						rerr = errUpstreamNoData
					}
					s.recordRetryError(gen, rerr)
					if !sleepCtx(ctx, backoff) {
						return
					}
					backoff = nextBackoff(backoff)
					break
				}
				continue
			}
			if rerr != nil {
				timedOut := watchdog.timedOut()
				reqCancel()
				_ = stream.Body.Close()
				s.setConnected(gen, false)
				if ctx.Err() != nil {
					return
				}
				if pos >= s.total {
					s.markComplete(gen)
					return
				}
				if timedOut {
					rerr = errUpstreamNoData
				} else if errors.Is(rerr, io.EOF) {
					rerr = errors.New("upstream stream ended early")
				}
				s.recordRetryError(gen, rerr)
				if !sleepCtx(ctx, backoff) {
					return
				}
				backoff = nextBackoff(backoff)
				break
			}
			// Zero bytes with no error should not spin; treat as a failed read.
			reqCancel()
			_ = stream.Body.Close()
			s.setConnected(gen, false)
			s.recordRetryError(gen, errors.New("upstream returned no data"))
			if pos >= s.total {
				s.markComplete(gen)
				return
			}
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = nextBackoff(backoff)
			break
		}
		if pausedIdle {
			if !s.waitLowWater(ctx, gen) {
				return
			}
		}
	}
}

// waitOpenGate waits until the forward window has room for a new upstream
// request, avoiding needless connection opens while the player is paused.
func (s *Session) waitOpenGate(ctx context.Context, gen uint64) bool {
	for {
		s.mu.Lock()
		if s.closed || s.gen != gen || s.degraded {
			s.mu.Unlock()
			return false
		}
		fwd := s.fetchOffset - s.readOffset
		if fwd < 0 {
			fwd = 0
		}
		if fwd < s.highBytes {
			s.mu.Unlock()
			return true
		}
		wake := s.wake
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return false
		case <-wake:
		}
	}
}

// waitWriteBudget returns how many bytes the prefetcher may read now. Near the
// high watermark it throttles to the reader's consumption rate; if the reader
// makes no progress for pauseTimeout it requests an idle reconnect. The
// watchdog is not armed while waiting here, so a voluntary high-watermark
// pause can never be mistaken for an upstream stall.
func (s *Session) waitWriteBudget(ctx context.Context, gen uint64, max int) (allowed int, status int) {
	for {
		s.mu.Lock()
		if s.closed || s.gen != gen || s.degraded {
			s.mu.Unlock()
			return 0, waitAbort
		}
		fwd := s.fetchOffset - s.readOffset
		if fwd < 0 {
			fwd = 0
		}
		if fwd < s.highBytes {
			allowed = int(s.highBytes - fwd)
			if allowed > max {
				allowed = max
			}
			if allowed < 1 {
				allowed = 1
			}
			s.mu.Unlock()
			return allowed, waitOK
		}
		wake := s.wake
		mark := s.readOffset
		s.mu.Unlock()

		timer := time.NewTimer(s.pauseTimeout)
		select {
		case <-ctx.Done():
			timer.Stop()
			return 0, waitAbort
		case <-wake:
			timer.Stop()
			continue
		case <-timer.C:
			s.mu.Lock()
			progressed := s.readOffset != mark
			closed := s.closed || s.gen != gen || s.degraded
			s.mu.Unlock()
			if closed {
				return 0, waitAbort
			}
			if progressed {
				continue
			}
			return 0, waitIdlePause
		}
	}
}

func (s *Session) waitLowWater(ctx context.Context, gen uint64) bool {
	for {
		s.mu.Lock()
		if s.closed || s.gen != gen || s.degraded {
			s.mu.Unlock()
			return false
		}
		fwd := s.fetchOffset - s.readOffset
		if fwd < 0 {
			fwd = 0
		}
		if fwd <= s.lowBytes {
			s.mu.Unlock()
			return true
		}
		wake := s.wake
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return false
		case <-wake:
		}
	}
}

func (s *Session) onWritten(gen uint64, pos int64, n int) {
	s.mgr.meter.AddUpstream(int64(n))
	s.mu.Lock()
	if !s.closed && s.gen == gen {
		if pos > s.fetchOffset {
			s.fetchOffset = pos
		}
		if !s.degraded {
			s.lastErr = ""
		}
	}
	s.mu.Unlock()
}

func (s *Session) setConnected(gen uint64, connected bool) {
	s.mu.Lock()
	ok := !s.closed && s.gen == gen
	if ok {
		s.upstreamConnected = connected
		if connected {
			s.lastErr = ""
		}
	}
	s.mu.Unlock()
	if connected && ok {
		s.mgr.clearError()
	}
}

func (s *Session) markComplete(gen uint64) {
	s.mu.Lock()
	if !s.closed && s.gen == gen {
		s.prefetchRunning = false
		s.upstreamConnected = false
	}
	s.mu.Unlock()
}

func (s *Session) recordRetryError(gen uint64, err error) {
	msg := prefetch.SafeError(err)
	s.mu.Lock()
	if !s.closed && s.gen == gen {
		s.lastErr = msg
		s.upstreamConnected = false
	}
	s.mu.Unlock()
	s.mgr.noteError(msg)
	s.mgr.meter.AddReconnect()
	s.reconnects.Add(1)
	s.mgr.notifyFeedbackUrgent()
}

func (s *Session) recordNonFatalError(gen uint64, err error) {
	msg := prefetch.SafeError(err)
	s.mu.Lock()
	if !s.closed && s.gen == gen {
		s.lastErr = msg
	}
	s.mu.Unlock()
	s.mgr.noteError(msg)
}

// degrade stops background prefetch permanently for this generation without
// discarding bytes already cached. Players can still drain cached data; new
// requests are transparently passed through once the cache window is gone.
func (s *Session) degrade(gen uint64, err error, kind degradeKind) {
	msg := prefetch.SafeError(err)
	s.mu.Lock()
	if s.closed || s.gen != gen {
		s.mu.Unlock()
		return
	}
	s.degraded = true
	s.degradedReason = msg
	s.lastErr = msg
	s.prefetchRunning = false
	s.upstreamConnected = false
	switch kind {
	case degradeAuth:
		s.authAbnormal = true
	case degradeMediaGone:
		s.mediaInvalid = true
	}
	cancel := s.genCancel
	s.genCancel = nil
	s.notifyLocked()
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.mgr.noteError(msg)
	s.mgr.notifyFeedbackUrgent()
}

func (s *Session) invalidate(gen uint64, err error) {
	msg := prefetch.SafeError(err)
	s.mu.Lock()
	if s.closed || s.gen != gen {
		s.mu.Unlock()
		return
	}
	s.invalid = true
	s.lastErr = msg
	s.prefetchRunning = false
	s.upstreamConnected = false
	s.mainActive = false
	s.activeMain = 0
	win := s.win
	s.win = nil
	cancel := s.genCancel
	s.genCancel = nil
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
	s.mgr.noteError(msg)
	s.mgr.notifyFeedbackUrgent()
}
