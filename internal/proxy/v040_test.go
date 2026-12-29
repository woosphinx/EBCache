package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ebcache/internal/config"
	"ebcache/internal/feedback"
)

type feedbackCapture struct {
	mu       sync.Mutex
	raw      []map[string]json.RawMessage
	decoded  []feedback.Snapshot
	authHdrs []string
	srv      *httptest.Server
}

func newFeedbackCapture(t *testing.T) *feedbackCapture {
	t.Helper()
	c := &feedbackCapture{}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		var raw map[string]json.RawMessage
		var dec feedback.Snapshot
		_ = json.Unmarshal(body, &raw)
		_ = json.Unmarshal(body, &dec)
		c.mu.Lock()
		c.raw = append(c.raw, raw)
		c.decoded = append(c.decoded, dec)
		c.authHdrs = append(c.authHdrs, r.Header.Get("Authorization"))
		c.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *feedbackCapture) snapshot() ([]map[string]json.RawMessage, []feedback.Snapshot, []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]map[string]json.RawMessage(nil), c.raw...),
		append([]feedback.Snapshot(nil), c.decoded...),
		append([]string(nil), c.authHdrs...)
}

func hybridConfig(upstream, tempDir string) config.Config {
	cfg := testConfig(upstream)
	cfg.Cache.Mode = config.ModeHybrid
	cfg.Cache.CapacityMiB = 16
	cfg.Cache.BlockKiB = 1024
	cfg.Cache.BackwardMiB = 2
	cfg.Cache.HotMiB = 4
	cfg.Cache.TempDir = tempDir
	cfg.Prefetch.ChunkKiB = 64
	return cfg
}

// Verification 1: consecutive movie switches must share one fixed global
// budget and release the previous window/temp file before creating the next.
func TestV040GlobalPoolAcrossMovieSwitch(t *testing.T) {
	tempDir := t.TempDir()
	up := newFakeUpstream(t, 48<<20, 0)
	cfg := hybridConfig(up.URL(), tempDir)
	_, ts := newProxy(t, cfg)

	ctx1, cancel1 := context.WithCancel(context.Background())
	req1, _ := http.NewRequestWithContext(ctx1, http.MethodGet, ts.URL+"/movie.mp4", nil)
	req1.Header.Set("Range", "bytes=0-")
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatalf("movie1 request: %v", err)
	}
	buf := make([]byte, 64<<10)
	if _, err := io.ReadFull(resp1.Body, buf); err != nil {
		t.Fatalf("movie1 read: %v", err)
	}
	waitFor(t, 5*time.Second, "first movie cache fills", func() bool {
		return getStatus(t, ts.URL).CacheUsedBytes >= 2<<20
	})
	cancel1()
	_ = resp1.Body.Close()

	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	req2, _ := http.NewRequestWithContext(ctx2, http.MethodGet, ts.URL+"/Videos/1/stream", nil)
	req2.Header.Set("Range", "bytes=0-")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("movie2 request: %v", err)
	}
	defer resp2.Body.Close()
	if _, err := io.ReadFull(resp2.Body, buf); err != nil {
		t.Fatalf("movie2 read: %v", err)
	}
	waitFor(t, 5*time.Second, "second movie cache fills", func() bool {
		return getStatus(t, ts.URL).CacheUsedBytes >= 1<<20
	})
	st := getStatus(t, ts.URL)
	if st.ActiveSessions != 1 {
		t.Fatalf("activeSessions=%d want 1 after movie switch", st.ActiveSessions)
	}
	if st.CacheCapacityBytes != 16<<20 {
		t.Fatalf("cacheCapacityBytes=%d want 16MiB", st.CacheCapacityBytes)
	}
	if st.CacheReservedBytes > st.CacheCapacityBytes {
		t.Fatalf("reserved=%d exceeds global capacity=%d", st.CacheReservedBytes, st.CacheCapacityBytes)
	}
	if st.CacheUsedBytes > st.CacheCapacityBytes {
		t.Fatalf("used=%d exceeds global capacity=%d", st.CacheUsedBytes, st.CacheCapacityBytes)
	}
	if st.TempBudgetBytes <= 0 || st.TempDirUsedBytes > st.TempBudgetBytes {
		t.Fatalf("tempDirUsed=%d tempBudget=%d", st.TempDirUsedBytes, st.TempBudgetBytes)
	}
	if st.TempFileLogicalBytes <= 0 || st.TempFileLogicalBytes > st.TempBudgetBytes {
		t.Fatalf("tempFileLogical=%d budget=%d", st.TempFileLogicalBytes, st.TempBudgetBytes)
	}
	files, _ := filepath.Glob(filepath.Join(tempDir, "ebcache-*.dat"))
	if len(files) != 1 {
		t.Fatalf("temp files=%v want exactly 1 active window file", files)
	}
	if fi, err := os.Stat(files[0]); err != nil || fi.Size() > 16<<20 {
		t.Fatalf("active temp file size=%v err=%v", fi, err)
	}
}

