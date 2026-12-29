// Package proxy implements EBCache's loopback HTTP reverse proxy: transparent
// Emby API/WebSocket pass-through plus active-range media caching.
package proxy

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"ebcache/internal/config"
	"ebcache/internal/httprange"
	"ebcache/internal/prefetch"
	"ebcache/internal/session"
	"ebcache/internal/stats"
)

// SetLogger installs a minimal log sink. Callers must never include queries,
// headers or bodies in log lines; EBCache only logs sanitized path/error text.
func (s *Server) SetLogger(fn func(string, ...any)) { s.logf = fn }

type Server struct {
	cfg       *config.Config
	upstream  *url.URL
	transport *http.Transport
	source    *prefetch.Source
	mgr       *session.Manager
	rp        *httputil.ReverseProxy
	logf      func(string, ...any)
}

// New validates cfg and constructs a server. The caller is responsible for
// listening on cfg.Listen (default loopback 127.0.0.1:18096).
func New(cfg config.Config) (*Server, error) {
	if err := cfg.Finalize(); err != nil {
		return nil, err
	}
	up := cfg.UpstreamURL()
	if up == nil {
		return nil, errors.New("invalid upstream URL")
	}
	tr := &http.Transport{
		Proxy: nil, // never inherit ambient proxy env for a LOCAL upstream
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSClientConfig:       &tls.Config{InsecureSkipVerify: cfg.TLS.InsecureSkipVerify}, // explicitly user-configurable; default false
		DisableCompression:    true,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second, // EmbyBond first ranged open may probe an entity first
	}
	src := prefetch.NewSource(up, tr, cfg.AllowedRedirectHosts)
	mgr := session.NewManager(&cfg, src)
	s := &Server{
		cfg:       &cfg,
		upstream:  up,
		transport: tr,
		source:    src,
		mgr:       mgr,
	}
	s.rp = s.buildReverseProxy()
	return s, nil
}

// Manager exposes the session manager for tests and the mobile wrapper.
func (s *Server) Manager() *session.Manager { return s.mgr }

// Config returns the finalized config copy.
func (s *Server) Config() config.Config { return *s.cfg }

// Status returns the current lightweight status snapshot.
func (s *Server) Status() stats.Snapshot { return s.mgr.Status() }

// Close releases sessions, prefetch goroutines and idle upstream connections.
func (s *Server) Close() {
	s.mgr.Close()
	s.transport.CloseIdleConnections()
}

func (s *Server) Handler() http.Handler { return http.HandlerFunc(s.serveHTTP) }

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if strings.HasPrefix(p, "/__ebcache/") {
		s.handleLocal(w, r)
		return
	}
	if s.handleMediaRequest(w, r) {
		return
	}
	s.rp.ServeHTTP(w, r)
	if isPlaybackStoppedPath(p) {
		s.mgr.NotifyStop()
	}
}

