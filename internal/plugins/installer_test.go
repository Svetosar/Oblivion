// SPDX-License-Identifier: AGPL-3.0-or-later

package plugins

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"oblivion/internal/db"
	"oblivion/internal/wpkg"
	"oblivion/sdk"
)

func newInstallerTestMgr(t *testing.T) (*Manager, string) {
	t.Helper()
	dir := t.TempDir()
	d, err := db.Open(context.Background(), filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	m := New(slog.New(slog.NewTextHandler(io.Discard, nil)), d)
	m.SetDataDir(dir)
	m.SetPluginManagerConfig(true, 32)
	return m, dir
}

func makeWPKGBytes(t *testing.T, id, ver string, priv ed25519.PrivateKey, wasm []byte) []byte {
	t.Helper()
	mf, err := json.Marshal(map[string]any{
		"id":           id,
		"name":         "Plugin " + id,
		"version":      ver,
		"api_version":  1,
		"capabilities": []string{"storage.kv", "http.api"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := wpkg.Pack(&buf, mf, wasm, priv, priv != nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSSRFBlocksPrivateAddresses(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "10.0.0.1", "172.16.0.1", "192.168.1.1", "169.254.169.254", "::1", "::ffff:127.0.0.1", "fe80::1"} {
		addr := netip.MustParseAddr(s)
		if !isBlockedAddr(addr) {
			t.Fatalf("expected %s to be blocked", s)
		}
	}
	if isBlockedAddr(netip.MustParseAddr("93.184.216.34")) {
		t.Fatal("public IP must not be blocked")
	}

	m, _ := newInstallerTestMgr(t)
	if _, _, _, err := m.fetchHTTPS(context.Background(), "http://example.com/plugin.wpkg", 1024, ""); !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("http:// must be rejected with ErrSSRFBlocked, got %v", err)
	}
	if _, _, _, err := m.fetchHTTPS(context.Background(), "https://127.0.0.1:8443/plugin.wpkg", 1024, ""); err == nil {
		t.Fatal("expected loopback HTTPS connection to be blocked by Dialer.Control")
	}
}

func TestOfflineInstallRollbackRemoveAndPurge(t *testing.T) {
	m, dir := newInstallerTestMgr(t)
	ctx := context.Background()
	echo := buildEchoWasm()

	// Unsigned offline .wpkg install.
	raw1 := makeWPKGBytes(t, "echo_pkg", "1.0.0", nil, echo)
	plan, err := m.PlanOffline(ctx, 1, bytes.NewReader(raw1), ResolveOptions{})
	if err != nil {
		t.Fatalf("PlanOffline: %v", err)
	}
	if len(plan.Warnings) == 0 {
		t.Fatal("expected unsigned warning in PlanOffline")
	}
	if _, err := m.CommitPlan(ctx, 1, plan.PlanID); err != nil {
		t.Fatalf("CommitPlan: %v", err)
	}

	// Verify KV persistence across remove (no purge) and cleanup on purge.
	kv := &kvStore{db: m.db, plugin: "echo_pkg"}
	if err := kv.Set(ctx, "k", []byte("v")); err != nil {
		t.Fatal(err)
	}

	// Broken update (invalid WASM bytes inside .wpkg) must roll back and leave v1.0.0 intact.
	_, priv, _ := wpkg.GenerateKey()
	badWasm := []byte{0x00, 'a', 's', 'm', 0xff, 0xff, 0xff, 0xff}
	rawBad := makeWPKGBytes(t, "echo_pkg", "1.1.0", priv, badWasm)
	planBad, err := m.PlanOffline(ctx, 1, bytes.NewReader(rawBad), ResolveOptions{})
	if err != nil {
		t.Fatalf("PlanOffline bad: %v", err)
	}
	if _, err := m.CommitPlan(ctx, 1, planBad.PlanID); err == nil {
		t.Fatal("expected broken WASM update to fail and roll back")
	}
	// Verify v1.0.0 is still installed in DB and on disk.
	var curVer string
	if err := m.db.QueryRowContext(ctx, `SELECT version FROM installed_plugins WHERE id = 'echo_pkg'`).Scan(&curVer); err != nil || curVer != "1.0.0" {
		t.Fatalf("expected rollback to keep 1.0.0, got %q (%v)", curVer, err)
	}

	// Remove without purge keeps plugin_kv.
	if _, err := m.RemovePlugin(ctx, "echo_pkg", false, false); err != nil {
		t.Fatalf("RemovePlugin: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "plugins", "echo_pkg")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected plugin dir to be removed")
	}
	if _, ok, _ := kv.Get(ctx, "k"); !ok {
		t.Fatal("expected plugin_kv to be preserved when purge=false")
	}

	// Reinstall and remove WITH purge=true deletes plugin_kv.
	plan2, err := m.PlanOffline(ctx, 1, bytes.NewReader(raw1), ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.CommitPlan(ctx, 1, plan2.PlanID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.RemovePlugin(ctx, "echo_pkg", true, false); err != nil {
		t.Fatalf("RemovePlugin purge: %v", err)
	}
	if _, ok, _ := kv.Get(ctx, "k"); ok {
		t.Fatal("expected plugin_kv to be deleted when purge=true")
	}
}

func TestBootIntegrityIsolationAndCatalogs(t *testing.T) {
	m, dir := newInstallerTestMgr(t)
	ctx := context.Background()
	_, priv, _ := wpkg.GenerateKey()
	echo := buildEchoWasm()

	raw := makeWPKGBytes(t, "signed_pkg", "1.0.0", priv, echo)
	plan, err := m.PlanOffline(ctx, 1, bytes.NewReader(raw), ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.CommitPlan(ctx, 1, plan.PlanID); err != nil {
		t.Fatal(err)
	}

	// Tamper the on-disk .wpkg file; LoadInstalledWASM must isolate it without panicking/stopping.
	var relPath string
	if err := m.db.QueryRowContext(ctx, `SELECT wpkg_path FROM installed_plugins WHERE id = 'signed_pkg'`).Scan(&relPath); err != nil {
		t.Fatal(err)
	}
	wpkgFile := filepath.Join(dir, "plugins", relPath)
	if err := os.WriteFile(wpkgFile, []byte("corrupted"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = m.UnloadWASM(ctx, "signed_pkg")
	m.LoadInstalledWASM(ctx)

	list, err := m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	foundErr := false
	for _, item := range list {
		if item.ID == "signed_pkg" {
			if item.Active || item.LoadError == "" {
				t.Fatalf("expected isolated plugin with LoadError, got %+v", item)
			}
			foundErr = true
		}
	}
	if !foundErr {
		t.Fatal("signed_pkg missing from List")
	}

	// Signed catalog over TLS test server (privacy UA check + TOFU + serial rollback + expiry).
	var gotUA string
	var catBytes []byte
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		_, _ = w.Write(catBytes)
	}))
	defer srv.Close()
	m.httpClient = srv.Client()

	now := time.Now().UTC()
	catBytes, err = wpkg.SignCatalog(wpkg.CatalogPayload{
		ID:        "comm",
		Name:      "Community",
		Serial:    2,
		ExpiresAt: now.Add(24 * time.Hour),
		Plugins: []wpkg.CatalogPlugin{
			{ID: "demo", Name: "Demo", Version: "1.0.0", Source: "owner/demo", PubKey: "aa"},
		},
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	ci, err := m.AddCatalog(ctx, srv.URL+"/catalog.json")
	if err != nil {
		t.Fatalf("AddCatalog: %v", err)
	}
	if gotUA != wpkgUserAgent {
		t.Fatalf("User-Agent = %q, want %q", gotUA, wpkgUserAgent)
	}
	if ci.Serial != 2 || ci.Expired {
		t.Fatalf("unexpected catalog info: %+v", ci)
	}

	// Serial rollback must be rejected.
	catBytes, _ = wpkg.SignCatalog(wpkg.CatalogPayload{
		ID: "comm", Name: "Community", Serial: 1, ExpiresAt: now.Add(24 * time.Hour),
	}, priv)
	if _, err := m.RefreshCatalog(ctx, "comm"); err == nil {
		t.Fatal("expected serial rollback to be rejected")
	}
}

func TestAtomicMultiPackageRollbackAndRecovery(t *testing.T) {
	m, dir := newInstallerTestMgr(t)
	ctx := context.Background()
	echo := buildEchoWasm()

	// Install initial v1.0.0 of pkg_a and pkg_b.
	rawA1 := makeWPKGBytes(t, "pkg_a", "1.0.0", nil, echo)
	rawB1 := makeWPKGBytes(t, "pkg_b", "1.0.0", nil, echo)
	for _, raw := range [][]byte{rawA1, rawB1} {
		plan, err := m.PlanOffline(ctx, 1, bytes.NewReader(raw), ResolveOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.CommitPlan(ctx, 1, plan.PlanID); err != nil {
			t.Fatal(err)
		}
	}

	var pathA1, pathB1 string
	if err := m.db.QueryRowContext(ctx, `SELECT wpkg_path FROM installed_plugins WHERE id = 'pkg_a'`).Scan(&pathA1); err != nil {
		t.Fatal(err)
	}
	if err := m.db.QueryRowContext(ctx, `SELECT wpkg_path FROM installed_plugins WHERE id = 'pkg_b'`).Scan(&pathB1); err != nil {
		t.Fatal(err)
	}

	// Build a 2-package plan where pkg_a is valid v2.0.0 and pkg_b has invalid WASM.
	rawA2 := makeWPKGBytes(t, "pkg_a", "2.0.0", nil, echo)
	badWasm := []byte{0x00, 'a', 's', 'm', 0xff, 0xff, 0xff, 0xff}
	rawB2Bad := makeWPKGBytes(t, "pkg_b", "2.0.0", nil, badWasm)

	stageDir := filepath.Join(m.stagingRoot(), "atomic-fail")
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "pkg_a.wpkg"), rawA2, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "pkg_b.wpkg"), rawB2Bad, 0o600); err != nil {
		t.Fatal(err)
	}
	pkgA2, err := wpkg.Open(bytes.NewReader(rawA2), wpkg.OpenOptions{MaxPayloadBytes: 32 << 20})
	if err != nil {
		t.Fatal(err)
	}
	pkgB2, err := wpkg.Open(bytes.NewReader(rawB2Bad), wpkg.OpenOptions{MaxPayloadBytes: 32 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.storeStagingPlan("atomic-fail", 1, "pkg_b", stageDir, &ResolveResult{
		Order: []PlanNode{
			{ID: "pkg_a", Version: "2.0.0", Source: "offline", ContentSHA256: pkgA2.ContentSHA256},
			{ID: "pkg_b", Version: "2.0.0", Source: "offline", ContentSHA256: pkgB2.ContentSHA256},
		},
	}, ResolveOptions{}); err != nil {
		t.Fatal(err)
	}

	if _, err := m.CommitPlan(ctx, 1, "atomic-fail"); err == nil {
		t.Fatal("expected multi-package commit with invalid pkg_b to fail")
	}

	// Both pkg_a and pkg_b must remain at v1.0.0 in DB and on disk.
	var verA, gotPathA string
	if err := m.db.QueryRowContext(ctx, `SELECT version, wpkg_path FROM installed_plugins WHERE id = 'pkg_a'`).Scan(&verA, &gotPathA); err != nil {
		t.Fatal(err)
	}
	if verA != "1.0.0" || gotPathA != pathA1 {
		t.Fatalf("pkg_a mutated after failed multi-package commit: ver=%q path=%q want 1.0.0 / %q", verA, gotPathA, pathA1)
	}
	entriesA, err := os.ReadDir(filepath.Join(dir, "plugins", "pkg_a"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entriesA) != 1 {
		t.Fatalf("expected only old version dir for pkg_a after rollback, got %v", entriesA)
	}

	// Simulate crash before DB commit (orphan v-orphan dir) and legacy .new/.old dirs.
	orphanDir := filepath.Join(dir, "plugins", "pkg_a", "v-orphan")
	legacyNew := filepath.Join(dir, "plugins", "pkg_a.new")
	for _, p := range []string{orphanDir, legacyNew} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	_ = m.UnloadWASM(ctx, "pkg_a")
	_ = m.UnloadWASM(ctx, "pkg_b")
	m.LoadInstalledWASM(ctx)

	if _, err := os.Stat(orphanDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected orphan v-orphan dir to be removed on startup")
	}
	if _, err := os.Stat(legacyNew); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected legacy .new dir to be removed on startup")
	}
	if _, err := os.Stat(filepath.Join(dir, "plugins", pathA1)); err != nil {
		t.Fatalf("expected active pkg_a v1.0.0 file to stay intact: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "plugins", pathB1)); err != nil {
		t.Fatalf("expected active pkg_b v1.0.0 file to stay intact: %v", err)
	}
}

type fakePasswordVerifier struct {
	want string
	hits int
}

func (f *fakePasswordVerifier) VerifyPassword(_ context.Context, _ *http.Request, _ int64, pw string) error {
	f.hits++
	if f.hits > 3 {
		return sdk.ErrRateLimited
	}
	if pw != f.want {
		return sdk.ErrInvalidPassword
	}
	return nil
}

func TestKernelPluginManagerAPI(t *testing.T) {
	m, _ := newInstallerTestMgr(t)
	m.SetPluginManagerConfig(false, 32) // Zero-Trust default: disabled
	m.services[sdk.ServicePasswordVerifier] = &fakePasswordVerifier{want: "secret-pass"}

	mux := http.NewServeMux()
	m.RegisterKernelAPI(mux)

	adminReq := func(method, target string, body io.Reader, ct string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, body)
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		pr := &sdk.Principal{UserID: 1, Username: "admin", Roles: []string{"admin"}, Perms: map[string]bool{"*": true}}
		req = req.WithContext(sdk.WithPrincipal(req.Context(), pr))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}

	// Capabilities reports disabled=false, and mutating endpoints return 403.
	w := adminReq("GET", "/api/v1/kernel/plugins/capabilities", nil, "")
	if w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte(`"install_enabled":false`)) {
		t.Fatalf("unexpected capabilities response: %d %s", w.Code, w.Body.String())
	}
	if w := adminReq("POST", "/api/v1/kernel/plugins/plan", bytes.NewBufferString(`{"source":"a/b"}`), "application/json"); w.Code != 403 {
		t.Fatalf("expected 403 when install disabled, got %d", w.Code)
	}

	// Enable admin installation.
	m.SetPluginManagerConfig(true, 32)
	raw := makeWPKGBytes(t, "api_pkg", "1.0.0", nil, buildEchoWasm())
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	fw, err := mw.CreateFormFile("file", "plugin.wpkg")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(raw)
	_ = mw.Close()

	w = adminReq("POST", "/api/v1/kernel/plugins/plan", &mpBuf, mw.FormDataContentType())
	if w.Code != 200 {
		t.Fatalf("plan failed: %d %s", w.Code, w.Body.String())
	}
	var plan InstallPlan
	if err := json.Unmarshal(w.Body.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}

	// Wrong password returns 403; valid password installs.
	w = adminReq("POST", "/api/v1/kernel/plugins/install",
		bytes.NewBufferString(`{"plan_id":"`+plan.PlanID+`","password":"wrong"}`), "application/json")
	if w.Code != 403 {
		t.Fatalf("expected 403 for wrong password, got %d", w.Code)
	}
	w = adminReq("POST", "/api/v1/kernel/plugins/install",
		bytes.NewBufferString(`{"plan_id":"`+plan.PlanID+`","password":"secret-pass"}`), "application/json")
	if w.Code != 200 {
		t.Fatalf("expected 200 install, got %d %s", w.Code, w.Body.String())
	}

	// Delete with purge=true succeeds, then 4th password attempt hits 429 rate limit.
	w = adminReq("DELETE", "/api/v1/kernel/plugins/api_pkg",
		bytes.NewBufferString(`{"password":"secret-pass","purge":true,"cascade":false}`), "application/json")
	if w.Code != 200 {
		t.Fatalf("expected 200 delete, got %d %s", w.Code, w.Body.String())
	}
	w = adminReq("DELETE", "/api/v1/kernel/plugins/api_pkg",
		bytes.NewBufferString(`{"password":"secret-pass","purge":true,"cascade":false}`), "application/json")
	if w.Code != 429 {
		t.Fatalf("expected 429 on rate limit, got %d", w.Code)
	}
}

func TestWASMTopologicalBootAndToggleDeps(t *testing.T) {
	m, _ := newInstallerTestMgr(t)
	ctx := context.Background()
	echo := buildEchoWasm()

	installWithDeps := func(id string, reqIDs ...string) {
		mfMap := map[string]any{
			"id": id, "name": id, "version": "1.0.0", "api_version": 1,
		}
		if len(reqIDs) > 0 {
			var reqs []map[string]string
			for _, r := range reqIDs {
				reqs = append(reqs, map[string]string{"id": r, "version": ">=1.0.0", "source": "offline"})
			}
			mfMap["requires"] = reqs
		}
		mfRaw, _ := json.Marshal(mfMap)
		var buf bytes.Buffer
		if err := wpkg.Pack(&buf, mfRaw, echo, nil, false); err != nil {
			t.Fatal(err)
		}
		plan, err := m.PlanOffline(ctx, 1, bytes.NewReader(buf.Bytes()), ResolveOptions{})
		if err != nil {
			t.Fatalf("PlanOffline %s: %v", id, err)
		}
		if _, err := m.CommitPlan(ctx, 1, plan.PlanID); err != nil {
			t.Fatalf("CommitPlan %s: %v", id, err)
		}
	}

	// Install aaa_base and zzz_child (alphabetical order would fail if zzz_child depended on something after it;
	// also test "zzz_base" with "aaa_child" so alphabetical order is WRONG without topo sort).
	installWithDeps("zzz_base")
	installWithDeps("aaa_child", "zzz_base")

	// Disabling zzz_base while aaa_child is enabled must fail with ErrReverseDependency.
	if _, err := m.SetEnabled(ctx, "zzz_base", false); !errors.Is(err, ErrReverseDependency) {
		t.Fatalf("expected ErrReverseDependency when disabling zzz_base, got %v", err)
	}

	// Unload both and reload via LoadInstalledWASM: topological order must load zzz_base before aaa_child.
	_ = m.UnloadWASM(ctx, "aaa_child")
	_ = m.UnloadWASM(ctx, "zzz_base")
	m.LoadInstalledWASM(ctx)

	list, err := m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range list {
		if (item.ID == "zzz_base" || item.ID == "aaa_child") && (!item.Active || item.LoadError != "") {
			t.Fatalf("expected %s active without error, got %+v", item.ID, item)
		}
	}
}
