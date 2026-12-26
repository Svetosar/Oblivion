// SPDX-License-Identifier: AGPL-3.0-or-later

package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"oblivion/internal/wasmplug"
	"oblivion/sdk"
)

type wasmBridge struct {
	kv     *kvStore
	log    *slog.Logger
	bus    *hookBus
	plugin string
}

func (b *wasmBridge) KVGet(ctx context.Context, key string) ([]byte, bool, error) {
	return b.kv.Get(ctx, key)
}

func (b *wasmBridge) KVSet(ctx context.Context, key string, val []byte) error {
	// Enforce per-plugin KV quota (key count and total byte size).
	var keys, totalBytes int
	err := b.kv.db.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(LENGTH(key) + LENGTH(value)), 0) FROM plugin_kv WHERE plugin_id = ? AND key != ?`,
		b.plugin, key).Scan(&keys, &totalBytes)
	if err != nil {
		return err
	}
	if keys >= wasmplug.MaxKVKeys || totalBytes+len(key)+len(val) > wasmplug.MaxKVTotalBytes {
		return wasmplug.ErrQuota
	}
	return b.kv.Set(ctx, key, val)
}

func (b *wasmBridge) KVDel(ctx context.Context, key string) error {
	return b.kv.Delete(ctx, key)
}

func (b *wasmBridge) Log(level, msg string) {
	switch level {
	case "warn":
		b.log.Warn(msg)
	case "error":
		b.log.Error(msg)
	default:
		b.log.Info(msg)
	}
}

func (b *wasmBridge) EmitAction(ctx context.Context, hook string, payload []byte) error {
	if len(payload) == 0 {
		b.bus.doAction(ctx, hook, json.RawMessage("null"))
		return nil
	}
	if !json.Valid(payload) {
		return errors.New("wasm action payload must be valid JSON")
	}
	b.bus.doAction(ctx, hook, json.RawMessage(append([]byte(nil), payload...)))
	return nil
}

func (m *Manager) handleExtAPI(w http.ResponseWriter, r *http.Request) {
	if sdk.PrincipalFrom(r.Context()) == nil {
		sdk.WriteError(w, http.StatusUnauthorized, "not authenticated")
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/api/v1/ext/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	id, _, _ := strings.Cut(rest, "/")
	if id == "" {
		http.NotFound(w, r)
		return
	}
	m.extMu.RLock()
	h := m.extHandlers[id]
	m.extMu.RUnlock()
	if h == nil {
		sdk.WriteError(w, http.StatusNotFound, "plugin not found")
		return
	}
	h.ServeHTTP(w, r)
}

type preparedWASM struct {
	mf      wasmplug.Manifest
	sb      *wasmplug.Sandbox
	handler http.Handler
}

func (m *Manager) compileWASM(ctx context.Context, mf wasmplug.Manifest, wasmBytes []byte) (*preparedWASM, error) {
	for _, p := range m.registered {
		if p.Manifest().ID == mf.ID {
			return nil, fmt.Errorf("plugin id %q collides with built-in plugin", mf.ID)
		}
	}
	br := &wasmBridge{
		kv:     &kvStore{db: m.db, plugin: mf.ID},
		log:    m.log.With("plugin", mf.ID, "wasm", true),
		bus:    m.bus,
		plugin: mf.ID,
	}
	sb, err := wasmplug.NewSandbox(ctx, mf, wasmBytes, br)
	if err != nil {
		return nil, err
	}
	var handler http.Handler
	if mf.HasCapability("http.api") {
		prefix := "/api/v1/ext/" + mf.ID
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			pr := sdk.PrincipalFrom(r.Context())
			if pr == nil {
				sdk.WriteError(w, http.StatusUnauthorized, "not authenticated")
				return
			}
			subPath := strings.TrimPrefix(r.URL.Path, prefix)
			if subPath == "" {
				subPath = "/"
			}
			body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			if err != nil {
				sdk.WriteError(w, http.StatusBadRequest, "read body")
				return
			}
			// Never expose secret login usernames to third-party WASM plugins.
			reqPayload, _ := json.Marshal(map[string]any{
				"method": r.Method,
				"path":   subPath,
				"query":  r.URL.RawQuery,
				"body":   string(body),
				"principal": map[string]any{
					"user_id": pr.UserID,
					"roles":   pr.Roles,
				},
			})
			out, err := sb.Call(r.Context(), wasmplug.KindHTTPAPI, reqPayload)
			if err != nil {
				if errors.Is(err, wasmplug.ErrBusy) {
					w.Header().Set("Retry-After", "1")
					sdk.WriteError(w, http.StatusServiceUnavailable, "plugin busy")
					return
				}
				m.log.Warn("wasm http.api failed", "plugin", mf.ID, "err", err)
				sdk.WriteError(w, http.StatusBadGateway, "plugin execution failed")
				return
			}
			var resp struct {
				Status int `json:"status"`
				Body   any `json:"body"`
			}
			if err := json.Unmarshal(out, &resp); err == nil && resp.Status >= 100 && resp.Status <= 599 {
				sdk.WriteJSON(w, resp.Status, resp.Body)
				return
			}
			if !json.Valid(out) {
				sdk.WriteError(w, http.StatusBadGateway, "invalid plugin response")
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write(out)
		})
	}
	return &preparedWASM{mf: mf, sb: sb, handler: handler}, nil
}

func (m *Manager) activateWASM(ctx context.Context, pw *preparedWASM) {
	mf, sb := pw.mf, pw.sb
	_ = m.UnloadWASM(ctx, mf.ID)

	if mf.HasCapability("hooks") {
		for _, h := range mf.Hooks {
			hookName := h
			m.bus.onAction(mf.ID, hookName, func(ctx context.Context, payload any) error {
				b, _ := json.Marshal(payload)
				_, err := sb.Call(ctx, wasmplug.KindHookAction, b)
				return err
			})
			m.bus.onFilter(mf.ID, hookName, func(ctx context.Context, val any) (any, error) {
				b, err := json.Marshal(val)
				if err != nil {
					return val, err
				}
				out, err := sb.Call(ctx, wasmplug.KindHookFilter, b)
				if err != nil || len(out) == 0 {
					return val, err
				}
				if _, isStr := val.(string); isStr {
					var s string
					if err := json.Unmarshal(out, &s); err == nil {
						return s, nil
					}
				}
				var next any
				if err := json.Unmarshal(out, &next); err != nil {
					return val, err
				}
				return next, nil
			})
		}
	}

	m.extMu.Lock()
	m.wasmPlugins[mf.ID] = sb
	m.wasmManifests[mf.ID] = mf
	if pw.handler != nil {
		m.extHandlers[mf.ID] = pw.handler
	}
	delete(m.wasmErrors, mf.ID)
	m.extMu.Unlock()
}

// LoadWASM compiles and activates a WASM plugin dynamically without restarting
// the server. If a WASM plugin with the same ID is already loaded, it is
// replaced atomically after the new sandbox compiles cleanly.
func (m *Manager) LoadWASM(ctx context.Context, mf wasmplug.Manifest, wasmBytes []byte) error {
	pw, err := m.compileWASM(ctx, mf, wasmBytes)
	if err != nil {
		return err
	}
	capsJSON, _ := json.Marshal(mf.Capabilities)
	if _, err := m.db.ExecContext(ctx,
		`INSERT INTO plugins(id, enabled, granted_caps) VALUES (?,1,?)
		 ON CONFLICT(id) DO UPDATE SET granted_caps = excluded.granted_caps`,
		mf.ID, string(capsJSON)); err != nil {
		_ = pw.sb.Close(ctx)
		return fmt.Errorf("register wasm plugin in db: %w", err)
	}
	m.activateWASM(ctx, pw)
	return nil
}

// UnloadWASM detaches routes and hooks for plugin id and closes its sandbox.
func (m *Manager) UnloadWASM(ctx context.Context, id string) error {
	m.bus.removePlugin(id)
	m.extMu.Lock()
	delete(m.extHandlers, id)
	delete(m.wasmManifests, id)
	sb := m.wasmPlugins[id]
	delete(m.wasmPlugins, id)
	m.extMu.Unlock()
	if sb != nil {
		return sb.Close(ctx)
	}
	return nil
}
