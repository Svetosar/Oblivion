// SPDX-License-Identifier: AGPL-3.0-or-later

package content

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"html"
	"html/template"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/microcosm-cc/bluemonday"
)

var (
	stripTags = bluemonday.StrictPolicy()
	spaceRe   = regexp.MustCompile(`\s+`)
	firstImg  = regexp.MustCompile(`<img[^>]*\ssrc="(/media/[0-9a-f]{32}\.(?:jpg|png|gif|webp))"`)
)

// leadMax bounds the stored plain-text lead; every excerpt is cut from it.
const leadMax = 600

var paragraphRe = regexp.MustCompile(`(?s)<p>(.*?)</p>`)

// blockEnd matches the end of block-level elements; a space goes there so the
// text of neighbouring items does not run together once the tags are gone.
var blockEnd = regexp.MustCompile(`(?i)</(?:p|h[1-6]|li|blockquote|pre|td|th|tr|div)>|<br\s*/?>`)

func plainText(htmlIn string) string {
	t := html.UnescapeString(stripTags.Sanitize(blockEnd.ReplaceAllString(htmlIn, "$0 ")))
	return strings.TrimSpace(spaceRe.ReplaceAllString(t, " "))
}

// leadText returns the plain text of the first paragraphs of sanitized HTML (at
// most leadMax characters). Headings and list items are skipped when there is
// prose, so a description never reads "Heading item item item". Without any
// paragraph the whole text is used.
func leadText(htmlIn string) string {
	var parts []string
	n := 0
	for _, m := range paragraphRe.FindAllStringSubmatch(htmlIn, -1) {
		if t := plainText(m[1]); t != "" {
			parts = append(parts, t)
			if n += utf8.RuneCountInString(t) + 1; n >= leadMax {
				break
			}
		}
	}
	t := strings.Join(parts, " ")
	if t == "" {
		t = plainText(htmlIn)
	}
	if utf8.RuneCountInString(t) > leadMax {
		t = string([]rune(t)[:leadMax])
	}
	return t
}

// derive computes what is stored next to the body at save time.
func derive(bodyHTML string) (lead, og string) { return leadText(bodyHTML), ogImage(bodyHTML) }

// excerpt cuts plain text (see leadText) to at most max characters at a word
// boundary: used for meta description and feed summaries.
func excerpt(t string, max int) string {
	if utf8.RuneCountInString(t) <= max {
		return t
	}
	r := []rune(t)[:max]
	if i := strings.LastIndex(string(r), " "); i > max/2 {
		return strings.TrimRight(string(r)[:i], " ,.;:-—") + "…"
	}
	return string(r) + "…"
}

// ogImage returns the path of the first uploaded image used in the post, or "".
func ogImage(htmlIn string) string {
	if m := firstImg.FindStringSubmatch(htmlIn); m != nil {
		return m[1]
	}
	return ""
}

// head is everything the theme puts into <head> besides the stylesheet.
type head struct {
	Title, Description, Canonical, RSS string
	RubricRSS, RubricRSSTitle          string
	OG                                 *openGraph
	JSONLD                             template.HTML // a complete <script type="application/ld+json"> element
}

type openGraph struct {
	Type, Title, Description, URL, Image, SiteName, Locale string
}

// ldScript renders structured data. json.Marshal escapes <, > and & as \u00XX,
// so the payload cannot close the script element.
func ldScript(v any) template.HTML {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return template.HTML(`<script type="application/ld+json">` + string(b) + `</script>`)
}

func isoDate(ts int64) string { return time.Unix(ts, 0).UTC().Format(time.RFC3339) }

// ---- robots / sitemap / feed ----------------------------------------------

func (p *Plugin) handleRobots(w http.ResponseWriter, r *http.Request) {
	st := p.settings(r.Context())
	var b strings.Builder
	b.WriteString("User-agent: *\nAllow: /\nDisallow: /api/\n")
	if st.BaseURL != "" {
		b.WriteString("\nSitemap: " + st.BaseURL + "/sitemap.xml\n")
	}
	serveBytes(w, r, "text/plain; charset=utf-8", []byte(b.String()), "")
}

