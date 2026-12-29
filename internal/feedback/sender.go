package feedback

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Sender states exposed in status/diagnostics.
const (
	StateDisabled    = "disabled"
	StateIdle        = "idle"
	StateConnecting  = "connecting"
	StateConnected   = "connected"
	StateBackoff     = "backoff"
	StateAuthFailed  = "auth_failed"
	StateUnsupported = "unsupported"
)

// SenderStatus is a sanitized snapshot for UI/diagnostics. It never contains
// the pairing token or a URL with credentials.
type SenderStatus struct {
	State         string
	LastError     string
	LastSuccessAt int64
	Attempts      int64
	Sent          int64
	Failed        int64
	Replaced      int64
}

type SenderOptions struct {
	Endpoint string
	Token    string
	DeviceID string
}

// Sender posts the latest Cache Feedback Protocol v1 snapshot to EmbyBond on
// an independent goroutine. At most one pending snapshot is retained: newer
// snapshots replace older unsent ones instead of building an unbounded queue.
// Offer never performs I/O and never blocks cache reads or writes.
type Sender struct {
	endpoint string
	token    string
	deviceID string
	client   *http.Client

	wake      chan struct{}
	stop      chan struct{}
	done      chan struct{}
	closeOnce sync.Once

	mu          sync.Mutex
	pending     *Snapshot
	state       string
	lastErr     string
	lastSuccess time.Time
	attempts    int64
	sent        int64
	failed      int64
	replaced    int64
	backoff     time.Duration
	nextAttempt time.Time
	authFailed  bool
	unsupported bool
}

// NewSender starts the asynchronous sender. endpoint must be the exact POST
// URL returned by config.FeedbackEndpoint().
func NewSender(opts SenderOptions) *Sender {
	s := &Sender{
		endpoint: strings.TrimSpace(opts.Endpoint),
		token:    strings.TrimSpace(opts.Token),
		deviceID: strings.TrimSpace(opts.DeviceID),
		client: &http.Client{
			Transport: &http.Transport{
				Proxy:                 nil, // never inherit ambient proxy env
				DialContext:           (&net.Dialer{Timeout: 1 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
				TLSHandshakeTimeout:   2 * time.Second,
				DisableCompression:    true,
				MaxIdleConns:          2,
				MaxIdleConnsPerHost:   2,
				IdleConnTimeout:       60 * time.Second,
				ResponseHeaderTimeout: 2 * time.Second,
			},
			Timeout: 2 * time.Second,
		},
		wake:  make(chan struct{}, 1),
		stop:  make(chan struct{}),
		done:  make(chan struct{}),
		state: StateIdle,
	}
	go s.run()
	return s
}

// Offer stores snap as the single latest pending snapshot. It is non-blocking
// and safe to call from any goroutine, including playback cache paths.
func (s *Sender) Offer(snap Snapshot) bool {
	if s == nil || s.endpoint == "" {
		return false
	}
	cp := snap
	s.mu.Lock()
	if s.authFailed || s.unsupported {
		s.mu.Unlock()
		return false
	}
	if s.pending != nil {
		s.replaced++
	}
	s.pending = &cp
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return true
}

func (s *Sender) takePending() *Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap := s.pending
	s.pending = nil
	return snap
}

func (s *Sender) run() {
	defer close(s.done)
	for {
		select {
		case <-s.stop:
			return
		case <-s.wake:
		}
		for {
			s.mu.Lock()
			terminal := s.authFailed || s.unsupported
			pending := s.pending
			next := s.nextAttempt
			s.mu.Unlock()
			if terminal {
				s.mu.Lock()
				s.pending = nil
				s.mu.Unlock()
				break
			}
			if pending == nil {
				break
			}
			if d := time.Until(next); d > 0 {
				timer := time.NewTimer(d)
				select {
				case <-s.stop:
					timer.Stop()
					return
				case <-timer.C:
				}
				continue
			}
			snap := s.takePending()
			if snap == nil {
				break
			}
			s.post(*snap)
		}
	}
}

func (s *Sender) post(snap Snapshot) {
	body, err := json.Marshal(snap)
	if err != nil {
		s.recordFailure("encode feedback failed", false)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, bytes.NewReader(body))
	if err != nil {
		s.recordFailure("invalid feedback endpoint", true)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "EBCache/"+CoreVersion)
	req.Header.Set("X-EmbyBond-Feedback-Protocol", "1")
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	s.mu.Lock()
	s.attempts++
	s.state = StateConnecting
	s.mu.Unlock()
	resp, err := s.client.Do(req)
	if err != nil {
		msg := "feedback request failed"
		if errors.Is(err, context.DeadlineExceeded) {
			msg = "feedback request timed out"
		}
		s.recordFailure(msg, false)
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		now := time.Now()
		s.mu.Lock()
		s.state = StateConnected
		s.lastErr = ""
		s.lastSuccess = now
		s.sent++
		s.backoff = 0
		s.nextAttempt = time.Time{}
		s.mu.Unlock()
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		s.mu.Lock()
		s.authFailed = true
		s.state = StateAuthFailed
		s.lastErr = "feedback authentication failed"
		s.failed++
		s.pending = nil
		s.mu.Unlock()
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented:
		s.mu.Lock()
		s.unsupported = true
		s.state = StateUnsupported
		s.lastErr = "EmbyBond feedback endpoint not supported"
		s.failed++
		s.pending = nil
		s.mu.Unlock()
	default:
		s.recordFailure("feedback endpoint returned HTTP status", false)
	}
}

func (s *Sender) recordFailure(msg string, terminal bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failed++
	s.lastErr = msg
	if terminal {
		s.unsupported = true
		s.state = StateUnsupported
		s.pending = nil
		return
	}
	if s.backoff <= 0 {
		s.backoff = 500 * time.Millisecond
	} else {
		s.backoff *= 2
		if s.backoff > 10*time.Second {
			s.backoff = 10 * time.Second
		}
	}
	s.state = StateBackoff
	s.nextAttempt = time.Now().Add(s.backoff)
}

// Status returns a lock-protected, sanitized sender status.
func (s *Sender) Status() SenderStatus {
	if s == nil {
		return SenderStatus{State: StateDisabled}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := SenderStatus{
		State:     s.state,
		LastError: s.lastErr,
		Attempts:  s.attempts,
		Sent:      s.sent,
		Failed:    s.failed,
		Replaced:  s.replaced,
	}
	if !s.lastSuccess.IsZero() {
		st.LastSuccessAt = s.lastSuccess.UnixMilli()
	}
	return st
}

// Close stops the sender goroutine and drops any pending snapshot. It waits a
// bounded time so callers are never held hostage by a slow network.
func (s *Sender) Close() {
	if s == nil {
		return
	}
	s.closeOnce.Do(func() { close(s.stop) })
	select {
	case <-s.done:
	case <-time.After(2500 * time.Millisecond):
	}
}
