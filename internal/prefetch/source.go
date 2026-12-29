// Package prefetch talks to the configured upstream Emby / EmbyBond server
// for media probing and ranged reads. It never logs or returns full URLs with
// query strings because Emby URLs commonly carry access tokens.
package prefetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"ebcache/internal/httprange"
)

var (
	ErrNotCacheable       = errors.New("resource is not a cacheable byte-range media")
	ErrRangeNotSupported  = errors.New("upstream ignored Range and returned full content")
	ErrEntityChanged      = errors.New("upstream media entity changed")
	ErrBadRangeResponse   = errors.New("upstream returned an unexpected range response")
	ErrRedirectNotAllowed = errors.New("upstream redirect target is not allowed")
	ErrTooManyRedirects   = errors.New("too many upstream redirects")
)

// StatusError is a non-2xx HTTP response from the upstream media endpoint.
// It intentionally carries only the numeric status code, never a URL or token.
type StatusError struct {
	Code int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("upstream range request returned HTTP %d", e.Code)
}

// StatusCode extracts the upstream HTTP status code from err, or 0.
func StatusCode(err error) int {
	var se *StatusError
	if errors.As(err, &se) {
		return se.Code
	}
	return 0
}

// IsAuthStatus reports whether code is an upstream authorization failure.
func IsAuthStatus(code int) bool {
	return code == http.StatusUnauthorized || code == http.StatusForbidden
}

// IsMediaGoneStatus reports whether code indicates the media URL is gone.
func IsMediaGoneStatus(code int) bool { return code == http.StatusNotFound || code == http.StatusGone }

// IsRetryableStatus reports whether an HTTP status deserves a backed-off retry.
func IsRetryableStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return code >= 500 && code <= 599
}

const (
	minCacheableTotal = 64 << 10
	maxRedirects      = 5
)

// MediaInfo is the validated immutable-entity metadata of a cacheable media
// resource.
type MediaInfo struct {
	Total          int64  `json:"total"`
	ETag           string `json:"etag,omitempty"`
	LastModified   string `json:"last_modified,omitempty"`
	ContentType    string `json:"content_type"`
	AcceptRanges   string `json:"accept_ranges,omitempty"`
	MediaSessionID string `json:"media_session_id,omitempty"`
}

// Changed reports whether a later upstream response proves the media entity
// is different. Missing validators are not treated as proof of change here;
// the caller already checks Content-Range start/total strictly.
func (m MediaInfo) Changed(other MediaInfo) bool {
	if m.Total != other.Total {
		return true
	}
	// Validators must match whenever either side offers one: a reconnect must
	// never splice bytes whose entity cannot be proven identical.
	if m.ETag != "" || other.ETag != "" {
		return m.ETag != other.ETag
	}
	if m.LastModified != "" || other.LastModified != "" {
		return m.LastModified != other.LastModified
	}
	return false
}

// RangeStream is an open upstream 206 response.
type RangeStream struct {
	Body           io.ReadCloser
	Start          int64
	End            int64
	Total          int64
	ETag           string
	LastModified   string
	MediaSessionID string
}

// Source is a single-upstream HTTP media client.
type Source struct {
	upstream     *url.URL
	basePath     string
	client       *http.Client
	allowedHosts map[string]bool
}

// NewSource creates a source bound to one upstream origin. redirectHosts may
// list extra hostnames allowed for redirects (credentials are stripped when
// crossing origins).
func NewSource(upstream *url.URL, transport http.RoundTripper, redirectHosts []string) *Source {
	s := &Source{
		upstream:     upstream,
		basePath:     strings.TrimRight(upstream.Path, "/"),
		allowedHosts: map[string]bool{},
	}
	for _, h := range redirectHosts {
		h = strings.ToLower(strings.TrimSpace(h))
		if h != "" {
			s.allowedHosts[h] = true
		}
	}
	s.client = &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return s
}

// Client exposes the underlying client for tests/diagnostics.
func (s *Source) Client() *http.Client { return s.client }

