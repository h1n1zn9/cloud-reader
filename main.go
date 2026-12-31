package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"cloud-reader/internal/archiver"
	"cloud-reader/internal/config"
	"cloud-reader/internal/gdrive"
	"cloud-reader/internal/library"
	"cloud-reader/internal/ops"
	"cloud-reader/internal/pcqueue"
	"cloud-reader/internal/server"
	"cloud-reader/internal/sources"
	"cloud-reader/internal/tunnel"
)

func main() {
	cfg, err := config.LoadValidated()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	// Hard-guard memory usage for 256MB / 512MB Pterodactyl containers
	if cfg.MemLimitMB > 0 {
		debug.SetMemoryLimit(cfg.MemLimitMB << 20)
	}

	store, err := library.NewStore(cfg.DataDir, cfg.CacheDir, cfg.MaxCacheMB)
	if err != nil {
		log.Fatalf("init store: %v", err)
	}

	var driveInitErr error
	var driveClient *gdrive.Client
	if cfg.ServiceAccountJSON != "" {
		tp, err := gdrive.NewTokenProviderFromJSON([]byte(cfg.ServiceAccountJSON), nil)
		if err != nil {
			driveInitErr = err
			log.Printf("[WARN] SERVICE_ACCOUNT_JSON 無效: %v", err)
		} else {
			driveClient = gdrive.NewClient(tp)
			log.Printf("[Drive] 已載入環境變數服務帳戶: %s", driveClient.ClientEmail())
		}
	} else if _, err := os.Stat(cfg.ServiceAccountFile); err == nil {
		tp, err := gdrive.NewTokenProviderFromFile(cfg.ServiceAccountFile, nil)
		if err != nil {
			driveInitErr = err
			log.Printf("[WARN] 無法載入 %s: %v", cfg.ServiceAccountFile, err)
		} else {
			driveClient = gdrive.NewClient(tp)
			log.Printf("[Drive] 已載入服務帳戶金鑰 (%s): %s", cfg.ServiceAccountFile, driveClient.ClientEmail())
		}
	} else {
		if !os.IsNotExist(err) {
			driveInitErr = err
		} else if cfg.GDriveFolderID != "" {
			driveInitErr = fmt.Errorf("已設定 GDRIVE_FOLDER_ID 但找不到服務帳戶金鑰 (%s)", cfg.ServiceAccountFile)
		}
		log.Printf("[Drive] 尚未找到服務帳戶金鑰 (%s)，請放入 JSON 並設定 GDRIVE_FOLDER_ID", cfg.ServiceAccountFile)
	}

	srcMgr, err := sources.NewManager(cfg.DataDir, "plugin-runner/runner.mjs")
	if err != nil {
		log.Fatalf("init sources manager: %v", err)
	}
	defer srcMgr.ShutdownRunner()

	bgCtx, bgCancel := context.WithCancel(context.Background())
	defer bgCancel()

	if len(srcMgr.ListSources()) == 0 {
		go func() {
			ctx, cancel := context.WithTimeout(bgCtx, 30*time.Second)
			defer cancel()
			if n, err := srcMgr.RefreshCatalog(ctx); err != nil {
				log.Printf("[Sources] 初次同步 Mangayomi-Plugins 失敗: %v", err)
			} else {
				log.Printf("[Sources] 已載入 %d 個線上來源 (Mangayomi-Plugins)", n)
			}
		}()
	}

	srv := server.New(cfg, driveClient, store, srcMgr, nil)
	srv.SetDriveInitError(driveInitErr)
	archMgr := archiver.NewManager(cfg, srcMgr, func(ctx context.Context) {
		_, _ = srv.ScanLibrary(ctx)
	})
	defer srv.Close()
	defer archMgr.Close()
	srv.SetArchiver(archMgr)

	updChecker := sources.NewUpdateChecker(srcMgr, cfg.AutoCheckHours, archMgr.IsBusy)
	defer updChecker.Close()
	srv.SetUpdateChecker(updChecker)

	opsMgr := ops.NewManager(cfg, func() {
		store.ReloadUserData()
		srcMgr.ReloadUserData()
		archMgr.ReloadHistory()
	}, archMgr.IsBusy)
	defer opsMgr.Close()
	srv.SetOps(opsMgr)

	pcQueue := pcqueue.NewManager(cfg.DataDir)
	srv.SetPCQueue(pcQueue)

	handler := srv.Handler()

	var tunMgr *tunnel.Manager
	if !cfg.TSDisable && (cfg.TSAuthKey != "" || tunnel.HasExistingState(cfg.DataDir)) {
		funnelEnabled := cfg.TSFunnel
		if funnelEnabled && strings.TrimSpace(cfg.AppPassword) == "" {
			log.Print("[SECURITY] Funnel disabled: public access requires APP_PASSWORD. Starting tailnet-only.")
			funnelEnabled = false
		}
		tunMgr = tunnel.StartAsync(cfg.DataDir, cfg.TSHostname, cfg.TSAuthKey, funnelEnabled, handler)
		defer tunMgr.Close()
	} else {
		tunMgr = tunnel.NewDisabled()
	}
	srv.SetTunnel(tunMgr)

	// Always scan library in background on boot AND periodically every 10 minutes so newly crawled
	// Google Drive books (from local PC or another device) appear automatically on iPhone!
	if driveInitErr != nil || cfg.GDriveFolderID != "" || cfg.LocalLibraryDir != "" {
		go func() {
			runScan := func(label string) {
				if archMgr.IsBusy() || bgCtx.Err() != nil {
					return
				}
				ctx, cancel := context.WithTimeout(bgCtx, 2*time.Minute)
				defer cancel()
				n, err := srv.ScanLibrary(ctx)
				if err != nil {
					log.Printf("[Scan] %s掃描失敗: %v", label, err)
				} else {
					log.Printf("[Scan] %s掃描完成，共索引 %d 本書", label, n)
				}
			}
			runScan("啟動自動")
			ticker := time.NewTicker(10 * time.Minute)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					runScan("定時背景")
				case <-bgCtx.Done():
					return
				}
			}
		}()
	}

	addr := fmt.Sprintf("%s:%d", cfg.BindAddr, cfg.Port)
	httpServer := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       90 * time.Second,
	}

	go func() {
		log.Printf("==================================================")
		log.Printf(" %s 已啟動！(記憶體保護上限: %d MB)", cfg.AppTitle, cfg.MemLimitMB)
		log.Printf(" 本機網址:  http://127.0.0.1:%d", cfg.Port)
		for _, ip := range localIPv4s() {
			log.Printf(" 區網/VPN:  http://%s:%d", ip, cfg.Port)
		}
		log.Printf("==================================================")
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server error: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	log.Printf("正在優雅關閉伺服器...")
	bgCancel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(ctx)
}

func localIPv4s() []string {
	var ips []string
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipNet, ok := a.(*net.IPNet); ok {
				if v4 := ipNet.IP.To4(); v4 != nil && !v4.IsLinkLocalUnicast() {
					ips = append(ips, v4.String())
				}
			}
		}
	}
	return ips
}
