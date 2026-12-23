// app-hub: monitor GitHub releases for apps installed on Android TVs/boxes and
// install updates over ADB.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"apphub/internal/adb"
	"apphub/internal/ai"
	"apphub/internal/config"
	"apphub/internal/github"
	"apphub/internal/monitor"
	"apphub/internal/store"
	"apphub/internal/version"
	"apphub/internal/web"
)

func main() {
	configPath := flag.String("config", "config.yaml", "path to the YAML config file")
	showVersion := flag.Bool("version", false, "print version and exit")
	gatewaySocket := flag.String("gateway-socket", "", "optional unix socket path for the fnOS unified gateway")
	gatewayPrefix := flag.String("gateway-prefix", "", "public path prefix when served through the fnOS unified gateway, e.g. /app/tv-hub")
	flag.Parse()
	if *showVersion {
		fmt.Printf("app-hub %s (%s)\n", version.Version, version.BuildTime)
		return
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	cfg, err := config.Load(*configPath)
	if err != nil {
		logger.Error("load config failed", "error", err)
		os.Exit(1)
	}
	if p := strings.TrimSpace(*gatewayPrefix); p != "" {
		cfg.Server.GatewayPrefix = strings.TrimRight(p, "/")
	}
	if cfg.Server.GatewayPrefix != "" && !strings.HasPrefix(cfg.Server.GatewayPrefix, "/") {
		logger.Error("invalid gateway prefix", "prefix", cfg.Server.GatewayPrefix)
		os.Exit(1)
	}
	st, err := store.Open(cfg.Storage.Path)
	if err != nil {
		logger.Error("open database failed", "path", cfg.Storage.Path, "error", err)
		os.Exit(1)
	}
	defer st.Close()
	if err := os.MkdirAll(cfg.Storage.DownloadsDir, 0o755); err != nil {
		logger.Error("create downloads dir failed", "path", cfg.Storage.DownloadsDir, "error", err)
		os.Exit(1)
	}
	// adb keeps its server state under $HOME/.android.
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		_ = os.MkdirAll(filepath.Join(home, ".android"), 0o700)
	}

	proxyFn := func() string {
		if v, ok, err := st.Setting(store.ProxySettingKey); err == nil && ok {
			return v
		}
		return cfg.Proxy.URL
	}
	adbClient := adb.New(cfg.ADB.Binary, time.Duration(cfg.ADB.TimeoutSec)*time.Second,
		time.Duration(cfg.ADB.InstallTimeoutSec)*time.Second, logger)
	ghClient := github.New(proxyFn, 30*time.Second, logger)
	aiClient := ai.New(proxyFn, logger)
	engine := monitor.New(&cfg, st, adbClient, ghClient, aiClient, logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go engine.Run(ctx)

	webSrv := web.New(&cfg, st, engine, adbClient, logger)
	webLn, err := net.Listen("tcp", cfg.Server.Listen)
	if err != nil {
		logger.Error("web listen failed", "addr", cfg.Server.Listen, "error", err)
		os.Exit(1)
	}

	var gatewayLn net.Listener
	if socketPath := strings.TrimSpace(*gatewaySocket); socketPath != "" {
		if err := os.Remove(socketPath); err != nil && !os.IsNotExist(err) {
			logger.Error("remove stale gateway socket failed", "path", socketPath, "error", err)
			os.Exit(1)
		}
		ln, err := net.Listen("unix", socketPath)
		if err != nil {
			logger.Error("gateway socket listen failed", "path", socketPath, "error", err)
			os.Exit(1)
		}
		if err := os.Chmod(socketPath, 0o666); err != nil {
			logger.Error("chmod gateway socket failed", "path", socketPath, "error", err)
			_ = ln.Close()
			os.Exit(1)
		}
		gatewayLn = ln
	}

	httpSrv := &http.Server{
		Addr:              cfg.Server.Listen,
		Handler:           webSrv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		logger.Info("app-hub web ui listening", "addr", webLn.Addr().String(), "version", version.Version,
			"poll_interval_sec", cfg.Poll.IntervalSec)
		if err := httpSrv.Serve(webLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("web server stopped", "error", err)
			stop()
		}
	}()
	if gatewayLn != nil {
		go func() {
			logger.Info("app-hub gateway listening", "socket", *gatewaySocket, "prefix", cfg.Server.GatewayPrefix)
			if err := httpSrv.Serve(gatewayLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("gateway server stopped", "error", err)
				stop()
			}
		}()
	}

	<-ctx.Done()
	logger.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	if gatewayLn != nil {
		_ = gatewayLn.Close()
		_ = os.Remove(*gatewaySocket)
	}
}