// TargetURL combines the configured upstream base path with the incoming
// request path and raw query.
func (s *Source) TargetURL(reqPath, rawQuery string) *url.URL {
	u := *s.upstream
	p := reqPath
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u.Path = s.basePath + p
	u.RawPath = ""
	u.RawQuery = rawQuery
	u.Fragment = ""
	return &u
}

func isRedirect(code int) bool {
	switch code {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	}
	return false
}

func stripSensitiveHeaders(h http.Header) {
	for _, k := range []string{"Authorization", "Cookie", "X-Emby-Token", "X-Emby-Authorization", "X-MediaBrowser-Token"} {
		h.Del(k)
	}
}

// redirectAllowed permits the exact same Host (scheme http/https transitions
// allowed) and configured allow-listed redirect hostnames. Different ports on
// the same IP are NOT implicitly trusted.
func (s *Source) redirectAllowed(from, to *url.URL) bool {
	if to.Scheme != "http" && to.Scheme != "https" {
		return false
	}
	if to.Host == "" {
		return false
	}
	if strings.EqualFold(from.Host, to.Host) {
		return true
	}
	return s.allowedHosts[strings.ToLower(to.Hostname())]
}

func sanitizeRequestError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		inner := ue.Err
		if inner == nil {
			return errors.New("upstream request failed")
		}
		var ne net.Error
		if errors.As(inner, &ne) && ne.Timeout() {
			return errors.New("upstream request timeout")
		}
		return fmt.Errorf("upstream request failed: %s", inner.Error())
	}
	return fmt.Errorf("upstream request failed: %s", err.Error())
}

// doRange sends a GET with a Range header and follows only allowed redirects.
func (s *Source) doRange(ctx context.Context, hdr http.Header, reqPath, rawQuery string, start, end int64) (*http.Response, error) {
	cur := s.TargetURL(reqPath, rawQuery)
	cur.Fragment = ""
	reqHeader := make(http.Header, len(hdr)+4)
	for k, vv := range hdr {
		for _, v := range vv {
			reqHeader.Add(k, v)
		}
	}
	reqHeader.Del("If-Range")
	reqHeader.Del("Range")
	reqHeader.Set("Accept-Encoding", "identity")
	if end < 0 {
		reqHeader.Set("Range", "bytes="+strconv.FormatInt(start, 10)+"-")
	} else {
		reqHeader.Set("Range", "bytes="+strconv.FormatInt(start, 10)+"-"+strconv.FormatInt(end, 10))
	}

	for hop := 0; hop <= maxRedirects; hop++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, cur.String(), nil)
		if err != nil {
			return nil, errors.New("invalid upstream request URL")
		}
		req.Header = reqHeader.Clone()
		req.Host = ""
		resp, err := s.client.Do(req)
		if err != nil {
			return nil, sanitizeRequestError(err)
		}
		if !isRedirect(resp.StatusCode) {
			return resp, nil
		}
		loc := resp.Header.Get("Location")
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if loc == "" {
			return nil, errors.New("upstream redirect without Location")
		}
		next, err := cur.Parse(loc)
		if err != nil {
			return nil, errors.New("upstream redirect has an invalid Location")
		}
		if !s.redirectAllowed(cur, next) {
			return nil, ErrRedirectNotAllowed
		}
		if !strings.EqualFold(next.Host, cur.Host) {
			stripSensitiveHeaders(reqHeader)
		}
		next.Fragment = ""
		cur = next
	}
	return nil, ErrTooManyRedirects
}

// boundedBody exposes at most the bytes declared by the current response's
// Content-Range. Bytes past that range are never read from the upstream body.
type boundedBody struct {
	rc        io.ReadCloser
	remaining int64
}

func (b *boundedBody) Read(p []byte) (int, error) {
	if b.remaining <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > b.remaining {
		p = p[:int(b.remaining)]
	}
	n, err := b.rc.Read(p)
	b.remaining -= int64(n)
	return n, err
}

func (b *boundedBody) Close() error { return b.rc.Close() }

