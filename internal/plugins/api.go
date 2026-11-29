// SPDX-License-Identifier: AGPL-3.0-or-later

package plugins

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"oblivion/sdk"
)

// RegisterKernelAPI mounts kernel-level endpoints for plugin inspection and toggling.
func (m *Manager) RegisterKernelAPI(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/kernel/active", m.handleActive)
	mux.HandleFunc("GET /api/v1/kernel/plugins", m.handleListPlugins)
	mux.HandleFunc("PUT /api/v1/kernel/plugins/{id}", m.handleSetPlugin)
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
	case err != nil:
		m.log.Error("set plugin enabled", "plugin", r.PathValue("id"), "err", err)
		sdk.WriteError(w, http.StatusInternalServerError, "internal error")
	default:
		sdk.WriteJSON(w, http.StatusOK, info)
	}
}
