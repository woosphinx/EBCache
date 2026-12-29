// Package config defines EBCache's user-facing configuration and defaults.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	ModeMemory = "memory"
	ModeHybrid = "hybrid"
)

// Config is the complete runtime configuration of EBCache.
type Config struct {
	Listen               string         `json:"listen"`
	Upstream             string         `json:"upstream"`
	Cache                CacheConfig    `json:"cache"`
	Prefetch             PrefetchConfig `json:"prefetch"`
	Session              SessionConfig  `json:"session"`
	TLS                  TLSConfig      `json:"tls"`
	Feedback             FeedbackConfig `json:"feedback"`
	AllowedRedirectHosts []string       `json:"allowed_redirect_hosts,omitempty"`
	LogLevel             string         `json:"log_level,omitempty"`
	_upstreamURL         *url.URL       `json:"-"`
}

// FeedbackConfig controls the optional Cache Feedback Protocol v1 sender. It
// is disabled by default so EBCache remains a standalone direct-Emby cache.
// Token is supplied at runtime from Android secure storage and is never logged.
type FeedbackConfig struct {
	Enabled        bool   `json:"enabled"`
	PairingAddress string `json:"pairing_address,omitempty"`
	Endpoint       string `json:"endpoint,omitempty"`
	DeviceID       string `json:"device_id,omitempty"`
	DeviceIDFile   string `json:"device_id_file,omitempty"`
	Token          string `json:"token,omitempty"`
}

type CacheConfig struct {
	CapacityMiB int64  `json:"capacity_mib"`
	Mode        string `json:"mode"`
	TempDir     string `json:"temp_dir,omitempty"`
	BlockKiB    int64  `json:"block_kib"`
	BackwardMiB int64  `json:"backward_mib"`
	HotMiB      int64  `json:"hot_mib"`
}

type PrefetchConfig struct {
	HighWatermark    float64 `json:"high_watermark"`
	LowWatermark     float64 `json:"low_watermark"`
	ChunkKiB         int64   `json:"chunk_kib"`
	PauseTimeoutSec  int     `json:"pause_timeout_sec"`
	NoDataTimeoutSec int     `json:"no_data_timeout_sec"`
}

type SessionConfig struct {
	IdleTimeoutSec int   `json:"idle_timeout_sec"`
	StopGraceSec   int   `json:"stop_grace_sec"`
	MaxSessions    int   `json:"max_sessions"`
	SmallProbeKiB  int64 `json:"small_probe_kib"`
}

type TLSConfig struct {
	InsecureSkipVerify bool `json:"insecure_skip_verify"`
}

// Default returns the first-run configuration. Listen is loopback-only and
// the upstream is intentionally empty: the user must supply it.
func Default() Config {
	return Config{
		Listen:   "127.0.0.1:18096",
		Upstream: "",
		Cache: CacheConfig{
			CapacityMiB: 512,
			Mode:        ModeHybrid,
			TempDir:     "",
			BlockKiB:    1024,
			BackwardMiB: 16,
			HotMiB:      64,
		},
		Prefetch: PrefetchConfig{
			HighWatermark:    0.95,
			LowWatermark:     0.75,
			ChunkKiB:         64,
			PauseTimeoutSec:  20,
			NoDataTimeoutSec: 3,
		},
		Session: SessionConfig{
			IdleTimeoutSec: 600,
			StopGraceSec:   15,
			MaxSessions:    1,
			SmallProbeKiB:  1024,
		},
		TLS:      TLSConfig{},
		Feedback: FeedbackConfig{Enabled: false},
		LogLevel: "info",
	}
}