// cacheableContentType normalizes accepted media MIME types. Some Emby /
// EmbyBond deployments serve .ts / .mpegts streams as
// "text/vnd.trolltech.linguist" because .ts collides with Qt translation
// sources in the local MIME table. Treat that known mislabel deterministically
// as MPEG-TS video instead of silently bypassing caching for every recording.
func cacheableContentType(ct string) (string, bool) {
	ct = strings.ToLower(strings.TrimSpace(ct))
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	if ct == "" {
		return "", false
	}
	if ct == "text/vnd.trolltech.linguist" {
		return "video/mp2t", true
	}
	if strings.HasPrefix(ct, "video/") || strings.HasPrefix(ct, "audio/") {
		return ct, true
	}
	switch ct {
	case "application/octet-stream", "binary/octet-stream", "application/x-matroska", "application/mp4":
		return ct, true
	}
	if strings.HasPrefix(ct, "application/x-") && !strings.Contains(ct, "mpegurl") && !strings.Contains(ct, "dash") {
		return ct, true
	}
	return "", false
}

// Probe validates that the request path supports a stable single byte range by
// issuing Range: bytes=0-0 and checking a real 206/Content-Range response.
func (s *Source) Probe(ctx context.Context, hdr http.Header, reqPath, rawQuery string) (*MediaInfo, error) {
	resp, err := s.doRange(ctx, hdr, reqPath, rawQuery, 0, 0)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		code := resp.StatusCode
		if IsAuthStatus(code) || IsMediaGoneStatus(code) || IsRetryableStatus(code) {
			return nil, &StatusError{Code: code}
		}
		return nil, fmt.Errorf("%w: status %d for probe", ErrNotCacheable, code)
	}
	if enc := strings.TrimSpace(resp.Header.Get("Content-Encoding")); enc != "" && !strings.EqualFold(enc, "identity") {
		return nil, fmt.Errorf("%w: content-encoding %s", ErrNotCacheable, enc)
	}
	if ar := strings.TrimSpace(resp.Header.Get("Accept-Ranges")); strings.EqualFold(ar, "none") {
		return nil, fmt.Errorf("%w: Accept-Ranges none", ErrNotCacheable)
	}
	start, end, total, ok := httprange.ParseContentRange(resp.Header.Get("Content-Range"))
	if !ok || start != 0 || end != 0 || total <= 0 {
		return nil, fmt.Errorf("%w: invalid Content-Range for probe", ErrNotCacheable)
	}
	if total < minCacheableTotal {
		return nil, fmt.Errorf("%w: media too small", ErrNotCacheable)
	}
	ct, okCT := cacheableContentType(resp.Header.Get("Content-Type"))
	if !okCT {
		return nil, fmt.Errorf("%w: content-type %s", ErrNotCacheable, resp.Header.Get("Content-Type"))
	}
	if resp.ContentLength >= 0 && resp.ContentLength != 1 {
		return nil, fmt.Errorf("%w: probe Content-Length %d", ErrNotCacheable, resp.ContentLength)
	}
	var one [1]byte
	if _, err := io.ReadFull(resp.Body, one[:]); err != nil {
		return nil, fmt.Errorf("%w: probe body incomplete", ErrNotCacheable)
	}
	return &MediaInfo{
		Total:          total,
		ETag:           strings.TrimSpace(resp.Header.Get("ETag")),
		LastModified:   strings.TrimSpace(resp.Header.Get("Last-Modified")),
		ContentType:    ct,
		AcceptRanges:   resp.Header.Get("Accept-Ranges"),
		MediaSessionID: strings.TrimSpace(resp.Header.Get("X-EmbyBond-Media-Id")),
	}, nil
}

