package proxy

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"ebcache/internal/config"
	"ebcache/internal/httprange"
)

// controlledUpstream is a deterministic range media server for v0.3 stability
// tests. It can silently stop sending on the first long request (connection
// stays open) or force a permanent HTTP status for non-probe range requests.
type controlledUpstream struct {
	t     *testing.T
	pd    *patternData
	total int64
	srv   *httptest.Server

	mu             sync.Mutex
	rangeStarts    []int64
	longStarts     []int64
	nonProbeCount  int
	stallFirst     bool
	stalled        bool
	stallAfter     int64
	forcedStatus   int
	forcedForRange bool
}

func newControlledUpstream(t *testing.T, total int64) *controlledUpstream {
	u := &controlledUpstream{t: t, pd: newPattern(), total: total}
	u.srv = httptest.NewServer(http.HandlerFunc(u.handle))
	t.Cleanup(u.srv.Close)
	return u
}

func (u *controlledUpstream) URL() string { return u.srv.URL }

func (u *controlledUpstream) starts() (longs []int64, nonProbe int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	longs = append([]int64(nil), u.longStarts...)
	return longs, u.nonProbeCount
}

func (u *controlledUpstream) handle(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/movie.mp4" && r.URL.Path != "/Videos/1/stream" {
		http.NotFound(w, r)
		return
	}
	rangeHdr := strings.TrimSpace(r.Header.Get("Range"))
	if rangeHdr == "" {
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Length", fmt.Sprint(u.total))
		w.WriteHeader(http.StatusOK)
		u.stream(w, r, 0, u.total)
		return
	}
	spec := httprange.Parse(rangeHdr)
	start, end, ok := spec.Resolve(u.total)
	if !ok || spec.Multi || !spec.Valid {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", u.total))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	isProbe := start == 0 && end == 0 && rangeHdr == "bytes=0-0"
	length := end - start + 1
	u.mu.Lock()
	u.rangeStarts = append(u.rangeStarts, start)
	if !isProbe {
		u.nonProbeCount++
	}
	if length > 64<<10 {
		u.longStarts = append(u.longStarts, start)
	}
	forced := 0
	stall := false
	if !isProbe && u.forcedStatus != 0 {
		forced = u.forcedStatus
	}
	if !isProbe && u.stallFirst && !u.stalled && length > 64<<10 {
		u.stalled = true
		stall = true
	}
	stallAfter := u.stallAfter
	u.mu.Unlock()

	if forced != 0 {
		http.Error(w, "forced upstream error", forced)
		return
	}
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("ETag", `"v1"`)
	w.Header().Set("Content-Range", httprange.FormatContentRange(start, end, u.total))
	w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	w.WriteHeader(http.StatusPartialContent)
	if stall {
		// Send a prefix, then keep the connection open without sending more.
		if stallAfter > length {
			stallAfter = length
		}
		u.streamExact(w, r, start, stallAfter)
		select {
		case <-r.Context().Done():
		case <-time.After(6 * time.Second):
		}
		return
	}
	u.stream(w, r, start, length)
}

func (u *controlledUpstream) stream(w http.ResponseWriter, r *http.Request, start, length int64) {
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 32<<10)
	written := int64(0)
	for written < length {
		if r.Context().Err() != nil {
			return
		}
		n := int64(len(buf))
		if length-written < n {
			n = length - written
		}
		u.pd.fill(buf[:n], start+written)
		wn, err := w.Write(buf[:n])
		if err != nil {
			return
		}
		written += int64(wn)
		if flusher != nil {
			flusher.Flush()
		}
	}
}

func (u *controlledUpstream) streamExact(w http.ResponseWriter, r *http.Request, start, length int64) {
	u.stream(w, r, start, length)
}

func withNoDataTimeout(cfg config.Config, sec int) config.Config {
	cfg.Prefetch.NoDataTimeoutSec = sec
	return cfg
}