// Verification 2: seeking outside the retained window rebuilds the window and
// recomputes contiguous_forward_bytes from the new read position.
func TestV040SeekRecomputesForwardCache(t *testing.T) {
	const total = 64 << 20
	up := newFakeUpstream(t, total, 1<<20) // 1 MiB/s so prefetch growth is observable
	cfg := hybridConfig(up.URL(), t.TempDir())
	cfg.Prefetch.ChunkKiB = 64
	_, ts := newProxy(t, cfg)

	ctx1, cancel1 := context.WithCancel(context.Background())
	req1, _ := http.NewRequestWithContext(ctx1, http.MethodGet, ts.URL+"/movie.mp4", nil)
	req1.Header.Set("Range", "bytes=0-")
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatalf("first range: %v", err)
	}
	buf := make([]byte, 64<<10)
	if _, err := io.ReadFull(resp1.Body, buf); err != nil {
		t.Fatalf("first read: %v", err)
	}
	waitFor(t, 4*time.Second, "forward cache before seek", func() bool {
		return getStatus(t, ts.URL).ContiguousForwardBytes >= 1<<20
	})
	before := getStatus(t, ts.URL).ContiguousForwardBytes
	cancel1()
	_ = resp1.Body.Close()

	// Jump far beyond the current 16 MiB window.
	const seekStart = 48 << 20
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	req2, _ := http.NewRequestWithContext(ctx2, http.MethodGet, ts.URL+"/movie.mp4", nil)
	req2.Header.Set("Range", fmt.Sprintf("bytes=%d-", seekStart))
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("seek range: %v", err)
	}
	defer resp2.Body.Close()
	if _, err := io.ReadFull(resp2.Body, buf); err != nil {
		t.Fatalf("seek read: %v", err)
	}
	after := getStatus(t, ts.URL).ContiguousForwardBytes
	if after < 0 {
		t.Fatalf("negative forward cache after seek: %d", after)
	}
	if after >= before/2 {
		t.Fatalf("after seek forward=%d should be recomputed from new read position (before=%d)", after, before)
	}
	if up.bytes() > 0 && after > 4<<20 {
		t.Fatalf("after seek forward=%d unexpectedly large due to stale prefetch", after)
	}
}

// Verification 3: unreachable feedback endpoint must not affect standalone
// cache reads or byte correctness.
func TestV040FeedbackUnreachableStandaloneCacheWorks(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddr := ln.Addr().String()
	_ = ln.Close()

	up := newFakeUpstream(t, 32<<20, 0)
	up.setMediaID("media-unreachable")
	cfg := testConfig(up.URL())
	cfg.Feedback.Enabled = true
	cfg.Feedback.Endpoint = "http://" + deadAddr + "/__embybond/cache-feedback/v1"
	cfg.Feedback.DeviceID = "test-device-unreachable"
	cfg.Feedback.Token = "secret-token"
	_, ts := newProxy(t, cfg)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/movie.mp4", nil)
	req.Header.Set("Range", "bytes=0-")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("standalone cache request failed: %v", err)
	}
	defer resp.Body.Close()
	buf := make([]byte, 256<<10)
	if _, err := io.ReadFull(resp.Body, buf); err != nil {
		t.Fatalf("standalone cache read failed: %v", err)
	}
	if !up.pd.equal(buf, 0) {
		t.Fatal("standalone cache bytes corrupted while feedback endpoint unreachable")
	}
	waitFor(t, 3*time.Second, "feedback sender enters backoff", func() bool {
		st := getStatus(t, ts.URL)
		return st.FeedbackState == feedback.StateBackoff || st.FeedbackState == feedback.StateAuthFailed
	})
	st := getStatus(t, ts.URL)
	if !st.ServiceRunning || st.CacheUsedBytes == 0 {
		t.Fatalf("standalone cache unhealthy while feedback failed: %+v", st)
	}
}

