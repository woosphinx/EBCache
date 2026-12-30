package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"ebcache/internal/config"
	"ebcache/internal/httprange"
	"ebcache/internal/stats"
)

// patternData is a deterministic non-periodic-aligned byte source (period is
// 1 MiB - 7 so a 1 MiB block offset mistake cannot accidentally match).
type patternData struct{ p []byte }

func newPattern() *patternData {
	const n = (1 << 20) - 7
	p := make([]byte, n)
	rng := rand.New(rand.NewSource(20261228))
	if _, err := rng.Read(p); err != nil {
		panic(err)
	}
	return &patternData{p: p}
}

func (pd *patternData) fill(dst []byte, off int64) {
	n := int64(len(pd.p))
	for len(dst) > 0 {
		pos := int(off % n)
		c := copy(dst, pd.p[pos:])
		dst = dst[c:]
		off += int64(c)
	}
}

func (pd *patternData) equal(buf []byte, off int64) bool {
	n := int64(len(pd.p))
	for len(buf) > 0 {
		pos := int(off % n)
		c := len(pd.p) - pos
		if c > len(buf) {
			c = len(buf)
		}
		if !bytes.Equal(buf[:c], pd.p[pos:pos+c]) {
			return false
		}
		buf = buf[c:]
		off += int64(c)
	}
	return true
}

type fakeUpstream struct {
	t     *testing.T
	pd    *patternData
	total int64
	rate  float64 // bytes/sec; 0 unlimited

	mu            sync.Mutex
	outage        bool
	ignoreRange   bool
	mediaID       string
	rangeReqs     int64
	longRangeReqs int64
	bytesServed   int64
	lastHost      string
	srv           *httptest.Server
}

func newFakeUpstream(t *testing.T, total int64, rate float64) *fakeUpstream {
	f := &fakeUpstream{t: t, pd: newPattern(), total: total, rate: rate}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeUpstream) URL() string { return f.srv.URL }

func (f *fakeUpstream) setOutage(v bool) {
	f.mu.Lock()
	f.outage = v
	f.mu.Unlock()
	if v {
		f.srv.CloseClientConnections()
	}
}

func (f *fakeUpstream) setIgnoreRange(v bool) {
	f.mu.Lock()
	f.ignoreRange = v
	f.mu.Unlock()
}

func (f *fakeUpstream) setMediaID(id string) {
	f.mu.Lock()
	f.mediaID = id
	f.mu.Unlock()
}

func (f *fakeUpstream) bytes() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bytesServed
}

func (f *fakeUpstream) longReqs() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.longRangeReqs
}

func (f *fakeUpstream) rangeReqCount() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rangeReqs
}

func (f *fakeUpstream) upstreamHost() string {
	u, _ := url.Parse(f.srv.URL)
	return u.Host
}