// OpenRange opens a single ranged GET starting at start. If end < 0 the request
// is open-ended ("bytes=start-"); otherwise it is bounded. The response is
// validated against expect before any byte is accepted.
func (s *Source) OpenRange(ctx context.Context, hdr http.Header, reqPath, rawQuery string, start, end int64, expect MediaInfo) (*RangeStream, error) {
	if start < 0 || start >= expect.Total {
		return nil, ErrBadRangeResponse
	}
	if end >= 0 && end < start {
		return nil, ErrBadRangeResponse
	}
	resp, err := s.doRange(ctx, hdr, reqPath, rawQuery, start, end)
	if err != nil {
		return nil, err
	}
	fail := func(e error) (*RangeStream, error) {
		_ = resp.Body.Close()
		return nil, e
	}
	switch resp.StatusCode {
	case http.StatusPartialContent:
		// continue validation
	case http.StatusOK:
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return fail(ErrRangeNotSupported)
	case http.StatusRequestedRangeNotSatisfiable:
		return fail(ErrBadRangeResponse)
	default:
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return fail(&StatusError{Code: resp.StatusCode})
	}
	if enc := strings.TrimSpace(resp.Header.Get("Content-Encoding")); enc != "" && !strings.EqualFold(enc, "identity") {
		return fail(fmt.Errorf("%w: content-encoding %s", ErrBadRangeResponse, enc))
	}
	crStart, crEnd, crTotal, ok := httprange.ParseContentRange(resp.Header.Get("Content-Range"))
	if !ok || crStart != start || crTotal != expect.Total || crEnd < crStart || crEnd >= crTotal {
		return fail(ErrBadRangeResponse)
	}
	if end >= 0 {
		if crEnd > end {
			return fail(ErrBadRangeResponse)
		}
		if end < crTotal-1 && crEnd != end {
			return fail(ErrBadRangeResponse)
		}
	}
	if resp.ContentLength >= 0 && resp.ContentLength != crEnd-crStart+1 {
		return fail(ErrBadRangeResponse)
	}
	etag := strings.TrimSpace(resp.Header.Get("ETag"))
	lm := strings.TrimSpace(resp.Header.Get("Last-Modified"))
	got := MediaInfo{Total: crTotal, ETag: etag, LastModified: lm, ContentType: resp.Header.Get("Content-Type")}
	if expect.Changed(got) {
		return fail(ErrEntityChanged)
	}
	declared := crEnd - crStart + 1
	return &RangeStream{
		Body:           &boundedBody{rc: resp.Body, remaining: declared},
		Start:          crStart,
		End:            crEnd,
		Total:          crTotal,
		ETag:           etag,
		LastModified:   lm,
		MediaSessionID: strings.TrimSpace(resp.Header.Get("X-EmbyBond-Media-Id")),
	}, nil
}

// SafeError returns a log/status-safe error string (never includes a full URL
// or query string).
func SafeError(err error) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "upstream timeout"
	case errors.Is(err, ErrEntityChanged):
		return "upstream media entity changed"
	case errors.Is(err, ErrNotCacheable):
		return err.Error()
	case errors.Is(err, ErrRangeNotSupported):
		return "upstream ignored Range (returned 200)"
	case errors.Is(err, ErrBadRangeResponse):
		if err == ErrBadRangeResponse {
			return "upstream returned unexpected range response"
		}
		return err.Error()
	case errors.Is(err, ErrRedirectNotAllowed):
		return "upstream redirect target not allowed"
	case errors.Is(err, ErrTooManyRedirects):
		return "too many upstream redirects"
	}
	var se *StatusError
	if errors.As(err, &se) {
		switch {
		case IsAuthStatus(se.Code):
			return fmt.Sprintf("upstream authorization failed (HTTP %d)", se.Code)
		case IsMediaGoneStatus(se.Code):
			return fmt.Sprintf("upstream media address may be invalid (HTTP %d)", se.Code)
		case IsRetryableStatus(se.Code):
			return fmt.Sprintf("upstream temporarily unavailable (HTTP %d)", se.Code)
		default:
			return fmt.Sprintf("upstream returned HTTP %d", se.Code)
		}
	}
	msg := err.Error()
	// Defensive scrub: drop any accidental URL/query material.
	if i := strings.Index(msg, "://"); i >= 0 {
		if q := strings.IndexAny(msg[i:], "?#"); q >= 0 {
			msg = msg[:i+q]
		}
	}
	return msg
}