// LoadFile overlays a JSON config file onto Default(). Missing fields keep
// their defaults, so a minimal file only needs "upstream" and "listen".
func LoadFile(path string) (Config, error) {
	cfg := Default()
	raw, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return cfg, fmt.Errorf("parse config: %w", err)
	}
	if err := cfg.Finalize(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// Finalize fills derived defaults, validates values, and prepares the parsed
// upstream URL. It is safe to call more than once.
func (c *Config) Finalize() error {
	if strings.TrimSpace(c.Listen) == "" {
		c.Listen = "127.0.0.1:18096"
	}
	c.LogLevel = strings.ToLower(strings.TrimSpace(c.LogLevel))
	if c.LogLevel == "" {
		c.LogLevel = "info"
	}
	if _, _, err := net.SplitHostPort(c.Listen); err != nil {
		return fmt.Errorf("listen %q is not host:port: %w", c.Listen, err)
	}
	up := strings.TrimSpace(c.Upstream)
	if up == "" {
		return errors.New("upstream is required (for example http://192.168.3.1:8096)")
	}
	u, err := url.Parse(up)
	if err != nil {
		return fmt.Errorf("invalid upstream URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("upstream scheme must be http or https, got %q", u.Scheme)
	}
	if u.Host == "" {
		return errors.New("upstream URL has no host")
	}
	if u.User != nil {
		return errors.New("upstream URL must not embed credentials")
	}
	if u.Fragment != "" {
		return errors.New("upstream URL must not contain a fragment")
	}
	u.RawQuery = ""
	u.Path = strings.TrimRight(u.Path, "/")
	c.Upstream = u.String()
	c._upstreamURL = u

	c.Cache.Mode = strings.ToLower(strings.TrimSpace(c.Cache.Mode))
	if c.Cache.Mode == "" {
		c.Cache.Mode = ModeHybrid
	}
	if c.Cache.Mode != ModeMemory && c.Cache.Mode != ModeHybrid {
		return fmt.Errorf("cache.mode must be %q or %q", ModeMemory, ModeHybrid)
	}
	if c.Cache.CapacityMiB < 16 {
		return errors.New("cache.capacity_mib must be at least 16")
	}
	if c.Cache.CapacityMiB > 65536 {
		return errors.New("cache.capacity_mib is unreasonably large")
	}
	if c.Cache.BlockKiB < 64 {
		return errors.New("cache.block_kib must be at least 64")
	}
	if c.Cache.BlockKiB > 4096 {
		return errors.New("cache.block_kib must be at most 4096")
	}
	if c.Cache.BlockKiB%64 != 0 {
		return errors.New("cache.block_kib must be a multiple of 64")
	}
	if c.Cache.BackwardMiB < 0 || c.Cache.BackwardMiB*MiB >= c.CapacityBytes()/2 {
		return errors.New("cache.backward_mib must be non-negative and less than half of capacity")
	}
	if c.Cache.Mode == ModeHybrid {
		if c.Cache.HotMiB < 0 || c.Cache.HotMiB*MiB > c.CapacityBytes() {
			return errors.New("cache.hot_mib must be between 0 and capacity")
		}
		if c.Cache.TempDir == "" {
			c.Cache.TempDir = filepath.Join(os.TempDir(), "ebcache")
		}
		if err := os.MkdirAll(c.Cache.TempDir, 0o700); err != nil {
			return fmt.Errorf("create cache.temp_dir: %w", err)
		}
	}
	if c.Prefetch.HighWatermark <= 0 || c.Prefetch.HighWatermark > 1 {
		return errors.New("prefetch.high_watermark must be in (0,1]")
	}
	if c.Prefetch.LowWatermark <= 0 || c.Prefetch.LowWatermark >= c.Prefetch.HighWatermark {
		return errors.New("prefetch.low_watermark must be in (0, high_watermark)")
	}
	if c.Prefetch.ChunkKiB < 16 || c.Prefetch.ChunkKiB > 1024 {
		return errors.New("prefetch.chunk_kib must be between 16 and 1024")
	}
	if c.Prefetch.PauseTimeoutSec < 1 || c.Prefetch.PauseTimeoutSec > 600 {
		return errors.New("prefetch.pause_timeout_sec must be between 1 and 600")
	}
	if c.Prefetch.NoDataTimeoutSec < 1 || c.Prefetch.NoDataTimeoutSec > 120 {
		return errors.New("prefetch.no_data_timeout_sec must be between 1 and 120")
	}
	if c.Session.IdleTimeoutSec < 10 {
		return errors.New("session.idle_timeout_sec must be at least 10")
	}
	if c.Session.StopGraceSec < 0 || c.Session.StopGraceSec > 600 {
		return errors.New("session.stop_grace_sec must be between 0 and 600")
	}
	if c.Session.MaxSessions < 1 || c.Session.MaxSessions > 32 {
		return errors.New("session.max_sessions must be between 1 and 32")
	}
	if c.Session.SmallProbeKiB < 64 || c.Session.SmallProbeKiB > 8192 {
		return errors.New("session.small_probe_kib must be between 64 and 8192")
	}
	for _, h := range c.AllowedRedirectHosts {
		if strings.TrimSpace(h) == "" {
			return errors.New("allowed_redirect_hosts contains an empty entry")
		}
	}

	if err := normalizeFeedback(&c.Feedback); err != nil {
		return err
	}
	return nil
}

func normalizeFeedback(f *FeedbackConfig) error {
	f.PairingAddress = strings.TrimSpace(f.PairingAddress)
	f.Endpoint = strings.TrimSpace(f.Endpoint)
	f.DeviceID = strings.TrimSpace(f.DeviceID)
	f.DeviceIDFile = strings.TrimSpace(f.DeviceIDFile)
	f.Token = strings.TrimSpace(f.Token)
	for name, raw := range map[string]*string{
		"feedback.pairing_address": &f.PairingAddress,
		"feedback.endpoint":        &f.Endpoint,
	} {
		if *raw == "" {
			continue
		}
		u, err := url.Parse(*raw)
		if err != nil {
			return fmt.Errorf("%s is invalid: %w", name, err)
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return fmt.Errorf("%s scheme must be http or https", name)
		}
		if u.Host == "" {
			return fmt.Errorf("%s has no host", name)
		}
		if u.User != nil {
			return fmt.Errorf("%s must not embed credentials", name)
		}
		if u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("%s must not contain query or fragment", name)
		}
		u.Path = strings.TrimRight(u.Path, "/")
		*raw = u.String()
	}
	if len(f.DeviceID) > 128 {
		return errors.New("feedback.device_id is too long")
	}
	if len([]rune(f.DeviceID)) > 0 {
		for _, r := range f.DeviceID {
			if r <= 0x20 || r == 0x7f {
				return errors.New("feedback.device_id must not contain whitespace or control characters")
			}
		}
	}
	if f.Enabled && f.DeviceID == "" && f.DeviceIDFile == "" {
		dir, err := os.UserConfigDir()
		if err != nil || dir == "" {
			dir = os.TempDir()
		}
		f.DeviceIDFile = filepath.Join(dir, "ebcache", "device-id")
	}
	return nil
}

// FeedbackEndpoint returns the exact POST target for Cache Feedback Protocol
// v1, or "" when no pairing address/endpoint was configured.
func (c *Config) FeedbackEndpoint() string {
	if strings.TrimSpace(c.Feedback.Endpoint) != "" {
		return strings.TrimSuffix(c.Feedback.Endpoint, "/")
	}
	if strings.TrimSpace(c.Feedback.PairingAddress) != "" {
		return strings.TrimSuffix(c.Feedback.PairingAddress, "/") + "/__embybond/cache-feedback/v1"
	}
	return ""
}

// UpstreamURL returns a copy of the validated upstream URL. Finalize must
// have been called first.
func (c *Config) UpstreamURL() *url.URL {
	if c._upstreamURL == nil {
		u, _ := url.Parse(c.Upstream)
		if u != nil {
			u.RawQuery = ""
			u.Path = strings.TrimRight(u.Path, "/")
		}
		return u
	}
	u := *c._upstreamURL
	return &u
}

const MiB int64 = 1 << 20

func (c *Config) CapacityBytes() int64   { return c.Cache.CapacityMiB * MiB }
func (c *Config) BlockBytes() int64      { return c.Cache.BlockKiB << 10 }
func (c *Config) BackwardBytes() int64   { return c.Cache.BackwardMiB * MiB }
func (c *Config) HotBytes() int64        { return c.Cache.HotMiB * MiB }
func (c *Config) ChunkBytes() int64      { return c.Prefetch.ChunkKiB << 10 }
func (c *Config) SmallProbeBytes() int64 { return c.Session.SmallProbeKiB << 10 }
func (c *Config) IdleTimeout() time.Duration {
	return time.Duration(c.Session.IdleTimeoutSec) * time.Second
}
func (c *Config) StopGrace() time.Duration {
	return time.Duration(c.Session.StopGraceSec) * time.Second
}
func (c *Config) PauseTimeout() time.Duration {
	return time.Duration(c.Prefetch.PauseTimeoutSec) * time.Second
}
func (c *Config) NoDataTimeout() time.Duration {
	return time.Duration(c.Prefetch.NoDataTimeoutSec) * time.Second
}
