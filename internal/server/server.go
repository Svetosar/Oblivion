// SPDX-License-Identifier: AGPL-3.0-or-later

// Package server wires the kernel HTTP server.
package server

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"oblivion/internal/admin"
	"oblivion/internal/config"
	"oblivion/internal/httpx"
	"oblivion/internal/plugins"
	"oblivion/sdk"
)

// New builds the HTTP server. Routes are registered on a ServeMux (Go 1.22+ patterns).
func New(cfg config.Config, log *slog.Logger, d *sql.DB, mgr *plugins.Manager, adminPrefix string) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := d.PingContext(ctx); err != nil {
			http.Error(w, "db unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte("ok\n"))
	})

	// Everything else belongs to plugins: /api/ to their API routes, the rest
	// to their public routes. The identity middleware resolves the principal
	// for every request and fails closed.
	mount := "/" + adminPrefix + "/admin"
	adminUI := admin.Handler(adminPrefix, cfg.SecureCookie)
	mux.Handle("GET "+mount, http.RedirectHandler(mount+"/", http.StatusMovedPermanently))
	mux.Handle("GET "+mount+"/", adminUI)
	apiRoot := http.NewServeMux()
	mgr.RegisterKernelAPI(apiRoot)
	apiRoot.Handle("/", mgr.APIHandler())
	mux.Handle("/api/", adminGate(adminPrefix, cfg.SecureCookie, apiRoot))
	mux.Handle("/", mgr.PublicHandler())

	// First is outermost. Security headers wrap everything, so even a panic
	// (500) or a rejected identity (403) carries the CSP and friends.
	handler := httpx.Chain(mux,
		httpx.SecurityHeaders(cfg.SecureCookie),
		httpx.Recover(log),
		httpx.AccessLog(log, "/"+adminPrefix),
		httpx.ForwardedHint(log, cfg.TrustedProxies),
		httpx.Gzip,
		bodyLimit(cfg.MaxBodyBytes, mgr),
		mgr.IdentityMiddleware,
	)
	return &http.Server{
		Addr:              cfg.Listen,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
}

// Serve runs the server until ctx is cancelled, then shuts down gracefully.
func Serve(ctx context.Context, srv *http.Server, wait time.Duration, log *slog.Logger) error {
	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", srv.Addr)
		errc <- srv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		return err
	}
	if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// bodyLimit applies the default request body limit, raised for the API routes
// of plugins that declare MaxBodyBytes in their manifest.
func bodyLimit(def int64, mgr *plugins.Manager) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, mgr.BodyLimit(r.URL.Path, def))
			next.ServeHTTP(w, r)
		})
	}
}

// adminGate hides unauthenticated auth entry points behind the gate cookie
// issued when visiting the secret admin URL. Direct bot hits receive 404.
func adminGate(prefix string, secureCookie bool, next http.Handler) http.Handler {
	cookieName := admin.GateCookieName(secureCookie)
	want := []byte(admin.GateCookieValue(prefix))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/api/v1/auth/login" || p == "/api/v1/auth/setup" ||
			p == "/api/v1/auth/challenge" || strings.HasPrefix(p, "/api/v1/auth/captcha/") ||
			p == "/api/v1/auth/me" || strings.HasPrefix(p, "/api/v1/kernel/") ||
			strings.HasPrefix(p, "/api/v1/ext/") {
			if sdk.PrincipalFrom(r.Context()) == nil {
				c, err := r.Cookie(cookieName)
				if err != nil || subtle.ConstantTimeCompare([]byte(c.Value), want) != 1 {
					http.NotFound(w, r)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}
