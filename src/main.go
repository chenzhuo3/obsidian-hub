package main

import (
	"log"
	"net"
	"net/http"
	"os"
	"time"
)

func main() {
	cfg := LoadConfig()
	if err := ValidateBindAddr(cfg.BindAddr); err != nil {
		log.Fatalf("startup refused: %v", err)
	}
	srv, err := NewServer(cfg)
	if err != nil {
		log.Fatalf("startup failed: %v", err)
	}
	defer srv.Close()
	ln, err := net.Listen("tcp", cfg.BindAddr)
	if err != nil {
		log.Fatalf("listen failed on %s: %v", cfg.BindAddr, err)
	}
	httpSrv := &http.Server{
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       35 * time.Second,
		WriteTimeout:      35 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	log.Printf("obsidian-mcp listening on %s (vault=%s state=%s)", ln.Addr().String(), cfg.VaultDir, cfg.StateDir)
	if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
		log.Printf("server error: %v", err)
		os.Exit(1)
	}
}
