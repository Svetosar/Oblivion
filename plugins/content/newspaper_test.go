// SPDX-License-Identifier: AGPL-3.0-or-later

package content

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html/template"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNewspaperFrontPageLayoutAndFallback(t *testing.T) {
	e := newEnv(t)
	r1 := e.rubric(editor, "Город", "blue")
	r2 := e.rubric(editor, "Культура", "purple")
	e.rubric(editor, "Пустая", "olive") // empty rubric must not appear as a section block

	cover := strings.Repeat("a", 32) + ".jpg"
	// Without placement=1, the newest post is promoted to the lead slot.
	e.create(editor, "post", "Старая новость", "published", map[string]any{"rubric_id": r1["id"], "slug": "old-news"})
	e.now = e.now.Add(time.Minute)
	e.create(editor, "post", "Свежая без метки", "published", map[string]any{"rubric_id": r1["id"], "slug": "fresh-auto"})

	home := e.get("/", "").Body.String()
	leadSec := between(t, home, `<section class="hero-grid`, `</section>`)
	if !strings.Contains(leadSec, "Свежая без метки") {
		t.Fatalf("expected newest post in lead slot when no placement=1 exists:\n%s", leadSec)
	}
	if strings.Contains(home, `<h2 class="sec r-olive">`) {
		t.Fatalf("empty rubric block should not be rendered:\n%s", home)
	}

	// Explicit placement=1 overrides newest post; placement=2 populates up to 4 important stories.
	e.now = e.now.Add(time.Minute)
	e.create(editor, "post", "Главный материал дня", "published", map[string]any{
		"rubric_id": r1["id"], "slug": "main-story", "dek": "Важный подзаголовок",
		"cover_media": cover, "placement": 1,
	})
	for i := 1; i <= 5; i++ {
		e.now = e.now.Add(time.Minute)
		e.create(editor, "post", fmt.Sprintf("Важное %d", i), "published", map[string]any{
			"rubric_id": r2["id"], "slug": fmt.Sprintf("imp-%d", i), "placement": 2,
		})
	}
	// Drafts must never leak into lead, important, or rubric blocks.
	e.now = e.now.Add(time.Minute)
	e.create(editor, "post", "Секретный черновик", "draft", map[string]any{
		"rubric_id": r1["id"], "placement": 1,
	})

	home = e.get("/", "").Body.String()
	if strings.Contains(home, "Секретный черновик") {
		t.Fatal("draft leaked onto front page")
	}
	if strings.Contains(home, `<link rel="preload" as="image"`) {
		t.Fatalf("unexpected image preload on front page:\n%s", home)
	}
	leadCard := between(t, home, `<article class="hero-main lead-card"`, `</article>`)
	if !strings.Contains(leadCard, "Главный материал дня") || !strings.Contains(leadCard, "Важный подзаголовок") || !strings.Contains(leadCard, `fetchpriority="high"`) {
		t.Fatalf("lead card wrong:\n%s", leadCard)
	}
	if strings.Contains(leadCard, `loading="lazy"`) {
		t.Fatalf("lead cover must be eager:\n%s", leadCard)
	}
	side := between(t, home, `<aside class="hero-side"`, `</aside>`)
	for i := 2; i <= 5; i++ {
		if !strings.Contains(side, fmt.Sprintf("Важное %d", i)) {
			t.Errorf("important side missing Важное %d:\n%s", i, side)
		}
	}
	if strings.Contains(side, "Важное 1") {
		t.Errorf("important side showed more than 4 items:\n%s", side)
	}

	// Rubric block for r2 shows 3 newest posts (Важное 5, 4, 3).
	r2Sec := between(t, home, `<h2 class="sec r-purple">`, `</section>`)
	for _, wantTitle := range []string{"Важное 5", "Важное 4", "Важное 3"} {
		if !strings.Contains(r2Sec, wantTitle) {
			t.Errorf("rubric block missing %q:\n%s", wantTitle, r2Sec)
		}
	}
	if strings.Contains(r2Sec, "Важное 2") {
		t.Errorf("rubric block showed more than 3 items:\n%s", r2Sec)
	}

	// Chronological "Все новости" feed keeps all posts without deduplication (even Главное/Важное).
	feedPanel := between(t, home, `Все новости</h2>`, `<nav class="pager"`)
	if !strings.Contains(feedPanel, "Главный материал дня") || !strings.Contains(feedPanel, "Важное 5") {
		t.Errorf("chronological feed dropped top items:\n%s", feedPanel)
	}

	// Page 2 has its own visible <h1> and no hero/rubric blocks.
	for i := 0; i < pageSize; i++ {
		e.now = e.now.Add(time.Minute)
		e.create(editor, "post", fmt.Sprintf("Лента %d", i), "published", nil)
	}
	p2 := e.get("/?page=2", "").Body.String()
	if !strings.Contains(p2, `<h1 class="h-page">Страница 2</h1>`) || strings.Contains(p2, "hero-grid") {
		t.Fatalf("page 2 wrong:\n%s", p2)
	}
	if strings.Count(p2, "<h1") != 1 {
		t.Fatalf("page 2 must have exactly one h1:\n%s", p2)
	}
}

