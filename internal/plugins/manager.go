// SPDX-License-Identifier: AGPL-3.0-or-later

// Package plugins is the kernel's plugin manager: validation, dependency
// ordering, migrations, lifecycle, routing and the hook bus.
//
// Honest security note: capabilities are a HARD boundary only for sandboxed
// (WASM) plugins. A natively compiled plugin is trusted code running in the
// kernel process; for it the capability system is an enforced API contract
// plus a review aid, not isolation. Only plugins compiled into the binary can
// be native.
package plugins

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"oblivion/internal/brand"
	"oblivion/internal/db"
	"oblivion/internal/httpx"
	"oblivion/internal/wasmplug"
	"oblivion/internal/wpkg"
	"oblivion/sdk"
)

var (
	ErrPluginNotFound  = errors.New("plugin not found")
	ErrPluginEssential = errors.New("essential plugin cannot be disabled")
)

// PluginInfo describes a compiled-in or WASM plugin and its persisted/runtime state.
type PluginInfo struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	Version        string          `json:"version"`
	Description    string          `json:"description"`
	Capabilities   []string        `json:"capabilities"`
	Provides       []string        `json:"provides,omitempty"`
	Requires       []string        `json:"requires,omitempty"`
	Enabled        bool            `json:"enabled"`
	Active         bool            `json:"active"`
	Essential      bool            `json:"essential"`
	WASM           bool            `json:"wasm,omitempty"`
	Source         string          `json:"source,omitempty"`
	PubKey         string          `json:"pubkey,omitempty"`
	LoadError      string          `json:"load_error,omitempty"`
	SettingsSchema json.RawMessage `json:"settings_schema,omitempty"`
}

var (
	idRe        = regexp.MustCompile(`^[a-z][a-z0-9_]{1,31}$`)
	nameRe      = regexp.MustCompile(`^[a-z][a-z0-9_.]{1,63}$`) // service and hook names
	reservedIDs = map[string]bool{"kernel": true, "admin": true, "api": true}
)

// Manager owns all plugins of one kernel instance.
type Manager struct {
	log *slog.Logger
	db  *sql.DB
	bus *hookBus

	apiMux    *http.ServeMux
	publicMux *http.ServeMux

	runtime    sdk.Runtime
	dataDir    string
	essential  map[string]bool
	registered []sdk.Plugin

	mu         sync.RWMutex
	services   map[string]any
	bodyLimits map[string]int64
	identity   sdk.Identity
	active     []string // ids, init order

	extMu         sync.RWMutex
	extHandlers   map[string]http.Handler
	wasmPlugins   map[string]*wasmplug.Sandbox
	wasmManifests map[string]wasmplug.Manifest
	wasmErrors    map[string]string

	installFromAdmin bool
	maxPluginMB      int
	httpClient       *http.Client

	planMu sync.Mutex
	plans  map[string]*stagedPlan
}

// New creates a manager. essential lists plugin ids without which the kernel
// must refuse to start (e.g. the auth plugin: fail closed).
func New(log *slog.Logger, d *sql.DB, essential ...string) *Manager {
	m := &Manager{
		log: log, db: d, bus: newHookBus(log),
		apiMux: http.NewServeMux(), publicMux: http.NewServeMux(),
		essential: map[string]bool{}, services: map[string]any{}, bodyLimits: map[string]int64{},
		extHandlers:   map[string]http.Handler{},
		wasmPlugins:   map[string]*wasmplug.Sandbox{},
		wasmManifests: map[string]wasmplug.Manifest{},
		wasmErrors:    map[string]string{},
		maxPluginMB:   wpkg.DefaultMaxMB,
		plans:         map[string]*stagedPlan{},
		runtime:       sdk.Runtime{BrandName: brand.Name, ClientIP: httpx.ClientIPFunc(nil)},
	}
	for _, e := range essential {
		m.essential[e] = true
	}
	m.apiMux.HandleFunc("/api/v1/ext/", m.handleExtAPI)
	return m
}

