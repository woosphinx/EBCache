// Package mobile is the gomobile-compatible wrapper around the EBCache Go
// core. It compiles as ordinary Go for desktop tests and is intended to be
// bound for Android in v0.2.0 via `gomobile bind`.
package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"ebcache/internal/config"
	"ebcache/internal/proxy"
	"ebcache/internal/stats"
)

const Version = "0.3.0"

type running struct {
	srv     *proxy.Server
	httpSrv *http.Server
	ln      net.Listener
}

var (
	mu      sync.Mutex
	current *running
)

// DefaultConfigJSON returns first-run defaults for the Android settings UI.
func DefaultConfigJSON() string {
	raw, _ := json.Marshal(config.Default())
	return string(raw)
}

// Start validates configJSON (JSON object overlaid onto defaults), binds the
// configured loopback address and starts serving in the background.
func Start(configJSON string) error {
	cfg := config.Default()
	if strings.TrimSpace(configJSON) != "" {
		if err := json.Unmarshal([]byte(configJSON), &cfg); err != nil {
			return errors.New("invalid config JSON")
		}
	}
	if err := cfg.Finalize(); err != nil {
		return err
	}
	srv, err := proxy.New(cfg)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		srv.Close()
		return errors.New("listen failed: " + err.Error())
	}
	hs := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
	}
	r := &running{srv: srv, httpSrv: hs, ln: ln}
	mu.Lock()
	if current != nil {
		mu.Unlock()
		hs.Close()
		_ = ln.Close()
		srv.Close()
		return errors.New("service already running")
	}
	current = r
	mu.Unlock()

	go func() {
		_ = hs.Serve(ln)
		mu.Lock()
		if current == r {
			current = nil
		}
		mu.Unlock()
	}()
	return nil
}

// Stop stops the HTTP listener and fully releases cache sessions/resources.
func Stop() {
	mu.Lock()
	r := current
	current = nil
	mu.Unlock()
	if r == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = r.httpSrv.Shutdown(ctx)
	_ = r.httpSrv.Close()
	r.srv.Close()
}

// StatusJSON returns a JSON snapshot for the local UI (same shape as
// /__ebcache/status). When stopped, serviceRunning is false.
func StatusJSON() string {
	mu.Lock()
	r := current
	mu.Unlock()
	if r == nil {
		snap := stats.Snapshot{ServiceRunning: false}
		raw, _ := json.Marshal(snap)
		return string(raw)
	}
	raw, _ := json.Marshal(r.srv.Status())
	return string(raw)
}

// Status returns the snapshot struct directly for bindings that support it.
func Status() stats.Snapshot {
	mu.Lock()
	r := current
	mu.Unlock()
	if r == nil {
		return stats.Snapshot{ServiceRunning: false}
	}
	return r.srv.Status()
}