func TestNewspaperArticleDetailsRelatedAndSEO(t *testing.T) {
	e := newEnv(t)
	e.setBase("https://example.com")
	r := e.rubric(editor, `<Мир & Наука>`, "teal")
	cover := strings.Repeat("b", 32) + ".png"
	bodyImg := strings.Repeat("c", 32) + ".png"

	for i := 1; i <= 4; i++ {
		e.now = e.now.Add(time.Minute)
		e.create(editor, "post", fmt.Sprintf("Похожая %d", i), "published", map[string]any{
			"rubric_id": r["id"], "slug": fmt.Sprintf("rel-%d", i),
		})
	}
	e.now = e.now.Add(time.Minute)
	e.create(editor, "post", "Статья с обложкой", "published", map[string]any{
		"rubric_id":     r["id"],
		"slug":          "cover-post",
		"dek":           `<script>alert(1)</script>Короткий подзаголовок`,
		"cover_media":   cover,
		"cover_caption": `Подпись <b>фото</b>`,
		"body_md":       "Первый абзац.\n\n![тело](/media/" + bodyImg + ")",
		"byline":        "Marina K.",
	})

	b := e.get("/posts/cover-post", "").Body.String()
	for _, need := range []string{
		`href="/rubric/`,
		`&lt;Мир &amp; Наука&gt;`,
		`&lt;script&gt;alert(1)&lt;/script&gt;Короткий подзаголовок`,
		`<figcaption>Подпись &lt;b&gt;фото&lt;/b&gt;</figcaption>`,
		`fetchpriority="high"`,
		`1 мин чтения`,
		`<meta property="og:image" content="https://example.com/media/` + cover + `">`,
		`Ещё в рубрике`,
	} {
		if !strings.Contains(b, need) {
			t.Errorf("article missing %q:\n%s", need, b)
		}
	}
	if strings.Contains(b, `<link rel="preload" as="image"`) {
		t.Fatalf("unexpected image preload on article:\n%s", b)
	}
	if strings.Contains(b, "<script>alert(1)</script>") {
		t.Fatal("unescaped dek script tag")
	}
	// Related section shows up to 3 other posts from the rubric and excludes itself.
	relSec := between(t, b, `<section class="related">`, `</section>`)
	if strings.Contains(relSec, "Статья с обложкой") || !strings.Contains(relSec, "Похожая 4") || !strings.Contains(relSec, "Похожая 2") || strings.Contains(relSec, "Похожая 1") {
		t.Fatalf("related section wrong:\n%s", relSec)
	}
	// JSON-LD NewsArticle + articleSection + publisher.
	ld := between(t, b, `<script type="application/ld+json">`, `</script>`)
	var obj map[string]any
	if err := json.Unmarshal([]byte(ld), &obj); err != nil {
		t.Fatal(err)
	}
	if obj["@type"] != "NewsArticle" || obj["articleSection"] != `<Мир & Наука>` {
		t.Fatalf("JSON-LD wrong: %v", obj)
	}
	if pub, _ := obj["publisher"].(map[string]any); pub["name"] != "Дневник" {
		t.Fatalf("publisher wrong: %v", obj["publisher"])
	}
	if imgs, _ := obj["image"].([]any); len(imgs) != 1 || imgs[0] != "https://example.com/media/"+cover {
		t.Fatalf("JSON-LD image should prefer cover_media: %v", obj["image"])
	}
}