// SetDataDir sets the directory under which plugins with CapFiles get a private folder.
func (m *Manager) SetDataDir(dir string) { m.dataDir = dir }

// SetPluginManagerConfig configures Admin UI plugin installation and max .wpkg payload size.
func (m *Manager) SetPluginManagerConfig(installFromAdmin bool, maxPluginMB int) {
	m.installFromAdmin = installFromAdmin
	if maxPluginMB > 0 {
		m.maxPluginMB = maxPluginMB
	}
}

// BodyLimit returns the request body limit for path: a plugin's declared
// MaxBodyBytes for its own /api/v1/<id>/ routes, def otherwise.
func (m *Manager) BodyLimit(path string, def int64) int64 {
	if m.installFromAdmin && path == "/api/v1/kernel/plugins/plan" {
		if l := m.maxPayloadBytes() + (1 << 20); l > def {
			return l
		}
	}
	rest, ok := strings.CutPrefix(path, "/api/v1/")
	if !ok {
		return def
	}
	id, _, _ := strings.Cut(rest, "/")
	m.mu.RLock()
	defer m.mu.RUnlock()
	if l, ok := m.bodyLimits[id]; ok && l > def {
		return l
	}
	return def
}

// SetRuntime sets the instance information exposed to plugins. Call before Start.
func (m *Manager) SetRuntime(rt sdk.Runtime) {
	if rt.BrandName == "" {
		rt.BrandName = brand.Name
	}
	m.runtime = rt
}

// Register adds a compiled-in plugin. Call before Start.
func (m *Manager) Register(p sdk.Plugin) { m.registered = append(m.registered, p) }

// APIHandler serves /api/v1/<plugin>/... routes.
func (m *Manager) APIHandler() http.Handler { return m.apiMux }

// PublicHandler serves plugin-registered public site routes.
func (m *Manager) PublicHandler() http.Handler { return m.publicMux }

// Emit lets the kernel itself fire an action (hook names start with "kernel.").
func (m *Manager) Emit(ctx context.Context, hook string, payload any) {
	m.bus.doAction(ctx, hook, payload)
}

// Active returns the ids of started plugins in init order.
func (m *Manager) Active() []string { return append([]string(nil), m.active...) }

func validate(mf sdk.Manifest) error {
	if !idRe.MatchString(mf.ID) {
		return fmt.Errorf("invalid id %q", mf.ID)
	}
	if reservedIDs[mf.ID] {
		return fmt.Errorf("plugin id %q is reserved", mf.ID)
	}
	if mf.APIVersion != sdk.APIVersion {
		return fmt.Errorf("api version %d, kernel speaks %d", mf.APIVersion, sdk.APIVersion)
	}
	if mf.Version == "" || mf.Name == "" {
		return errors.New("name and version are required")
	}
	caps := map[sdk.Capability]bool{}
	for _, c := range mf.Capabilities {
		if !sdk.KnownCapabilities[c] {
			return fmt.Errorf("unknown capability %q", c)
		}
		caps[c] = true
	}
	for _, n := range append(append(append([]string{}, mf.Hooks...), mf.Provides...), mf.Requires...) {
		if !nameRe.MatchString(n) {
			return fmt.Errorf("invalid hook/service name %q", n)
		}
	}
	if len(mf.Hooks) > 0 && !caps[sdk.CapHooks] {
		return errors.New("declares hooks without capability hooks")
	}
	if mf.MaxBodyBytes < 0 || mf.MaxBodyBytes > MaxPluginBody {
		return fmt.Errorf("MaxBodyBytes must be within 0..%d", MaxPluginBody)
	}
	if mf.Migrations != nil && !caps[sdk.CapDB] {
		return errors.New("declares migrations without capability db")
	}
	for _, s := range mf.Provides {
		if s == sdk.ServiceIdentity && !caps[sdk.CapIdentity] {
			return errors.New("provides identity without capability identity")
		}
	}
	return nil
}