func (f *fakeUpstream) handle(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/embybond-sim/PlaybackInfo":
		// Mimics EmbyBond: media mapping Location uses the inbound Host,
		// which must be the player's EBCache loopback host:port.
		f.mu.Lock()
		f.lastHost = r.Host
		f.mu.Unlock()
		w.Header().Set("Location", "http://"+r.Host+"/__embybond/media/abc")
		w.WriteHeader(http.StatusFound)
		return
	case "/api/absolute-location":
		w.Header().Set("Location", "http://"+f.upstreamHost()+"/Videos/1/stream?x=1")
		w.WriteHeader(http.StatusFound)
		return
	case "/api/json":
		body := fmt.Sprintf(`{"Url":"http://%s/Videos/1/stream?api_key=abc","Ok":true}`, f.upstreamHost())
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
		return
	case "/Users/AuthenticateByName":
		body, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.Header.Get("X-Emby-Authorization") != "MediaBrowser Token=abc" || !bytes.Contains(body, []byte("Pw")) {
			http.Error(w, "bad login passthrough", http.StatusBadRequest)
			return
		}
		w.Header().Set("Set-Cookie", "EmbySession=xyz; Path=/")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"AccessToken":"tok-123","User":{"Id":"u1"}}`)
		return
	case "/Sessions/Playing/Stopped":
		w.WriteHeader(http.StatusNoContent)
		return
	case "/__embybond/media/abc", "/movie.mp4", "/Videos/1/stream":
		f.serveMedia(w, r)
		return
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeUpstream) serveMedia(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	outage := f.outage
	ignore := f.ignoreRange
	rate := f.rate
	mediaID := f.mediaID
	f.mu.Unlock()
	if outage {
		http.Error(w, "simulated outage", http.StatusServiceUnavailable)
		return
	}
	if mediaID != "" {
		w.Header().Set("X-EmbyBond-Media-Id", mediaID)
	}
	rangeHdr := strings.TrimSpace(r.Header.Get("Range"))
	spec := httprange.Parse(rangeHdr)
	ct := "video/mp4"

	writeFull := func() {
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Last-Modified", "Mon, 01 Dec 2025 00:00:00 GMT")
		w.Header().Set("Content-Length", fmt.Sprint(f.total))
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodHead {
			return
		}
		f.stream(w, r, 0, f.total, rate)
	}

	if ignore || rangeHdr == "" {
		writeFull()
		return
	}
	if spec.Multi || !spec.Valid {
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", f.total))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	start, end, ok := spec.Resolve(f.total)
	if !ok {
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", f.total))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	length := end - start + 1
	f.mu.Lock()
	f.rangeReqs++
	if length > 64<<10 {
		f.longRangeReqs++
	}
	f.mu.Unlock()
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("ETag", `"v1"`)
	w.Header().Set("Last-Modified", "Mon, 01 Dec 2025 00:00:00 GMT")
	w.Header().Set("Content-Range", httprange.FormatContentRange(start, end, f.total))
	w.Header().Set("Content-Length", fmt.Sprint(length))
	w.WriteHeader(http.StatusPartialContent)
	if r.Method == http.MethodHead {
		return
	}
	f.stream(w, r, start, length, rate)
}

func (f *fakeUpstream) stream(w http.ResponseWriter, r *http.Request, start, length int64, rate float64) {
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 32<<10)
	written := int64(0)
	begin := time.Now()
	ctx := r.Context()
	for written < length {
		select {
		case <-ctx.Done():
			return
		default:
		}
		f.mu.Lock()
		down := f.outage
		f.mu.Unlock()
		if down {
			return
		}
		n := int64(len(buf))
		if length-written < n {
			n = length - written
		}
		f.pd.fill(buf[:n], start+written)
		wn, err := w.Write(buf[:n])
		if err != nil {
			return
		}
		written += int64(wn)
		f.mu.Lock()
		f.bytesServed += int64(wn)
		f.mu.Unlock()
		if flusher != nil {
			flusher.Flush()
		}
		if rate > 0 {
			want := time.Duration(float64(written) / rate * float64(time.Second))
			if d := want - time.Since(begin); d > 0 {
				timer := time.NewTimer(d)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
		}
	}
}

func testConfig(upstream string) config.Config {
	cfg := config.Default()
	cfg.Upstream = upstream
	cfg.Listen = "127.0.0.1:0"
	cfg.Cache.Mode = config.ModeMemory
	cfg.Cache.CapacityMiB = 128
	cfg.Cache.BlockKiB = 1024
	cfg.Cache.BackwardMiB = 16
	cfg.Prefetch.ChunkKiB = 64
	cfg.Prefetch.HighWatermark = 0.95
	cfg.Prefetch.LowWatermark = 0.75
	cfg.Prefetch.PauseTimeoutSec = 20
	cfg.Session.IdleTimeoutSec = 120
	cfg.Session.StopGraceSec = 2
	cfg.Session.MaxSessions = 1
	cfg.Session.SmallProbeKiB = 1024
	return cfg
}

func newProxy(t *testing.T, cfg config.Config) (*Server, *httptest.Server) {
	t.Helper()
	srv, err := New(cfg)
	if err != nil {
		t.Fatalf("proxy.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		srv.Close()
	})
	return srv, ts
}

func getStatus(t *testing.T, proxyURL string) stats.Snapshot {
	t.Helper()
	resp, err := http.Get(proxyURL + "/__ebcache/status")
	if err != nil {
		t.Fatalf("status request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status code %d", resp.StatusCode)
	}
	var snap stats.Snapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	return snap
}

func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func TestRangeSemanticsAndPassthrough(t *testing.T) {
	const total = 16 << 20

	t.Run("closed-range", func(t *testing.T) {
		up := newFakeUpstream(t, total, 0)
		_, ts := newProxy(t, testConfig(up.URL()))
		req, _ := http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
		req.Header.Set("Range", "bytes=1000-2000")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 206 {
			t.Fatalf("status=%d want 206", resp.StatusCode)
		}
		if got := resp.Header.Get("Content-Range"); got != fmt.Sprintf("bytes 1000-2000/%d", total) {
			t.Fatalf("Content-Range=%q", got)
		}
		body, _ := io.ReadAll(resp.Body)
		if len(body) != 1001 || !up.pd.equal(body, 1000) {
			t.Fatalf("body mismatch len=%d", len(body))
		}
	})

	t.Run("suffix-range-passthrough-tail-probe", func(t *testing.T) {
		up := newFakeUpstream(t, total, 0)
		_, ts := newProxy(t, testConfig(up.URL()))
		req, _ := http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
		req.Header.Set("Range", "bytes=-1024")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 206 {
			t.Fatalf("status=%d", resp.StatusCode)
		}
		if got := resp.Header.Get("Content-Range"); got != fmt.Sprintf("bytes %d-%d/%d", total-1024, total-1, total) {
			t.Fatalf("Content-Range=%q", got)
		}
		body, _ := io.ReadAll(resp.Body)
		if len(body) != 1024 || !up.pd.equal(body, total-1024) {
			t.Fatal("suffix body mismatch")
		}
		// Tail probe before a session must not create a window at EOF.
		if st := getStatus(t, ts.URL); st.ActiveSessions != 0 {
			t.Fatalf("tail probe created %d sessions", st.ActiveSessions)
		}
	})

	t.Run("open-ended-range-cached", func(t *testing.T) {
		up := newFakeUpstream(t, total, 0)
		_, ts := newProxy(t, testConfig(up.URL()))
		req, _ := http.NewRequest("GET", ts.URL+"/Videos/1/stream", nil)
		req.Header.Set("Range", "bytes=1000-")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 206 {
			t.Fatalf("status=%d", resp.StatusCode)
		}
		if resp.ContentLength != total-1000 {
			t.Fatalf("Content-Length=%d", resp.ContentLength)
		}
		buf := make([]byte, 256<<10)
		if _, err := io.ReadFull(resp.Body, buf); err != nil {
			t.Fatal(err)
		}
		if !up.pd.equal(buf, 1000) {
			t.Fatal("open-ended body mismatch")
		}
		waitFor(t, 5*time.Second, "prefetch fills", func() bool {
			return getStatus(t, ts.URL).ContiguousForwardBytes > 4<<20
		})
	})

	t.Run("416-range-not-satisfiable", func(t *testing.T) {
		up := newFakeUpstream(t, total, 0)
		_, ts := newProxy(t, testConfig(up.URL()))
		req, _ := http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", total+100))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 416 {
			t.Fatalf("status=%d want 416", resp.StatusCode)
		}
		if got := resp.Header.Get("Content-Range"); got != fmt.Sprintf("bytes */%d", total) {
			t.Fatalf("Content-Range=%q", got)
		}
	})

	t.Run("if-range-passthrough", func(t *testing.T) {
		up := newFakeUpstream(t, total, 0)
		_, ts := newProxy(t, testConfig(up.URL()))
		before := up.rangeReqCount()
		req, _ := http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
		req.Header.Set("Range", "bytes=0-99")
		req.Header.Set("If-Range", `"v1"`)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 206 || len(body) != 100 || !up.pd.equal(body, 0) {
			t.Fatalf("If-Range passthrough failed status=%d len=%d", resp.StatusCode, len(body))
		}
		if up.rangeReqCount()-before != 1 {
			t.Fatalf("expected exactly one upstream range request, got %d", up.rangeReqCount()-before)
		}
		if st := getStatus(t, ts.URL); st.ActiveSessions != 0 {
			t.Fatalf("If-Range should not create session, got %d", st.ActiveSessions)
		}
	})

	t.Run("multi-range-passthrough", func(t *testing.T) {
		up := newFakeUpstream(t, total, 0)
		_, ts := newProxy(t, testConfig(up.URL()))
		req, _ := http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
		req.Header.Set("Range", "bytes=0-1,5-6")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 416 {
			t.Fatalf("expected upstream 416 for multi-range pass-through, got %d", resp.StatusCode)
		}
		if st := getStatus(t, ts.URL); st.ActiveSessions != 0 {
			t.Fatalf("multi-range should not create session")
		}
	})

	t.Run("head-passthrough", func(t *testing.T) {
		up := newFakeUpstream(t, total, 0)
		_, ts := newProxy(t, testConfig(up.URL()))
		req, _ := http.NewRequest("HEAD", ts.URL+"/movie.mp4", nil)
		req.Header.Set("Range", "bytes=0-0")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 206 || resp.Header.Get("Content-Range") != fmt.Sprintf("bytes 0-0/%d", total) {
			t.Fatalf("HEAD passthrough status=%d CR=%q", resp.StatusCode, resp.Header.Get("Content-Range"))
		}
		if st := getStatus(t, ts.URL); st.ActiveSessions != 0 {
			t.Fatalf("HEAD should not create session")
		}
	})

	t.Run("upstream-ignores-range-200-not-cached", func(t *testing.T) {
		up := newFakeUpstream(t, total, 0)
		up.setIgnoreRange(true)
		_, ts := newProxy(t, testConfig(up.URL()))
		req, _ := http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
		req.Header.Set("Range", "bytes=100-200")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("status=%d want pass-through 200", resp.StatusCode)
		}
		if resp.ContentLength != total {
			t.Fatalf("Content-Length=%d want full %d", resp.ContentLength, total)
		}
		buf := make([]byte, 64)
		if _, err := io.ReadFull(resp.Body, buf); err != nil {
			t.Fatal(err)
		}
		// Must be bytes from offset 0 of the full response, not offset 100.
		if !up.pd.equal(buf, 0) {
			t.Fatal("200 response mis-treated as offset data")
		}
		if st := getStatus(t, ts.URL); st.ActiveSessions != 0 || st.CacheUsedBytes != 0 {
			t.Fatalf("200 response was cached: %+v", st)
		}
	})
}

func TestSeekInsideAndOutsideCache(t *testing.T) {
	const total = 64 << 20
	up := newFakeUpstream(t, total, 0) // fast upstream for seek test
	cfg := testConfig(up.URL())
	cfg.Cache.CapacityMiB = 32
	cfg.Cache.BackwardMiB = 4
	cfg.Prefetch.HighWatermark = 0.85
	cfg.Prefetch.LowWatermark = 0.65
	_, ts := newProxy(t, cfg)

	// Start playback at 0 with a tiny request; prefetch fills the window.
	req, _ := http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
	req.Header.Set("Range", "bytes=0-100")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 206 {
		t.Fatalf("initial status=%d", resp.StatusCode)
	}
	waitFor(t, 10*time.Second, "initial prefetch window", func() bool {
		return getStatus(t, ts.URL).ContiguousForwardBytes >= 16<<20
	})
	status := getStatus(t, ts.URL)
	if status.CacheUsedBytes > status.CacheCapacityBytes {
		t.Fatalf("used %d > cap %d", status.CacheUsedBytes, status.CacheCapacityBytes)
	}
	longReqsBefore := up.longReqs()

	// Seek inside cached window (non block aligned): must be served from cache
	// without issuing another upstream range request.
	inStart := int64(5<<20 + 12345)
	inEnd := inStart + (1 << 20) - 1
	req, _ = http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", inStart, inEnd))
	start := time.Now()
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if time.Since(start) > 2*time.Second {
		t.Fatalf("in-cache seek took too long: %v", time.Since(start))
	}
	if resp.StatusCode != 206 || int64(len(body)) != (1<<20) || !up.pd.equal(body, inStart) {
		t.Fatalf("in-cache seek status=%d len=%d", resp.StatusCode, len(body))
	}
	if up.longReqs() != longReqsBefore {
		t.Fatalf("in-cache seek went upstream: long reqs %d -> %d", longReqsBefore, up.longReqs())
	}

	// Seek outside cached window (non aligned): generation resets and new
	// window delivers correct bytes at the new offset.
	outStart := int64(40<<20 + 7777)
	longBeforeOut := up.longReqs()
	req, _ = http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-", outStart))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 512<<10)
	if _, err := io.ReadFull(resp.Body, buf); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 206 || !up.pd.equal(buf, outStart) {
		t.Fatalf("outside seek status=%d or data mismatch", resp.StatusCode)
	}
	if resp.Header.Get("Content-Range") != httprange.FormatContentRange(outStart, total-1, total) {
		t.Fatalf("outside seek Content-Range=%q", resp.Header.Get("Content-Range"))
	}
	if up.longReqs() <= longBeforeOut {
		t.Fatalf("outside seek did not start a new upstream range")
	}
	waitFor(t, 5*time.Second, "new window prefetch", func() bool {
		return getStatus(t, ts.URL).ContiguousForwardBytes >= 4<<20
	})

	// Small tail probe outside new window must pass through and not reset it.
	req, _ = http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
	req.Header.Set("Range", "bytes=-1024")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	tail, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 206 || len(tail) != 1024 || !up.pd.equal(tail, total-1024) {
		t.Fatalf("tail probe failed status=%d len=%d", resp.StatusCode, len(tail))
	}
	// Window should still serve at the new offset from cache.
	longAfterTail := up.longReqs()
	req, _ = http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", outStart+1000, outStart+1000+65535))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 206 || !up.pd.equal(body, outStart+1000) {
		t.Fatalf("after tail probe: status=%d len=%d", resp.StatusCode, len(body))
	}
	if up.longReqs() != longAfterTail {
		t.Fatalf("tail probe reset the window (new upstream req)")
	}
}

func TestEmbyBondCompatibilityAndURLRewrites(t *testing.T) {
	const total = 8 << 20
	up := newFakeUpstream(t, total, 0)
	_, ts := newProxy(t, testConfig(up.URL()))
	proxyURL, _ := url.Parse(ts.URL)
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}

	// 1) EmbyBond-style PlaybackInfo redirect: Host must be preserved so the
	// Location stays on EBCache, then the mapped media URL must be cached.
	req, _ := http.NewRequest("POST", ts.URL+"/embybond-sim/PlaybackInfo", strings.NewReader(`{}`))
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 302 {
		t.Fatalf("PlaybackInfo status=%d", resp.StatusCode)
	}
	wantLoc := ts.URL + "/__embybond/media/abc"
	if got := resp.Header.Get("Location"); got != wantLoc {
		t.Fatalf("Location=%q want %q (Host was not preserved for EmbyBond)", got, wantLoc)
	}
	up.mu.Lock()
	gotHost := up.lastHost
	up.mu.Unlock()
	if gotHost != proxyURL.Host {
		t.Fatalf("upstream saw Host=%q want proxy host %q", gotHost, proxyURL.Host)
	}
	req, _ = http.NewRequest("GET", wantLoc, nil)
	req.Header.Set("Range", "bytes=0-4095")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 206 || len(body) != 4096 || !up.pd.equal(body, 0) {
		t.Fatalf("mapped media status=%d len=%d", resp.StatusCode, len(body))
	}
	waitFor(t, 5*time.Second, "embybond media session", func() bool {
		return getStatus(t, ts.URL).ActiveSessions == 1
	})

	// 2) Absolute Location pointing at the upstream origin is rewritten.
	req, _ = http.NewRequest("GET", ts.URL+"/api/absolute-location", nil)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	wantAbs := ts.URL + "/Videos/1/stream?x=1"
	if got := resp.Header.Get("Location"); got != wantAbs {
		t.Fatalf("rewritten Location=%q want %q", got, wantAbs)
	}

	// 3) Small JSON bodies containing upstream absolute URLs are rewritten and
	// Content-Length stays consistent.
	req, _ = http.NewRequest("GET", ts.URL+"/api/json", nil)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(`"Url":"`+ts.URL+`/Videos/1/stream?api_key=abc"`)) {
		t.Fatalf("JSON body not rewritten: %s", raw)
	}
	if resp.ContentLength != int64(len(raw)) {
		t.Fatalf("Content-Length=%d len=%d", resp.ContentLength, len(raw))
	}

	// 4) Login POST, body and headers pass through unchanged.
	req, _ = http.NewRequest("POST", ts.URL+"/Users/AuthenticateByName", strings.NewReader(`{"Username":"u","Pw":"secret"}`))
	req.Header.Set("X-Emby-Authorization", "MediaBrowser Token=abc")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("login passthrough status=%d", resp.StatusCode)
	}
	if !strings.Contains(resp.Header.Get("Set-Cookie"), "EmbySession=xyz") {
		t.Fatalf("Set-Cookie not passed through: %q", resp.Header.Get("Set-Cookie"))
	}
}

func TestHybridEndToEndAndCleanup(t *testing.T) {
	const total = 24 << 20
	up := newFakeUpstream(t, total, 0)
	cfg := testConfig(up.URL())
	cfg.Cache.Mode = config.ModeHybrid
	cfg.Cache.TempDir = t.TempDir()
	cfg.Cache.CapacityMiB = 16
	cfg.Cache.HotMiB = 4
	cfg.Cache.BackwardMiB = 2
	cfg.Cache.BlockKiB = 1024
	cfg.Session.SmallProbeKiB = 64
	srv, ts := newProxy(t, cfg)

	req, _ := http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
	req.Header.Set("Range", "bytes=0-")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 2<<20)
	if _, err := io.ReadFull(resp.Body, buf); err != nil {
		t.Fatal(err)
	}
	if !up.pd.equal(buf, 0) {
		t.Fatal("hybrid body mismatch")
	}
	// Force an out-of-window seek through file-backed cold blocks.
	req2, _ := http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
	seekOff := int64(15<<20 + 333)
	req2.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", seekOff, seekOff+(1<<20)-1))
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	resp.Body.Close()
	if resp2.StatusCode != 206 || len(body2) != 1<<20 || !up.pd.equal(body2, seekOff) {
		t.Fatalf("hybrid seek status=%d len=%d", resp2.StatusCode, len(body2))
	}
	if st := getStatus(t, ts.URL); st.CacheUsedBytes > st.CacheCapacityBytes {
		t.Fatalf("hybrid used %d > cap %d", st.CacheUsedBytes, st.CacheCapacityBytes)
	}
	srv.Manager().NotifyStop()
	waitFor(t, 6*time.Second, "hybrid session release", func() bool {
		st := getStatus(t, ts.URL)
		return st.ActiveSessions == 0 && st.CacheUsedBytes == 0
	})
	entries, _ := os.ReadDir(cfg.Cache.TempDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "ebcache-") {
			t.Fatalf("temp cache file left behind: %s", e.Name())
		}
	}
}

func TestLoopbackGuard(t *testing.T) {
	if !isLoopbackRemote("127.0.0.1:12345") || !isLoopbackRemote("[::1]:12345") {
		t.Fatal("loopback addresses rejected")
	}
	if isLoopbackRemote("192.168.1.20:5555") || isLoopbackRemote("10.0.0.1:80") {
		t.Fatal("non-loopback address accepted")
	}
	if !isPlaybackStoppedPath("/Sessions/Playing/Stopped") {
		t.Fatal("stop path not recognized")
	}
	// Cache session keys isolate accounts and media versions.
	mk := func(token, source string) string {
		r := httptest.NewRequest("GET", "http://127.0.0.1/Videos/1/stream?MediaSourceId="+source+"&api_key="+token, nil)
		return sessionKey(r)
	}
	a := mk("tokenA", "src1")
	b := mk("tokenB", "src1")
	c := mk("tokenA", "src2")
	if a == b || a == c || b == c {
		t.Fatalf("session keys not isolated: %q %q %q", a, b, c)
	}
	if strings.Contains(a, "tokenA") {
		t.Fatalf("session key leaks raw token: %q", a)
	}
}

func TestHighWatermarkBoundedAndIdleRelease(t *testing.T) {
	const total = 64 << 20
	up := newFakeUpstream(t, total, 0) // unlimited upstream
	cfg := testConfig(up.URL())
	cfg.Cache.CapacityMiB = 16
	cfg.Cache.BackwardMiB = 2
	cfg.Prefetch.HighWatermark = 0.75
	cfg.Prefetch.LowWatermark = 0.50
	cfg.Prefetch.PauseTimeoutSec = 2
	cfg.Session.IdleTimeoutSec = 10
	cfg.Session.StopGraceSec = 1
	_, ts := newProxy(t, cfg)

	req, _ := http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
	req.Header.Set("Range", "bytes=0-65535")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 206 || len(body) != 65536 || !up.pd.equal(body, 0) {
		t.Fatalf("initial range status=%d len=%d", resp.StatusCode, len(body))
	}
	// forwardCap = 16 - 2 - 2 = 12 MiB, high watermark = 9 MiB.
	waitFor(t, 5*time.Second, "cache fills to high watermark", func() bool {
		return getStatus(t, ts.URL).ContiguousForwardBytes >= 8<<20
	})
	// Upstream byte counter must plateau once the high watermark is reached.
	var stable int64 = -1
	for i := 0; i < 40; i++ {
		st := getStatus(t, ts.URL)
		if st.CacheUsedBytes > st.CacheCapacityBytes {
			t.Fatalf("used %d > cap %d", st.CacheUsedBytes, st.CacheCapacityBytes)
		}
		b := up.bytes()
		if b == stable {
			break
		}
		stable = b
		time.Sleep(200 * time.Millisecond)
	}
	st := getStatus(t, ts.URL)
	if st.ContiguousForwardBytes > 9<<20+64<<10 {
		t.Fatalf("forward %d exceeded high watermark 9MiB", st.ContiguousForwardBytes)
	}
	if st.CacheUsedBytes > 16<<20 {
		t.Fatalf("used %d exceeded configured capacity", st.CacheUsedBytes)
	}
	before := up.bytes()
	time.Sleep(600 * time.Millisecond)
	if after := up.bytes(); after-before > 128<<10 {
		t.Fatalf("prefetch kept downloading at high watermark: %d bytes in 600ms", after-before)
	}
	// Client gone: session must be released after idle_timeout_sec (10s).
	waitFor(t, 14*time.Second, "idle session released", func() bool {
		s := getStatus(t, ts.URL)
		return s.ActiveSessions == 0 && s.CacheUsedBytes == 0
	})
	afterClose := up.bytes()
	time.Sleep(500 * time.Millisecond)
	if up.bytes() != afterClose {
		t.Fatalf("upstream traffic continued after idle release: %d bytes", up.bytes()-afterClose)
	}
}

// TestAcceptance_ForwardPrefetchOutageResume is the task-book key acceptance
// test: ~20 Mbps player consumption against a ~40 Mbps upstream, forward cache
// grows to >=64 MiB, 10 s upstream outage continues delivering exact bytes,
// recovery regrows the cache, and stop cancels prefetch.
func TestAcceptance_ForwardPrefetchOutageResume(t *testing.T) {
	if testing.Short() {
		t.Skip("acceptance test takes about one minute in -short mode")
	}
	const (
		total      = 512 << 20
		playerRate = 2_500_000.0 // bytes/s = 20 Mbps
		upRate     = 5_000_000.0 // bytes/s = 40 Mbps
	)
	up := newFakeUpstream(t, total, upRate)
	cfg := testConfig(up.URL())
	_, ts := newProxy(t, cfg)

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/movie.mp4", nil)
	req.Header.Set("Range", "bytes=0-")
	client := &http.Client{Transport: &http.Transport{DisableCompression: true}}
	startReq := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("player request: %v", err)
	}
	defer resp.Body.Close()
	headerLatency := time.Since(startReq)
	if resp.StatusCode != 206 {
		t.Fatalf("status=%d want 206", resp.StatusCode)
	}
	if headerLatency > 3*time.Second {
		t.Fatalf("first-byte latency %v: playback waited for cache fill", headerLatency)
	}

	readStart := time.Now()
	buf := make([]byte, 32<<10)
	var totalRead int64
	var readAtOutageStart int64
	var outageStart, restoredAt time.Time
	var outageTriggered, outageDone, resumeDone bool
	var baselineForward, restoredForward, outageRead int64
	var lastStatus stats.Snapshot
	var maxUsed int64
	lastPoll := time.Time{}
	const outageLength = 10 * time.Second

	deadline := readStart.Add(120 * time.Second)
	for time.Now().Before(deadline) && !resumeDone {
		now := time.Now()
		if now.Sub(lastPoll) >= 500*time.Millisecond {
			st := getStatus(t, ts.URL)
			lastStatus = st
			lastPoll = now
			if st.CacheUsedBytes > maxUsed {
				maxUsed = st.CacheUsedBytes
			}
			if st.CacheUsedBytes > st.CacheCapacityBytes {
				t.Fatalf("cache used %d exceeds capacity %d", st.CacheUsedBytes, st.CacheCapacityBytes)
			}
			if !outageTriggered && st.ContiguousForwardBytes >= 64<<20 {
				outageTriggered = true
				baselineForward = st.ContiguousForwardBytes
				readAtOutageStart = totalRead
				up.setOutage(true)
				outageStart = time.Now()
				t.Logf("outage start: read=%.1fMiB forward=%.1fMiB used=%.1fMiB up=%.1fMbps down=%.1fMbps",
					float64(totalRead)/(1<<20), float64(baselineForward)/(1<<20), float64(st.CacheUsedBytes)/(1<<20), st.UpstreamMbps, st.DownstreamMbps)
			} else if outageTriggered && !outageDone && time.Since(outageStart) >= outageLength {
				outageDone = true
				outageRead = totalRead - readAtOutageStart
				restoredForward = st.ContiguousForwardBytes
				restoredAt = time.Now()
				up.setOutage(false)
				t.Logf("outage end: readDuring=%.1fMiB forward=%.1fMiB reconnects=%d",
					float64(outageRead)/(1<<20), float64(restoredForward)/(1<<20), st.ReconnectCount)
			} else if outageDone && time.Since(restoredAt) >= 2*time.Second &&
				st.ContiguousForwardBytes >= restoredForward+(8<<20) {
				resumeDone = true
				t.Logf("recovered: forward=%.1fMiB reconnects=%d read=%.1fMiB",
					float64(st.ContiguousForwardBytes)/(1<<20), st.ReconnectCount, float64(totalRead)/(1<<20))
				break
			}
		}
		// Pace reads at 20 Mbps.
		allowedTime := readStart.Add(time.Duration(float64(totalRead) / playerRate * float64(time.Second)))
		if d := time.Until(allowedTime); d > 0 {
			timer := time.NewTimer(d)
			select {
			case <-ctx.Done():
				timer.Stop()
				t.Fatalf("test context deadline while pacing")
			case <-timer.C:
			}
		}
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if !up.pd.equal(buf[:n], totalRead) {
				t.Fatalf("byte mismatch at player offset %d (read %d bytes)", totalRead, n)
			}
			totalRead += int64(n)
		}
		if rerr != nil {
			t.Fatalf("player read error at offset %d: %v", totalRead, rerr)
		}
	}
	if !outageTriggered {
		t.Fatalf("forward cache never reached 64MiB: last=%+v", lastStatus)
	}
	if !outageDone {
		t.Fatalf("outage phase not completed: last=%+v", lastStatus)
	}
	if !resumeDone {
		t.Fatalf("cache did not regrow after upstream restore: last=%+v", lastStatus)
	}
	if baselineForward < 64<<20 {
		t.Fatalf("baseline forward cache %d < 64MiB", baselineForward)
	}
	if outageRead < 18_000_000 {
		t.Fatalf("during 10s outage read only %d bytes, want ~25MB at 20Mbps", outageRead)
	}
	upBytes := up.bytes()
	if upBytes < totalRead+24<<20 {
		t.Fatalf("upstream served %d bytes, player read %d: prefetch did not run ahead", upBytes, totalRead)
	}
	if lastStatus.ReconnectCount < 1 {
		t.Fatalf("expected reconnectCount >= 1 after outage, got 0")
	}
	if long := up.longReqs(); long > 5 {
		t.Fatalf("too many long upstream Range requests (%d): prefetch fragmented", long)
	}
	if maxUsed > cfg.CapacityBytes() {
		t.Fatalf("max cache used %d > capacity %d", maxUsed, cfg.CapacityBytes())
	}

	// Explicit stop event cancels prefetch immediately and releases cache
	// after stop_grace_sec.
	stopResp, err := http.Post(ts.URL+"/Sessions/Playing/Stopped", "application/json", strings.NewReader(`{"Paused":true}`))
	if err != nil {
		t.Fatalf("stop event: %v", err)
	}
	stopResp.Body.Close()
	if stopResp.StatusCode != 204 {
		t.Fatalf("stop event status=%d", stopResp.StatusCode)
	}
	time.Sleep(400 * time.Millisecond)
	before := up.bytes()
	time.Sleep(1200 * time.Millisecond)
	after := up.bytes()
	if after-before > 256<<10 {
		t.Fatalf("prefetch continued after stop event: %d bytes in 1.2s", after-before)
	}
	waitFor(t, 6*time.Second, "session resources released", func() bool {
		st := getStatus(t, ts.URL)
		return st.ActiveSessions == 0 && st.CacheUsedBytes == 0
	})
	t.Logf("acceptance summary: bytesRead=%.1fMiB upstreamServed=%.1fMiB baselineForward=%.1fMiB outageRead=%.1fMiB longRangeReqs=%d reconnects=%d maxUsed=%.1fMiB",
		float64(totalRead)/(1<<20), float64(upBytes)/(1<<20), float64(baselineForward)/(1<<20),
		float64(outageRead)/(1<<20), up.longReqs(), lastStatus.ReconnectCount, float64(maxUsed)/(1<<20))
}
