package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultsAndValidation(t *testing.T) {
	cfg := Default()
	if err := cfg.Finalize(); err == nil {
		t.Fatal("Finalize accepted empty upstream")
	}
	cfg.Upstream = "http://192.168.1.1:8096/"
	if err := cfg.Finalize(); err != nil {
		t.Fatalf("default config with upstream failed: %v", err)
	}
	if cfg.Listen != "127.0.0.1:18096" {
		t.Fatalf("listen=%q", cfg.Listen)
	}
	if cfg.CapacityBytes() != 512<<20 {
		t.Fatalf("capacity=%d", cfg.CapacityBytes())
	}
	if cfg.Upstream != "http://192.168.1.1:8096" {
		t.Fatalf("upstream not normalized: %q", cfg.Upstream)
	}
	if cfg.Prefetch.NoDataTimeoutSec != 3 || cfg.NoDataTimeout() != 3e9 {
		t.Fatalf("no_data_timeout_sec default=%d dur=%v", cfg.Prefetch.NoDataTimeoutSec, cfg.NoDataTimeout())
	}
	badTimeout := Default()
	badTimeout.Upstream = "http://192.168.1.1:8096"
	badTimeout.Prefetch.NoDataTimeoutSec = 0
	if err := badTimeout.Finalize(); err == nil {
		t.Fatal("accepted zero no_data_timeout_sec")
	}

	bad := Default()
	bad.Upstream = "ftp://example.com"
	bad.Cache.Mode = ModeMemory
	if err := bad.Finalize(); err == nil {
		t.Fatal("accepted non-http upstream")
	}
	bad = Default()
	bad.Upstream = "http://192.168.1.1:8096"
	bad.Cache.Mode = "unknown"
	if err := bad.Finalize(); err == nil {
		t.Fatal("accepted unknown cache mode")
	}
	bad = Default()
	bad.Upstream = "http://192.168.1.1:8096"
	bad.Cache.Mode = ModeMemory
	bad.Prefetch.LowWatermark = 0.99
	if err := bad.Finalize(); err == nil {
		t.Fatal("accepted low watermark >= high watermark")
	}
}

func TestLoadFileOverlay(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	raw := `{"upstream":"http://192.168.1.1:8096","listen":"127.0.0.1:18096","cache":{"mode":"memory","capacity_mib":128,"block_kib":1024,"backward_mib":8,"hot_mib":32}}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Cache.Mode != ModeMemory || cfg.Cache.CapacityMiB != 128 || cfg.Prefetch.HighWatermark != 0.95 {
		t.Fatalf("unexpected overlay: %+v", cfg.Cache)
	}
	if cfg.Cache.HotMiB != 32 {
		t.Fatalf("hot_mib lost: %d", cfg.Cache.HotMiB)
	}
}
