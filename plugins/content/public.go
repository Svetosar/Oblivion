// SPDX-License-Identifier: AGPL-3.0-or-later

package content

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"errors"
	"html"
	"html/template"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

//go:embed theme/*
var themeFS embed.FS

const pageSize = 10

type navItem struct{ Slug, Title string }

type rubricRef struct {
	ID    int64
	Slug  string
	Name  string
	Color string
}

type rubricBlock struct {
	Rubric rubricRef
	Posts  []listEntry
}

type listEntry struct {
	ID          int64
	Slug, Title string
	Dek         string
	CoverMedia  string
	CoverHTML   template.HTML
	Rubric      *rubricRef
	PublishedAt int64
	DateISO     string
	DateText    string
}

type pageData struct {
	// set by handlers
	PageTitle     string // without the site name; empty on the front page
	Description   string
	Path          string // canonical path ("/posts/x", "/?page=2"); empty = no canonical
	OGType        string // "website" or "article"
	OGImage       string // root-relative path of the share image, or ""
	IsHome        bool
	PageNum       int
	Lead          *listEntry
	Important     []listEntry
	RubricBlocks  []rubricBlock
	Posts         []listEntry
	Newer         string
	Older         string
	Item          *itemView
	ItemRubric    *rubricRef
	CoverHTML     template.HTML
	Byline        string        // the nickname to publish with a post, or ""
	Body          template.HTML // sanitized when saved (see renderMarkdown)
	ReadMin       int
	PublishedISO  string
	PublishedText string
	Related       []listEntry
	Rubric        *rubricRef
	RubricFeedURL string
	CurrentRubric string
	Recent        []listEntry

	// filled in by render
	UI                         *tr
	SiteTitle, SiteDescription string
	BrandName                  string
	Today                      string
	ContentLang                string
	UIAttr                     template.HTMLAttr // ` lang="xx"` when the UI language differs from the content language
	Head                       head
	Nav                        []navItem
	Rubrics                    []rubricRef
}

var funcs = template.FuncMap{
	// rowData bundles one list entry with its language for the shared "row" template.
	"rowData": func(p listEntry, lang string) struct {
		Post listEntry
		Lang string
	} {
		return struct {
			Post listEntry
			Lang string
		}{p, lang}
	},
}

func page(name string) *template.Template {
	return template.Must(template.New(name).Funcs(funcs).ParseFS(themeFS, "theme/layout.html", "theme/"+name+".html"))
}

var (
	tplIndex    = page("index")
	tplSingle   = page("single")
	tplRubric   = page("rubric")
	tplNotFound = page("notfound")
)

func (p *Plugin) registerPublic() error {
	routes := []struct {
		pattern string
		fn      http.HandlerFunc
	}{
		{"GET /{$}", p.handleIndex},
		{"GET /posts/{slug}", p.handlePost},
		{"GET /posts/{slug}/", p.redirectNoSlash("/posts/")},
		{"GET /rubric/{slug}", p.handleRubric},
		{"GET /rubric/{slug}/", p.redirectNoSlash("/rubric/")},
		{"GET /rubric/{slug}/feed.xml", p.handleRubricFeed},
		{"GET /{slug}", p.handlePage},
		{"GET /{slug}/", p.redirectNoSlash("/")},
		{"GET /theme/style.css", handleCSS},
		{"GET /theme/favicon.svg", handleFavicon},
		{"GET /theme/fonts/{name}", handleFont},
		{"GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/theme/favicon.svg", http.StatusMovedPermanently)
		}},
		{"GET /robots.txt", p.handleRobots},
		{"GET /sitemap.xml", p.handleSitemap},
		{"GET /feed.xml", p.handleFeed},
	}
	for _, rt := range routes {
		if err := p.h.HandlePublic(rt.pattern, rt.fn); err != nil {
			return err
		}
	}
	return nil
}