// Requirement 1: upstream keeps the TCP connection open but stops sending
// data; the watchdog cancels that request and reconnects from the last
// contiguous cached byte without clearing cache or interrupting the player.
func TestWatchdogSilentStallCancelsAndResumes(t *testing.T) {
	const (
		total      = 16 << 20
		stallBytes = 512 << 10
	)
	up := newControlledUpstream(t, total)
	up.stallFirst = true
	up.stallAfter = stallBytes
	cfg := withNoDataTimeout(testConfig(up.URL()), 1)
	cfg.Cache.CapacityMiB = 32
	cfg.Cache.BackwardMiB = 2
	cfg.Prefetch.HighWatermark = 0.9
	cfg.Prefetch.LowWatermark = 0.5
	cfg.Prefetch.PauseTimeoutSec = 20
	_, ts := newProxy(t, cfg)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/movie.mp4", nil)
	req.Header.Set("Range", "bytes=0-")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 206 {
		t.Fatalf("status=%d want 206", resp.StatusCode)
	}
	// Read part of the stalled prefix; the rest sits in cache while prefetch
	// times out and reconnects.
	first := make([]byte, 256<<10)
	if _, err := io.ReadFull(resp.Body, first); err != nil {
		t.Fatal(err)
	}
	if !up.pd.equal(first, 0) {
		t.Fatal("stalled prefix bytes mismatch")
	}
	waitFor(t, 5*time.Second, "watchdog reconnect count", func() bool {
		return getStatus(t, ts.URL).ReconnectCount >= 1
	})
	st := getStatus(t, ts.URL)
	if st.CacheUsedBytes < stallBytes {
		t.Fatalf("cache was cleared during reconnect: used=%d", st.CacheUsedBytes)
	}
	// Continue playing through the reconnect; data must remain byte-exact.
	rest := make([]byte, 3<<20-int64(len(first)))
	if _, err := io.ReadFull(resp.Body, rest); err != nil {
		t.Fatalf("read after watchdog reconnect: %v", err)
	}
	if !up.pd.equal(rest, int64(len(first))) {
		t.Fatal("bytes after watchdog reconnect mismatch")
	}
	longs, _ := up.starts()
	if len(longs) < 2 {
		t.Fatalf("expected at least 2 long Range requests, got %v", longs)
	}
	if longs[0] != 0 || longs[1] != stallBytes {
		t.Fatalf("reconnect did not resume at last contiguous offset: starts=%v want [0 %d]", longs, stallBytes)
	}
}

// Requirement 3: small cached/uncached probes never move the main read cursor
// or reset the prefetch generation.
func TestSmallProbesDoNotDisturbMainPlayback(t *testing.T) {
	const total = 64 << 20
	up := newControlledUpstream(t, total)
	cfg := testConfig(up.URL())
	cfg.Cache.CapacityMiB = 16
	cfg.Cache.BackwardMiB = 2
	cfg.Prefetch.HighWatermark = 0.50
	cfg.Prefetch.LowWatermark = 0.25
	cfg.Prefetch.PauseTimeoutSec = 20
	cfg.Session.SmallProbeKiB = 64
	cfg.Session.IdleTimeoutSec = 30
	_, ts := newProxy(t, cfg)

	req, _ := http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
	req.Header.Set("Range", "bytes=0-")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	prefix := make([]byte, 256<<10)
	if _, err := io.ReadFull(resp.Body, prefix); err != nil {
		t.Fatal(err)
	}
	if !up.pd.equal(prefix, 0) {
		t.Fatal("prefix mismatch")
	}
	// Let prefetch reach the high watermark (~6 MiB forward) and pause.
	waitFor(t, 5*time.Second, "prefetch to high watermark", func() bool {
		return getStatus(t, ts.URL).ContiguousForwardBytes >= 5<<20
	})
	before := getStatus(t, ts.URL)
	longBefore, _ := up.starts()

	// 1) Small cached probe at 1 MiB: served from cache, no upstream request.
	cachedStart := int64(1 << 20)
	req, _ = http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", cachedStart, cachedStart+1023))
	pResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	pBody, _ := io.ReadAll(pResp.Body)
	pResp.Body.Close()
	if pResp.StatusCode != 206 || len(pBody) != 1024 || !up.pd.equal(pBody, cachedStart) {
		t.Fatalf("cached probe failed status=%d len=%d", pResp.StatusCode, len(pBody))
	}

	// 2) Small uncached tail probe: transparent upstream pass-through.
	req, _ = http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
	req.Header.Set("Range", "bytes=-1024")
	tResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	tBody, _ := io.ReadAll(tResp.Body)
	tResp.Body.Close()
	if tResp.StatusCode != 206 || len(tBody) != 1024 || !up.pd.equal(tBody, total-1024) {
		t.Fatalf("tail probe failed status=%d len=%d", tResp.StatusCode, len(tBody))
	}

	after := getStatus(t, ts.URL)
	if after.ActiveSessions != 1 {
		t.Fatalf("probe reset session: active=%d", after.ActiveSessions)
	}
	if after.ContiguousForwardBytes < before.ContiguousForwardBytes-64<<10 {
		t.Fatalf("probe moved main read cursor: forward %d -> %d", before.ContiguousForwardBytes, after.ContiguousForwardBytes)
	}
	longAfter, _ := up.starts()
	if len(longAfter) != len(longBefore) {
		t.Fatalf("probe caused new long upstream request: %d -> %d", len(longBefore), len(longAfter))
	}
	// Main stream continues exactly where it left off.
	cont := make([]byte, 2<<20)
	if _, err := io.ReadFull(resp.Body, cont); err != nil {
		t.Fatalf("main stream after probes: %v", err)
	}
	if !up.pd.equal(cont, int64(len(prefix))) {
		t.Fatal("main stream bytes corrupted after probes")
	}
}

