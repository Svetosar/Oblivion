// SPDX-License-Identifier: AGPL-3.0-or-later

package plugins_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/textproto"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"oblivion/internal/admin"
	"oblivion/internal/config"
	"oblivion/internal/db"
	"oblivion/internal/httpx"
	iplugins "oblivion/internal/plugins"
	"oblivion/internal/server"
	officialplugins "oblivion/plugins"
	"oblivion/sdk"
)

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// TestWholeSystem boots the real server with every official plugin, exactly as
// cmd/oblivion does, and walks the path from first-run setup to a reader
// opening a published post. It is the test that notices when plugins stop
// working together.
func TestWholeSystem(t *testing.T) {
	logs := &syncBuf{}
	log := slog.New(slog.NewTextHandler(logs, nil))
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "o.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	cfg := config.Config{SecureCookie: false, MaxBodyBytes: 1 << 20, DataDir: t.TempDir()}
	mgr := iplugins.New(log, d, officialplugins.EssentialIDs...)
	mgr.SetDataDir(cfg.DataDir)
	mgr.SetRuntime(sdk.Runtime{SecureCookies: false, ClientIP: httpx.ClientIPFunc(nil)})
	for _, p := range officialplugins.All() {
		mgr.Register(p)
	}
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer mgr.Close(context.Background())
	adminPrefix, err := admin.EnsurePrefix(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(server.New(cfg, log, d, mgr, adminPrefix).Handler)
	defer ts.Close()

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Transport: &http.Transport{DisableCompression: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var csrf string
	do := func(method, path string, body io.Reader, ctype string, hdr map[string]string) (*http.Response, []byte) {
		t.Helper()
		req, _ := http.NewRequest(method, ts.URL+path, body)
		if ctype != "" {
			req.Header.Set("Content-Type", ctype)
		}
		if csrf != "" && method != "GET" {
			req.Header.Set("X-CSRF-Token", csrf)
		}
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.Header.Get("Content-Encoding") == "gzip" {
			zr, err := gzip.NewReader(bytes.NewReader(b))
			if err != nil {
				t.Fatalf("%s: bad gzip: %v", path, err)
			}
			b, _ = io.ReadAll(zr)
		}
		return resp, b
	}
	js := func(v any) io.Reader { b, _ := json.Marshal(v); return bytes.NewReader(b) }
	expect := func(resp *http.Response, body []byte, code int) {
		t.Helper()
		if resp.StatusCode != code {
			t.Fatalf("%s %s: status %d, want %d: %.300s", resp.Request.Method, resp.Request.URL.Path, resp.StatusCode, code, body)
		}
	}

	// 0. /admin and un-gated auth setup must return 404 until the secret admin URL is visited.
	resp, b := do("GET", "/admin", nil, "", nil)
	expect(resp, b, 404)
	m := regexp.MustCompile(`setup_token=(\S+)`).FindStringSubmatch(logs.String())
	if m == nil {
		t.Fatalf("no setup token in log:\n%s", logs)
	}
	resp, b = do("POST", "/api/v1/auth/setup", js(map[string]string{"token": m[1], "username": "admin", "password": "a very long password"}), "application/json", nil)
	expect(resp, b, 404)
	resp, b = do("GET", "/"+adminPrefix+"/admin/", nil, "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("secret admin path: %d %s", resp.StatusCode, b)
	}

	// 1. First run: the setup token is in the log, and only then.
	resp, b = do("GET", "/api/v1/auth/setup", nil, "", nil)
	expect(resp, b, 200)
	resp, b = do("POST", "/api/v1/auth/setup", js(map[string]string{"token": m[1], "username": "admin", "password": "a very long password"}), "application/json", nil)
	expect(resp, b, 201)
	var sess struct{ CSRF string }
	_ = json.Unmarshal(b, &sess)
	csrf = sess.CSRF

	// 2. Settings, an image and a post that uses it.
	resp, b = do("PUT", "/api/v1/content/settings", js(map[string]string{"site_title": "Дневник", "site_description": "Заметки", "base_url": "https://example.com", "content_lang": "ru"}), "application/json", nil)
	expect(resp, b, 200)

	img := image.NewRGBA(image.Rect(0, 0, 1200, 800))
	for x := 0; x < 1200; x++ {
		img.Set(x, x%800, color.RGBA{200, 10, 10, 255})
	}
	var pngBytes bytes.Buffer
	_ = png.Encode(&pngBytes, img)
	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="file"; filename="волна.png"`)
	pw, _ := mw.CreatePart(h)
	_, _ = pw.Write(pngBytes.Bytes())
	_ = mw.Close()
	resp, b = do("POST", "/api/v1/media/items", &mp, mw.FormDataContentType(), nil)
	expect(resp, b, 201)
	var media struct {
		URL           string
		Width, Height int
	}
	_ = json.Unmarshal(b, &media)
	if media.Width != 1200 || media.Height != 800 {
		t.Fatalf("media: %+v", media)
	}

	post := map[string]any{"kind": "post", "title": "Море", "slug": "more", "status": "published",
		"body_md": "# Раздел\n\nПервый абзац про море.\n\n![волна](" + media.URL + ")"}
	resp, b = do("POST", "/api/v1/content/items", js(post), "application/json", nil)
	expect(resp, b, 201)

	// The public author is a nickname. With the real auth plugin behind the
	// content plugin, no spelling of a login gets through, and the login is
	// never published.
	for _, nick := range []string{"admin", "ADMIN", "аdmin", "a.d.m.i.n", "adm1n", "Ivan admin"} {
		bad := map[string]any{"kind": "post", "title": "x", "slug": "x", "status": "draft", "body_md": "x", "byline": nick}
		resp, b = do("POST", "/api/v1/content/items", js(bad), "application/json", nil)
		if resp.StatusCode != 400 {
			t.Errorf("nickname %q: status %d, want 400: %.200s", nick, resp.StatusCode, b)
		}
	}
	signed := map[string]any{"kind": "post", "title": "Подписанный", "slug": "signed", "status": "published", "body_md": "Текст.", "byline": "Иван Петров"}
	resp, b = do("POST", "/api/v1/content/items", js(signed), "application/json", nil)
	expect(resp, b, 201)
	resp, b = do("GET", "/posts/signed", nil, "", nil)
	expect(resp, b, 200)
	if !strings.Contains(string(b), "Иван Петров") || strings.Contains(string(b), ">admin<") || strings.Contains(string(b), `"admin"`) {
		t.Errorf("the public post must show the nickname and never the login:\n%s", b)
	}
	resp, b = do("GET", "/posts/more", nil, "", nil)
	expect(resp, b, 200)
	if strings.Contains(string(b), "admin") {
		t.Errorf("a post without a nickname names the login:\n%s", b)
	}

	// Images and the favicon are meant to be shown on other sites (feed readers, embeds):
	// they are cross-origin. Pages and the API stay same-origin.
	for path, want := range map[string]string{
		media.URL: "cross-origin", "/theme/favicon.svg": "cross-origin",
		"/posts/more": "same-origin", "/api/v1/auth/setup": "same-origin", "/theme/style.css": "same-origin",
	} {
		resp, b = do("GET", path, nil, "", nil)
		expect(resp, b, 200)
		if got := resp.Header.Get("Cross-Origin-Resource-Policy"); got != want {
			t.Errorf("%s: Cross-Origin-Resource-Policy = %q, want %q", path, got, want)
		}
	}

	// 3. A reader (no cookies, Russian browser, gzip) opens the post.
	reader := &http.Client{Transport: &http.Transport{DisableCompression: true}}
	req, _ := http.NewRequest("GET", ts.URL+"/posts/more", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Set("Accept-Language", "ru-RU,ru;q=0.9")
	rr, err := reader.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer rr.Body.Close()
	zr, err := gzip.NewReader(rr.Body)
	if err != nil {
		t.Fatalf("page not gzip-compressed: %v (encoding %q)", err, rr.Header.Get("Content-Encoding"))
	}
	pageB, _ := io.ReadAll(zr)
	page := string(pageB)
	for _, need := range []string{
		`<html lang="ru">`, "<title>Море — Дневник</title>",
		`<link rel="canonical" href="https://example.com/posts/more">`,
		`<meta property="og:image" content="https://example.com` + media.URL + `">`,
		`width="1200" height="800"`, `srcset="` + strings.TrimSuffix(media.URL, ".png") + `-480.png 480w, ` + strings.TrimSuffix(media.URL, ".png") + `-960.png 960w, ` + media.URL + ` 1200w"`,
		`sizes="(max-width: 800px) 100vw, 896px"`, `decoding="async"`,
		"<h2>Раздел</h2>", `"@type":"NewsArticle"`,
	} {
		if !strings.Contains(page, need) {
			t.Errorf("page lacks %q:\n%s", need, page)
		}
	}
	if strings.Count(page, "<h1") != 1 {
		t.Error("page must have exactly one h1")
	}
	for _, hdr := range []string{"Content-Security-Policy", "X-Content-Type-Options", "Referrer-Policy", "ETag"} {
		if rr.Header.Get(hdr) == "" {
			t.Errorf("missing header %s", hdr)
		}
	}
	if vary := strings.Join(rr.Header.Values("Vary"), ","); !strings.Contains(vary, "Accept-Language") || !strings.Contains(vary, "Accept-Encoding") {
		t.Errorf("Vary = %q", vary)
	}

	// 2b. Newspaper flow: rubric + cover_media + placement=1, verified end-to-end with media filter.
	resp, b = do("POST", "/api/v1/content/rubrics", js(map[string]string{"name": "Наука", "color": "teal"}), "application/json", nil)
	expect(resp, b, 201)
	var rub struct {
		ID   int64  `json:"id"`
		Slug string `json:"slug"`
	}
	_ = json.Unmarshal(b, &rub)
	coverName := strings.TrimPrefix(media.URL, "/media/")
	coverPost := map[string]any{
		"kind": "post", "title": "Экспедиция", "slug": "ekspeditsiya", "status": "published",
		"body_md": "Подробности экспедиции.", "rubric_id": rub.ID, "dek": "Важное открытие",
		"cover_media": coverName, "cover_caption": "Фото архива", "placement": 1,
	}
	resp, b = do("POST", "/api/v1/content/items", js(coverPost), "application/json", nil)
	expect(resp, b, 201)

	req2, _ := http.NewRequest("GET", ts.URL+"/posts/ekspeditsiya", nil)
	req2.Header.Set("Accept-Encoding", "gzip")
	req2.Header.Set("Accept-Language", "ru-RU,ru;q=0.9")
	rr2, err := reader.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	defer rr2.Body.Close()
	zr2, err := gzip.NewReader(rr2.Body)
	if err != nil {
		t.Fatalf("cover post not gzipped: %v", err)
	}
	coverPageB, _ := io.ReadAll(zr2)
	coverPage := string(coverPageB)
	for _, need := range []string{
		`<meta property="og:image" content="https://example.com` + media.URL + `">`,
		`width="1200" height="800"`, `srcset="` + strings.TrimSuffix(media.URL, ".png") + `-480.png 480w`, `decoding="async" fetchpriority="high"`,
		`"articleSection":"Наука"`, `"@type":"NewsArticle"`,
		`<figcaption>Фото архива</figcaption>`,
	} {
		if !strings.Contains(coverPage, need) {
			t.Errorf("cover post lacks %q:\n%s", need, coverPage)
		}
	}
	if strings.Contains(coverPage, `<link rel="preload" as="image"`) {
		t.Errorf("cover post has unexpected image preload:\n%s", coverPage)
	}

	// 4. The image itself, the machine-readable surfaces, and what must not exist.
	if resp, b = do("GET", media.URL, nil, "", nil); resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("image: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	for path, marker := range map[string]string{
		"/sitemap.xml": "https://example.com/posts/more", "/feed.xml": "<title>Море</title>", "/robots.txt": "Sitemap: https://example.com/sitemap.xml",
		"/": "<h1 class=\"sr-only\">Дневник</h1>", "/" + adminPrefix + "/admin/": "",
	} {
		resp, b = do("GET", path, nil, "", nil)
		if path == "/"+adminPrefix+"/admin/" {
			if resp.StatusCode != 200 && resp.StatusCode != 503 { // 503 when the SPA has not been built
				t.Errorf("admin: %d", resp.StatusCode)
			}
			continue
		}
		if resp.StatusCode != 200 || !strings.Contains(string(b), marker) {
			t.Errorf("%s: %d, missing %q in %.200s", path, resp.StatusCode, marker, b)
		}
	}
	// Mutations without the CSRF token are refused even with a valid session.
	saved := csrf
	csrf = ""
	resp, b = do("POST", "/api/v1/content/items", js(post), "application/json", nil)
	expect(resp, b, 403)
	csrf = saved

	// 5. Logging out ends the session.
	resp, b = do("POST", "/api/v1/auth/logout", nil, "", nil)
	expect(resp, b, 204)
	resp, b = do("GET", "/api/v1/auth/me", nil, "", nil)
	expect(resp, b, 401)
	resp, b = do("GET", "/api/v1/content/items", nil, "", nil)
	expect(resp, b, 401)
}

func TestKernelPluginEndpointsAndDisabledContent(t *testing.T) {
	logs := &syncBuf{}
	log := slog.New(slog.NewTextHandler(logs, nil))
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "k.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	cfg := config.Config{SecureCookie: false, MaxBodyBytes: 1 << 20, DataDir: t.TempDir()}

	adminPrefix, err := admin.EnsurePrefix(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	boot := func() (*iplugins.Manager, *httptest.Server) {
		mgr := iplugins.New(log, d, officialplugins.EssentialIDs...)
		mgr.SetDataDir(cfg.DataDir)
		mgr.SetRuntime(sdk.Runtime{SecureCookies: false, ClientIP: httpx.ClientIPFunc(nil)})
		for _, p := range officialplugins.All() {
			mgr.Register(p)
		}
		if err := mgr.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		return mgr, httptest.NewServer(server.New(cfg, log, d, mgr, adminPrefix).Handler)
	}
	mgr, ts := boot()
	defer mgr.Close(context.Background())
	defer ts.Close()

	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Transport: &http.Transport{DisableCompression: true}}
	var csrf string
	do := func(method, path string, body any) (int, []byte) {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, ts.URL+path, r)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if csrf != "" && method != "GET" {
			req.Header.Set("X-CSRF-Token", csrf)
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}

	// Unauthenticated kernel endpoints without gate-cookie return 404 (stealth).
	if st, _ := do("GET", "/api/v1/kernel/active", nil); st != 404 {
		t.Fatalf("unauth active without gate = %d, want 404", st)
	}
	if st, _ := do("GET", "/api/v1/kernel/plugins", nil); st != 404 {
		t.Fatalf("unauth plugins without gate = %d, want 404", st)
	}

	// Visit secret admin path to obtain gate cookie before setup.
	if resp, err := c.Get(ts.URL + "/" + adminPrefix + "/admin/"); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
	}

	// With gate-cookie, unauthenticated kernel endpoints return 401.
	if st, _ := do("GET", "/api/v1/kernel/active", nil); st != 401 {
		t.Fatalf("unauth active with gate = %d, want 401", st)
	}
	if st, _ := do("GET", "/api/v1/kernel/plugins", nil); st != 401 {
		t.Fatalf("unauth plugins with gate = %d, want 401", st)
	}

	// Setup admin, then create an author and test RBAC.
	m := regexp.MustCompile(`setup_token=(\S+)`).FindStringSubmatch(logs.String())
	if m == nil {
		t.Fatalf("no setup token")
	}
	st, b := do("POST", "/api/v1/auth/setup", map[string]string{"token": m[1], "username": "admin", "password": "a very long password"})
	if st != 201 {
		t.Fatalf("setup = %d: %s", st, b)
	}
	var sess struct{ CSRF string }
	_ = json.Unmarshal(b, &sess)
	csrf = sess.CSRF

	st, b = do("POST", "/api/v1/auth/users", map[string]string{"username": "writer", "password": "a very long password", "role": "author"})
	if st != 201 {
		t.Fatalf("create author = %d: %s", st, b)
	}

	// Admin can inspect plugins, cannot disable auth (409), gets 404 on unknown.
	if st, _ = do("GET", "/api/v1/kernel/plugins", nil); st != 200 {
		t.Fatalf("admin plugins = %d, want 200", st)
	}
	if st, _ = do("PUT", "/api/v1/kernel/plugins/auth", map[string]bool{"enabled": false}); st != 409 {
		t.Fatalf("disable auth = %d, want 409", st)
	}
	if st, _ = do("PUT", "/api/v1/kernel/plugins/nope", map[string]bool{"enabled": false}); st != 404 {
		t.Fatalf("disable unknown = %d, want 404", st)
	}
	// Disable content plugin; takes effect after restart.
	if st, b = do("PUT", "/api/v1/kernel/plugins/content", map[string]bool{"enabled": false}); st != 200 {
		t.Fatalf("disable content = %d: %s", st, b)
	}

	// Author gets 200 on /kernel/active, 403 on /kernel/plugins and PUT.
	_, _ = do("POST", "/api/v1/auth/logout", nil)
	csrf = ""
	_, cb := do("GET", "/api/v1/auth/challenge", nil)
	var ch struct {
		Salt       string `json:"salt"`
		Difficulty int    `json:"difficulty"`
		Exp        int64  `json:"exp"`
		Sig        string `json:"sig"`
	}
	_ = json.Unmarshal(cb, &ch)
	var nonce uint64
	for ; ; nonce++ {
		sum := sha256.Sum256([]byte(ch.Salt + ":" + strconv.FormatUint(nonce, 10)))
		zeros := 0
		for _, by := range sum {
			if by == 0 {
				zeros += 8
				continue
			}
			for bit := 7; bit >= 0 && by&(1<<bit) == 0; bit-- {
				zeros++
			}
			break
		}
		if zeros >= ch.Difficulty {
			break
		}
	}
	st, b = do("POST", "/api/v1/auth/login", map[string]any{
		"username": "writer",
		"password": "a very long password",
		"form_ms":  1200,
		"challenge": map[string]any{
			"salt": ch.Salt, "nonce": nonce, "exp": ch.Exp, "difficulty": ch.Difficulty, "sig": ch.Sig,
		},
	})
	if st != 200 {
		t.Fatalf("author login = %d: %s", st, b)
	}
	_ = json.Unmarshal(b, &sess)
	csrf = sess.CSRF
	if st, _ = do("GET", "/api/v1/kernel/active", nil); st != 200 {
		t.Fatalf("author active = %d, want 200", st)
	}
	if st, _ = do("GET", "/api/v1/kernel/plugins", nil); st != 403 {
		t.Fatalf("author plugins = %d, want 403", st)
	}
	if st, _ = do("PUT", "/api/v1/kernel/plugins/media", map[string]bool{"enabled": false}); st != 403 {
		t.Fatalf("author toggle = %d, want 403", st)
	}

	// Restart server: content must be inactive, / returns 404 (not 500).
	ts.Close()
	mgr.Close(context.Background())
	mgr2, ts2 := boot()
	defer mgr2.Close(context.Background())
	defer ts2.Close()
	ts = ts2
	if st, b = do("GET", "/api/v1/kernel/active", nil); st != 200 || strings.Contains(string(b), `"content"`) {
		t.Fatalf("after restart active = %d %s, want no content", st, b)
	}
	if st, _ = do("GET", "/", nil); st != 404 {
		t.Fatalf("GET / with content disabled = %d, want 404", st)
	}
}
