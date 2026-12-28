package proxy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

const maxRewriteBody = 4 << 20

var hopByHopHeaders = map[string]bool{
	"connection":          true,
	"keep-alive":          true,
	"proxy-authenticate":  true,
	"proxy-authorization": true,
	"te":                  true,
	"trailer":             true,
	"transfer-encoding":   true,
	"upgrade":             true,
	"proxy-connection":    true,
	"http2-settings":      true,
}

// isMediaCandidate applies conservative path heuristics. Final cacheability is
// always decided by the upstream 206 probe, never by extension alone.
func isMediaCandidate(r *http.Request) bool {
	p := strings.ToLower(r.URL.Path)
	if p == "" || p == "/" {
		return false
	}
	// HLS/DASH/segments/subtitles/statics are explicitly pass-through in v0.1.
	for _, suf := range []string{".m3u8", ".mpd", ".m4s", ".ts", ".vtt", ".srt", ".ass", ".ssa", ".sub", ".idx"} {
		if strings.HasSuffix(p, suf) {
			return false
		}
	}
	if strings.Contains(p, "/hls") || strings.Contains(p, "/dash/") {
		return false
	}
	if strings.Contains(p, "/livetv") || strings.Contains(p, "/live/") {
		return false
	}
	q := r.URL.Query()
	if q.Get("LiveStreamId") != "" {
		return false
	}
	// EmbyBond's own media mapping endpoint is always a media candidate.
	if strings.HasPrefix(p, "/__embybond/media/") {
		return true
	}
	if strings.Contains(p, "/videos/") || strings.Contains(p, "/video/") {
		if strings.Contains(p, "/stream") || strings.Contains(p, "/original") || strings.Contains(p, "/download") {
			return true
		}
	}
	if strings.Contains(p, "/items/") && strings.Contains(p, "/download") {
		return true
	}
	switch path.Ext(p) {
	case ".mp4", ".mkv", ".webm", ".mov", ".m4v", ".avi", ".flv", ".wmv",
		".m2ts", ".mpg", ".mpeg", ".flac", ".mp3", ".m4a", ".aac", ".ogg":
		return true
	}
	return false
}

// uncachedMediaReason explains why a media-like request is deliberately not
// cached. It returns "" for non-media API/static requests so they do not
// overwrite the status page with unrelated reasons.
func uncachedMediaReason(r *http.Request) string {
	p := strings.ToLower(r.URL.Path)
	if p == "" || p == "/" {
		return ""
	}
	for _, suf := range []string{".m3u8", ".mpd"} {
		if strings.HasSuffix(p, suf) {
			return "HLS/DASH 流媒体本轮不支持缓存"
		}
	}
	for _, suf := range []string{".m4s", ".ts"} {
		if strings.HasSuffix(p, suf) {
			return "HLS/DASH 分段请求不缓存"
		}
	}
	for _, suf := range []string{".vtt", ".srt", ".ass", ".ssa", ".sub", ".idx"} {
		if strings.HasSuffix(p, suf) {
			return "字幕/索引请求不缓存"
		}
	}
	if strings.Contains(p, "/hls") || strings.Contains(p, "/dash/") {
		return "HLS/DASH 流媒体本轮不支持缓存"
	}
	if strings.Contains(p, "/livetv") || strings.Contains(p, "/live/") || r.URL.Query().Get("LiveStreamId") != "" {
		return "直播流不缓存"
	}
	return ""
}

func isCredentialQueryKey(k string) bool {
	switch strings.ToLower(k) {
	case "api_key", "x-emby-token", "token", "access_token", "x-mediabrowser-token":
		return true
	}
	return false
}