// Requirement 4: permanent HTTP errors stop retrying and surface a clear
// authorization/media-gone status instead of hammering the upstream.
func TestPermanentHTTPErrorsStopRetrying(t *testing.T) {
	const total = 8 << 20
	for _, tc := range []struct {
		name       string
		status     int
		wantAuth   bool
		wantGone   bool
		wantErrSub string
	}{
		{"401-auth", http.StatusUnauthorized, true, false, "authorization"},
		{"404-gone", http.StatusNotFound, false, true, "invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			up := newControlledUpstream(t, total)
			up.forcedStatus = tc.status
			cfg := withNoDataTimeout(testConfig(up.URL()), 1)
			_, ts := newProxy(t, cfg)

			req, _ := http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
			req.Header.Set("Range", "bytes=1000-2000")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			// Wait for the prefetch attempt to be classified and then verify no
			// further retries happen over a full backoff window.
			waitFor(t, 3*time.Second, "permanent error status", func() bool {
				st := getStatus(t, ts.URL)
				return st.LastError != ""
			})
			_, count1 := up.starts()
			time.Sleep(1200 * time.Millisecond)
			_, count2 := up.starts()
			if count2 != count1 {
				t.Fatalf("permanent HTTP %d kept retrying: %d -> %d non-probe requests", tc.status, count1, count2)
			}
			st := getStatus(t, ts.URL)
			if st.AuthAbnormal != tc.wantAuth || st.MediaAddressInvalid != tc.wantGone {
				t.Fatalf("flags auth=%v gone=%v, want auth=%v gone=%v (err=%q)",
					st.AuthAbnormal, st.MediaAddressInvalid, tc.wantAuth, tc.wantGone, st.LastError)
			}
			if !strings.Contains(strings.ToLower(st.LastError), tc.wantErrSub) {
				t.Fatalf("lastError=%q does not mention %q", st.LastError, tc.wantErrSub)
			}
			if st.PlaybackUsingCache {
				t.Fatalf("degraded permanent error should not claim playback using cache: %+v", st)
			}
		})
	}
}

// Requirement 5: cache bytes stay identical across watchdog reconnect and
// in-cache / out-of-cache seeks.
func TestByteConsistencyAcrossReconnectAndSeek(t *testing.T) {
	const total = 64 << 20
	up := newControlledUpstream(t, total)
	up.stallFirst = true
	up.stallAfter = 256 << 10
	cfg := withNoDataTimeout(testConfig(up.URL()), 1)
	cfg.Cache.CapacityMiB = 32
	cfg.Cache.BackwardMiB = 2
	cfg.Prefetch.HighWatermark = 0.50
	cfg.Prefetch.LowWatermark = 0.25
	cfg.Prefetch.PauseTimeoutSec = 20
	_, ts := newProxy(t, cfg)

	mainReq, _ := http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
	mainReq.Header.Set("Range", "bytes=0-")
	mainResp, err := http.DefaultClient.Do(mainReq)
	if err != nil {
		t.Fatal(err)
	}
	head := make([]byte, 2<<20)
	if _, err := io.ReadFull(mainResp.Body, head); err != nil {
		t.Fatal(err)
	}
	if !up.pd.equal(head, 0) {
		t.Fatal("head bytes mismatch after reconnect")
	}
	waitFor(t, 5*time.Second, "reconnect observed", func() bool {
		return getStatus(t, ts.URL).ReconnectCount >= 1
	})
	waitFor(t, 5*time.Second, "forward cache after reconnect", func() bool {
		return getStatus(t, ts.URL).ContiguousForwardBytes >= 8<<20
	})

	// In-cache seek reuses the window without another long upstream request.
	longsBefore, _ := up.starts()
	inStart := int64(4 << 20)
	req, _ := http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", inStart, inStart+(1<<20)-1))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 206 || int64(len(body)) != 1<<20 || !up.pd.equal(body, inStart) {
		t.Fatalf("in-cache seek mismatch status=%d len=%d", resp.StatusCode, len(body))
	}
	longsAfterIn, _ := up.starts()
	if len(longsAfterIn) != len(longsBefore) {
		t.Fatalf("in-cache seek opened a new long request: %d -> %d", len(longsBefore), len(longsAfterIn))
	}

	// Out-of-cache seek rebuilds the generation and still delivers exact bytes.
	outStart := int64(40<<20 + 777)
	req, _ = http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", outStart, outStart+(512<<10)-1))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 206 || len(body) != 512<<10 || !up.pd.equal(body, outStart) {
		t.Fatalf("out-of-cache seek mismatch status=%d len=%d", resp.StatusCode, len(body))
	}
	longsAfterOut, _ := up.starts()
	last := longsAfterOut[len(longsAfterOut)-1]
	if last != outStart {
		t.Fatalf("new generation Range started at %d, want %d", last, outStart)
	}
	mainResp.Body.Close()

	// Cached seek after the new generation prefetches further.
	waitFor(t, 5*time.Second, "new generation prefetch", func() bool {
		return getStatus(t, ts.URL).ContiguousForwardBytes >= 2<<20
	})
	req, _ = http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", outStart+1000, outStart+1000+65535))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 206 || !up.pd.equal(body, outStart+1000) {
		t.Fatalf("post-rebuild cached seek mismatch status=%d len=%d", resp.StatusCode, len(body))
	}
}

