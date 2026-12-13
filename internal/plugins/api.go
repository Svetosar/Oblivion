// SPDX-License-Identifier: AGPL-3.0-or-later

package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"oblivion/internal/wasmplug"
	"oblivion/internal/wpkg"
	"oblivion/sdk"
)

// RegisterKernelAPI mounts kernel-level endpoints for plugin inspection and toggling.
func (m *Manager) RegisterKernelAPI(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/kernel/active", m.handleActive)
	mux.HandleFunc("GET /api/v1/kernel/plugins", m.handleListPlugins)
	mux.HandleFunc("GET /api/v1/kernel/plugins/capabilities", m.handlePluginCapabilities)
	mux.HandleFunc("POST /api/v1/kernel/plugins/plan", m.handlePluginPlan)
	mux.HandleFunc("POST /api/v1/kernel/plugins/install", m.handlePluginInstall)
	mux.HandleFunc("DELETE /api/v1/kernel/plugins/{id}", m.handlePluginRemove)
	mux.HandleFunc("PUT /api/v1/kernel/plugins/{id}", m.handleSetPlugin)
	mux.HandleFunc("GET /api/v1/kernel/plugins/{id}/settings", m.handleGetPluginSettings)
	mux.HandleFunc("PUT /api/v1/kernel/plugins/{id}/settings", m.handlePutPluginSettings)
	mux.HandleFunc("GET /api/v1/kernel/catalogs", m.handleListCatalogs)
	mux.HandleFunc("POST /api/v1/kernel/catalogs", m.handleAddCatalog)
	mux.HandleFunc("POST /api/v1/kernel/catalogs/{id}/refresh", m.handleRefreshCatalog)
	mux.HandleFunc("DELETE /api/v1/kernel/catalogs/{id}", m.handleRemoveCatalog)
}

func (m *Manager) handleActive(w http.ResponseWriter, r *http.Request) {
	if sdk.PrincipalFrom(r.Context()) == nil {
		sdk.WriteError(w, http.StatusUnauthorized, "not authenticated")
		return
	}
	active := m.Active()
	if active == nil {
		active = []string{}
	}
	sdk.WriteJSON(w, http.StatusOK, map[string][]string{"active": active})
}

func needAdmin(w http.ResponseWriter, r *http.Request) bool {
	pr := sdk.PrincipalFrom(r.Context())
	if pr == nil {
		sdk.WriteError(w, http.StatusUnauthorized, "not authenticated")
		return false
	}
	if !pr.Can("*") {
		sdk.WriteError(w, http.StatusForbidden, "forbidden")
		return false
	}
	return true
}

func (m *Manager) handleListPlugins(w http.ResponseWriter, r *http.Request) {
	if !needAdmin(w, r) {
		return
	}
	list, err := m.List(r.Context())
	if err != nil {
		m.log.Error("list plugins", "err", err)
		sdk.WriteError(w, http.StatusInternalServerError, "internal error")
		return
	}
	sdk.WriteJSON(w, http.StatusOK, list)
}

func (m *Manager) handleSetPlugin(w http.ResponseWriter, r *http.Request) {
	if !needAdmin(w, r) {
		return
	}
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || in.Enabled == nil || dec.More() {
		sdk.WriteError(w, http.StatusBadRequest, "expected JSON {\"enabled\": boolean}")
		return
	}
	info, err := m.SetEnabled(r.Context(), r.PathValue("id"), *in.Enabled)
	switch {
	case errors.Is(err, ErrPluginNotFound):
		sdk.WriteError(w, http.StatusNotFound, "plugin not found")
	case errors.Is(err, ErrPluginEssential):
		sdk.WriteError(w, http.StatusConflict, "essential plugin cannot be disabled")
	case errors.Is(err, ErrReverseDependency):
		sdk.WriteError(w, http.StatusConflict, err.Error())
	case err != nil:
		m.log.Error("set plugin enabled", "plugin", r.PathValue("id"), "err", err)
		sdk.WriteError(w, http.StatusInternalServerError, "internal error")
	default:
		sdk.WriteJSON(w, http.StatusOK, info)
	}
}