type urlEntry struct {
	Loc     string `xml:"loc"`
	LastMod string `xml:"lastmod,omitempty"`
}

type urlSet struct {
	XMLName xml.Name   `xml:"http://www.sitemaps.org/schemas/sitemap/0.9 urlset"`
	URLs    []urlEntry `xml:"url"`
}

func (p *Plugin) handleSitemap(w http.ResponseWriter, r *http.Request) {
	st := p.settings(r.Context())
	if st.BaseURL == "" {
		p.notFound(w, r)
		return
	}
	out, err := p.cachedDoc("sitemap", func() ([]byte, error) {
		rows, err := p.db.QueryContext(r.Context(),
			`SELECT kind, slug, updated_at FROM content_items WHERE status = 'published' ORDER BY id LIMIT 50000`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		set := urlSet{URLs: []urlEntry{{Loc: st.BaseURL + "/"}}}
		for rows.Next() {
			var kind, slug string
			var upd int64
			if err := rows.Scan(&kind, &slug, &upd); err != nil {
				return nil, err
			}
			path := "/" + slug
			if kind == "post" {
				path = "/posts/" + slug
			}
			set.URLs = append(set.URLs, urlEntry{Loc: st.BaseURL + path, LastMod: time.Unix(upd, 0).UTC().Format("2006-01-02")})
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		rRows, err := p.db.QueryContext(r.Context(),
			`SELECT slug FROM content_rubrics
			 WHERE EXISTS (SELECT 1 FROM content_items WHERE rubric_id = content_rubrics.id AND status = 'published' AND kind = 'post')
			 ORDER BY position, id`)
		if err != nil {
			return nil, err
		}
		defer rRows.Close()
		for rRows.Next() {
			var slug string
			if err := rRows.Scan(&slug); err != nil {
				return nil, err
			}
			set.URLs = append(set.URLs, urlEntry{Loc: st.BaseURL + "/rubric/" + slug})
		}
		if err := rRows.Err(); err != nil {
			return nil, err
		}
		out, err := xml.MarshalIndent(set, "", "  ")
		return append([]byte(xml.Header), out...), err
	})
	if err != nil {
		p.internalErr(w, "sitemap", err)
		return
	}
	serveBytes(w, r, "application/xml; charset=utf-8", out, "")
}

type rssItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	GUID        string `xml:"guid"`
	PubDate     string `xml:"pubDate"`
	Description string `xml:"description"`
	Content     string `xml:"http://purl.org/rss/1.0/modules/content/ encoded"`
}

type rssChannel struct {
	Title         string    `xml:"title"`
	Link          string    `xml:"link"`
	Description   string    `xml:"description"`
	Language      string    `xml:"language"`
	LastBuildDate string    `xml:"lastBuildDate,omitempty"`
	AtomLink      atomLink  `xml:"http://www.w3.org/2005/Atom link"`
	Items         []rssItem `xml:"item"`
}

type atomLink struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr"`
	Type string `xml:"type,attr"`
}

type rssDoc struct {
	XMLName xml.Name   `xml:"rss"`
	Version string     `xml:"version,attr"`
	Channel rssChannel `xml:"channel"`
}

// absolutize makes root-relative links in sanitized HTML absolute: feed readers
// have no base URL to resolve them against.
func absolutize(h, base string) string {
	return strings.NewReplacer(`src="/`, `src="`+base+`/`, `href="/`, `href="`+base+`/`).Replace(h)
}

