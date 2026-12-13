// SPDX-License-Identifier: AGPL-3.0-or-later

package plugins

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"oblivion/internal/db"
	"oblivion/internal/wasmplug"
	"oblivion/sdk"
)

func u32lebTest(v uint32) []byte {
	var out []byte
	for {
		b := byte(v & 0x7f)
		v >>= 7
		if v != 0 {
			b |= 0x80
		}
		out = append(out, b)
		if v == 0 {
			break
		}
	}
	return out
}

func wasmSecTest(id byte, payload []byte) []byte {
	out := []byte{id}
	out = append(out, u32lebTest(uint32(len(payload)))...)
	return append(out, payload...)
}

func wasmStrTest(s string) []byte {
	out := u32lebTest(uint32(len(s)))
	return append(out, s...)
}

// buildEchoWasm returns a tiny valid Wasm module that echoes input bytes.
func buildEchoWasm() []byte {
	var mod bytes.Buffer
	mod.Write([]byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00})
	// Type 0: (i32)->i32; Type 1: (i32,i32,i32)->i64
	var tsec bytes.Buffer
	tsec.Write(u32lebTest(2))
	tsec.Write([]byte{0x60, 1, 0x7f, 1, 0x7f})
	tsec.Write([]byte{0x60, 3, 0x7f, 0x7f, 0x7f, 1, 0x7e})
	mod.Write(wasmSecTest(1, tsec.Bytes()))
	mod.Write(wasmSecTest(3, []byte{2, 0, 1}))
	mod.Write(wasmSecTest(5, []byte{1, 0x00, 1}))

	var esec bytes.Buffer
	esec.Write(u32lebTest(3))
	esec.Write(wasmStrTest("memory"))
	esec.Write([]byte{0x02, 0x00})
	esec.Write(wasmStrTest("oblivion_alloc"))
	esec.Write([]byte{0x00, 0x00})
	esec.Write(wasmStrTest("oblivion_handle"))
	esec.Write([]byte{0x00, 0x01})
	mod.Write(wasmSecTest(7, esec.Bytes()))

	allocBody := append([]byte{0x00, 0x41}, u32lebTest(1024)...)
	allocBody = append(allocBody, 0x0b)
	handleBody := []byte{
		0x00,
		0x20, 0x01, 0xad, 0x42, 0x20, 0x86,
		0x20, 0x02, 0xad, 0x84, 0x0b,
	}
	var csec bytes.Buffer
	csec.Write(u32lebTest(2))
	csec.Write(u32lebTest(uint32(len(allocBody))))
	csec.Write(allocBody)
	csec.Write(u32lebTest(uint32(len(handleBody))))
	csec.Write(handleBody)
	mod.Write(wasmSecTest(10, csec.Bytes()))
	return mod.Bytes()
}

