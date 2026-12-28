// ebcache is the standalone CLI build of the EmbyBond Cache proxy core. The
// same core is used by the Android TV wrapper in mobile/.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"ebcache/internal/config"
	"ebcache/internal/proxy"
)

const version = "0.3.0"

func main() {
	var (
		configPath = flag.String("config", "", "path to JSON config file")
		upstream   = flag.String("upstream", "", "upstream Emby/EmbyBond URL, e.g. http://192.168.3.1:8096")
		listen     = flag.String("listen", "", "local proxy listen address (default 127.0.0.1:18096)")
		cacheMiB   = flag.Int64("cache-mib", 0, "cache capacity in MiB (default 512)")
		mode       = flag.String("mode", "", "cache mode: memory or hybrid")
		tempDir    = flag.String("temp-dir", "", "private temp directory for hybrid mode")
		showVer    = flag.Bool("version", false, "print version and exit")
	)
	flag.Parse()
	if *showVer {
		fmt.Println("ebcache " + version)
		return
	}

	var cfg config.Config
	var err error
	if *configPath != "" {
		cfg, err = config.LoadFile(*configPath)
		if err != nil {
			log.Fatalf("load config: %v", err)
		}
	} else {
		cfg = config.Default()
	}
	if *upstream != "" {
		cfg.Upstream = *upstream
	}
	if *listen != "" {
		cfg.Listen = *listen
	}
	if *cacheMiB > 0 {
		cfg.Cache.CapacityMiB = *cacheMiB
	}
	if *mode != "" {
		cfg.Cache.Mode = *mode
	}
	if *tempDir != "" {
		cfg.Cache.TempDir = *tempDir
	}
	if err := cfg.Finalize(); err != nil {
		log.Fatalf("config error: %v", err)
	}

	srv, err := proxy.New(cfg)
	if err != nil {
		log.Fatalf("init proxy: %v", err)
	}
	defer srv.Close()

	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		log.Fatalf("listen %s: %v", cfg.Listen, err)
	}
	log.Printf("ebcache %s listening on http://%s -> upstream %s (cache=%d MiB mode=%s)", version, ln.Addr().String(), cfg.Upstream, cfg.Cache.CapacityMiB, cfg.Cache.Mode)
	if !isLoopbackListen(cfg.Listen) {
		log.Printf("warning: listen address is not loopback; only use this on a trusted network (status endpoint remains loopback-only)")
	}

	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
		// No WriteTimeout: media responses are long-lived progressive streams.
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-stop
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(ctx)
	}()

	err = httpSrv.Serve(ln)
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Printf("server error: %v", err)
		os.Exit(1)
	}
}

func isLoopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}
