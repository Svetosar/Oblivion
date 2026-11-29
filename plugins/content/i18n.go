// SPDX-License-Identifier: AGPL-3.0-or-later

package content

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// tr holds the UI strings of the public theme. Posts are never translated:
// only the chrome around them follows the visitor's browser language.
type tr struct {
	Lang, Locale  string
	DefaultTitle  string
	Newer, Older  string
	Latest        string // heading of the list under the lead story
	Important     string
	MainBadge     string
	AllInRubric   string
	MoreInRubric  string
	RecentPosts   string
	MinRead       string
	PoweredBy     string
	RubricFeed    string
	RubricsLabel  string
	PagesLabel    string
	NothingYet    string
	PageN         string // "Page 2"
	NotFound      string
	NotFoundText  string
	BackHome      string
	By            string
	Feed          string
	SkipToContent string
}

var (
	langRU = &tr{Lang: "ru", Locale: "ru_RU", DefaultTitle: "Мой сайт", Newer: "← Новее", Older: "Старше →", Latest: "Все новости",
		Important: "Важное", MainBadge: "Главное", AllInRubric: "Все материалы", MoreInRubric: "Ещё в рубрике",
		RecentPosts: "Свежие публикации", MinRead: "мин чтения", PoweredBy: "Сделано на", RubricFeed: "RSS рубрики",
		RubricsLabel: "Рубрики", PagesLabel: "Страницы",
		NothingYet: "Пока ничего не опубликовано.", PageN: "Страница", NotFound: "Страница не найдена",
		NotFoundText: "Такой страницы нет. Возможно, она удалена или адрес введён с ошибкой.",
		BackHome:     "На главную", By: "Автор", Feed: "RSS-лента", SkipToContent: "К содержимому"}
	langEN = &tr{Lang: "en", Locale: "en_US", DefaultTitle: "My site", Newer: "← Newer", Older: "Older →", Latest: "More stories",
		Important: "Important", MainBadge: "Lead", AllInRubric: "All stories", MoreInRubric: "More in this section",
		RecentPosts: "Recent stories", MinRead: "min read", PoweredBy: "Powered by", RubricFeed: "Section RSS",
		RubricsLabel: "Sections", PagesLabel: "Pages",
		NothingYet: "Nothing has been published yet.", PageN: "Page", NotFound: "Page not found",
		NotFoundText: "There is no such page. It may have been removed, or the address is mistyped.",
		BackHome:     "Back to the front page", By: "By", Feed: "RSS feed", SkipToContent: "Skip to content"}
)

var (
	ruMonthsGen = [13]string{
		"", "января", "февраля", "марта", "апреля", "мая", "июня",
		"июля", "августа", "сентября", "октября", "ноября", "декабря",
	}
	enMonths = [13]string{
		"", "January", "February", "March", "April", "May", "June",
		"July", "August", "September", "October", "November", "December",
	}
	ruWeekdays = [7]string{
		"Воскресенье", "Понедельник", "Вторник", "Среда", "Четверг", "Пятница", "Суббота",
	}
	enWeekdays = [7]string{
		"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday",
	}
)

func isoDay(ts int64, loc *time.Location) string {
	return time.Unix(ts, 0).In(loc).Format("2006-01-02")
}

func fmtDate(ts int64, loc *time.Location, lang string) string {
	t := time.Unix(ts, 0).In(loc)
	if lang == "en" {
		return fmt.Sprintf("%s %d, %d", enMonths[t.Month()], t.Day(), t.Year())
	}
	return fmt.Sprintf("%d %s %d", t.Day(), ruMonthsGen[t.Month()], t.Year())
}

func fmtMastheadDate(now time.Time, loc *time.Location, lang string) string {
	t := now.In(loc)
	if lang == "en" {
		return fmt.Sprintf("%s, %s %d, %d", enWeekdays[t.Weekday()], enMonths[t.Month()], t.Day(), t.Year())
	}
	return fmt.Sprintf("%s, %d %s %d", ruWeekdays[t.Weekday()], t.Day(), ruMonthsGen[t.Month()], t.Year())
}

// pickLang chooses the UI language from Accept-Language: the supported language
// with the highest q wins; Russian is the default.
func pickLang(r *http.Request) *tr {
	type cand struct {
		lang string
		q    float64
		pos  int
	}
	var cands []cand
	for i, part := range strings.Split(r.Header.Get("Accept-Language"), ",") {
		tag, q := part, 1.0
		if semi := strings.IndexByte(part, ';'); semi >= 0 {
			tag = part[:semi]
			if v := strings.TrimSpace(part[semi+1:]); strings.HasPrefix(v, "q=") {
				if f, err := strconv.ParseFloat(v[2:], 64); err == nil {
					q = f
				}
			}
		}
		primary, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(tag)), "-")
		if (primary == "ru" || primary == "en") && q > 0 {
			cands = append(cands, cand{primary, q, i})
		}
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].q > cands[j].q })
	if len(cands) > 0 && cands[0].lang == "en" {
		return langEN
	}
	return langRU
}