func TestLoadAndUnloadWASMLiveAndSettingsAPI(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	mgr := New(slog.New(slog.NewTextHandler(io.Discard, nil)), d)
	if err := mgr.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer mgr.Close(ctx)

	mf, err := wasmplug.ParseManifest([]byte(`{
		"id": "echo_ext",
		"name": "Echo Ext",
		"version": "1.0.0",
		"api_version": 1,
		"capabilities": ["http.api", "hooks", "kv"],
		"hooks": ["content.html"],
		"settings_schema": {
			"type": "object",
			"properties": {
				"banner": {"type": "string", "title": "Banner"}
			}
		}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.LoadWASM(ctx, mf, buildEchoWasm()); err != nil {
		t.Fatal(err)
	}

	// Unauthenticated request to /api/v1/ext/... must fail closed with 401.
	anonReq := httptest.NewRequest(http.MethodPost, "/api/v1/ext/echo_ext/hello", strings.NewReader(`{"ok":true}`))
	anonRec := httptest.NewRecorder()
	mgr.APIHandler().ServeHTTP(anonRec, anonReq)
	if anonRec.Code != 401 {
		t.Fatalf("expected 401 for unauthenticated ext call, got %d", anonRec.Code)
	}

	// Authenticated request succeeds, passes user_id & roles, and never leaks username.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/ext/echo_ext/hello", strings.NewReader(`{"ok":true}`))
	req = req.WithContext(sdk.WithPrincipal(req.Context(), &sdk.Principal{
		UserID: 7, Username: "secret_editor_login", Roles: []string{"editor"},
	}))
	rec := httptest.NewRecorder()
	mgr.APIHandler().ServeHTTP(rec, req)
	bodyStr := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(bodyStr, `"path":"/hello"`) || !strings.Contains(bodyStr, `"user_id":7`) {
		t.Fatalf("unexpected ext response: %d %s", rec.Code, bodyStr)
	}
	if strings.Contains(bodyStr, "secret_editor_login") || strings.Contains(bodyStr, `"username"`) {
		t.Fatalf("secret username leaked to WASM plugin: %s", bodyStr)
	}

	// Verify filter hook is registered and returns transformed/echoed value.
	got := mgr.bus.applyFilters(ctx, "content.html", "<p>hi</p>")
	if got != "<p>hi</p>" {
		t.Fatalf("unexpected filter result: %v", got)
	}

	// Verify kernel settings API (admin-only).
	kmux := http.NewServeMux()
	mgr.RegisterKernelAPI(kmux)

	adminReq := func(method, target, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r = r.WithContext(sdk.WithPrincipal(r.Context(), &sdk.Principal{
			UserID: 1, Username: "admin", Roles: []string{"admin"}, Perms: map[string]bool{"*": true},
		}))
		w := httptest.NewRecorder()
		kmux.ServeHTTP(w, r)
		return w
	}

	if w := adminReq(http.MethodPut, "/api/v1/kernel/plugins/echo_ext/settings", `{"evil":1}`); w.Code != 400 {
		t.Fatalf("expected 400 for unknown setting key, got %d: %s", w.Code, w.Body.String())
	}
	if w := adminReq(http.MethodPut, "/api/v1/kernel/plugins/echo_ext/settings", `{"banner":123}`); w.Code != 400 {
		t.Fatalf("expected 400 for wrong setting type, got %d: %s", w.Code, w.Body.String())
	}
	if w := adminReq(http.MethodPut, "/api/v1/kernel/plugins/echo_ext/settings", `{"banner":"Hello"}`); w.Code != 200 {
		t.Fatalf("PUT settings = %d: %s", w.Code, w.Body.String())
	}
	if w := adminReq(http.MethodGet, "/api/v1/kernel/plugins/echo_ext/settings", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"banner":"Hello"`) {
		t.Fatalf("GET settings = %d: %s", w.Code, w.Body.String())
	}

	// Non-admin is forbidden.
	rNoAdmin := httptest.NewRequest(http.MethodGet, "/api/v1/kernel/plugins/echo_ext/settings", nil)
	rNoAdmin = rNoAdmin.WithContext(sdk.WithPrincipal(rNoAdmin.Context(), &sdk.Principal{
		UserID: 2, Username: "author", Roles: []string{"author"}, Perms: map[string]bool{"content.write": true},
	}))
	wNoAdmin := httptest.NewRecorder()
	kmux.ServeHTTP(wNoAdmin, rNoAdmin)
	if wNoAdmin.Code != 403 {
		t.Fatalf("expected 403 for non-admin, got %d", wNoAdmin.Code)
	}

	// UnloadWASM removes route and hooks live without restarting Manager.
	if err := mgr.UnloadWASM(ctx, "echo_ext"); err != nil {
		t.Fatal(err)
	}
	rec2Req := httptest.NewRequest(http.MethodGet, "/api/v1/ext/echo_ext/hello", nil)
	rec2Req = rec2Req.WithContext(sdk.WithPrincipal(rec2Req.Context(), &sdk.Principal{
		UserID: 7, Username: "secret_editor_login", Roles: []string{"editor"},
	}))
	rec2 := httptest.NewRecorder()
	mgr.APIHandler().ServeHTTP(rec2, rec2Req)
	if rec2.Code != 404 {
		t.Fatalf("expected 404 after UnloadWASM, got %d", rec2.Code)
	}
}