// Start validates, orders and initializes all enabled plugins.
func (m *Manager) Start(ctx context.Context) error {
	byID := map[string]sdk.Plugin{}
	for _, p := range m.registered {
		mf := p.Manifest()
		if err := validate(mf); err != nil {
			return fmt.Errorf("plugin %q: %w", mf.ID, err)
		}
		if _, dup := byID[mf.ID]; dup {
			return fmt.Errorf("duplicate plugin id %q", mf.ID)
		}
		byID[mf.ID] = p
	}
	for id := range m.essential {
		if _, ok := byID[id]; !ok {
			return fmt.Errorf("essential plugin %q is not compiled in", id)
		}
	}

	enabled, err := m.loadState(ctx, byID)
	if err != nil {
		return err
	}
	for id := range m.essential {
		if !enabled[id] {
			return fmt.Errorf("essential plugin %q is disabled", id)
		}
	}

	order, err := m.order(byID, enabled)
	if err != nil {
		return err
	}
	for _, id := range order {
		if err := m.startOne(ctx, byID[id]); err != nil {
			if m.essential[id] {
				return fmt.Errorf("essential plugin %q failed: %w", id, err)
			}
			m.log.Error("plugin failed to start; continuing without it", "plugin", id, "err", err)
			continue
		}
		m.active = append(m.active, id)
	}

	m.mu.Lock()
	if s, ok := m.services[sdk.ServiceIdentity].(sdk.Identity); ok {
		m.identity = s
	}
	hasID := m.identity != nil
	m.mu.Unlock()
	if !hasID {
		for _, p := range m.registered {
			if slices.Contains(p.Manifest().Provides, sdk.ServiceIdentity) {
				return errors.New("no active plugin provides identity service")
			}
		}
	}
	m.LoadInstalledWASM(ctx)
	m.log.Info("plugins started", "active", m.active)
	return nil
}

// loadState ensures a row per registered plugin (new ones are enabled: they are
// compiled in, i.e. trusted) and returns the enabled set.
func (m *Manager) loadState(ctx context.Context, byID map[string]sdk.Plugin) (map[string]bool, error) {
	enabled := map[string]bool{}
	for id, p := range byID {
		caps, _ := json.Marshal(p.Manifest().Capabilities)
		if _, err := m.db.ExecContext(ctx,
			`INSERT INTO plugins(id, enabled, granted_caps) VALUES (?, 1, ?) ON CONFLICT(id) DO NOTHING`, id, string(caps)); err != nil {
			return nil, err
		}
	}
	rows, err := m.db.QueryContext(ctx, `SELECT id, enabled FROM plugins`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var en int
		if err := rows.Scan(&id, &en); err != nil {
			return nil, err
		}
		if _, ok := byID[id]; ok {
			enabled[id] = en == 1
		}
	}
	return enabled, rows.Err()
}