func TestRubricPagesFeedsRedirectsAndSitemap(t *testing.T) {
	e := newEnv(t)
	r := e.rubric(editor, "Экономика", "green")
	slug := r["slug"].(string)
	for i := 0; i < pageSize+2; i++ {
		e.now = e.now.Add(time.Minute)
		e.create(editor, "post", fmt.Sprintf("Эко %02d", i), "published", map[string]any{"rubric_id": r["id"]})
	}
	e.create(editor, "post", "Не та рубрика", "published", nil)

	// Without BaseURL, rubric RSS is 404.
	want(t, e.get("/rubric/"+slug+"/feed.xml", ""), 404)
	want(t, e.get("/rubric/unknown", ""), 404)

	p1 := e.get("/rubric/"+slug, "")
	want(t, p1, 200)
	b1 := p1.Body.String()
	if !strings.Contains(b1, `<h1 class="h-rubric r-green">`) || !strings.Contains(b1, `href="/rubric/`+slug+`?page=2"`) || strings.Contains(b1, "Не та рубрика") {
		t.Fatalf("rubric page 1 wrong:\n%s", b1)
	}
	p2 := e.get("/rubric/"+slug+"?page=2", "")
	want(t, p2, 200)
	if !strings.Contains(p2.Body.String(), "Эко 00") {
		t.Fatalf("rubric page 2 missing oldest post:\n%s", p2.Body.String())
	}
	want(t, e.get("/rubric/"+slug+"?page=3", ""), 404)
	want(t, e.get("/rubric/"+slug+"?page=0", ""), 404)

	// Trailing slash redirects & %2F open-redirect safety.
	redir := e.get("/rubric/"+slug+"/", "")
	if redir.Code != 301 || redir.Header().Get("Location") != "/rubric/"+slug {
		t.Fatalf("trailing slash redirect: %d %q", redir.Code, redir.Header().Get("Location"))
	}
	evil := e.get("/rubric/%2F%2Fevil.com/", "")
	if loc := evil.Header().Get("Location"); strings.HasPrefix(loc, "//") || strings.Contains(loc, "evil.com") {
		t.Fatalf("open redirect via rubric slash: %d %q", evil.Code, loc)
	}

	// Enable BaseURL: sitemap & rubric feed work and invalidate on rubric changes.
	// Empty rubrics must not appear in sitemap.xml.
	emptyRubric := e.rubric(editor, "Пустая", "purple")
	e.setBase("https://example.com")
	sm := e.get("/sitemap.xml", "").Body.String()
	if !strings.Contains(sm, "https://example.com/rubric/"+slug) {
		t.Fatalf("sitemap missing rubric:\n%s", sm)
	}
	if strings.Contains(sm, "/rubric/"+emptyRubric["slug"].(string)) {
		t.Fatalf("sitemap included empty rubric:\n%s", sm)
	}
	fd := e.get("/rubric/"+slug+"/feed.xml", "")
	want(t, fd, 200)
	var rss struct {
		Channel struct {
			Title string `xml:"title"`
			Items []struct {
				Title string `xml:"title"`
			} `xml:"item"`
		} `xml:"channel"`
	}
	if err := xml.Unmarshal(fd.Body.Bytes(), &rss); err != nil {
		t.Fatalf("rubric feed not XML: %v\n%s", err, fd.Body)
	}
	if !strings.Contains(rss.Channel.Title, "Экономика") || len(rss.Channel.Items) != pageSize+2 {
		t.Fatalf("rubric feed wrong: %+v", rss.Channel)
	}
	want(t, e.get("/rubric/missing/feed.xml", ""), 404)

	// Deleting the rubric removes it from sitemap immediately.
	want(t, e.do(admin, "DELETE", fmt.Sprintf("/api/v1/content/rubrics/%d", int64(r["id"].(float64))), nil), 204)
	if strings.Contains(e.get("/sitemap.xml", "").Body.String(), "/rubric/"+slug) {
		t.Fatal("deleted rubric still in sitemap")
	}
}