func (s *Server) handleLocal(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRemote(r.RemoteAddr) {
		http.Error(w, "local management endpoint is loopback-only", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	switch r.URL.Path {
	case "/__ebcache/status":
		snap := s.mgr.Status()
		fb := s.mgr.Feedback()
		payload := struct {
			*stats.Snapshot
			SessionID                 string `json:"sessionId,omitempty"`
			MediaSessionID            string `json:"mediaSessionId,omitempty"`
			ForwardHighWatermarkBytes int64  `json:"forwardHighWatermarkBytes"`
			ForwardLowWatermarkBytes  int64  `json:"forwardLowWatermarkBytes"`
		}{
			Snapshot:                  &snap,
			SessionID:                 fb.SessionID,
			MediaSessionID:            fb.MediaSessionID,
			ForwardHighWatermarkBytes: fb.ForwardHighWatermarkBytes,
			ForwardLowWatermarkBytes:  fb.ForwardLowWatermarkBytes,
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(payload)
	case "/__ebcache/feedback":
		// Legacy fields stay at the top level for EmbyBond v0.5.19 loopback
		// compatibility; protocol v1 fields are included as a compatible
		// superset. Remote co-scheduling uses POST /__embybond/cache-feedback/v1.
		fb := s.mgr.Feedback()
		v1 := s.mgr.FeedbackV1()
		payload := struct {
			*session.CacheFeedback
			ProtocolVersion      int      `json:"protocol_version"`
			DeviceID             string   `json:"device_id"`
			Seq                  uint64   `json:"seq"`
			PlaybackRate         *float64 `json:"playback_rate"`
			Paused               *bool    `json:"paused"`
			StarvationDurationMs int64    `json:"starvation_duration_ms"`
		}{
			CacheFeedback:        &fb,
			ProtocolVersion:      1,
			DeviceID:             v1.DeviceID,
			Seq:                  v1.Seq,
			PlaybackRate:         v1.PlaybackRate,
			Paused:               v1.Paused,
			StarvationDurationMs: v1.StarvationDurationMs,
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(payload)
	case "/__ebcache/healthz":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	default:
		http.NotFound(w, r)
	}
}

// handleMediaRequest serves cacheable ranged media and strict full-file GETs.
// It returns false whenever the request should go through transparent
// pass-through instead.
func (s *Server) handleMediaRequest(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	if !isMediaCandidate(r) {
		if reason := uncachedMediaReason(r); reason != "" {
			s.mgr.NoteUnused(reason)
		}
		return false
	}
	spec := httprange.Parse(r.Header.Get("Range"))
	fullGET := !spec.Present
	if spec.Present && (!spec.Valid || spec.Multi || !spec.UnitBytes) {
		s.mgr.NoteUnused("不支持的 Range 形式，已透明转发")
		return false
	}
	if strings.TrimSpace(r.Header.Get("If-Range")) != "" {
		// Let upstream validate If-Range against its current entity.
		s.mgr.NoteUnused("If-Range 条件请求已透明转发")
		return false
	}
	key := sessionKey(r)
	headers := upstreamHeaders(r.Header)
	if sess := s.mgr.Get(key); sess != nil {
		if sess.Handle(w, r, spec, headers, fullGET) {
			return true
		}
		return false
	}

	// New media identity: validate with a real 206 bytes=0-0 probe.
	pctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	info, err := s.source.Probe(pctx, headers, r.URL.Path, r.URL.RawQuery)
	cancel()
	if err != nil || info == nil {
		code := prefetch.StatusCode(err)
		s.mgr.NoteProbeFailure("未满足缓存条件，已透明转发: "+prefetch.SafeError(err),
			prefetch.IsAuthStatus(code), prefetch.IsMediaGoneStatus(code))
		if s.logf != nil && r.Context().Err() == nil {
			s.logf("media probe passed through path=%s: %s", r.URL.Path, prefetch.SafeError(err))
		}
		return false
	}
	var start, end int64
	var ok bool
	if fullGET {
		start, end, ok = 0, info.Total-1, true
	} else {
		start, end, ok = spec.Resolve(info.Total)
	}
	if !ok {
		w.Header().Set("Content-Type", info.ContentType)
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Range", "bytes */"+strconvFormatInt(info.Total))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return true
	}
	rangeLen := end - start + 1
	// A tiny tail probe before any playback session exists is a container
	// probe, not a playback start. Do not create a window at EOF for it.
	if spec.Present && start > 0 && end == info.Total-1 && rangeLen <= s.cfg.SmallProbeBytes() {
		s.mgr.NoteUnused("小型尾部探测请求，已透明转发")
		return false
	}
	sess, err := s.mgr.Create(key, *info, headers, r.URL.Path, r.URL.RawQuery, start)
	if err != nil || sess == nil {
		reason := "缓存会话创建失败，已透明转发"
		if err != nil {
			reason += "：" + prefetch.SafeError(err)
		}
		s.mgr.NoteUnused(reason)
		return false
	}
	return sess.Handle(w, r, spec, headers, fullGET)
}

func strconvFormatInt(v int64) string {
	// small helper to avoid importing strconv in multiple places
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var b [24]byte
	i := len(b)
	for v > 0 {
		i--
		b[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

func isLoopbackRemote(addr string) bool {
	host := addr
	if h, _, err := net.SplitHostPort(addr); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	if ip != nil {
		return ip.IsLoopback()
	}
	return strings.EqualFold(host, "localhost")
}

func isPlaybackStoppedPath(p string) bool {
	lp := strings.ToLower(p)
	return strings.Contains(lp, "/sessions/playing/stopped")
}