// redirectNoSlash sends prefix+slug+"/" to prefix+slug with a permanent redirect:
// one URL per page. The target is built from the validated slug, never from the
// request path: an encoded slash (%2F) decodes inside a wildcard segment, so
// "/%2Fevil.com/" would otherwise yield "Location: //evil.com", an open redirect.
func (p *Plugin) redirectNoSlash(prefix string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		slug := r.PathValue("slug")
		if len(slug) > 100 || !slugRe.MatchString(slug) {
			p.notFound(w, r)
			return
		}
		target := prefix + slug
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusMovedPermanently)
	}
}

func handleFavicon(w http.ResponseWriter, r *http.Request) {
	b, err := themeFS.ReadFile("theme/favicon.svg")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	// Feed readers and bookmark tools fetch the site icon from their own pages.
	w.Header().Set("Cross-Origin-Resource-Policy", "cross-origin")
	_, _ = w.Write(b)
}

// themeFonts are the only files served under /theme/fonts/ (self-hosted, SIL OFL 1.1).
var themeFonts = map[string]bool{
	"onest-latin.woff2": true, "onest-cyrillic.woff2": true,
	"literata-latin.woff2": true, "literata-cyrillic.woff2": true,
}

// handleFont serves a bundled font. The name is looked up in a fixed list and never
// joined to a path, so there is nothing to traverse. A font file never changes under
// its name, hence the long immutable cache.
func handleFont(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !themeFonts[name] {
		http.NotFound(w, r)
		return
	}
	b, err := themeFS.ReadFile("theme/fonts/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "font/woff2")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	_, _ = w.Write(b)
}

func handleCSS(w http.ResponseWriter, r *http.Request) {
	b, err := themeFS.ReadFile("theme/style.css")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	serveBytes(w, r, "text/css; charset=utf-8", b, "")
}

var ogVariantRe = regexp.MustCompile(`/media/[0-9a-f]{32}-1600\.(?:jpg|png|gif|webp)`)

// ogVariant picks the 1600px variant from coverHTML's srcset when present so
// social previews do not pull a multi-megabyte original.
func ogVariant(coverHTML template.HTML, fallback string) string {
	if m := ogVariantRe.FindString(string(coverHTML)); m != "" {
		return m
	}
	return fallback
}

func (p *Plugin) coverHTML(ctx context.Context, cover, alt string, eager bool) template.HTML {
	if cover == "" || !coverRe.MatchString(cover) {
		return ""
	}
	tag := `<img src="/media/` + cover + `" alt="` + html.EscapeString(alt) + `">`
	// Do not pass loading= before finalHTML: media's filter skips tags that
	// already carry width/height/loading.
	out := strings.TrimSpace(p.finalHTML(ctx, tag))
	if out == "" {
		return ""
	}
	var extra string
	if eager {
		extra = ` fetchpriority="high"`
	} else if !strings.Contains(out, "loading=") {
		extra = ` loading="lazy"`
	}
	if extra != "" {
		if strings.HasSuffix(out, "/>") {
			out = out[:len(out)-2] + extra + "/>"
		} else if strings.HasSuffix(out, ">") {
			out = out[:len(out)-1] + extra + ">"
		}
	}
	return template.HTML(out)
}

func readingMinutes(bodyHTML string) int {
	words := len(strings.Fields(plainText(bodyHTML)))
	if words == 0 {
		return 1
	}
	return (words + 199) / 200
}

func makeListEntry(id int64, slug, title, lead, dek, cover string, pub int64, rSlug, rName, rColor string, loc *time.Location, lang string) listEntry {
	d := strings.TrimSpace(dek)
	if d == "" {
		d = excerpt(lead, 200)
	}
	e := listEntry{
		ID:          id,
		Slug:        slug,
		Title:       title,
		Dek:         d,
		CoverMedia:  cover,
		PublishedAt: pub,
		DateISO:     isoDay(pub, loc),
		DateText:    fmtDate(pub, loc, lang),
	}
	if rSlug != "" {
		e.Rubric = &rubricRef{Slug: rSlug, Name: rName, Color: rColor}
	}
	return e
}

func scanListEntries(rows *sql.Rows, loc *time.Location, lang string) ([]listEntry, error) {
	var out []listEntry
	for rows.Next() {
		var id, pub int64
		var slug, title, lead, dek, cover, rSlug, rName, rColor string
		if err := rows.Scan(&id, &slug, &title, &lead, &dek, &cover, &pub, &rSlug, &rName, &rColor); err != nil {
			return nil, err
		}
		out = append(out, makeListEntry(id, slug, title, lead, dek, cover, pub, rSlug, rName, rColor, loc, lang))
	}
	return out, rows.Err()
}

func (p *Plugin) attachCovers(ctx context.Context, entries []listEntry) {
	for i := range entries {
		if entries[i].CoverMedia != "" {
			entries[i].CoverHTML = p.coverHTML(ctx, entries[i].CoverMedia, entries[i].Title, false)
		}
	}
}

// buildPageHTML fills in shared page metadata and executes template t into HTML bytes.
func (p *Plugin) buildPageHTML(ctx context.Context, st settings, ui *tr, code int, t *template.Template, d pageData) ([]byte, error) {
	nav := d.Nav
	if nav == nil {
		var err error
		nav, err = p.nav(ctx)
		if err != nil {
			return nil, err
		}
	}
	rubrics := d.Rubrics
	if rubrics == nil {
		var err error
		rubrics, err = p.publicRubrics(ctx)
		if err != nil {
			return nil, err
		}
	}
	d.UI, d.Nav, d.Rubrics, d.ContentLang = ui, nav, rubrics, st.ContentLang
	d.BrandName = p.h.Runtime().BrandName
	d.Today = fmtMastheadDate(p.now(), st.location(), ui.Lang)
	if ui.Lang != st.ContentLang {
		d.UIAttr = template.HTMLAttr(` lang="` + ui.Lang + `"`)
	}
	d.SiteTitle, d.SiteDescription = st.SiteTitle, st.SiteDescription
	if d.SiteTitle == "" {
		d.SiteTitle = ui.DefaultTitle
	}

	d.Head.Title = d.SiteTitle
	if d.PageTitle != "" {
		d.Head.Title = d.PageTitle + " — " + d.SiteTitle
	}
	desc := d.Description
	if desc == "" && d.IsHome {
		desc = d.SiteDescription
	}
	d.Head.Description = desc

	abs := func(path string) string { return st.BaseURL + path }
	if st.BaseURL != "" {
		if d.Path != "" {
			d.Head.Canonical = abs(d.Path)
		}
		d.Head.RSS = abs("/feed.xml")
		if d.Rubric != nil {
			d.Head.RubricRSS = abs("/rubric/" + d.Rubric.Slug + "/feed.xml")
			d.Head.RubricRSSTitle = d.Rubric.Name + " — " + d.SiteTitle
		}
	}
	if code == http.StatusOK && d.OGType != "" {
		og := &openGraph{Type: d.OGType, Title: d.PageTitle, Description: desc, SiteName: d.SiteTitle, Locale: ui.Locale}
		if og.Title == "" {
			og.Title = d.SiteTitle
		}
		if st.BaseURL != "" {
			og.URL = d.Head.Canonical
			if d.OGImage != "" {
				og.Image = abs(d.OGImage)
			}
		}
		d.Head.OG = og
	}
	if code == http.StatusOK && st.BaseURL != "" {
		d.Head.JSONLD = p.structuredData(d, st, abs)
	}

	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "layout", d); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// render fills in the parts every page shares (language, site settings, head
// metadata, navigation) and writes the page.
func (p *Plugin) render(w http.ResponseWriter, r *http.Request, code int, t *template.Template, d pageData) {
	ctx := r.Context()
	st, ui := p.settings(ctx), pickLang(r)
	out, err := p.buildPageHTML(ctx, st, ui, code, t, d)
	if err != nil {
		p.internalErr(w, "render page", err)
		return
	}
	// The chrome language follows the visitor; caches must keep variants apart.
	if code != http.StatusOK {
		writeHTMLStatus(w, code, out)
		return
	}
	w.Header().Add("Vary", "Accept-Language")
	serveBytes(w, r, "text/html; charset=utf-8", out, "")
}

func writeHTMLStatus(w http.ResponseWriter, code int, out []byte) {
	w.Header().Add("Vary", "Accept-Language")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(code)
	_, _ = w.Write(out)
}

func (p *Plugin) structuredData(d pageData, st settings, abs func(string) string) template.HTML {
	switch {
	case d.IsHome:
		ld := map[string]any{"@context": "https://schema.org", "@type": "WebSite", "name": d.SiteTitle,
			"url": abs("/"), "inLanguage": st.ContentLang}
		if d.SiteDescription != "" {
			ld["description"] = d.SiteDescription
		}
		return ldScript(ld)
	case d.Rubric != nil:
		ld := map[string]any{"@context": "https://schema.org", "@type": "CollectionPage", "name": d.Rubric.Name,
			"url": abs(d.Path), "inLanguage": st.ContentLang}
		return ldScript(ld)
	case d.Item != nil:
		it := d.Item
		ld := map[string]any{"@context": "https://schema.org", "@type": "WebPage", "name": it.Title, "url": abs(d.Path),
			"inLanguage": st.ContentLang, "dateModified": isoDate(it.UpdatedAt)}
		if it.Kind == "post" {
			ld["@type"] = "NewsArticle"
			ld["headline"] = it.Title
			ld["mainEntityOfPage"] = abs(d.Path)
			ld["publisher"] = map[string]any{"@type": "Organization", "name": d.SiteTitle}
			if d.ItemRubric != nil {
				ld["articleSection"] = d.ItemRubric.Name
			}
			if d.Byline != "" {
				ld["author"] = map[string]any{"@type": "Person", "name": d.Byline}
			}
			if it.PublishedAt != nil {
				ld["datePublished"] = isoDate(*it.PublishedAt)
			}
			if d.Description != "" {
				ld["description"] = d.Description
			}
			if d.OGImage != "" {
				ld["image"] = []string{abs(d.OGImage)}
			}
		}
		return ldScript(ld)
	}
	return ""
}

func (p *Plugin) notFound(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	st, ui := p.settings(ctx), pickLang(r)
	key := "404:" + ui.Lang + ":" + isoDay(p.now().Unix(), st.location())
	out, err := p.cachedDoc(key, func() ([]byte, error) {
		var recent []listEntry
		rows, err := p.db.QueryContext(ctx,
			`SELECT i.id, i.slug, i.title, i.lead, i.dek, i.cover_media, i.published_at,
			        COALESCE(r.slug, ''), COALESCE(r.name, ''), COALESCE(r.color, '')
			 FROM content_items i
			 LEFT JOIN content_rubrics r ON r.id = i.rubric_id
			 WHERE i.kind = 'post' AND i.status = 'published'
			 ORDER BY i.published_at DESC, i.id DESC LIMIT 5`)
		if err == nil {
			recent, _ = scanListEntries(rows, st.location(), ui.Lang)
			rows.Close()
		}
		return p.buildPageHTML(ctx, st, ui, http.StatusNotFound, tplNotFound, pageData{PageTitle: ui.NotFound, Recent: recent})
	})
	if err != nil {
		p.internalErr(w, "render 404", err)
		return
	}
	writeHTMLStatus(w, http.StatusNotFound, out)
}

func (p *Plugin) nav(ctx context.Context) ([]navItem, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT slug, title FROM content_items WHERE kind = 'page' AND status = 'published' ORDER BY published_at, id LIMIT 20`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []navItem{}
	for rows.Next() {
		var n navItem
		if err := rows.Scan(&n.Slug, &n.Title); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (p *Plugin) publicRubrics(ctx context.Context) ([]rubricRef, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT id, slug, name, color FROM content_rubrics ORDER BY position, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []rubricRef{}
	for rows.Next() {
		var r rubricRef
		if err := rows.Scan(&r.ID, &r.Slug, &r.Name, &r.Color); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func parsePageNum(r *http.Request) (int, bool) {
	q := r.URL.Query().Get("page")
	if q == "" {
		return 1, true
	}
	v, err := strconv.Atoi(q)
	if err != nil || v < 1 || v > 10_000 {
		return 0, false
	}
	return v, true
}

func (p *Plugin) handleIndex(w http.ResponseWriter, r *http.Request) {
	pg, ok := parsePageNum(r)
	if !ok {
		p.notFound(w, r)
		return
	}
	ctx := r.Context()
	st, ui := p.settings(ctx), pickLang(r)
	loc := st.location()

	if pg == 1 {
		key := "index:" + ui.Lang + ":" + isoDay(p.now().Unix(), loc)
		out, err := p.cachedDoc(key, func() ([]byte, error) {
			d, err := p.buildFrontPageData(ctx, st, ui, loc)
			if err != nil {
				return nil, err
			}
			return p.buildPageHTML(ctx, st, ui, http.StatusOK, tplIndex, d)
		})
		if err != nil {
			p.internalErr(w, "render front page", err)
			return
		}
		w.Header().Add("Vary", "Accept-Language")
		serveBytes(w, r, "text/html; charset=utf-8", out, "")
		return
	}

	rows, err := p.db.QueryContext(ctx,
		`SELECT i.id, i.slug, i.title, i.lead, i.dek, i.cover_media, i.published_at,
		        COALESCE(r.slug, ''), COALESCE(r.name, ''), COALESCE(r.color, '')
		 FROM content_items i
		 LEFT JOIN content_rubrics r ON r.id = i.rubric_id
		 WHERE i.kind = 'post' AND i.status = 'published'
		 ORDER BY i.published_at DESC, i.id DESC LIMIT ? OFFSET ?`, pageSize+1, (pg-1)*pageSize)
	if err != nil {
		p.internalErr(w, "list posts", err)
		return
	}
	posts, err := scanListEntries(rows, loc, ui.Lang)
	rows.Close()
	if err != nil {
		p.internalErr(w, "scan posts", err)
		return
	}
	if len(posts) == 0 {
		p.notFound(w, r) // an empty page past the end is a 404, not a thin duplicate
		return
	}

	d := pageData{
		IsHome:    true,
		OGType:    "website",
		Path:      "/?page=" + strconv.Itoa(pg),
		PageTitle: ui.PageN + " " + strconv.Itoa(pg),
		PageNum:   pg,
	}
	if len(posts) > pageSize {
		posts, d.Older = posts[:pageSize], "/?page="+strconv.Itoa(pg+1)
	}
	if pg == 2 {
		d.Newer = "/"
	} else {
		d.Newer = "/?page=" + strconv.Itoa(pg-1)
	}
	p.attachCovers(ctx, posts)
	d.Posts = posts
	p.render(w, r, http.StatusOK, tplIndex, d)
}

func (p *Plugin) buildFrontPageData(ctx context.Context, st settings, ui *tr, loc *time.Location) (pageData, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT i.id, i.slug, i.title, i.lead, i.dek, i.cover_media, i.published_at,
		        COALESCE(r.slug, ''), COALESCE(r.name, ''), COALESCE(r.color, '')
		 FROM content_items i
		 LEFT JOIN content_rubrics r ON r.id = i.rubric_id
		 WHERE i.kind = 'post' AND i.status = 'published'
		 ORDER BY i.published_at DESC, i.id DESC LIMIT ?`, pageSize+1)
	if err != nil {
		return pageData{}, err
	}
	posts, err := scanListEntries(rows, loc, ui.Lang)
	rows.Close()
	if err != nil {
		return pageData{}, err
	}

	d := pageData{IsHome: true, OGType: "website", Path: "/", PageNum: 1}
	if len(posts) > pageSize {
		posts, d.Older = posts[:pageSize], "/?page=2"
	}

	// Lead story (placement = 1, or newest published post as fallback).
	lRows, err := p.db.QueryContext(ctx,
		`SELECT i.id, i.slug, i.title, i.lead, i.dek, i.cover_media, i.published_at,
		        COALESCE(r.slug, ''), COALESCE(r.name, ''), COALESCE(r.color, '')
		 FROM content_items i
		 LEFT JOIN content_rubrics r ON r.id = i.rubric_id
		 WHERE i.kind = 'post' AND i.status = 'published' AND i.placement = 1
		 ORDER BY i.published_at DESC, i.id DESC LIMIT 1`)
	if err != nil {
		return pageData{}, err
	}
	leads, err := scanListEntries(lRows, loc, ui.Lang)
	lRows.Close()
	if err != nil {
		return pageData{}, err
	}
	if len(leads) > 0 {
		d.Lead = &leads[0]
	} else if len(posts) > 0 {
		lead := posts[0]
		d.Lead = &lead
	}
	var leadID int64
	if d.Lead != nil {
		leadID = d.Lead.ID
		if d.Lead.CoverMedia != "" {
			d.Lead.CoverHTML = p.coverHTML(ctx, d.Lead.CoverMedia, d.Lead.Title, true)
			d.OGImage = ogVariant(d.Lead.CoverHTML, "/media/"+d.Lead.CoverMedia)
		}
	}

	// Important stories (placement = 2, up to 4 excluding the lead).
	iRows, err := p.db.QueryContext(ctx,
		`SELECT i.id, i.slug, i.title, i.lead, i.dek, i.cover_media, i.published_at,
		        COALESCE(r.slug, ''), COALESCE(r.name, ''), COALESCE(r.color, '')
		 FROM content_items i
		 LEFT JOIN content_rubrics r ON r.id = i.rubric_id
		 WHERE i.kind = 'post' AND i.status = 'published' AND i.placement = 2 AND i.id <> ?
		 ORDER BY i.published_at DESC, i.id DESC LIMIT 4`, leadID)
	if err != nil {
		return pageData{}, err
	}
	imp, err := scanListEntries(iRows, loc, ui.Lang)
	iRows.Close()
	if err != nil {
		return pageData{}, err
	}
	d.Important = imp

	// Per-rubric blocks (up to 3 newest published posts per non-empty rubric).
	rubrics, err := p.publicRubrics(ctx)
	if err != nil {
		return pageData{}, err
	}
	d.Rubrics = rubrics
	if len(rubrics) > 0 {
		rubByID := make(map[int64]rubricRef, len(rubrics))
		for _, rub := range rubrics {
			rubByID[rub.ID] = rub
		}
		rRows, err := p.db.QueryContext(ctx,
			`SELECT id, slug, title, lead, dek, cover_media, published_at, rubric_id
			 FROM (
			   SELECT id, slug, title, lead, dek, cover_media, published_at, rubric_id,
			          ROW_NUMBER() OVER (PARTITION BY rubric_id ORDER BY published_at DESC, id DESC) AS rn
			   FROM content_items
			   WHERE kind = 'post' AND status = 'published' AND rubric_id IS NOT NULL AND id <> ?
			 ) WHERE rn <= 3
			 ORDER BY rubric_id, rn`, leadID)
		if err != nil {
			return pageData{}, err
		}
		grouped := map[int64][]listEntry{}
		for rRows.Next() {
			var id, pub, rid int64
			var slug, title, lead, dek, cover string
			if err := rRows.Scan(&id, &slug, &title, &lead, &dek, &cover, &pub, &rid); err != nil {
				rRows.Close()
				return pageData{}, err
			}
			rub := rubByID[rid]
			e := makeListEntry(id, slug, title, lead, dek, cover, pub, rub.Slug, rub.Name, rub.Color, loc, ui.Lang)
			if e.CoverMedia != "" {
				e.CoverHTML = p.coverHTML(ctx, e.CoverMedia, e.Title, false)
			}
			grouped[rid] = append(grouped[rid], e)
		}
		if err := rRows.Err(); err != nil {
			rRows.Close()
			return pageData{}, err
		}
		rRows.Close()
		for _, rub := range rubrics {
			if list := grouped[rub.ID]; len(list) > 0 {
				d.RubricBlocks = append(d.RubricBlocks, rubricBlock{Rubric: rub, Posts: list})
			}
		}
	}

	p.attachCovers(ctx, posts)
	d.Posts = posts
	return d, nil
}