func TestNotFoundShowsRecentPostsAndFooterBrand(t *testing.T) {
	e := newEnv(t)
	for i := 1; i <= 6; i++ {
		e.now = e.now.Add(time.Minute)
		e.create(editor, "post", fmt.Sprintf("Свежая %d", i), "published", nil)
	}
	e.create(editor, "post", "Скрытый черновик", "draft", nil)

	nf := e.get("/missing-page", "")
	want(t, nf, 404)
	b := nf.Body.String()
	if strings.Contains(b, "Скрытый черновик") || strings.Contains(b, "Свежая 1") {
		t.Fatalf("404 leaked draft or showed >5 items:\n%s", b)
	}
	for i := 2; i <= 6; i++ {
		if !strings.Contains(b, fmt.Sprintf("Свежая %d", i)) {
			t.Errorf("404 missing recent post %d", i)
		}
	}
	if !strings.Contains(b, "Сделано на Oblivion") {
		t.Errorf("footer missing BrandName:\n%s", b)
	}
	if strings.Contains(strings.ToLower(b), "трекер") {
		t.Fatal("forbidden phrase in footer")
	}
}

func TestTimezoneChangesRenderedDate(t *testing.T) {
	e := newEnv(t)
	// 2026-11-29 22:30:00 UTC == 2026-11-30 01:30:00 Europe/Moscow.
	e.now = time.Date(2026, 11, 29, 22, 30, 0, 0, time.UTC)
	e.create(editor, "post", "Ночная новость", "published", map[string]any{"slug": "night"})

	moscow := e.get("/posts/night", "").Body.String()
	if !strings.Contains(moscow, "30 ноября 2026") {
		t.Fatalf("expected Moscow date 30 ноября 2026:\n%s", moscow)
	}
	want(t, e.do(admin, "PUT", "/api/v1/content/settings", map[string]any{"timezone": "UTC", "content_lang": "ru"}), 200)
	utc := e.get("/posts/night", "").Body.String()
	if !strings.Contains(utc, "29 ноября 2026") {
		t.Fatalf("expected UTC date 29 ноября 2026:\n%s", utc)
	}
}