const pluginSettingsKey = "__settings"

func (m *Manager) pluginKnown(id string) bool {
	for _, p := range m.registered {
		if p.Manifest().ID == id {
			return true
		}
	}
	m.extMu.RLock()
	_, ok := m.wasmPlugins[id]
	m.extMu.RUnlock()
	return ok
}

func (m *Manager) handleGetPluginSettings(w http.ResponseWriter, r *http.Request) {
	if !needAdmin(w, r) {
		return
	}
	id := r.PathValue("id")
	if !m.pluginKnown(id) {
		sdk.WriteError(w, http.StatusNotFound, "plugin not found")
		return
	}
	kv := &kvStore{db: m.db, plugin: id}
	raw, ok, err := kv.Get(r.Context(), pluginSettingsKey)
	if err != nil {
		m.log.Error("get plugin settings", "plugin", id, "err", err)
		sdk.WriteError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if !ok || len(raw) == 0 {
		sdk.WriteJSON(w, http.StatusOK, map[string]any{})
		return
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		sdk.WriteJSON(w, http.StatusOK, map[string]any{})
		return
	}
	sdk.WriteJSON(w, http.StatusOK, obj)
}

func (m *Manager) handlePutPluginSettings(w http.ResponseWriter, r *http.Request) {
	if !needAdmin(w, r) {
		return
	}
	id := r.PathValue("id")
	if !m.pluginKnown(id) {
		sdk.WriteError(w, http.StatusNotFound, "plugin not found")
		return
	}
	var obj map[string]any
	dec := json.NewDecoder(io.LimitReader(r.Body, 64<<10))
	if err := dec.Decode(&obj); err != nil || obj == nil || dec.More() {
		sdk.WriteError(w, http.StatusBadRequest, "expected JSON object")
		return
	}
	m.extMu.RLock()
	mf, isWasm := m.wasmManifests[id]
	m.extMu.RUnlock()
	if isWasm {
		if err := wasmplug.ValidateSettings(mf.SettingsSchema, obj); err != nil {
			sdk.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	b, err := json.Marshal(obj)
	if err != nil {
		sdk.WriteError(w, http.StatusBadRequest, "invalid JSON object")
		return
	}
	kv := &kvStore{db: m.db, plugin: id}
	if err := kv.Set(r.Context(), pluginSettingsKey, b); err != nil {
		m.log.Error("save plugin settings", "plugin", id, "err", err)
		sdk.WriteError(w, http.StatusInternalServerError, "internal error")
		return
	}
	sdk.WriteJSON(w, http.StatusOK, obj)
}

func (m *Manager) requireInstallEnabled(w http.ResponseWriter) bool {
	if !m.installFromAdmin {
		sdk.WriteError(w, http.StatusForbidden, ErrInstallDisabled.Error())
		return false
	}
	return true
}

func (m *Manager) verifyAdminPassword(w http.ResponseWriter, r *http.Request, password string) bool {
	pr := sdk.PrincipalFrom(r.Context())
	if pr == nil {
		sdk.WriteError(w, http.StatusUnauthorized, "not authenticated")
		return false
	}
	if password == "" {
		sdk.WriteError(w, http.StatusBadRequest, "password is required")
		return false
	}
	m.mu.RLock()
	svc, ok := m.services[sdk.ServicePasswordVerifier]
	m.mu.RUnlock()
	if !ok {
		sdk.WriteError(w, http.StatusServiceUnavailable, "password verifier unavailable")
		return false
	}
	pv, ok := svc.(sdk.PasswordVerifier)
	if !ok {
		sdk.WriteError(w, http.StatusInternalServerError, "invalid password verifier")
		return false
	}
	if err := pv.VerifyPassword(r.Context(), r, pr.UserID, password); err != nil {
		switch {
		case errors.Is(err, sdk.ErrRateLimited):
			w.Header().Set("Retry-After", "5")
			sdk.WriteError(w, http.StatusTooManyRequests, "too many attempts, try again later")
		case errors.Is(err, sdk.ErrInvalidPassword):
			sdk.WriteError(w, http.StatusForbidden, "invalid password")
		case errors.Is(err, sdk.ErrTooBusy):
			w.Header().Set("Retry-After", "2")
			sdk.WriteError(w, http.StatusServiceUnavailable, "server is busy, try again in a moment")
		default:
			m.log.Error("verify admin password", "err", err)
			sdk.WriteError(w, http.StatusInternalServerError, "internal error")
		}
		return false
	}
	return true
}

func (m *Manager) handlePluginCapabilities(w http.ResponseWriter, r *http.Request) {
	if !needAdmin(w, r) {
		return
	}
	mb := m.maxPluginMB
	if mb <= 0 {
		mb = wpkg.DefaultMaxMB
	}
	sdk.WriteJSON(w, http.StatusOK, map[string]any{
		"install_enabled": m.installFromAdmin,
		"max_plugin_mb":   mb,
	})
}

func (m *Manager) handlePluginPlan(w http.ResponseWriter, r *http.Request) {
	if !needAdmin(w, r) || !m.requireInstallEnabled(w) {
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(2 * time.Minute))
	_ = rc.SetWriteDeadline(time.Now().Add(2 * time.Minute))

	pr := sdk.PrincipalFrom(r.Context())
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/form-data") {
		maxMem := int64(2 << 20)
		if err := r.ParseMultipartForm(maxMem); err != nil {
			sdk.WriteError(w, http.StatusBadRequest, "invalid multipart upload")
			return
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()
		f, _, err := r.FormFile("file")
		if err != nil {
			sdk.WriteError(w, http.StatusBadRequest, "missing file field")
			return
		}
		defer f.Close()
		plan, err := m.PlanOffline(r.Context(), pr.UserID, f, ResolveOptions{})
		if err != nil {
			m.writePlanError(w, err)
			return
		}
		sdk.WriteJSON(w, http.StatusOK, plan)
		return
	}

	var in struct {
		Source string `json:"source"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || strings.TrimSpace(in.Source) == "" || dec.More() {
		sdk.WriteError(w, http.StatusBadRequest, "expected JSON {\"source\": string} or multipart file")
		return
	}
	planCtx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	plan, err := m.PlanRemote(planCtx, pr.UserID, in.Source, ResolveOptions{})
	if err != nil {
		m.writePlanError(w, err)
		return
	}
	sdk.WriteJSON(w, http.StatusOK, plan)
}

func (m *Manager) writePlanError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrTOFUKeyMismatch), errors.Is(err, ErrDowngradeBlocked):
		sdk.WriteError(w, http.StatusConflict, err.Error())
	case errors.Is(err, wpkg.ErrTooLarge):
		sdk.WriteError(w, http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, ErrSSRFBlocked), errors.Is(err, wpkg.ErrInvalidHeader), errors.Is(err, wpkg.ErrBadSignature),
		errors.Is(err, wpkg.ErrUnsigned), errors.Is(err, wpkg.ErrTrailingData), errors.Is(err, wpkg.ErrInvalidWASM),
		errors.Is(err, ErrCycleDetected), errors.Is(err, ErrMissingSource), errors.Is(err, ErrCatalogExpired):
		sdk.WriteError(w, http.StatusBadRequest, err.Error())
	default:
		sdk.WriteError(w, http.StatusBadRequest, err.Error())
	}
}

func (m *Manager) handlePluginInstall(w http.ResponseWriter, r *http.Request) {
	if !needAdmin(w, r) || !m.requireInstallEnabled(w) {
		return
	}
	var in struct {
		PlanID   string `json:"plan_id"`
		Password string `json:"password"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || strings.TrimSpace(in.PlanID) == "" || dec.More() {
		sdk.WriteError(w, http.StatusBadRequest, "expected JSON {\"plan_id\": string, \"password\": string}")
		return
	}
	if !m.verifyAdminPassword(w, r, in.Password) {
		return
	}
	pr := sdk.PrincipalFrom(r.Context())
	nodes, err := m.CommitPlan(r.Context(), pr.UserID, in.PlanID)
	if err != nil {
		if errors.Is(err, ErrPlanNotFound) {
			sdk.WriteError(w, http.StatusNotFound, err.Error())
			return
		}
		sdk.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	sdk.WriteJSON(w, http.StatusOK, map[string]any{"installed": nodes})
}

func (m *Manager) handlePluginRemove(w http.ResponseWriter, r *http.Request) {
	if !needAdmin(w, r) || !m.requireInstallEnabled(w) {
		return
	}
	var in struct {
		Password string `json:"password"`
		Purge    bool   `json:"purge"`
		Cascade  bool   `json:"cascade"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || dec.More() {
		sdk.WriteError(w, http.StatusBadRequest, "expected JSON {\"password\": string, \"purge\": bool, \"cascade\": bool}")
		return
	}
	if !m.verifyAdminPassword(w, r, in.Password) {
		return
	}
	removed, err := m.RemovePlugin(r.Context(), r.PathValue("id"), in.Purge, in.Cascade)
	switch {
	case errors.Is(err, ErrPluginNotFound):
		sdk.WriteError(w, http.StatusNotFound, "plugin not found")
	case errors.Is(err, ErrPluginEssential):
		sdk.WriteError(w, http.StatusConflict, "built-in or essential plugin cannot be removed")
	case errors.Is(err, ErrReverseDependency):
		sdk.WriteError(w, http.StatusConflict, err.Error())
	case err != nil:
		m.log.Error("remove plugin", "plugin", r.PathValue("id"), "err", err)
		sdk.WriteError(w, http.StatusInternalServerError, "internal error")
	default:
		sdk.WriteJSON(w, http.StatusOK, map[string]any{"removed": removed})
	}
}

func (m *Manager) handleListCatalogs(w http.ResponseWriter, r *http.Request) {
	if !needAdmin(w, r) {
		return
	}
	cats, err := m.ListCatalogs(r.Context())
	if err != nil {
		m.log.Error("list catalogs", "err", err)
		sdk.WriteError(w, http.StatusInternalServerError, "internal error")
		return
	}
	sdk.WriteJSON(w, http.StatusOK, cats)
}

func (m *Manager) handleAddCatalog(w http.ResponseWriter, r *http.Request) {
	if !needAdmin(w, r) || !m.requireInstallEnabled(w) {
		return
	}
	var in struct {
		URL string `json:"url"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || strings.TrimSpace(in.URL) == "" || dec.More() {
		sdk.WriteError(w, http.StatusBadRequest, "expected JSON {\"url\": string}")
		return
	}
	ci, err := m.AddCatalog(r.Context(), in.URL)
	if err != nil {
		if errors.Is(err, ErrTOFUKeyMismatch) {
			sdk.WriteError(w, http.StatusConflict, err.Error())
			return
		}
		sdk.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	sdk.WriteJSON(w, http.StatusOK, ci)
}

func (m *Manager) handleRefreshCatalog(w http.ResponseWriter, r *http.Request) {
	if !needAdmin(w, r) || !m.requireInstallEnabled(w) {
		return
	}
	ci, err := m.RefreshCatalog(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, ErrPluginNotFound) {
			sdk.WriteError(w, http.StatusNotFound, "catalog not found")
			return
		}
		sdk.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	sdk.WriteJSON(w, http.StatusOK, ci)
}

func (m *Manager) handleRemoveCatalog(w http.ResponseWriter, r *http.Request) {
	if !needAdmin(w, r) || !m.requireInstallEnabled(w) {
		return
	}
	err := m.RemoveCatalog(r.Context(), r.PathValue("id"))
	if errors.Is(err, ErrPluginNotFound) {
		sdk.WriteError(w, http.StatusNotFound, "catalog not found")
		return
	}
	if err != nil {
		m.log.Error("remove catalog", "err", err)
		sdk.WriteError(w, http.StatusInternalServerError, "internal error")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