// order drops plugins whose required services cannot be provided and returns the
// rest topologically sorted (providers first). Deterministic: ties by id.
func (m *Manager) order(byID map[string]sdk.Plugin, enabled map[string]bool) ([]string, error) {
	live := map[string]bool{}
	for id, en := range enabled {
		if en {
			live[id] = true
		}
	}
	// Fixpoint: remove plugins with unsatisfiable requirements.
	for changed := true; changed; {
		changed = false
		provided := map[string]string{}
		for id := range live {
			for _, s := range byID[id].Manifest().Provides {
				if other, dup := provided[s]; dup {
					return nil, fmt.Errorf("service %q provided by both %q and %q", s, other, id)
				}
				provided[s] = id
			}
		}
		for id := range live {
			for _, r := range byID[id].Manifest().Requires {
				if _, ok := provided[r]; !ok {
					if m.essential[id] {
						return nil, fmt.Errorf("essential plugin %q requires service %q which nothing provides", id, r)
					}
					m.log.Error("plugin disabled: unmet requirement", "plugin", id, "service", r)
					delete(live, id)
					changed = true
					break
				}
			}
		}
	}
	provider := map[string]string{}
	for id := range live {
		for _, s := range byID[id].Manifest().Provides {
			provider[s] = id
		}
	}
	ids := make([]string, 0, len(live))
	for id := range live {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var out []string
	state := map[string]int{} // 1 visiting, 2 done
	var visit func(string) error
	visit = func(id string) error {
		switch state[id] {
		case 1:
			return fmt.Errorf("dependency cycle involving %q", id)
		case 2:
			return nil
		}
		state[id] = 1
		for _, r := range byID[id].Manifest().Requires {
			if dep := provider[r]; dep != id {
				if err := visit(dep); err != nil {
					return err
				}
			}
		}
		state[id] = 2
		out = append(out, id)
		return nil
	}
	for _, id := range ids {
		if err := visit(id); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (m *Manager) startOne(ctx context.Context, p sdk.Plugin) (err error) {
	mf := p.Manifest()
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic in Init: %v", r)
		}
	}()
	h := &host{
		m: m, id: mf.ID, log: m.log.With("plugin", mf.ID),
		caps: map[sdk.Capability]bool{}, hooks: map[string]bool{},
		provides: map[string]bool{}, requires: map[string]bool{},
	}
	for _, c := range mf.Capabilities {
		h.caps[c] = true
	}
	for _, s := range mf.Hooks {
		h.hooks[s] = true
	}
	for _, s := range mf.Provides {
		h.provides[s] = true
	}
	for _, s := range mf.Requires {
		h.requires[s] = true
	}
	if mf.MaxBodyBytes > 0 {
		m.mu.Lock()
		m.bodyLimits[mf.ID] = mf.MaxBodyBytes
		m.mu.Unlock()
	}
	if err := MigratePlugin(ctx, m.db, p); err != nil {
		return err
	}
	return p.Init(ctx, h)
}

// MigratePlugin applies the migrations a plugin declares in its manifest. Start
// uses it for every plugin; tools that must have a schema without starting the
// server (account management on a fresh volume) call it directly.
func MigratePlugin(ctx context.Context, d *sql.DB, p sdk.Plugin) error {
	mf := p.Manifest()
	if mf.Migrations == nil {
		return nil
	}
	if err := db.Migrate(ctx, d, mf.Migrations, "plugin_"+mf.ID+"_migrations"); err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	return nil
}

// Close shuts plugins down in reverse init order.
func (m *Manager) Close(ctx context.Context) {
	byID := map[string]sdk.Plugin{}
	for _, p := range m.registered {
		byID[p.Manifest().ID] = p
	}
	for i := len(m.active) - 1; i >= 0; i-- {
		if c, ok := byID[m.active[i]].(sdk.Closer); ok {
			if err := c.Close(ctx); err != nil {
				m.log.Warn("plugin close failed", "plugin", m.active[i], "err", err)
			}
		}
	}
	m.extMu.Lock()
	for id, sb := range m.wasmPlugins {
		if err := sb.Close(ctx); err != nil {
			m.log.Warn("wasm plugin close failed", "plugin", id, "err", err)
		}
	}
	m.wasmPlugins = map[string]*wasmplug.Sandbox{}
	m.wasmManifests = map[string]wasmplug.Manifest{}
	m.extHandlers = map[string]http.Handler{}
	m.extMu.Unlock()
}

// IdentityMiddleware resolves the request principal through the identity
// service (if any) and stores it in the request context. A forbidden result
// answers 403; any other error answers 500 (fail closed, never anonymous).
func (m *Manager) IdentityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		id := m.identity
		m.mu.RUnlock()
		if id == nil || r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		p, err := id.Authenticate(r)
		switch {
		case errors.Is(err, sdk.ErrForbidden):
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		case err != nil:
			m.log.Error("identity failure", "err", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		next.ServeHTTP(w, r.WithContext(sdk.WithPrincipal(r.Context(), p)))
	})
}

