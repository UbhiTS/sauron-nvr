package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"sauron-nvr/internal/ai"
	"sauron-nvr/internal/api"
	"sauron-nvr/internal/camnet"
	"sauron-nvr/internal/config"
	"sauron-nvr/internal/db"
	"sauron-nvr/internal/exporter"
	"sauron-nvr/internal/go2rtc"
	"sauron-nvr/internal/hardware"
	"sauron-nvr/internal/models"
	"sauron-nvr/internal/recorder"
)

func runHealthcheck(args []string) int {
	fs := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	port := strings.TrimSpace(os.Getenv("SAURON_PORT"))
	if port == "" {
		port = "8090"
	}
	defaultURL := fmt.Sprintf("http://127.0.0.1:%s/api/v1/readyz", port)
	target := fs.String("url", defaultURL, "readiness URL")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, *target, nil)
	if err != nil {
		return 1
	}
	resp, err := (&http.Client{Timeout: 4 * time.Second}).Do(req)
	if err != nil {
		return 1
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return 0
	}
	return 1
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(runHealthcheck(os.Args[2:]))
	}

	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	log.SetPrefix("[sauron] ")

	cfg := config.Load()
	for _, w := range cfg.Validate() {
		log.Printf("[config] warning: %s", w)
	}
	if err := cfg.EnsureDirs(); err != nil {
		log.Fatalf("failed preparing directories: %v", err)
	}

	hw := hardware.Probe()
	log.Printf("hardware probe: %s | canRunLocalAi=%v | hwEncoder=%v | devices=%d", hw.OSProbe, hw.CanRunLocalAI, hw.HWEncoder != nil, len(hw.DetectedDevices))

	store, err := db.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("failed opening sqlite WAL db at %s: %v", cfg.DBPath, err)
	}
	defer func() { _ = store.Close() }()
	if jm, err := store.JournalMode(); err == nil {
		log.Printf("database ready at %s (journal_mode=%s, cameras=%d)", cfg.DBPath, jm, store.CountCameras())
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var bgWG sync.WaitGroup
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		t := time.NewTicker(2 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := store.CheckpointPassive(); err != nil {
					log.Printf("[db] passive WAL checkpoint warning: %v", err)
				}
			}
		}
	}()

	var computeCfg models.ComputeSettings
	_, _ = store.GetSetting("compute", &computeCfg)
	aiEnabled := hw.CanRunLocalAI && computeCfg.ActiveModeID != "recorder-only"

	aiScript := os.Getenv("SAURON_AI_SCRIPT")
	if aiScript == "" {
		aiScript = "/app/ai/sauron_ai.py"
	}
	if aiEnabled {
		if _, err := os.Stat(aiScript); err == nil {
			bgWG.Add(1)
			go func() {
				defer bgWG.Done()
				superviseAIWorker(ctx, aiScript)
			}()
		} else {
			log.Printf("[ai-worker] script %s not found; running without local AI subprocess", aiScript)
		}
	} else {
		log.Printf("[ai-worker] skipped cleanly (local AI disabled or recorder-only mode - 0 MB Python RAM used)")
	}

	g2 := go2rtc.NewManager(cfg)
	rec := recorder.NewManager(cfg, store, func(p string) (uint64, uint64, error) {
		free, total, _, err := api.DiskUsage(p)
		return free, total, err
	}).WithAudioAACCheck(g2.HasNativeAAC)
	exp := exporter.NewService(cfg, store)
	aiBridge := ai.NewBridge(cfg.AIWorkerURL, aiEnabled, cfg.ThumbsDir, store)

	srv := api.NewServer(ctx, cfg, store, hw, g2, rec, exp, aiBridge)
	if cams, err := store.ListCameras(); err == nil {
		if err := g2.SyncConfig(cams); err != nil {
			log.Printf("[go2rtc] initial config sync warning: %v", err)
		}
	}
	g2.Start(ctx)
	rec.Start(ctx)
	srv.SyncAllCameras()

	httpSrv := &http.Server{
		Addr: cfg.ListenAddr, Handler: srv.Handler(),
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 15 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 64 << 10,
	}
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		log.Printf("shutting down gracefully...")
		shutCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
		srv.Close()
		workersDone := make(chan struct{})
		go func() {
			rec.Wait()
			g2.Wait()
			bgWG.Wait()
			close(workersDone)
		}()
		select {
		case <-workersDone:
		case <-time.After(10 * time.Second):
			log.Printf("shutdown timeout reached while waiting for background workers")
		}
	}()

	log.Printf("Sauron NVR %s listening on %s (web=%s, tv=%s, recordings=%s)", api.ServerVersion, cfg.ListenAddr, cfg.WebDir, cfg.TVDir, cfg.RecordingDir)
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("http server failed: %v", err)
	}
	<-shutdownDone
}

func superviseAIWorker(ctx context.Context, scriptPath string) {
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		log.Printf("[ai-worker] python3 not found in PATH")
		return
	}
	backoff := 3 * time.Second
	for ctx.Err() == nil {
		started := time.Now()
		cmd := exec.CommandContext(ctx, pyBin, scriptPath)
		cmd.Dir, cmd.Stdout, cmd.Stderr, cmd.WaitDelay = filepath.Dir(scriptPath), os.Stdout, os.Stderr, 4*time.Second
		cmd.Cancel = func() error {
			if cmd.Process != nil {
				return cmd.Process.Signal(syscall.SIGTERM)
			}
			return nil
		}
		log.Printf("[ai-worker] starting %s %s", pyBin, scriptPath)
		err := cmd.Run()
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) >= 60*time.Second {
			backoff = 3 * time.Second
		}
		wait := camnet.JitteredBackoff(backoff)
		log.Printf("[ai-worker] exited (%v), restarting in %s", err, wait.Round(time.Millisecond))
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		backoff = min(30*time.Second, backoff*2)
	}
}