// contentQueryFingerprint hashes all non-credential query parameters so media
// versions with different tags/sources/transcode arguments never share a cache
// session, without storing raw query values in the session key.
func contentQueryFingerprint(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	var parts []string
	for k, vv := range q {
		if isCredentialQueryKey(k) {
			continue
		}
		for _, v := range vv {
			parts = append(parts, k+"="+v)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	sort.Strings(parts)
	sum := sha256.Sum256([]byte(strings.Join(parts, "&")))
	return hex.EncodeToString(sum[:8])
}

// sessionKey isolates cache sessions by media path, all content-affecting
// query parameters, and a hash of the caller's Emby credential (never logged).
// Different accounts therefore cannot read each other's cached media.
func sessionKey(r *http.Request) string {
	var b strings.Builder
	p := r.URL.Path
	if strings.HasPrefix(p, "/__embybond/media/") {
		b.WriteString("ebm:")
		b.WriteString(p)
	} else {
		b.WriteString("url:")
		b.WriteString(p)
	}
	if qf := contentQueryFingerprint(r.URL.Query()); qf != "" {
		b.WriteString("?q=")
		b.WriteString(qf)
	}
	b.WriteString("|auth:")
	b.WriteString(authFingerprint(r))
	return b.String()
}

func authFingerprint(r *http.Request) string {
	h := sha256.New()
	has := false
	write := func(k, v string) {
		if strings.TrimSpace(v) == "" {
			return
		}
		has = true
		h.Write([]byte(k))
		h.Write([]byte{0})
		h.Write([]byte(v))
		h.Write([]byte{0})
	}
	for _, k := range []string{"X-Emby-Token", "X-Emby-Authorization", "Authorization", "X-MediaBrowser-Token", "Cookie"} {
		vals := r.Header.Values(k)
		if len(vals) > 0 {
			write(k, strings.Join(vals, "; "))
		}
	}
	q := r.URL.Query()
	var qkeys []string
	for k := range q {
		if isCredentialQueryKey(k) {
			qkeys = append(qkeys, k)
		}
	}
	sort.Strings(qkeys)
	for _, k := range qkeys {
		for _, v := range q[k] {
			write(strings.ToLower(k), v)
		}
	}
	if !has {
		return "anon"
	}
	sum := h.Sum(nil)
	return hex.EncodeToString(sum[:8])
}

// upstreamHeaders clones request headers for prefetch/probe requests: no Range
// (the source sets it), no If-Range, no hop-by-hop headers and no Accept-Encoding
// (identity is requested explicitly).
func upstreamHeaders(in http.Header) http.Header {
	dynamic := map[string]bool{}
	for _, v := range in.Values("Connection") {
		for _, part := range strings.Split(v, ",") {
			if p := strings.ToLower(strings.TrimSpace(part)); p != "" {
				dynamic[p] = true
			}
		}
	}
	out := make(http.Header, len(in))
	for k, vv := range in {
		lk := strings.ToLower(k)
		if hopByHopHeaders[lk] || dynamic[lk] {
			continue
		}
		switch lk {
		case "range", "if-range", "accept-encoding", "host", "content-length", "expect":
			continue
		}
		cp := make([]string, len(vv))
		copy(cp, vv)
		out[http.CanonicalHeaderKey(k)] = cp
	}
	return out
}

func (s *Server) buildReverseProxy() *httputil.ReverseProxy {
	target := s.upstream
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			// Critical for EmbyBond: it builds its media mapping Location from
			// the inbound Host header. Preserving the player's Host (the
			// EBCache loopback address) keeps the player pointed at EBCache.
			// It also makes upstream-generated absolute URLs reference us.
			pr.Out.Host = pr.In.Host
		},
		Transport:      s.transport,
		FlushInterval:  100 * time.Millisecond,
		ModifyResponse: s.modifyResponse,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if s.logf != nil && r.Context().Err() == nil {
				s.logf("upstream pass-through error path=%s", r.URL.Path)
			}
			http.Error(w, "Upstream connection failed", http.StatusBadGateway)
		},
	}
}

func localBaseFor(inHost string, cfgListen string) string {
	h := strings.TrimSpace(inHost)
	if h == "" {
		h = cfgListen
	}
	return "http://" + h
}

// rewriteUpstreamURL rewrites an absolute (or protocol-relative) URL that
// points at the configured upstream origin so the player stays on EBCache.
func rewriteUpstreamURL(v string, upstream *url.URL, localBase string) (string, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return v, false
	}
	u, err := url.Parse(v)
	if err != nil || u.Host == "" {
		return v, false
	}
	if !strings.EqualFold(u.Host, upstream.Host) {
		return v, false
	}
	if u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https" {
		return v, false
	}
	p := u.EscapedPath()
	if p == "" {
		p = "/"
	}
	out := localBase + p
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	if u.Fragment != "" {
		out += "#" + u.Fragment
	}
	return out, true
}

func rewriteBodyURLs(data []byte, upstream *url.URL, localBase string) []byte {
	origins := []string{upstream.Scheme + "://" + upstream.Host}
	other := "https://"
	if upstream.Scheme == "https" {
		other = "http://"
	}
	origins = append(origins, other+upstream.Host)
	for _, o := range origins {
		if o != "" && o != localBase {
			data = bytes.ReplaceAll(data, []byte(o), []byte(localBase))
		}
	}
	return data
}

type prefixReadCloser struct {
	io.Reader
	io.Closer
}

func (s *Server) modifyResponse(resp *http.Response) error {
	if resp == nil {
		return nil
	}
	inHost := ""
	if resp.Request != nil {
		inHost = resp.Request.Host
	}
	localBase := localBaseFor(inHost, s.cfg.Listen)

	for _, hk := range []string{"Location", "Content-Location"} {
		if v := resp.Header.Get(hk); v != "" {
			if nv, ok := rewriteUpstreamURL(v, s.upstream, localBase); ok {
				resp.Header.Set(hk, nv)
			}
		}
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	enc := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	rewriteBody := strings.Contains(ct, "json") || strings.HasPrefix(ct, "text/") || strings.Contains(ct, "xml")
	if !rewriteBody || (enc != "" && enc != "identity") || resp.Body == nil || resp.Body == http.NoBody {
		return nil
	}
	if resp.ContentLength > maxRewriteBody {
		return nil
	}
	orig := resp.Body
	data, err := io.ReadAll(io.LimitReader(orig, maxRewriteBody+1))
	if err != nil {
		resp.Body = &prefixReadCloser{Reader: io.MultiReader(bytes.NewReader(data), orig), Closer: orig}
		return nil
	}
	if len(data) > maxRewriteBody {
		resp.Body = &prefixReadCloser{Reader: io.MultiReader(bytes.NewReader(data), orig), Closer: orig}
		return nil
	}
	_ = orig.Close()
	nb := rewriteBodyURLs(data, s.upstream, localBase)
	if len(nb) != len(data) {
		resp.ContentLength = int64(len(nb))
		resp.Header.Set("Content-Length", strconv.Itoa(len(nb)))
		resp.TransferEncoding = nil
	}
	resp.Body = io.NopCloser(bytes.NewReader(nb))
	return nil
}
