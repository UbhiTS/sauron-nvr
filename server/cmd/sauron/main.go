package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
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
	"sauron-nvr/internal/recorder"
)

func main() {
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

	go func() {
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

	aiScript := os.Getenv("SAURON_AI_SCRIPT")
	if aiScript == "" {
		aiScript = "/app/ai/sauron_ai.py"
	}
	if hw.CanRunLocalAI {
		if _, err := os.Stat(aiScript); err == nil {
			go superviseAIWorker(ctx, aiScript)
		} else {
			log.Printf("[ai-worker] script %s not found; running without local AI subprocess", aiScript)
		}
	} else {
		log.Printf("[ai-worker] skipped cleanly (canRunLocalAi=false - 0 MB Python RAM used)")
	}

	g2 := go2rtc.NewManager(cfg)
	rec := recorder.NewManager(cfg, store, func(p string) (uint64, uint64, error) {
		free, total, _, err := api.DiskUsage(p)
		return free, total, err
	}).WithAudioAACCheck(g2.HasNativeAAC)
	exp := exporter.NewService(cfg, store)
	aiBridge := ai.NewBridge(cfg.AIWorkerURL, hw.CanRunLocalAI, cfg.ThumbsDir, store)

	srv := api.NewServer(ctx, cfg, store, hw, g2, rec, exp, aiBridge)
	if cams, err := store.ListCameras(); err == nil {
		if err := g2.SyncConfig(cams); err != nil {
			log.Printf("[go2rtc] initial config sync warning: %v", err)
		}
	}
	g2.Start(ctx)
	rec.Start(ctx)
	srv.SyncAllCameras()

	httpSrv := &http.Server{Addr: cfg.ListenAddr, Handler: srv.Handler(), ReadHeaderTimeout: 15 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 64 << 10}
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		log.Printf("shutting down gracefully...")
		shutCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
		time.Sleep(500 * time.Millisecond)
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
		cmd.Dir, cmd.Stdout, cmd.Stderr = filepath.Dir(scriptPath), os.Stdout, os.Stderr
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