func (p *Plugin) handleFeed(w http.ResponseWriter, r *http.Request) {
	st := p.settings(r.Context())
	if st.BaseURL == "" {
		p.notFound(w, r)
		return
	}
	ui := langRU
	if st.ContentLang == "en" {
		ui = langEN
	}
	title := st.SiteTitle
	if title == "" {
		title = ui.DefaultTitle
	}
	desc := st.SiteDescription
	if desc == "" {
		desc = title
	}
	out, err := p.cachedDoc("feed", func() ([]byte, error) {
		return p.buildFeed(r.Context(), st, title, st.BaseURL+"/", st.BaseURL+"/feed.xml", desc,
			`kind = 'post' AND status = 'published'`)
	})
	if err != nil {
		p.internalErr(w, "feed", err)
		return
	}
	serveBytes(w, r, "application/rss+xml; charset=utf-8", out, "")
}

func (p *Plugin) handleRubricFeed(w http.ResponseWriter, r *http.Request) {
	st := p.settings(r.Context())
	if st.BaseURL == "" {
		p.notFound(w, r)
		return
	}
	slug := r.PathValue("slug")
	if !slugRe.MatchString(slug) || len(slug) > maxRubricSlug {
		p.notFound(w, r)
		return
	}
	var rubID int64
	var rubName string
	err := p.db.QueryRowContext(r.Context(), `SELECT id, name FROM content_rubrics WHERE slug = ?`, slug).Scan(&rubID, &rubName)
	if errors.Is(err, sql.ErrNoRows) {
		p.notFound(w, r)
		return
	}
	if err != nil {
		p.internalErr(w, "load rubric feed", err)
		return
	}
	ui := langRU
	if st.ContentLang == "en" {
		ui = langEN
	}
	siteTitle := st.SiteTitle
	if siteTitle == "" {
		siteTitle = ui.DefaultTitle
	}
	title := rubName + " — " + siteTitle
	link := st.BaseURL + "/rubric/" + slug
	self := link + "/feed.xml"
	out, err := p.cachedDoc("feed:rubric:"+slug, func() ([]byte, error) {
		return p.buildFeed(r.Context(), st, title, link, self, title,
			`kind = 'post' AND status = 'published' AND rubric_id = ?`, rubID)
	})
	if err != nil {
		p.internalErr(w, "rubric feed", err)
		return
	}
	serveBytes(w, r, "application/rss+xml; charset=utf-8", out, "")
}