// Requirement 5 (v0.3): strict full-file GET is cached and returns HTTP 200
// while Range GET still returns 206.
func TestFullFileGETCachedAs200(t *testing.T) {
	const total = 8 << 20
	up := newControlledUpstream(t, total)
	_, ts := newProxy(t, testConfig(up.URL()))

	resp, err := http.Get(ts.URL + "/movie.mp4")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("full GET status=%d want 200", resp.StatusCode)
	}
	if resp.ContentLength != total {
		t.Fatalf("Content-Length=%d want %d", resp.ContentLength, total)
	}
	if resp.Header.Get("Content-Range") != "" {
		t.Fatalf("200 response must not carry Content-Range: %q", resp.Header.Get("Content-Range"))
	}
	body := make([]byte, 1<<20)
	if _, err := io.ReadFull(resp.Body, body); err != nil {
		t.Fatal(err)
	}
	if !up.pd.equal(body, 0) {
		t.Fatal("full GET body mismatch")
	}
	waitFor(t, 3*time.Second, "full GET session", func() bool {
		st := getStatus(t, ts.URL)
		return st.ActiveSessions == 1 && st.PlaybackUsingCache
	})

	// A Range request on the same session still returns 206.
	req, _ := http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
	req.Header.Set("Range", "bytes=4096-8191")
	rr, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rb, _ := io.ReadAll(rr.Body)
	rr.Body.Close()
	if rr.StatusCode != http.StatusPartialContent || len(rb) != 4096 || !up.pd.equal(rb, 4096) {
		t.Fatalf("range after full GET status=%d len=%d", rr.StatusCode, len(rb))
	}
}

// Requirement 2 (session side): concurrent seeks/probes while a stream and
// generation switches are active must not race or corrupt responses.
func TestConcurrentSeekAndGenerationSwitch(t *testing.T) {
	const total = 64 << 20
	up := newControlledUpstream(t, total)
	cfg := testConfig(up.URL())
	cfg.Cache.CapacityMiB = 32
	cfg.Cache.BackwardMiB = 2
	cfg.Prefetch.HighWatermark = 0.50
	cfg.Prefetch.LowWatermark = 0.25
	cfg.Session.SmallProbeKiB = 64
	srv, ts := newProxy(t, cfg)

	var wg sync.WaitGroup
	errCh := make(chan error, 32)
	offsets := []int64{0, 5 << 20, 12 << 20, 20 << 20, 28 << 20, 36 << 20, 44 << 20, 52 << 20}
	for _, off := range offsets {
		off := off
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, off+(256<<10)-1))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				errCh <- err
				return
			}
			body, rerr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if rerr != nil {
				errCh <- rerr
				return
			}
			if resp.StatusCode != http.StatusPartialContent || len(body) != 256<<10 || !up.pd.equal(body, off) {
				errCh <- fmt.Errorf("offset %d: status=%d len=%d mismatch", off, resp.StatusCode, len(body))
			}
		}()
	}
	// Small probes run concurrently too.
	for i := 0; i < 4; i++ {
		start := int64((i + 1) * 1024)
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest("GET", ts.URL+"/movie.mp4", nil)
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, start+511))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				errCh <- err
				return
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if len(body) != 512 || !up.pd.equal(body, start) {
				errCh <- fmt.Errorf("probe at %d corrupted", start)
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	srv.Close()
	if st := getStatus(t, ts.URL); st.ActiveSessions != 0 {
		// Server is closed above; status should not claim live sessions.
		t.Fatalf("manager close left active sessions=%d", st.ActiveSessions)
	}
}
