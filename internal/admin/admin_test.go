// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"oblivion/internal/db"
)

func TestHandler(t *testing.T) {
	root := fstest.MapFS{
		"index.html":    {Data: []byte("<!doctype html>INDEX")},
		"assets/app.js": {Data: []byte("js")},
		"favicon.svg":   {Data: []byte("svg")},
	}
	const prefix = "abcd1234abcd1234abcd1234abcd1234"
	h := handler(root, prefix, true)
	get := func(p string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", p, nil))
		return w
	}
	mount := "/" + prefix + "/admin"
	for _, p := range []string{mount + "/", mount, mount + "/index.html", mount + "/some/client/route", mount + "/../etc/passwd", mount + "/assets/../index.html"} {
		w := get(p)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "INDEX") {
			t.Errorf("%s: %d %q", p, w.Code, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-cache" {
			t.Errorf("%s: entry point must not be cached: %q", p, w.Header().Get("Cache-Control"))
		}
		cookies := w.Result().Cookies()
		if len(cookies) == 0 || cookies[0].Name != "__Host-ag" || cookies[0].Value != GateCookieValue(prefix) || !cookies[0].HttpOnly || !cookies[0].Secure {
			t.Errorf("%s: missing or invalid gate cookie: %+v", p, cookies)
		}
	}
	if w := get(mount + "/assets/app.js"); w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Errorf("asset: %d %v", w.Code, w.Header())
	}
	if w := get(mount + "/assets/missing.js"); w.Code != 404 {
		t.Errorf("missing asset must 404 (not fall back to HTML): %d", w.Code)
	}
	if w := get(mount + "/favicon.svg"); w.Code != 200 || w.Body.String() != "svg" {
		t.Errorf("plain file: %d %q", w.Code, w.Body.String())
	}
}

func TestNotBuilt(t *testing.T) {
	w := httptest.NewRecorder()
	handler(fstest.MapFS{".gitkeep": {}}, "abcd1234abcd1234abcd1234abcd1234", false).ServeHTTP(w, httptest.NewRequest("GET", "/abcd1234abcd1234abcd1234abcd1234/admin/", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d", w.Code)
	}
}

func TestEnsureAndRotatePrefix(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	p1, err := EnsurePrefix(ctx, d)
	if err != nil || !validPrefixRe.MatchString(p1) {
		t.Fatalf("EnsurePrefix: %q %v", p1, err)
	}
	p2, err := EnsurePrefix(ctx, d)
	if err != nil || p2 != p1 {
		t.Fatalf("EnsurePrefix must be stable: %q != %q (%v)", p2, p1, err)
	}
	p3, err := RotatePrefix(ctx, d)
	if err != nil || !validPrefixRe.MatchString(p3) || p3 == p1 {
		t.Fatalf("RotatePrefix: %q %v", p3, err)
	}
	p4, err := EnsurePrefix(ctx, d)
	if err != nil || p4 != p3 {
		t.Fatalf("EnsurePrefix after rotate: %q != %q (%v)", p4, p3, err)
	}
}