func (p *Plugin) buildRubricPageData(ctx context.Context, st settings, ui *tr, rub rubricRef, pg int) (pageData, bool, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT i.id, i.slug, i.title, i.lead, i.dek, i.cover_media, i.published_at,
		        r.slug, r.name, r.color
		 FROM content_items i
		 JOIN content_rubrics r ON r.id = i.rubric_id
		 WHERE i.rubric_id = ? AND i.kind = 'post' AND i.status = 'published'
		 ORDER BY i.published_at DESC, i.id DESC LIMIT ? OFFSET ?`, rub.ID, pageSize+1, (pg-1)*pageSize)
	if err != nil {
		return pageData{}, false, err
	}
	posts, err := scanListEntries(rows, st.location(), ui.Lang)
	rows.Close()
	if err != nil {
		return pageData{}, false, err
	}
	if pg > 1 && len(posts) == 0 {
		return pageData{}, false, nil
	}
	d := pageData{
		PageTitle:     rub.Name,
		Path:          "/rubric/" + rub.Slug,
		OGType:        "website",
		PageNum:       pg,
		Rubric:        &rub,
		CurrentRubric: rub.Slug,
	}
	if pg > 1 {
		d.Path = "/rubric/" + rub.Slug + "?page=" + strconv.Itoa(pg)
		d.PageTitle = rub.Name + " — " + ui.PageN + " " + strconv.Itoa(pg)
	}
	if st.BaseURL != "" {
		d.RubricFeedURL = "/rubric/" + rub.Slug + "/feed.xml"
	}
	if len(posts) > pageSize {
		posts, d.Older = posts[:pageSize], "/rubric/"+rub.Slug+"?page="+strconv.Itoa(pg+1)
	}
	if pg == 2 {
		d.Newer = "/rubric/" + rub.Slug
	} else if pg > 2 {
		d.Newer = "/rubric/" + rub.Slug + "?page=" + strconv.Itoa(pg-1)
	}
	p.attachCovers(ctx, posts)
	d.Posts = posts
	return d, true, nil
}

func (p *Plugin) handleRubric(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if !slugRe.MatchString(slug) || len(slug) > maxRubricSlug {
		p.notFound(w, r)
		return
	}
	pg, ok := parsePageNum(r)
	if !ok {
		p.notFound(w, r)
		return
	}
	ctx := r.Context()
	var rub rubricRef
	err := p.db.QueryRowContext(ctx, `SELECT id, slug, name, color FROM content_rubrics WHERE slug = ?`, slug).
		Scan(&rub.ID, &rub.Slug, &rub.Name, &rub.Color)
	if errors.Is(err, sql.ErrNoRows) {
		p.notFound(w, r)
		return
	}
	if err != nil {
		p.internalErr(w, "load rubric", err)
		return
	}
	st, ui := p.settings(ctx), pickLang(r)

	if pg == 1 {
		key := "rubric:" + rub.Slug + ":" + ui.Lang + ":" + isoDay(p.now().Unix(), st.location())
		out, err := p.cachedDoc(key, func() ([]byte, error) {
			d, _, err := p.buildRubricPageData(ctx, st, ui, rub, 1)
			if err != nil {
				return nil, err
			}
			return p.buildPageHTML(ctx, st, ui, http.StatusOK, tplRubric, d)
		})
		if err != nil {
			p.internalErr(w, "render rubric page", err)
			return
		}
		w.Header().Add("Vary", "Accept-Language")
		serveBytes(w, r, "text/html; charset=utf-8", out, "")
		return
	}

	d, found, err := p.buildRubricPageData(ctx, st, ui, rub, pg)
	if err != nil {
		p.internalErr(w, "list rubric posts", err)
		return
	}
	if !found {
		p.notFound(w, r)
		return
	}
	p.render(w, r, http.StatusOK, tplRubric, d)
}

func (p *Plugin) showPublished(w http.ResponseWriter, r *http.Request, kind, slug string) {
	ctx := r.Context()
	st, ui := p.settings(ctx), pickLang(r)
	loc := st.location()
	v := p.version.Load()
	key := kind + ":" + slug + ":" + ui.Lang + ":" + isoDay(p.now().Unix(), loc)

	if cp, ok := p.pages.get(v, key); ok {
		hit := true
		if cp.byline != "" {
			taken, err := p.acc.NameTaken(ctx, cp.byline)
			hit = err == nil && !taken
		}
		if hit {
			w.Header().Add("Vary", "Accept-Language")
			serveBytes(w, r, "text/html; charset=utf-8", cp.html, "")
			return
		}
	}

	var lead, og string
	it, err := scanItem(p.db.QueryRowContext(ctx,
		`SELECT `+itemCols+`, lead, og_image FROM content_items WHERE kind = ? AND slug = ? AND status = 'published'`, kind, slug), &lead, &og)
	if errors.Is(err, sql.ErrNoRows) {
		p.notFound(w, r)
		return
	}
	if err != nil {
		p.internalErr(w, "load item", err)
		return
	}
	body := p.finalHTML(ctx, it.BodyHTML)
	path, ogType := "/"+it.Slug, "website"
	desc := excerpt(lead, 160)
	var itemRubric *rubricRef
	var coverHTML template.HTML
	var readMin int
	var related []listEntry

	if kind == "post" {
		path, ogType = "/posts/"+it.Slug, "article"
		if strings.TrimSpace(it.Dek) != "" {
			desc = strings.TrimSpace(it.Dek)
		}
		if it.CoverMedia != "" && coverRe.MatchString(it.CoverMedia) {
			alt := it.CoverCaption
			if alt == "" {
				alt = it.Title
			}
			coverHTML = p.coverHTML(ctx, it.CoverMedia, alt, true)
			og = ogVariant(coverHTML, "/media/"+it.CoverMedia)
		}
		readMin = readingMinutes(body)
		if it.RubricID != nil {
			var rub rubricRef
			err := p.db.QueryRowContext(ctx, `SELECT id, slug, name, color FROM content_rubrics WHERE id = ?`, *it.RubricID).
				Scan(&rub.ID, &rub.Slug, &rub.Name, &rub.Color)
			if err == nil {
				itemRubric = &rub
				rRows, err := p.db.QueryContext(ctx,
					`SELECT i.id, i.slug, i.title, i.lead, i.dek, i.cover_media, i.published_at,
					        r.slug, r.name, r.color
					 FROM content_items i
					 JOIN content_rubrics r ON r.id = i.rubric_id
					 WHERE i.rubric_id = ? AND i.kind = 'post' AND i.status = 'published' AND i.id <> ?
					 ORDER BY i.published_at DESC, i.id DESC LIMIT 3`, rub.ID, it.ID)
				if err == nil {
					related, _ = scanListEntries(rRows, loc, ui.Lang)
					rRows.Close()
					p.attachCovers(ctx, related)
				}
			}
		}
	}

	var pubISO, pubText string
	if it.PublishedAt != nil {
		pubISO = isoDay(*it.PublishedAt, loc)
		pubText = fmtDate(*it.PublishedAt, loc, ui.Lang)
	}
	var curRubric string
	if itemRubric != nil {
		curRubric = itemRubric.Slug
	}
	byline, bylineOK := p.publicBylineChecked(ctx, &it)
	d := pageData{
		PageTitle: it.Title, Description: desc, Path: path, OGType: ogType, OGImage: og,
		Item: &it, ItemRubric: itemRubric, CurrentRubric: curRubric, CoverHTML: coverHTML,
		Byline: byline, Body: template.HTML(body), ReadMin: readMin,
		PublishedISO: pubISO, PublishedText: pubText, Related: related,
	}
	out, err := p.buildPageHTML(ctx, st, ui, http.StatusOK, tplSingle, d)
	if err != nil {
		p.internalErr(w, "render page", err)
		return
	}
	if bylineOK {
		p.pages.set(v, key, cachedPage{byline: byline, html: out})
	}
	w.Header().Add("Vary", "Accept-Language")
	serveBytes(w, r, "text/html; charset=utf-8", out, "")
}

func (p *Plugin) handlePost(w http.ResponseWriter, r *http.Request) {
	p.showPublished(w, r, "post", r.PathValue("slug"))
}

func (p *Plugin) handlePage(w http.ResponseWriter, r *http.Request) {
	p.showPublished(w, r, "page", r.PathValue("slug"))
}
