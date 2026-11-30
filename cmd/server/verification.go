package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"appkitchen/checker/chromecheck"
	"appkitchen/engine"
	"appkitchen/httpapi"
)

type verification struct {
	server  *http.Server
	checker *chromecheck.Checker
	db      engine.DBStore
	mu      sync.RWMutex
	active  map[string]struct{}
}

func startVerifier(db engine.DBStore, profileDir string) (*verification, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	address := listener.Addr().String()
	baseURL := "http://" + address
	v := &verification{
		db: db, checker: chromecheck.NewWithProfile(baseURL, db, 1, profileDir), active: make(map[string]struct{}),
	}
	harness := httpapi.NewScopedHarness(db, v.scope)
	server := &http.Server{
		Addr:              address,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		IdleTimeout:       30 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			if r.Host != address || (origin != "" && origin != baseURL) {
				http.NotFound(w, r)
				return
			}
			harness.ServeHTTP(w, r)
		}),
	}
	v.server = server
	go func() { _ = server.Serve(listener) }()
	return v, nil
}

func (v *verification) scope(app string, operation func() error) error {
	v.mu.RLock()
	defer v.mu.RUnlock()
	for prefix := range v.active {
		if strings.HasPrefix(app, prefix+"-") {
			return operation()
		}
	}
	return engine.ErrNotFound
}

func (v *verification) Run(ctx context.Context, input engine.VerifyInput) (report engine.Report, err error) {
	// The engine uses verify-<run>-aN. The loopback DB uses the platform namespace.
	prefix := "verify_" + strings.TrimPrefix(input.AppPrefix, "verify-")
	input.AppPrefix = prefix
	v.mu.Lock()
	v.active[prefix] = struct{}{}
	v.mu.Unlock()
	defer func() {
		v.mu.Lock()
		delete(v.active, prefix)
		v.mu.Unlock()
		// Drain any HTTP writes in flight after the checker's own cleanup.
		err = errors.Join(err, v.db.DeletePrefix(prefix+"-"))
	}()
	return v.checker.Run(ctx, input)
}

func (v *verification) Close() {
	v.checker.Close()
	_ = v.server.Close()
}
