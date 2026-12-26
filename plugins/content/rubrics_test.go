// SPDX-License-Identifier: AGPL-3.0-or-later

package content

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"oblivion/internal/db"
	"oblivion/internal/plugins"
)

const rubrics = "/api/v1/content/rubrics"

func (e *env) rubric(user, name, color string) map[string]any {
	e.t.Helper()
	w := e.do(user, "POST", rubrics, map[string]any{"name": name, "color": color})
	want(e.t, w, 201)
	m := map[string]any{}
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		e.t.Fatal(err)
	}
	return m
}

func (e *env) listRubrics(user string) []map[string]any {
	e.t.Helper()
	w := e.do(user, "GET", rubrics, nil)
	want(e.t, w, 200)
	var out []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func TestRubricsCreateListAndPermissions(t *testing.T) {
	e := newEnv(t)
	want(t, e.do("", "GET", rubrics, nil), 401)
	want(t, e.do(alice, "POST", rubrics, map[string]any{"name": "Политика", "color": "blue"}), 403)

	r := e.rubric(editor, "Политика", "blue")
	if r["slug"] != "politika" || r["name"] != "Политика" || r["color"] != "blue" {
		t.Fatalf("rubric: %v", r)
	}
	e.rubric(editor, "Экономика", "green")
	// The same name again gets a free slug instead of failing.
	if again := e.rubric(editor, "Политика", "blue"); again["slug"] == "politika" || again["slug"] == "" {
		t.Fatalf("second rubric with the same name: %v", again)
	}
	// Authors may read the list (they pick a rubric for their draft).
	got := e.listRubrics(alice)
	if len(got) != 3 || got[0]["name"] != "Политика" || got[1]["name"] != "Экономика" {
		t.Fatalf("list order: %v", got)
	}
	if got[0]["position"].(float64) >= got[1]["position"].(float64) {
		t.Fatalf("new rubrics go to the end: %v", got)
	}
}

func TestRubricValidation(t *testing.T) {
	e := newEnv(t)
	bad := []map[string]any{
		{"name": "", "color": "blue"},
		{"name": strings.Repeat("я", 61), "color": "blue"},
		{"name": "Наука", "color": "#ff0000"}, // only the fixed palette: contrast is checked for those
		{"name": "Наука", "color": ""},
		{"name": "Наука", "color": "blue", "slug": "Bad Slug"},
	}
	for _, b := range bad {
		if w := e.do(editor, "POST", rubrics, b); w.Code != 400 {
			t.Errorf("%v: status %d, want 400: %s", b, w.Code, w.Body)
		}
	}
	e.rubric(editor, "Наука", "teal")
	if w := e.do(editor, "POST", rubrics, map[string]any{"name": "Другая", "color": "teal", "slug": "nauka"}); w.Code != 409 {
		t.Errorf("explicit duplicate slug: %d, want 409", w.Code)
	}
}

func TestRubricsAreCapped(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < maxRubrics; i++ {
		e.rubric(editor, fmt.Sprintf("Рубрика %d", i), "blue")
	}
	if w := e.do(editor, "POST", rubrics, map[string]any{"name": "Лишняя", "color": "blue"}); w.Code != 409 {
		t.Fatalf("over the cap: %d, want 409: %s", w.Code, w.Body)
	}
}

func TestRubricUpdateAndOrder(t *testing.T) {
	e := newEnv(t)
	a := e.rubric(editor, "Первая", "blue")
	b := e.rubric(editor, "Вторая", "green")
	c := e.rubric(editor, "Третья", "purple")
	aid := fmt.Sprint(int64(a["id"].(float64)))

	w := e.do(editor, "PUT", rubrics+"/"+aid, map[string]any{"name": "Главная", "slug": "glavnaya", "color": "brown"})
	want(t, w, 200)
	if got := e.listRubrics(editor)[0]; got["name"] != "Главная" || got["slug"] != "glavnaya" || got["color"] != "brown" {
		t.Fatalf("after update: %v", got)
	}
	want(t, e.do(alice, "PUT", rubrics+"/"+aid, map[string]any{"name": "x", "color": "blue"}), 403)
	want(t, e.do(editor, "PUT", rubrics+"/99999", map[string]any{"name": "x", "color": "blue"}), 404)

	ids := []any{c["id"], a["id"], b["id"]}
	want(t, e.do(editor, "PUT", rubrics+"/order", map[string]any{"ids": ids}), 204)
	got := e.listRubrics(editor)
	if got[0]["name"] != "Третья" || got[1]["name"] != "Главная" || got[2]["name"] != "Вторая" {
		t.Fatalf("order: %v", got)
	}
	// The order must name every rubric exactly once: a partial or doubled list is refused.
	for _, bad := range [][]any{{a["id"]}, {a["id"], a["id"], b["id"]}, {a["id"], b["id"], c["id"], float64(99999)}} {
		if w := e.do(editor, "PUT", rubrics+"/order", map[string]any{"ids": bad}); w.Code != 400 {
			t.Errorf("order %v: %d, want 400", bad, w.Code)
		}
	}
}

func TestRubricDeleteIsForAdministratorsAndKeepsItems(t *testing.T) {
	e := newEnv(t)
	r := e.rubric(editor, "Спорт", "olive")
	rid := fmt.Sprint(int64(r["id"].(float64)))
	it := e.create(editor, "post", "Матч", "published", map[string]any{"rubric_id": r["id"]})

	want(t, e.do(editor, "DELETE", rubrics+"/"+rid, nil), 403)
	want(t, e.do("", "DELETE", rubrics+"/"+rid, nil), 401)
	v := e.p.version.Load()
	want(t, e.do(admin, "DELETE", rubrics+"/"+rid, nil), 204)
	if e.p.version.Load() == v {
		t.Error("deleting a rubric changes public pages: the version must be bumped before answering")
	}
	want(t, e.do(admin, "DELETE", rubrics+"/"+rid, nil), 404)
	// The article stays, without a rubric.
	w := e.do(editor, "GET", fmt.Sprintf("/api/v1/content/items/%d", id(it)), nil)
	want(t, w, 200)
	var got map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if got["rubric_id"] != nil {
		t.Fatalf("rubric_id after the rubric was deleted: %v", got["rubric_id"])
	}
}

func TestItemNewspaperFields(t *testing.T) {
	e := newEnv(t)
	r := e.rubric(editor, "Город", "slate")
	cover := strings.Repeat("a", 32) + ".jpg"
	it := e.create(editor, "post", "Главное событие", "published", map[string]any{
		"rubric_id": r["id"], "dek": "Подзаголовок", "cover_media": cover, "cover_caption": "Фото: редакция", "placement": 1,
	})
	if it["rubric_id"] != r["id"] || it["dek"] != "Подзаголовок" || it["cover_media"] != cover || it["cover_caption"] != "Фото: редакция" || it["placement"] != float64(1) {
		t.Fatalf("created item: %v", it)
	}
	// A plain item has none of it.
	plain := e.create(editor, "post", "Обычная", "draft", nil)
	if plain["rubric_id"] != nil || plain["dek"] != "" || plain["cover_media"] != "" || plain["placement"] != float64(0) {
		t.Fatalf("defaults: %v", plain)
	}

	bad := []map[string]any{
		{"rubric_id": 99999},
		{"dek": strings.Repeat("я", 301)},
		{"cover_media": "../../etc/passwd"},
		{"cover_media": strings.Repeat("a", 32)}, // no extension
		{"cover_media": strings.Repeat("A", 32) + ".jpg"},
		{"cover_caption": strings.Repeat("я", 301)},
		{"placement": 3}, {"placement": -1},
	}
	for _, b := range bad {
		body := map[string]any{"kind": "post", "title": "x", "body_md": "x", "status": "draft"}
		for k, v := range b {
			body[k] = v
		}
		if w := e.do(editor, "POST", "/api/v1/content/items", body); w.Code != 400 {
			t.Errorf("%v: status %d, want 400: %s", b, w.Code, w.Body)
		}
	}
	// Cover captions and subtitles are plain text: HTML is shown as text by the theme, and the
	// admin API stores exactly what was sent.
	e.create(editor, "post", "С разметкой", "draft", map[string]any{"dek": "<b>x</b>"})
}

func TestPlacementIsAnEditorialDecision(t *testing.T) {
	e := newEnv(t)
	r := e.rubric(editor, "Мир", "slate")
	// An author may choose a rubric and write a subtitle, but not put the story on the front page.
	d := e.create(alice, "post", "Моя заметка", "draft", map[string]any{"rubric_id": r["id"], "dek": "Коротко"})
	if d["rubric_id"] != r["id"] {
		t.Fatalf("author draft: %v", d)
	}
	body := func(placement int) map[string]any {
		return map[string]any{"title": "Моя заметка", "body_md": "x", "status": "draft", "version": d["version"], "rubric_id": r["id"], "dek": "Коротко", "placement": placement}
	}
	path := fmt.Sprintf("/api/v1/content/items/%d", id(d))
	want(t, e.do(alice, "PUT", path, body(1)), 403)
	if w := e.do(alice, "POST", "/api/v1/content/items", map[string]any{"kind": "post", "title": "y", "body_md": "y", "status": "draft", "placement": 2}); w.Code != 403 {
		t.Errorf("author creating with a placement: %d, want 403", w.Code)
	}
	// An editor sets it; the author's later edit that leaves it unchanged is allowed.
	ed := e.do(editor, "PUT", path, body(2))
	want(t, ed, 200)
	var cur map[string]any
	_ = json.Unmarshal(ed.Body.Bytes(), &cur)
	keep := body(2)
	keep["version"] = cur["version"]
	want(t, e.do(alice, "PUT", path, keep), 200)
	clear := body(0)
	clear["version"] = cur["version"].(float64) + 1
	want(t, e.do(alice, "PUT", path, clear), 403)
}

func TestListFiltersRubricAndSearch(t *testing.T) {
	e := newEnv(t)
	r1 := e.rubric(editor, "Город", "blue")
	r2 := e.rubric(editor, "Море", "teal")
	e.create(editor, "post", "Заметка про Море", "published", map[string]any{"rubric_id": r2["id"]})
	e.create(editor, "post", "Морской порт в городе", "draft", map[string]any{"rubric_id": r1["id"]})
	e.create(editor, "post", "Без рубрики", "published", nil)

	list := func(qs string) []map[string]any {
		t.Helper()
		w := e.do(alice, "GET", "/api/v1/content/items?kind=post"+qs, nil)
		want(t, w, 200)
		var out []map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	r2ID := fmt.Sprint(int64(r2["id"].(float64)))
	if got := list("&rubric_id=" + r2ID); len(got) != 1 || got[0]["title"] != "Заметка про Море" {
		t.Fatalf("rubric_id filter: %v", got)
	}
	if got := list("&rubric_id=none"); len(got) != 1 || got[0]["title"] != "Без рубрики" {
		t.Fatalf("rubric_id=none filter: %v", got)
	}
	for _, bad := range []string{"abc", "0", "-1"} {
		want(t, e.do(alice, "GET", "/api/v1/content/items?rubric_id="+bad, nil), 400)
	}
	// Cyrillic case-insensitive search.
	if got := list("&q=море"); len(got) != 1 || got[0]["title"] != "Заметка про Море" {
		t.Fatalf("cyrillic search: %v", got)
	}
	if got := list("&status=draft&q=ПОРТ"); len(got) != 1 || got[0]["title"] != "Морской порт в городе" {
		t.Fatalf("combined status+q: %v", got)
	}
	want(t, e.do(alice, "GET", "/api/v1/content/items?q="+strings.Repeat("а", 101), nil), 400)
}

func TestSearchIncludesOldArchiveAndPaginates(t *testing.T) {
	e := newEnv(t)
	_, err := e.p.db.Exec(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x < 10000)
		INSERT INTO content_items(kind, slug, title, body_md, body_html, status, author_id, author_name, created_at, updated_at)
		SELECT 'post', 'archive-' || x, CASE WHEN x IN (1, 5000, 5001) THEN 'Архивный Маяк' ELSE 'Другой' END,
		'', '', 'draft', 1, 'Author', x, x FROM n`)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate startup after migrating an existing archive.
	if err := e.p.backfillTitleSearch(context.Background()); err != nil {
		t.Fatal(err)
	}
	for offset, wantID := range []float64{5001, 5000, 1} {
		w := e.do(alice, "GET", fmt.Sprintf("/api/v1/content/items?kind=post&q=МАЯК&limit=1&offset=%d", offset), nil)
		want(t, w, 200)
		var items []map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil {
			t.Fatal(err)
		}
		if len(items) != 1 || items[0]["id"] != wantID {
			t.Fatalf("offset %d: %v", offset, items)
		}
	}
}

func TestSearchTracksTitleEdits(t *testing.T) {
	e := newEnv(t)
	it := e.create(editor, "post", "Старый маяк", "draft", nil)
	path := fmt.Sprintf("/api/v1/content/items/%d", id(it))
	want(t, e.putVersioned(editor, path, map[string]any{"title": "Новый ПОРТ", "body_md": "x", "status": "draft"}), 200)
	for _, tc := range []struct {
		query string
		count int
	}{{"маяк", 0}, {"порт", 1}} {
		w := e.do(alice, "GET", "/api/v1/content/items?q="+tc.query, nil)
		want(t, w, 200)
		var items []map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil {
			t.Fatal(err)
		}
		if len(items) != tc.count {
			t.Errorf("search %q: got %d results, want %d", tc.query, len(items), tc.count)
		}
	}
}

func newBenchEnv(b *testing.B) (*Plugin, http.Handler) {
	b.Helper()
	d, err := db.Open(context.Background(), filepath.Join(b.TempDir(), "b.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = d.Close() })
	p := New()
	p.now = func() time.Time { return time.Unix(1_800_000_000, 0) }
	acc := &fakeAccounts{logins: map[string]bool{"admin": true}}
	m := plugins.New(slog.New(slog.NewTextHandler(io.Discard, nil)), d)
	m.Register(fakeIdentity{})
	m.Register(acc)
	m.Register(p)
	if err := m.Start(context.Background()); err != nil {
		b.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/api/", m.APIHandler())
	mux.Handle("/", m.PublicHandler())
	return p, m.IdentityMiddleware(mux)
}

func BenchmarkSearchArchive10k(b *testing.B) {
	p, h := newBenchEnv(b)
	_, err := p.db.Exec(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x < 10000)
		INSERT INTO content_items(kind, slug, title, title_search, body_md, body_html, status, author_id, author_name, created_at, updated_at, published_at)
		SELECT 'post', 'bench-' || x,
		       CASE WHEN x IN (1, 5000, 5001, 10000) THEN 'Архивный Маяк' ELSE 'Обычная городская новость' END,
		       CASE WHEN x IN (1, 5000, 5001, 10000) THEN 'архивный маяк' ELSE 'обычная городская новость' END,
		       '', '', 'published', 1, 'Author', x, x, x FROM n`)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest("GET", "/api/v1/content/items?kind=post&q=%D0%9C%D0%90%D0%AF%D0%9A&limit=50&offset=0", nil)
		req.Header.Set("X-Test-User", alice)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 200 {
			b.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
	}
}
