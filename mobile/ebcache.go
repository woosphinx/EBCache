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
	"ebcache/internal/feedback"
	"ebcache/internal/proxy"
	"ebcache/internal/stats"
)

const Version = "0.4.0"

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

// SupportedFeedbackProtocols returns the Cache Feedback Protocol version range
// implemented by this core ("1").
func SupportedFeedbackProtocols() string { return feedback.SupportedProtocolRange }

// NewDeviceID returns a new random, non-hardware device identifier. Android
// persists it in private preferences and passes it back in config.feedback.
func NewDeviceID() string { return feedback.RandomDeviceID() }

// Pair performs the optional EmbyBond pairing handshake using the Go core's
// dedicated client (no ambient proxy, redirects refused) and returns JSON with
// token/endpoint/protocol_version for the Android secure credential store.
func Pair(pairingAddress, deviceID, deviceName, pairingCode string) (string, error) {
	res, err := feedback.Pair(context.Background(), pairingAddress, deviceID, deviceName, pairingCode)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(struct {
		ProtocolVersion int    `json:"protocol_version"`
		Token           string `json:"token"`
		Endpoint        string `json:"endpoint,omitempty"`
	}{ProtocolVersion: res.ProtocolVersion, Token: res.Token, Endpoint: res.Endpoint})
	if err != nil {
		return "", errors.New("encode pairing result failed")
	}
	return string(raw), nil
}
