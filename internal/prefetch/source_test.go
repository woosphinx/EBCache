package prefetch

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"
)

func TestProbeRejectsUnauthorizedRedirect(t *testing.T) {
	var hit atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit.Store(true)
		http.Error(w, "should not be reached", http.StatusTeapot)
	}))
	defer target.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/m", http.StatusFound)
	}))
	defer upstream.Close()

	u, _ := url.Parse(upstream.URL)
	src := NewSource(u, http.DefaultTransport, nil)
	if _, err := src.Probe(context.Background(), http.Header{}, "/m", "api_key=secret"); !errors.Is(err, ErrRedirectNotAllowed) {
		t.Fatalf("expected ErrRedirectNotAllowed, got %v", err)
	}
	if hit.Load() {
		t.Fatal("redirect target was contacted even though it is not allowed")
	}
}

func TestProbeNormalizesLinguistMPEGTSContentType(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/vnd.trolltech.linguist")
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Range", "bytes 0-0/1048576")
		w.Header().Set("Content-Length", "1")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte{0x47})
	}))
	defer target.Close()
	u, _ := url.Parse(target.URL)
	src := NewSource(u, http.DefaultTransport, nil)
	info, err := src.Probe(context.Background(), http.Header{}, "/videos/1/stream.ts", "Static=true")
	if err != nil {
		t.Fatalf("probe failed: %v", err)
	}
	if info.ContentType != "video/mp2t" {
		t.Fatalf("ContentType=%q want video/mp2t", info.ContentType)
	}
}

func TestProbeAllowedRedirectStripsCredentials(t *testing.T) {
	var sawAuth, sawCookie atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-Emby-Token") != "" {
			sawAuth.Store(true)
		}
		if r.Header.Get("Cookie") != "" {
			sawCookie.Store(true)
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Range", "bytes 0-0/1048576")
		w.Header().Set("Content-Length", "1")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte{0x42})
	}))
	defer target.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/signed/media?expires=1", http.StatusFound)
	}))
	defer upstream.Close()

	tu, _ := url.Parse(target.URL)
	u, _ := url.Parse(upstream.URL)
	src := NewSource(u, http.DefaultTransport, []string{tu.Hostname()})
	hdr := http.Header{
		"Authorization": {"Bearer secret"},
		"Cookie":        {"EmbySession=abc"},
		"X-Emby-Token":  {"tok"},
	}
	info, err := src.Probe(context.Background(), hdr, "/m", "api_key=secret")
	if err != nil {
		t.Fatalf("allowed redirect probe failed: %v", err)
	}
	if info.Total != 1048576 || info.ETag != `"v1"` {
		t.Fatalf("unexpected media info: %+v", info)
	}
	if sawAuth.Load() || sawCookie.Load() {
		t.Fatal("credentials were forwarded to a different redirect host")
	}
	if strconv.FormatInt(info.Total, 10) != "1048576" {
		t.Fatal("unexpected total")
	}
}