// Verification 4: feedback JSON matches Cache Feedback Protocol v1 fields,
// increments seq per session, carries media_session_id from the real upstream
// response header, and sends an end state on playback stop.
func TestV040FeedbackProtocolV1AndEndState(t *testing.T) {
	capSrv := newFeedbackCapture(t)
	up := newFakeUpstream(t, 32<<20, 0)
	up.setMediaID("media-session-123")
	cfg := testConfig(up.URL())
	cfg.Feedback.Enabled = true
	cfg.Feedback.Endpoint = capSrv.srv.URL + "/__embybond/cache-feedback/v1"
	cfg.Feedback.DeviceID = "device-random-test"
	cfg.Feedback.Token = "pair-token-123"
	_, ts := newProxy(t, cfg)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/movie.mp4", nil)
	req.Header.Set("Range", "bytes=0-")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("media request: %v", err)
	}
	defer resp.Body.Close()
	if _, err := io.ReadFull(resp.Body, make([]byte, 64<<10)); err != nil {
		t.Fatalf("media read: %v", err)
	}
	waitFor(t, 3*time.Second, "first protocol v1 feedback", func() bool {
		_, dec, _ := capSrv.snapshot()
		return len(dec) >= 1
	})
	_, dec, auths := capSrv.snapshot()
	first := dec[0]
	if first.ProtocolVersion != 1 || first.DeviceID != "device-random-test" ||
		first.MediaSessionID != "media-session-123" || first.SessionID == "" {
		t.Fatalf("unexpected identity fields: %+v", first)
	}
	if first.CacheCapacityBytes != cfg.CapacityBytes() || first.ForwardHighWatermarkBytes <= 0 ||
		first.ForwardLowWatermarkBytes >= first.ForwardHighWatermarkBytes {
		t.Fatalf("unexpected cache fields: %+v", first)
	}
	if !first.PlaybackActive || first.Paused != nil || first.PlaybackRate != nil ||
		first.EstimatedBitrateMbps != nil {
		t.Fatalf("active/null honesty fields wrong: %+v", first)
	}
	if first.UpdatedAt <= 0 || first.Seq == 0 || first.CacheState == "" {
		t.Fatalf("missing seq/state/updated_at: %+v", first)
	}
	if len(auths) > 0 && auths[0] != "Bearer pair-token-123" {
		t.Fatalf("authorization header=%q", auths[0])
	}

	// Verify exact wire keys and JSON null presence.
	raws, _, _ := capSrv.snapshot()
	if len(raws[0]) != 18 {
		t.Fatalf("protocol v1 field count=%d want 18 keys=%v", len(raws[0]), raws[0])
	}
	for _, k := range []string{"paused", "estimated_bitrate_mbps", "playback_rate"} {
		if v, ok := raws[0][k]; !ok || string(v) != "null" {
			t.Fatalf("%s must be present as null, got %q ok=%v", k, string(v), ok)
		}
	}

	// seq must increase within the same session; wait for one periodic tick.
	waitFor(t, 3*time.Second, "second periodic feedback", func() bool {
		_, dec, _ := capSrv.snapshot()
		return len(dec) >= 2 && dec[len(dec)-1].Seq > dec[0].Seq
	})

	// Playback stop must produce a best-effort playback_ended snapshot.
	stopReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/Sessions/Playing/Stopped",
		strings.NewReader(`{"SessionId":"x"}`))
	stopReq.Header.Set("Content-Type", "application/json")
	stopResp, err := http.DefaultClient.Do(stopReq)
	if err != nil {
		t.Fatalf("stop event: %v", err)
	}
	_, _ = io.Copy(io.Discard, stopResp.Body)
	_ = stopResp.Body.Close()
	waitFor(t, 3*time.Second, "playback_ended feedback", func() bool {
		_, dec, _ := capSrv.snapshot()
		for _, d := range dec {
			if !d.PlaybackActive && d.CacheState == "playback_ended" && d.MediaSessionID == "media-session-123" {
				return true
			}
		}
		return false
	})
}

// Verification 4b: without a real X-EmbyBond-Media-Id header, no scheduling
// feedback is sent even when co-scheduling is enabled.
func TestV040NoMediaIDNoFeedback(t *testing.T) {
	capSrv := newFeedbackCapture(t)
	up := newFakeUpstream(t, 16<<20, 0)
	// intentionally no media id
	cfg := testConfig(up.URL())
	cfg.Feedback.Enabled = true
	cfg.Feedback.PairingAddress = capSrv.srv.URL
	cfg.Feedback.DeviceID = "device-no-media"
	_, ts := newProxy(t, cfg)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/movie.mp4", nil)
	req.Header.Set("Range", "bytes=0-")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("media request: %v", err)
	}
	defer resp.Body.Close()
	if _, err := io.ReadFull(resp.Body, make([]byte, 64<<10)); err != nil {
		t.Fatalf("media read: %v", err)
	}
	// Wait past one periodic feedback tick.
	time.Sleep(1300 * time.Millisecond)
	_, dec, _ := capSrv.snapshot()
	if len(dec) != 0 {
		t.Fatalf("sent %d feedback snapshots without reliable media_session_id", len(dec))
	}
	st := getStatus(t, ts.URL)
	if st.FeedbackState != "waiting_media_id" {
		t.Fatalf("feedbackState=%q want waiting_media_id", st.FeedbackState)
	}
}