func (p *Plugin) buildFeed(ctx context.Context, st settings, title, link, selfURL, desc, whereSQL string, args ...any) ([]byte, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT slug, title, body_html, lead, dek, cover_media, published_at FROM content_items WHERE `+whereSQL+`
		 ORDER BY published_at DESC, id DESC LIMIT 20`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ch := rssChannel{Title: title, Link: link, Description: desc, Language: st.ContentLang,
		AtomLink: atomLink{Href: selfURL, Rel: "self", Type: "application/rss+xml"}}
	var newest int64
	for rows.Next() {
		var slug, t, body, lead, dek, cover string
		var pub int64
		if err := rows.Scan(&slug, &t, &body, &lead, &dek, &cover, &pub); err != nil {
			return nil, err
		}
		body = p.finalHTML(ctx, body)
		if cover != "" && coverRe.MatchString(cover) {
			body = `<figure><img src="/media/` + cover + `" alt="` + html.EscapeString(t) + `"></figure>` + body
		}
		itemDesc := strings.TrimSpace(dek)
		if itemDesc == "" {
			itemDesc = excerpt(lead, 300)
		}
		itemLink := st.BaseURL + "/posts/" + slug
		ch.Items = append(ch.Items, rssItem{Title: t, Link: itemLink, GUID: itemLink, PubDate: time.Unix(pub, 0).UTC().Format(time.RFC1123Z),
			Description: itemDesc, Content: absolutize(body, st.BaseURL)})
		newest = max(newest, pub)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if newest > 0 {
		ch.LastBuildDate = time.Unix(newest, 0).UTC().Format(time.RFC1123Z)
	}
	out, err := xml.MarshalIndent(rssDoc{Version: "2.0", Channel: ch}, "", "  ")
	return append([]byte(xml.Header), out...), err
}

// docCache keeps rendered sitemap/feed/front-page documents. Any write to content
// or settings bumps Plugin.version, which invalidates everything at once.
const maxCachedDocs = 128

type inflightKey struct {
	ver int64
	key string
}

type inflightCall struct {
	done chan struct{}
	b    []byte
	err  error
}

type docCache struct {
	mu       sync.Mutex
	ver      int64
	m        map[string][]byte
	inflight map[inflightKey]*inflightCall
}

func (p *Plugin) cachedDoc(key string, build func() ([]byte, error)) ([]byte, error) {
	v := p.version.Load() // read before building: a write during the build leaves the entry stale
	fk := inflightKey{ver: v, key: key}

	p.docs.mu.Lock()
	if b, ok := p.docs.m[key]; ok && p.docs.ver == v {
		p.docs.mu.Unlock()
		return b, nil
	}
	if call, ok := p.docs.inflight[fk]; ok {
		p.docs.mu.Unlock()
		<-call.done
		return call.b, call.err
	}
	if p.docs.inflight == nil {
		p.docs.inflight = map[inflightKey]*inflightCall{}
	}
	call := &inflightCall{done: make(chan struct{})}
	p.docs.inflight[fk] = call
	p.docs.mu.Unlock()

	call.b, call.err = build()

	p.docs.mu.Lock()
	delete(p.docs.inflight, fk)
	if call.err == nil && v >= p.docs.ver {
		if v > p.docs.ver || p.docs.m == nil || len(p.docs.m) >= maxCachedDocs {
			p.docs.ver, p.docs.m = v, map[string][]byte{}
		}
		p.docs.m[key] = call.b
	}
	p.docs.mu.Unlock()
	close(call.done)
	return call.b, call.err
}

type cachedPage struct {
	byline string
	html   []byte
}

type pageCache struct {
	mu  sync.Mutex
	ver int64
	m   map[string]cachedPage
}

func (c *pageCache) get(ver int64, key string) (cachedPage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ver != ver || c.m == nil {
		return cachedPage{}, false
	}
	cp, ok := c.m[key]
	return cp, ok
}

func (c *pageCache) set(ver int64, key string, cp cachedPage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ver < c.ver {
		return
	}
	if ver > c.ver || c.m == nil || len(c.m) >= maxCachedDocs {
		c.ver, c.m = ver, map[string]cachedPage{}
	}
	c.m[key] = cp
}

// ---- conditional responses --------------------------------------------------

// serveBytes writes body with a content-derived ETag and answers 304 when the
// client already has it. Pages stay revalidated ("no-cache"): cheap, always fresh.
func serveBytes(w http.ResponseWriter, r *http.Request, ctype string, body []byte, vary string) {
	sum := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(sum[:12]) + `"`
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("ETag", etag)
	h.Set("Cache-Control", "no-cache")
	if vary != "" {
		h.Add("Vary", vary)
	}
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write(body)
}

func etagMatches(header, etag string) bool {
	for _, t := range strings.Split(header, ",") {
		t = strings.TrimPrefix(strings.TrimSpace(t), "W/")
		if t == "*" || t == etag {
			return true
		}
	}
	return false
}

// finalHTML lets other plugins post-process rendered article HTML (for example
// the media plugin adds image dimensions). It is a filter, not a dependency:
// without listeners the HTML passes through unchanged.
//
// Whatever the filters return is untrusted: a buggy or hostile filter must not
// be able to inject script. A changed result is therefore sanitized again with
// the article policy plus the few image attributes filters legitimately add.
// An unchanged result was sanitized when saved and is not processed twice.
func (p *Plugin) finalHTML(ctx context.Context, h string) string {
	v, err := p.h.ApplyFilters(ctx, "content.html", h)
	s, ok := v.(string)
	if err != nil || !ok {
		return h
	}
	if s == h {
		return s
	}
	return filteredPolicy.Sanitize(s)
}
