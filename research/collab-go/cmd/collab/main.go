// Command collab is a proof of concept of the live collaboration service in
// Go (MUL-10675): the Hocuspocus wire protocol and every document's Yjs
// state in Go (github.com/Deln0r/ygo), the editor's Markdown codec in a
// pool of Node worker processes running the unchanged TypeScript codec.
//
// It talks to the same Go API endpoints as apps/collab and accepts the same
// tickets, so the existing editor connects to it unchanged.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func env(name, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return fallback
}

func envInt(name string, fallback int) int {
	if v, err := strconv.Atoi(env(name, "")); err == nil && v > 0 {
		return v
	}
	return fallback
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	cfg := Config{
		Port:                     envInt("COLLAB_PORT", 8095),
		Secret:                   env("COLLAB_SECRET", ""),
		APIURL:                   strings.TrimRight(env("MULTICA_API_URL", ""), "/"),
		StoreDebounce:            time.Duration(envInt("COLLAB_STORE_DEBOUNCE_MS", 5000)) * time.Millisecond,
		StoreMaxDebounce:         time.Duration(envInt("COLLAB_STORE_MAX_DEBOUNCE_MS", 30000)) * time.Millisecond,
		MaxMessageBytes:          envInt("COLLAB_MAX_MESSAGE_BYTES", 8<<20),
		MaxConnectionsPerActor:   envInt("COLLAB_MAX_CONNECTIONS_PER_ACTOR", 100),
		MaxDocumentsPerWorkspace: envInt("COLLAB_MAX_DOCUMENTS_PER_WORKSPACE", 500),
		MaxHeapBytes:             uint64(envInt("COLLAB_MAX_HEAP_MB", 0)) << 20,
		CodecWorkers:             envInt("COLLAB_CODEC_WORKERS", 4),
		CodecCmd:                 strings.Fields(env("COLLAB_CODEC_CMD", "node --import tsx bench/codec-worker.ts")),
		CodecDir:                 env("COLLAB_CODEC_DIR", "../../apps/collab"),
		CodecTimeout:             time.Duration(envInt("COLLAB_CODEC_TIMEOUT_MS", 20000)) * time.Millisecond,
	}
	if cfg.Secret == "" || cfg.APIURL == "" {
		fmt.Fprintln(os.Stderr, "COLLAB_SECRET and MULTICA_API_URL are required")
		os.Exit(2)
	}
	codec, err := NewCodecPool(cfg.CodecWorkers, cfg.CodecCmd, cfg.CodecDir, cfg.CodecTimeout, log)
	if err != nil {
		fmt.Fprintln(os.Stderr, "codec:", err)
		os.Exit(1)
	}
	defer codec.Close()
	if path := env("COLLAB_CODEC_BENCH", ""); path != "" {
		codecBench(codec, path, cfg.CodecWorkers)
		return
	}
	srv := NewServer(cfg, NewAPI(cfg.APIURL, cfg.Secret), codec, log)
	httpSrv := &http.Server{Addr: fmt.Sprintf(":%d", cfg.Port), Handler: srv.Handler()}
	go func() {
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}()
	log.Info("collab-go listening", "port", cfg.Port, "codec_workers", cfg.CodecWorkers)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	<-stop
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// Store every open document before exiting.
	srv.mu.Lock()
	rooms := make([]*Room, 0, len(srv.rooms))
	for _, r := range srv.rooms {
		rooms = append(rooms, r)
	}
	srv.mu.Unlock()
	for _, r := range rooms {
		r.writeMu.Lock()
		if _, err := r.persist(ctx, persistReq{}, 0); err != nil {
			log.Warn("store on shutdown failed", "name", r.name, "error", err)
		}
		r.writeMu.Unlock()
	}
	_ = httpSrv.Shutdown(ctx)
}