func (m *Manager) loadEnabledMap(ctx context.Context) (map[string]bool, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT id, enabled FROM plugins`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		var en int
		if err := rows.Scan(&id, &en); err != nil {
			return nil, err
		}
		out[id] = en == 1
	}
	return out, rows.Err()
}

// List returns all compiled-in plugins with their enabled, active, and essential status.
func (m *Manager) List(ctx context.Context) ([]PluginInfo, error) {
	enabledMap, err := m.loadEnabledMap(ctx)
	if err != nil {
		return nil, err
	}
	m.mu.RLock()
	activeSet := make(map[string]bool, len(m.active))
	for _, id := range m.active {
		activeSet[id] = true
	}
	m.mu.RUnlock()

	idProviders := 0
	for _, p := range m.registered {
		mf := p.Manifest()
		en, ok := enabledMap[mf.ID]
		if !ok {
			en = true
		}
		if en && slices.Contains(mf.Provides, sdk.ServiceIdentity) {
			idProviders++
		}
	}

	out := make([]PluginInfo, 0, len(m.registered))
	for _, p := range m.registered {
		mf := p.Manifest()
		en, ok := enabledMap[mf.ID]
		if !ok {
			en = true
		}
		caps := make([]string, len(mf.Capabilities))
		for i, c := range mf.Capabilities {
			caps[i] = string(c)
		}
		ess := m.essential[mf.ID] || (slices.Contains(mf.Provides, sdk.ServiceIdentity) && idProviders <= 1)
		out = append(out, PluginInfo{
			ID:           mf.ID,
			Name:         mf.Name,
			Version:      mf.Version,
			Description:  mf.Description,
			Capabilities: caps,
			Provides:     append([]string(nil), mf.Provides...),
			Requires:     append([]string(nil), mf.Requires...),
			Enabled:      en,
			Active:       activeSet[mf.ID],
			Essential:    ess,
		})
	}
	installedRows, err := m.db.QueryContext(ctx, `SELECT id, source, pubkey, manifest_json FROM installed_plugins`)
	if err != nil {
		return nil, err
	}
	type instRow struct {
		source, pubkey string
		mf             wasmplug.Manifest
	}
	installedWASM := make(map[string]instRow)
	for installedRows.Next() {
		var id, src, pub, mfJSON string
		if err := installedRows.Scan(&id, &src, &pub, &mfJSON); err == nil {
			var mf wasmplug.Manifest
			_ = json.Unmarshal([]byte(mfJSON), &mf)
			if mf.ID == "" {
				mf.ID = id
			}
			installedWASM[id] = instRow{source: src, pubkey: pub, mf: mf}
		}
	}
	_ = installedRows.Close()

	seenWASM := make(map[string]bool)
	m.extMu.RLock()
	for _, mf := range m.wasmManifests {
		seenWASM[mf.ID] = true
		reqs := make([]string, len(mf.Requires))
		for i, r := range mf.Requires {
			reqs[i] = r.ID
		}
		en, ok := enabledMap[mf.ID]
		if !ok {
			en = true
		}
		ir := installedWASM[mf.ID]
		out = append(out, PluginInfo{
			ID:             mf.ID,
			Name:           mf.Name,
			Version:        mf.Version,
			Description:    mf.Description,
			Capabilities:   append([]string(nil), mf.Capabilities...),
			Provides:       append([]string(nil), mf.Provides...),
			Requires:       reqs,
			Enabled:        en,
			Active:         true,
			WASM:           true,
			Source:         ir.source,
			PubKey:         ir.pubkey,
			LoadError:      m.wasmErrors[mf.ID],
			SettingsSchema: mf.SettingsSchema,
		})
	}
	for id, ir := range installedWASM {
		if seenWASM[id] {
			continue
		}
		mf := ir.mf
		reqs := make([]string, len(mf.Requires))
		for i, r := range mf.Requires {
			reqs[i] = r.ID
		}
		en := enabledMap[id]
		out = append(out, PluginInfo{
			ID:             id,
			Name:           mf.Name,
			Version:        mf.Version,
			Description:    mf.Description,
			Capabilities:   append([]string(nil), mf.Capabilities...),
			Provides:       append([]string(nil), mf.Provides...),
			Requires:       reqs,
			Enabled:        en,
			Active:         false,
			WASM:           true,
			Source:         ir.source,
			PubKey:         ir.pubkey,
			LoadError:      m.wasmErrors[id],
			SettingsSchema: mf.SettingsSchema,
		})
	}
	m.extMu.RUnlock()
	slices.SortFunc(out, func(a, b PluginInfo) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

// SetEnabled persists whether plugin id should start on next server boot.
// Disabling an essential plugin or the last identity provider returns ErrPluginEssential.
func (m *Manager) SetEnabled(ctx context.Context, id string, enable bool) (PluginInfo, error) {
	var target sdk.Plugin
	for _, p := range m.registered {
		if p.Manifest().ID == id {
			target = p
			break
		}
	}
	if target == nil {
		// Check if it is an installed WASM plugin (toggled dynamically without restart).
		var pub, sha, rel, mfJSON string
		err := m.db.QueryRowContext(ctx, `SELECT pubkey, content_sha256, wpkg_path, manifest_json FROM installed_plugins WHERE id = ?`, id).Scan(&pub, &sha, &rel, &mfJSON)
		if err != nil {
			return PluginInfo{}, ErrPluginNotFound
		}
		var mf wasmplug.Manifest
		_ = json.Unmarshal([]byte(mfJSON), &mf)

		val := 0
		if enable {
			if err := m.checkWASMDepsActive(ctx, mf); err != nil {
				return PluginInfo{}, err
			}
			if err := m.loadOneInstalledWASM(ctx, id, pub, sha, rel); err != nil {
				return PluginInfo{}, err
			}
			val = 1
		} else {
			enabledMap, err := m.loadEnabledMap(ctx)
			if err != nil {
				return PluginInfo{}, err
			}
			installed, _, err := m.currentInstalledMeta(ctx)
			if err != nil {
				return PluginInfo{}, err
			}
			activeMeta := make(map[string]InstalledMeta)
			for k, meta := range installed {
				if meta.BuiltIn || enabledMap[k] {
					activeMeta[k] = meta
				}
			}
			if _, err := CheckDependents(id, activeMeta, false); err != nil {
				return PluginInfo{}, err
			}
			_ = m.UnloadWASM(ctx, id)
		}
		if _, err := m.db.ExecContext(ctx, `UPDATE plugins SET enabled = ? WHERE id = ?`, val, id); err != nil {
			return PluginInfo{}, err
		}
		list, err := m.List(ctx)
		if err != nil {
			return PluginInfo{}, err
		}
		for _, info := range list {
			if info.ID == id {
				return info, nil
			}
		}
		return PluginInfo{}, ErrPluginNotFound
	}
	mf := target.Manifest()
	if !enable {
		if m.essential[id] {
			return PluginInfo{}, ErrPluginEssential
		}
		if slices.Contains(mf.Provides, sdk.ServiceIdentity) {
			enabledMap, err := m.loadEnabledMap(ctx)
			if err != nil {
				return PluginInfo{}, err
			}
			other := false
			for _, p := range m.registered {
				omf := p.Manifest()
				if omf.ID == id || !slices.Contains(omf.Provides, sdk.ServiceIdentity) {
					continue
				}
				en, ok := enabledMap[omf.ID]
				if !ok || en {
					other = true
					break
				}
			}
			if !other {
				return PluginInfo{}, ErrPluginEssential
			}
		}
	}
	caps, _ := json.Marshal(mf.Capabilities)
	val := 0
	if enable {
		val = 1
	}
	if _, err := m.db.ExecContext(ctx,
		`INSERT INTO plugins(id, enabled, granted_caps) VALUES (?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET enabled = excluded.enabled, granted_caps = excluded.granted_caps`,
		id, val, string(caps)); err != nil {
		return PluginInfo{}, err
	}
	list, err := m.List(ctx)
	if err != nil {
		return PluginInfo{}, err
	}
	for _, info := range list {
		if info.ID == id {
			return info, nil
		}
	}
	return PluginInfo{}, ErrPluginNotFound
}