func TestFrontPageCacheInvalidatesOnWritesLanguageAndMidnight(t *testing.T) {
	e := newEnv(t)
	e.now = time.Date(2026, 11, 29, 20, 30, 0, 0, time.UTC) // 23:30 Europe/Moscow
	r := e.rubric(editor, "Город", "blue")
	post := e.create(editor, "post", "Первая запись", "published", map[string]any{"slug": "first", "rubric_id": r["id"]})

	ru1 := e.get("/", "ru-RU,ru;q=0.9").Body.String()
	en1 := e.get("/", "en-US,en;q=0.9").Body.String()
	if !strings.Contains(ru1, "29 ноября 2026") || !strings.Contains(en1, "November 29, 2026") {
		t.Fatalf("language cache entries mixed:\nRU:%s\nEN:%s", ru1, en1)
	}

	// Midnight in Europe/Moscow (21:01 UTC = 00:01 MSK on Nov 30) flips the cache key even without a write.
	e.now = time.Date(2026, 11, 29, 21, 1, 0, 0, time.UTC)
	ru2 := e.get("/", "ru-RU,ru;q=0.9").Body.String()
	if !strings.Contains(ru2, "30 ноября 2026") {
		t.Fatalf("front page cache stayed stale across midnight:\n%s", ru2)
	}

	// Post edit, rubric update, and settings update each invalidate immediately.
	url := fmt.Sprintf("/api/v1/content/items/%d", id(post))
	want(t, e.putVersioned(editor, url, map[string]any{"title": "Обновлённый заголовок", "slug": "first", "body_md": "x", "status": "published", "rubric_id": r["id"]}), 200)
	if !strings.Contains(e.get("/", "").Body.String(), "Обновлённый заголовок") {
		t.Fatal("post edit not reflected on cached front page")
	}

	rURL := fmt.Sprintf("/api/v1/content/rubrics/%d", int64(r["id"].(float64)))
	want(t, e.do(editor, "PUT", rURL, map[string]any{"name": "Мегаполис", "color": "blue"}), 200)
	if !strings.Contains(e.get("/", "").Body.String(), "Мегаполис") {
		t.Fatal("rubric edit not reflected on cached front page")
	}

	want(t, e.do(admin, "PUT", "/api/v1/content/settings", map[string]any{"site_title": "Новая газета", "content_lang": "ru", "timezone": "Europe/Moscow"}), 200)
	if !strings.Contains(e.get("/", "").Body.String(), "Новая газета") {
		t.Fatal("settings edit not reflected on cached front page")
	}
}

func TestOGVariantPrefers1600(t *testing.T) {
	hash := strings.Repeat("a", 32)
	fallback := "/media/" + hash + ".jpg"
	withSrcset := template.HTML(`<img src="` + fallback + `" srcset="/media/` + hash + `-480.jpg 480w, /media/` + hash + `-960.jpg 960w, /media/` + hash + `-1600.jpg 1600w, ` + fallback + ` 2000w" sizes="100vw">`)
	if got := ogVariant(withSrcset, fallback); got != "/media/"+hash+"-1600.jpg" {
		t.Fatalf("ogVariant = %q, want -1600 variant", got)
	}
	noVariant := template.HTML(`<img src="` + fallback + `">`)
	if got := ogVariant(noVariant, fallback); got != fallback {
		t.Fatalf("ogVariant = %q, want fallback %q", got, fallback)
	}
}

func TestNotFoundAndRubricCachedAndCSS304(t *testing.T) {
	e := newEnv(t)
	r := e.rubric(editor, "Культура", "teal")
	slug := r["slug"].(string)
	e.create(editor, "post", "Премьера", "published", map[string]any{"rubric_id": r["id"]})

	// Warm 404 and rubric page 1 caches, then close the DB to prove subsequent hits
	// are served from docCache without hitting SQLite.
	want(t, e.get("/no-such-page", ""), 404)
	want(t, e.get("/rubric/"+slug, ""), 200)

	// CSS ETag / 304 Not Modified.
	css1 := e.get("/theme/style.css", "")
	want(t, css1, 200)
	etag := css1.Header().Get("ETag")
	if etag == "" {
		t.Fatal("style.css missing ETag")
	}
	req := httptest.NewRequest("GET", "/theme/style.css", nil)
	req.Header.Set("If-None-Match", etag)
	css2 := httptest.NewRecorder()
	e.h.ServeHTTP(css2, req)
	if css2.Code != 304 {
		t.Fatalf("style.css If-None-Match = %d, want 304", css2.Code)
	}

	// Verify 404 stays cached even after DB close (invalid rubric slug skips DB lookup).
	_ = e.p.db.Close()
	nf2 := e.get("/rubric/BAD!", "")
	want(t, nf2, 404)
	if !strings.Contains(nf2.Body.String(), "Премьера") {
		t.Fatalf("cached 404 missing expected post:\n%s", nf2.Body.String())
	}
}
