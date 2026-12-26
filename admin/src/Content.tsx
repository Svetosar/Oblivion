import { useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import { ApiError, PLACEMENT_RU, altText, api, can, errMsg, fmtDate, mergeById, type Item, type MediaItem, type Me, type Rubric } from "./api";
import { dropUnsaved, go, useUnsavedGuard } from "./hooks";
import { Icon } from "./icons";
import { useConfirm, useToast } from "./ui";

const LIST_PAGE = 50;

export function ContentList({ me, query }: { me: Me; query: string }) {
  const kind = new URLSearchParams(query).get("kind") === "page" ? "page" : "post";
  const [items, setItems] = useState<Item[] | null>(null);
  const [rubrics, setRubrics] = useState<Rubric[]>([]);
  const [more, setMore] = useState(false);
  const [err, setErr] = useState("");
  const generation = useRef(0);
  const loadingMore = useRef(false);
  const [moreBusy, setMoreBusy] = useState(false);

  const [statusFilter, setStatusFilter] = useState("");
  const [rubricFilter, setRubricFilter] = useState("");
  const [searchInput, setSearchInput] = useState("");
  const [searchQuery, setSearchQuery] = useState("");

  useEffect(() => {
    const t = setTimeout(() => setSearchQuery(searchInput.trim()), 250);
    return () => clearTimeout(t);
  }, [searchInput]);

  useEffect(() => {
    setStatusFilter("");
    setRubricFilter("");
    setSearchInput("");
    setSearchQuery("");
  }, [kind]);

  useEffect(() => {
    if (kind !== "post") return;
    api<Rubric[]>("GET", "/content/rubrics").then(setRubrics, () => setRubrics([]));
  }, [kind]);

  const rubricMap = useMemo(() => new Map(rubrics.map((r) => [r.id, r])), [rubrics]);

  const buildQS = (offset: number) => {
    const p = new URLSearchParams({ kind, limit: String(LIST_PAGE) });
    if (offset > 0) p.set("offset", String(offset));
    if (kind === "post") {
      if (statusFilter) p.set("status", statusFilter);
      if (rubricFilter) p.set("rubric_id", rubricFilter);
      if (searchQuery) p.set("q", searchQuery);
    }
    return p.toString();
  };

  useEffect(() => {
    const current = ++generation.current;
    loadingMore.current = false;
    setMoreBusy(false);
    setItems(null);
    setMore(false);
    setErr("");
    api<Item[]>("GET", `/content/items?${buildQS(0)}`).then(
      (r) => {
        if (generation.current !== current) return;
        setItems(r);
        setMore(r.length === LIST_PAGE);
      },
      (e) => { if (generation.current === current) setErr(errMsg(e)); },
    );
    return () => { generation.current++; };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [kind, statusFilter, rubricFilter, searchQuery]);

  const showMore = () => {
    if (!items || loadingMore.current) return;
    loadingMore.current = true;
    setMoreBusy(true);
    const current = generation.current;
    api<Item[]>("GET", `/content/items?${buildQS(items.length)}`).then(
      (r) => {
        if (generation.current !== current) return;
        setItems((cur) => mergeById(cur ?? [], r));
        setMore(r.length === LIST_PAGE);
      },
      (e) => { if (generation.current === current) setErr(errMsg(e)); },
    ).finally(() => {
      if (generation.current === current) { loadingMore.current = false; setMoreBusy(false); }
    });
  };

  const hasFilters = kind === "post" && !!(statusFilter || rubricFilter || searchQuery);
  const resetFilters = () => {
    setStatusFilter("");
    setRubricFilter("");
    setSearchInput("");
    setSearchQuery("");
  };

  const canWrite = can(me, "content.write") || can(me, "content.write.own");
  const noun = kind === "post" ? "материал" : "страницу";
  return (
    <>
      <div className="top">
        <h1>{kind === "post" ? "Материалы" : "Страницы"}</h1>
        {canWrite && (
          <a className="button primary" href={`#/content/new?kind=${kind}`}>
            <Icon name="plus" small />
            {kind === "post" ? "Написать материал" : "Создать страницу"}
          </a>
        )}
      </div>
      {kind === "post" && (
        <div className="filter-bar" role="search" aria-label="Фильтр материалов">
          <label className="sr-only" htmlFor="f-status">
            Статус
          </label>
          <select id="f-status" value={statusFilter} onChange={(e) => setStatusFilter(e.target.value)} aria-label="Фильтр по статусу">
            <option value="">Все статусы</option>
            <option value="published">Опубликовано</option>
            <option value="draft">Черновик</option>
          </select>
          <label className="sr-only" htmlFor="f-rubric">
            Рубрика
          </label>
          <select id="f-rubric" value={rubricFilter} onChange={(e) => setRubricFilter(e.target.value)} aria-label="Фильтр по рубрике">
            <option value="">Все рубрики</option>
            <option value="none">Без рубрики</option>
            {rubrics.map((r) => (
              <option key={r.id} value={String(r.id)}>
                {r.name}
              </option>
            ))}
          </select>
          <div className="search-wrap">
            <Icon name="search" small />
            <input
              type="search"
              value={searchInput}
              onChange={(e) => setSearchInput(e.target.value)}
              placeholder="Поиск по заголовку…"
              aria-label="Поиск по заголовку"
              maxLength={100}
            />
            {searchInput && (
              <button
                type="button"
                className="ghost sm ico"
                aria-label="Очистить поиск"
                onClick={() => {
                  setSearchInput("");
                  setSearchQuery("");
                }}
              >
                <Icon name="x" small />
              </button>
            )}
          </div>
        </div>
      )}
      {err && (
        <div className="err-box" role="alert">
          Не удалось загрузить список: {err}
        </div>
      )}
      {items === null && !err && (
        <div className="card" role="status" aria-busy="true" aria-label="Загрузка списка" style={{ display: "flex", flexDirection: "column", gap: 14 }}>
          <div className="skel" style={{ height: 18, width: "60%" }} />
          <div className="skel" style={{ height: 18, width: "75%" }} />
          <div className="skel" style={{ height: 18, width: "50%" }} />
        </div>
      )}
      {items && items.length === 0 && hasFilters && (
        <div className="empty">
          <h2>Ничего не найдено</h2>
          <p>Попробуйте изменить параметры поиска или сбросить фильтры.</p>
          <button type="button" onClick={resetFilters}>
            Сбросить фильтры
          </button>
        </div>
      )}
      {items && items.length === 0 && !hasFilters && (
        <div className="empty">
          <h2>{kind === "post" ? "Здесь появятся ваши материалы" : "Здесь появятся ваши страницы"}</h2>
          <p>Создайте первую {noun === "материал" ? "запись" : "страницу"}: она сохранится как черновик, пока вы её не опубликуете.</p>
          {canWrite && (
            <a className="button primary" href={`#/content/new?kind=${kind}`}>
              <Icon name="plus" small />
              {kind === "post" ? "Написать материал" : "Создать страницу"}
            </a>
          )}
        </div>
      )}
      {items && items.length > 0 && (
        <table className="stack">
          <thead>
            <tr>
              <th>{kind === "post" ? "Материал" : "Страница"}</th>
              {kind === "post" && <th>Рубрика</th>}
              <th>Статус</th>
              <th>Автор</th>
              <th>Изменён</th>
            </tr>
          </thead>
          <tbody>
            {items.map((it) => {
              const rub = it.rubric_id ? rubricMap.get(it.rubric_id) : undefined;
              return (
                <tr key={it.id}>
                  <td className="wide">
                    <a href={`#/content/${it.id}`}>{it.title}</a>
                    {kind === "post" && it.placement > 0 && (
                      <span className={"tag place-" + it.placement} style={{ marginLeft: 8 }}>
                        {it.placement === 1 && <i className="dot" style={{ width: 7, height: 7 }} aria-hidden="true" />}
                        {PLACEMENT_RU[it.placement]}
                      </span>
                    )}
                  </td>
                  {kind === "post" && (
                    <td>
                      {rub ? (
                        <span className={"rubric-badge r-" + rub.color}>
                          <i className="r-dot" aria-hidden="true" />
                          {rub.name}
                        </span>
                      ) : (
                        <span className="muted">—</span>
                      )}
                    </td>
                  )}
                  <td>
                    <span className={"tag " + it.status}>
                      <Icon name={it.status === "published" ? "check" : "pencil"} small />
                      {it.status === "published" ? "Опубликовано" : "Черновик"}
                    </span>
                  </td>
                  <td>{it.author_name}</td>
                  <td>{fmtDate(it.updated_at)}</td>
                </tr>
              );
            })}
          </tbody>
        </table>
      )}
      {items && items.length > 0 && (
        <p className="muted" style={{ textAlign: "center", margin: 0 }} role="status">
          Показано: {items.length}
        </p>
      )}
      {more && (
        <div className="row" style={{ justifyContent: "center" }}>
          <button type="button" onClick={showMore} disabled={moreBusy}>
            Показать ещё
          </button>
        </div>
      )}
    </>
  );
}

// Everything Save sends, as one comparable string.
const snapshot = (
  title: string,
  slug: string,
  body: string,
  status: string,
  byline: string,
  rubricId: number | null,
  dek: string,
  coverMedia: string,
  coverCaption: string,
  placement: number,
) => JSON.stringify([title, slug, body, status, byline, rubricId, dek, coverMedia, coverCaption, placement]);

export function ContentEditor({ me, idOrNew, query, onKind, mediaActive = true }: { me: Me; idOrNew: string; query: string; onKind: (k: "post" | "page") => void; mediaActive?: boolean }) {
  const isNew = idOrNew === "new";
  const initKind = new URLSearchParams(query).get("kind") === "page" ? "page" : "post";
  const initByline = isNew && initKind === "post" ? (me.default_byline ?? "") : "";

  const [kind, setKind] = useState<"post" | "page">(initKind);
  const [title, setTitle] = useState("");
  const [slug, setSlug] = useState("");
  const [body, setBody] = useState("");
  const [status, setStatus] = useState<"draft" | "published">("draft");
  const [byline, setByline] = useState(initByline);
  const [rubricId, setRubricId] = useState<number | null>(null);
  const [dek, setDek] = useState("");
  const [coverMedia, setCoverMedia] = useState("");
  const [coverCaption, setCoverCaption] = useState("");
  const [placement, setPlacement] = useState<number>(0);

  const [rubrics, setRubrics] = useState<Rubric[]>([]);
  const [loaded, setLoaded] = useState(isNew);
  // The address the item has on the site now; changing it breaks links to a published item.
  const [live, setLive] = useState<{ slug: string; published: boolean } | null>(null);
  const [err, setErr] = useState("");
  const [preview, setPreview] = useState<{ body: string; html: string } | null>(null);
  const [previewError, setPreviewError] = useState("");
  const [previewRetry, setPreviewRetry] = useState(0);
  const [picker, setPicker] = useState<null | "body" | "cover">(null);
  const [tab, setTab] = useState<"write" | "preview">("write");
  const ta = useRef<HTMLTextAreaElement>(null);
  const [saving, setSaving] = useState(false);
  const version = useRef(0); // the version of the item that was loaded or last saved
  const [stale, setStale] = useState(false); // the server holds a newer version than ours
  const [conflict, setConflict] = useState<Item | null>(null);
  const busy = useRef(false); // set at once, unlike state: blocks a second submit
  const toast = useToast();
  const confirm = useConfirm();

  // What the server holds. Refs, so that navigation right after Save sees the new value.
  const stored = useRef(snapshot("", "", "", "draft", initByline, null, "", "", "", 0));
  const draft = snapshot(title, slug, body, status, byline, rubricId, dek, coverMedia, coverCaption, placement);
  const dirty = draft !== stored.current;
  useUnsavedGuard(() => draft !== stored.current);

  useEffect(() => {
    onKind(kind);
  }, [kind, onKind]);

  useEffect(() => {
    if (kind !== "post") return;
    api<Rubric[]>("GET", "/content/rubrics").then(setRubrics, () => setRubrics([]));
  }, [kind]);

  useEffect(() => {
    if (isNew) return;
    api<Item>("GET", `/content/items/${idOrNew}`).then(
      (it) => {
        setKind(it.kind);
        setTitle(it.title);
        setSlug(it.slug);
        setBody(it.body_md ?? "");
        setStatus(it.status);
        setByline(it.byline ?? "");
        setRubricId(it.rubric_id ?? null);
        setDek(it.dek ?? "");
        setCoverMedia(it.cover_media ?? "");
        setCoverCaption(it.cover_caption ?? "");
        setPlacement(it.placement ?? 0);
        setLive({ slug: it.slug, published: it.status === "published" });
        stored.current = snapshot(
          it.title,
          it.slug,
          it.body_md ?? "",
          it.status,
          it.byline ?? "",
          it.rubric_id ?? null,
          it.dek ?? "",
          it.cover_media ?? "",
          it.cover_caption ?? "",
          it.placement ?? 0,
        );
        version.current = it.version;
        setLoaded(true);
      },
      (e) => setErr(errMsg(e)),
    );
  }, [idOrNew, isNew]);

  // Server-side preview: exactly the sanitizer that publishing uses.
  useEffect(() => {
    if (tab !== "preview") return;
    let cancelled = false;
    setPreviewError("");
    const t = setTimeout(() => {
      api<{ html: string }>("POST", "/content/preview", { body_md: body }).then(
        (r) => {
          if (!cancelled) setPreview({ body, html: r.html });
        },
        (e) => { if (!cancelled) setPreviewError(errMsg(e)); },
      );
    }, 400);
    return () => {
      cancelled = true;
      clearTimeout(t);
    };
  }, [body, tab, previewRetry]);

  const canPublish = can(me, "content.publish");
  const siteHref = (itemKind: "post" | "page", itemSlug: string) => (itemKind === "post" ? `/posts/${itemSlug}` : `/${itemSlug}`);

  // save stores the item; `st` lets the Publish button save with the status "published" in one step.
  const save = async (e?: FormEvent, st: "draft" | "published" = status) => {
    e?.preventDefault();
    if (busy.current) return;
    busy.current = true;
    setSaving(true); // fields are read-only meanwhile, so nothing typed gets lost
    setErr("");
    setStale(false);
    const payload = {
      title,
      slug,
      body_md: body,
      status: st,
      byline,
      rubric_id: kind === "post" ? rubricId : null,
      dek: kind === "post" ? dek : "",
      cover_media: kind === "post" ? coverMedia : "",
      cover_caption: kind === "post" ? coverCaption : "",
      placement: kind === "post" ? placement : 0,
    };
    const now = snapshot(title, slug, body, st, byline, payload.rubric_id, payload.dek, payload.cover_media, payload.cover_caption, payload.placement);
    try {
      if (isNew) {
        const it = await api<Item>("POST", "/content/items", { kind, ...payload });
        stored.current = now;
        dropUnsaved();
        toast(
          st === "published"
            ? { kind: "success", text: "Опубликовано", action: { label: "Открыть на сайте", href: siteHref(kind, it.slug) } }
            : { kind: "success", text: "Сохранено" },
        );
        go(`/content/${it.id}`);
        return; // stay busy until the editor of the new item replaces this one
      }
      const it = await api<Item>("PUT", `/content/items/${idOrNew}`, { ...payload, version: version.current });
      version.current = it.version;
      stored.current = snapshot(
        title,
        it.slug,
        body,
        st,
        byline,
        payload.rubric_id,
        payload.dek,
        payload.cover_media,
        payload.cover_caption,
        payload.placement,
      );
      const justPublished = st === "published" && status !== "published";
      setStatus(st);
      setSlug(it.slug);
      setLive({ slug: it.slug, published: it.status === "published" });
      toast(
        justPublished || st === "published"
          ? {
              kind: "success",
              text: justPublished ? "Опубликовано" : "Сохранено",
              action: { label: "Открыть на сайте", href: siteHref(kind, it.slug) },
            }
          : { kind: "success", text: "Сохранено" },
      );
    } catch (e) {
      // 412: someone saved this item after we opened it. Our text stays in the editor.
      const isConflict = e instanceof ApiError && e.status === 412;
      setStale(isConflict);
      setConflict(null);
      if (isConflict) {
        try {
          setConflict(await api<Item>("GET", `/content/items/${idOrNew}`));
        } catch (loadError) {
          setErr(errMsg(loadError));
          busy.current = false;
          setSaving(false);
          return;
        }
      }
      setErr(errMsg(e));
    }
    busy.current = false;
    setSaving(false);
  };

  // Only replace the version that was shown in the comparison.
  const overwrite = async () => {
    if (!conflict) return;
    version.current = conflict.version;
    await save();
  };

  const remove = async () => {
    const label = kind === "post" ? "материал" : "страницу";
    const ok = await confirm({
      title: `Удалить ${label} «${title || "без названия"}»?`,
      body: "Запись будет удалена навсегда и исчезнет с сайта.",
      cancelLabel: kind === "post" ? "Оставить материал" : "Оставить страницу",
      confirmLabel: kind === "post" ? "Удалить материал" : "Удалить страницу",
      danger: true,
    });
    if (!ok) return;
    try {
      await api("DELETE", `/content/items/${idOrNew}`);
      stored.current = draft; // already confirmed: do not ask again
      toast({ kind: "success", text: kind === "post" ? "Материал удалён" : "Страница удалена" });
      go(`/content?kind=${kind}`);
    } catch (e) {
      setErr(errMsg(e));
    }
  };

  const insert = (m: MediaItem) => {
    if (busy.current) return;
    const md = `![${altText(m.filename)}](${m.url})`;
    const el = ta.current;
    const at = el ? el.selectionStart : body.length;
    setBody(body.slice(0, at) + md + body.slice(at));
    setPicker(null);
    el?.focus();
  };

  const pickCover = (m: MediaItem) => {
    if (busy.current) return;
    setCoverMedia(m.url.replace(/^\/media\//, ""));
    setPicker(null);
  };

  if (!loaded) return err ? <div className="err-box" role="alert">{err}</div> : <p className="muted">Загрузка…</p>;
  const noun = kind === "post" ? "материал" : "страницу";
  return (
    <form onSubmit={(e) => void save(e)}>
      <div className="ed-bar">
        <a className="button ghost sm" href={`#/content?kind=${kind}`} style={{ paddingLeft: 8 }}>
          <Icon name="left" small />
          {kind === "post" ? "Материалы" : "Страницы"}
        </a>
        <span className={"tag " + status}>
          <Icon name={status === "published" ? "check" : "pencil"} small />
          {status === "published" ? "Опубликовано" : "Черновик"}
        </span>
        <span className="muted" role="status" style={{ fontSize: "var(--text-sm)" }}>
          {saving ? "Сохранение…" : dirty ? "Изменения не сохранены" : isNew ? "Новый " + (kind === "post" ? "материал" : "страница") : "Все изменения сохранены"}
        </span>
        <span className="spacer" />
        {live?.published && (
          <a className="button sm" href={siteHref(kind, live.slug)} target="_blank" rel="noreferrer">
            <Icon name="ext" small />
            Открыть на сайте
          </a>
        )}
        <button type="button" className="sm" aria-pressed={tab === "preview"} onClick={() => setTab(tab === "preview" ? "write" : "preview")}>
          <Icon name="eye" small />
          {tab === "preview" ? "Назад к тексту" : "Предпросмотр"}
        </button>
        <button type="submit" className="sm" aria-disabled={saving}>
          Сохранить
        </button>
        {canPublish && status !== "published" && (
          <button type="button" className="primary sm" aria-disabled={saving} onClick={() => void save(undefined, "published")}>
            Опубликовать
          </button>
        )}
        {canPublish && status === "published" && (
          <button type="button" className="sm" aria-disabled={saving} onClick={() => void save(undefined, "draft")}>
            Снять с публикации
          </button>
        )}
      </div>

      {err && (
        <div className="err-box" role="alert">
          {err}
        </div>
      )}
      {stale && (
        <div className="warn" role="alert" style={{ flexDirection: "column" }}>
          <div style={{ fontWeight: 600 }}>Материал уже изменили, пока вы его правили</div>
          <div>Ваш текст остался в редакторе. Выберите, какую версию оставить.</div>
          {conflict && <div style={{ maxWidth: "100%", overflowWrap: "anywhere" }}>
            {([
              ["Заголовок", title, conflict.title], ["Адрес", slug, conflict.slug],
              ["Текст", body, conflict.body_md ?? ""], ["Статус", status, conflict.status],
              ["Подпись", byline, conflict.byline], ["Рубрика", String(rubricId ?? ""), String(conflict.rubric_id ?? "")],
              ["Подзаголовок", dek, conflict.dek ?? ""], ["Обложка", coverMedia, conflict.cover_media ?? ""],
              ["Подпись обложки", coverCaption, conflict.cover_caption ?? ""], ["Размещение", String(placement), String(conflict.placement)],
            ] as [string, string, string][]).filter(([, local, remote]) => local !== remote).map(([label, local, remote]) => (
              <details key={label} open>
                <summary>{label}</summary>
                <strong>Ваша версия</strong><pre style={{ whiteSpace: "pre-wrap" }}>{local || "(пусто)"}</pre>
                <strong>Сохранённая версия</strong><pre style={{ whiteSpace: "pre-wrap" }}>{remote || "(пусто)"}</pre>
              </details>
            ))}
            <button type="button" className="sm" onClick={() => {
              void navigator.clipboard.writeText(body).then(
                () => toast({ kind: "success", text: "Текст скопирован" }),
                () => toast({ kind: "error", text: "Не удалось скопировать текст" }),
              );
            }}>Скопировать мой текст</button>
          </div>}
          <div className="row" style={{ margin: 0, justifyContent: "flex-start" }}>
            <button type="button" className="primary sm" disabled={!conflict || saving} onClick={() => void overwrite()}>
              Сохранить мой текст поверх
            </button>
            {/* Reloading asks first, because the text in this editor would be lost. */}
            <button type="button" className="sm" onClick={() => location.reload()}>
              Загрузить новую версию
            </button>
          </div>
        </div>
      )}

      <div className="ed">
        <div className="ed-main">
          <div className="ed-col">
            <label style={{ margin: 0 }}>
              <span className="sr-only">Заголовок</span>
              <textarea
                className="ed-title"
                rows={1}
                value={title}
                onChange={(e) => setTitle(e.target.value.replace(/\n/g, " "))}
                onKeyDown={(e) => e.key === "Enter" && e.preventDefault()}
                readOnly={saving}
                required
                maxLength={200}
                placeholder="Заголовок"
              />
            </label>
            {kind === "post" && (
              <label style={{ margin: 0 }}>
                <span className="sr-only">Подзаголовок</span>
                <textarea
                  className="ed-dek"
                  rows={2}
                  value={dek}
                  onChange={(e) => setDek(e.target.value.replace(/\n/g, " "))}
                  readOnly={saving}
                  maxLength={300}
                  placeholder="Подзаголовок — показывается на главной и под заголовком"
                />
                {dek.length > 0 && <span className="help">{dek.length} из 300 символов</span>}
              </label>
            )}
            <div className="row" style={{ margin: 0, justifyContent: "flex-start" }}>
              {mediaActive && (
                <button type="button" className="sm" onClick={() => setPicker(picker === "body" ? null : "body")}>
                  <Icon name="image" small />
                  Вставить картинку
                </button>
              )}
              <span className="help">Текст пишется в Markdown</span>
            </div>
            {mediaActive && picker === "body" && <MediaPicker onPick={insert} />}
            <div className={"editor tab-" + tab}>
              <textarea ref={ta} value={body} onChange={(e) => setBody(e.target.value)} readOnly={saving} rows={22} spellCheck aria-label="Текст в Markdown" placeholder={"Начните писать " + noun + "…"} />
              {/* The HTML below was produced and sanitized by the server (goldmark + bluemonday). */}
              <div className="preview body">
                {previewError ? <div role="alert">{previewError} <button type="button" onClick={() => { setPreviewError(""); setPreview(null); setPreviewRetry((n) => n + 1); }}>Повторить</button></div>
                  : preview?.body === body ? <div dangerouslySetInnerHTML={{ __html: preview.html }} /> : <p>Загрузка предпросмотра…</p>}
              </div>
            </div>
          </div>
        </div>

        <aside className="ed-panel" aria-label="Публикация">
          <section className="card" style={{ display: "flex", flexDirection: "column" }}>
            <h2>Публикация</h2>
            <label className="inline" style={{ marginTop: 0, justifyContent: "space-between" }}>
              Статус
              <select value={status} disabled={saving} onChange={(e) => setStatus(e.target.value as "draft" | "published")}>
                <option value="draft">Черновик</option>
                <option value="published" disabled={!canPublish}>
                  Опубликовано
                </option>
              </select>
            </label>
            {!canPublish && <p className="help" style={{ margin: "8px 0 0" }}>Ваша роль не позволяет публиковать: это делает редактор.</p>}
            {kind === "post" && (
              <>
                <label>
                  Рубрика
                  <select
                    value={rubricId === null ? "" : String(rubricId)}
                    disabled={saving}
                    onChange={(e) => setRubricId(e.target.value ? Number(e.target.value) : null)}
                    style={{ width: "100%" }}
                  >
                    <option value="">Без рубрики</option>
                    {rubrics.map((r) => (
                      <option key={r.id} value={String(r.id)}>
                        {r.name}
                      </option>
                    ))}
                  </select>
                </label>
                <label>
                  На главной
                  <select
                    value={String(placement)}
                    disabled={saving || !canPublish}
                    onChange={(e) => setPlacement(Number(e.target.value))}
                    style={{ width: "100%" }}
                  >
                    <option value="0">Нет</option>
                    <option value="2">Важное</option>
                    <option value="1">Главное</option>
                  </select>
                  {!canPublish && <span className="help">Размещение на главной выбирает редактор.</span>}
                </label>
              </>
            )}
            <label>
              Адрес
              <input value={slug} onChange={(e) => setSlug(e.target.value)} readOnly={saving} pattern="[a-z0-9]+(-[a-z0-9]+)*" placeholder="my-post" />
              <span className="help">Пусто: адрес создаётся из заголовка. Латиница, цифры и дефис</span>
            </label>
            {live?.published && slug !== "" && slug !== live.slug && (
              <div className="warn" role="status" style={{ marginBottom: 0 }}>
                Материал уже опубликован. Если сменить адрес, сломаются все ссылки на него, в том числе в поисковиках.
              </div>
            )}
            {kind === "post" && (
              <>
                <label>
                  Автор на сайте
                  <input value={byline} onChange={(e) => setByline(e.target.value)} readOnly={saving} maxLength={32} placeholder="Иван Петров" autoComplete="off" />
                  <span className="help">Буквы (кириллица или латиница), цифры, пробел, точка. Не может совпадать с логином. Пусто: автор не показывается</span>
                </label>
                {mediaActive && (
                  <div className="cover-box">
                    <div style={{ fontSize: "var(--text-sm)", fontWeight: "var(--weight-medium)" }}>Обложка</div>
                    {coverMedia && <img className="cover-preview" src={`/media/${coverMedia}`} alt={coverCaption || title || "Обложка"} />}
                    <div className="row" style={{ margin: 0, justifyContent: "flex-start" }}>
                      <button type="button" className="sm" disabled={saving} onClick={() => setPicker(picker === "cover" ? null : "cover")}>
                        <Icon name="image" small />
                        {coverMedia ? "Заменить обложку" : "Выбрать обложку"}
                      </button>
                      {coverMedia && (
                        <button
                          type="button"
                          className="ghost sm danger"
                          disabled={saving}
                          onClick={() => {
                            setCoverMedia("");
                            setCoverCaption("");
                          }}
                        >
                          Убрать обложку
                        </button>
                      )}
                    </div>
                    {picker === "cover" && <MediaPicker onPick={pickCover} />}
                    {coverMedia && (
                      <label style={{ marginTop: 4 }}>
                        Подпись к обложке
                        <input value={coverCaption} onChange={(e) => setCoverCaption(e.target.value)} readOnly={saving} maxLength={300} placeholder="Фото: редакция" />
                      </label>
                    )}
                  </div>
                )}
              </>
            )}
          </section>
          {!isNew && (
            <button type="button" className="ghost danger" onClick={() => void remove()}>
              <Icon name="trash" small />
              Удалить {kind === "post" ? "материал" : "страницу"}
            </button>
          )}
        </aside>
      </div>
    </form>
  );
}

const PICKER_PAGE = 24;

function MediaPicker({ onPick }: { onPick: (m: MediaItem) => void }) {
  const [items, setItems] = useState<MediaItem[] | null>(null);
  const [more, setMore] = useState(false);
  useEffect(() => {
    api<MediaItem[]>("GET", `/media/items?limit=${PICKER_PAGE}`).then(
      (r) => {
        setItems(r);
        setMore(r.length === PICKER_PAGE);
      },
      () => setItems([]),
    );
  }, []);
  const showMore = () => {
    if (!items) return;
    api<MediaItem[]>("GET", `/media/items?limit=${PICKER_PAGE}&offset=${items.length}`).then(
      (r) => {
        setItems((cur) => mergeById(cur ?? [], r));
        setMore(r.length === PICKER_PAGE);
      },
      () => setMore(false),
    );
  };
  if (!items) return <p className="muted">Загрузка…</p>;
  if (items.length === 0) return <p className="muted">Картинок пока нет. Загрузите их в разделе «Медиа».</p>;
  return (
    <>
      <div className="grid picker">
        {items.map((m) => (
          <button type="button" key={m.id} className="thumb" onClick={() => onPick(m)} title={m.filename}>
            <img src={m.url} alt={m.filename} loading="lazy" />
          </button>
        ))}
      </div>
      {more && (
        <p>
          <button type="button" onClick={showMore}>
            Показать ещё
          </button>
        </p>
      )}
    </>
  );
}
