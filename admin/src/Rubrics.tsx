import { useCallback, useEffect, useState, type FormEvent } from "react";
import { RUBRIC_COLORS, api, can, errMsg, type Me, type Rubric, type RubricColor } from "./api";
import { Icon } from "./icons";
import { useConfirm, useToast } from "./ui";

export function RubricsPage({ me }: { me: Me }) {
  const [list, setList] = useState<Rubric[] | null>(null);
  const [err, setErr] = useState("");
  const [editing, setEditing] = useState<Rubric | null>(null);
  const [name, setName] = useState("");
  const [slug, setSlug] = useState("");
  const [color, setColor] = useState<RubricColor>("blue");
  const [saving, setSaving] = useState(false);

  const toast = useToast();
  const confirm = useConfirm();
  const canEdit = can(me, "content.write");
  const canDelete = can(me, "content.settings");

  const load = useCallback(() => {
    setErr("");
    api<Rubric[]>("GET", "/content/rubrics").then(setList, (e) => setErr(errMsg(e)));
  }, []);
  useEffect(load, [load]);

  const startCreate = () => {
    setEditing(null);
    setName("");
    setSlug("");
    setColor("blue");
  };

  const startEdit = (r: Rubric) => {
    setEditing(r);
    setName(r.name);
    setSlug(r.slug);
    setColor(r.color);
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (saving) return;
    setSaving(true);
    try {
      if (editing) {
        await api("PUT", `/content/rubrics/${editing.id}`, { name, slug, color });
        toast({ kind: "success", text: "Рубрика обновлена" });
        startCreate();
      } else {
        await api("POST", "/content/rubrics", { name, slug, color });
        toast({ kind: "success", text: "Рубрика создана" });
        startCreate();
      }
      load();
    } catch (e) {
      toast({ kind: "error", text: errMsg(e) });
    } finally {
      setSaving(false);
    }
  };

  const move = async (idx: number, dir: -1 | 1) => {
    if (!list) return;
    const next = idx + dir;
    if (next < 0 || next >= list.length) return;
    const reordered = list.slice();
    const [picked] = reordered.splice(idx, 1);
    reordered.splice(next, 0, picked);
    setList(reordered);
    try {
      await api("PUT", "/content/rubrics/order", { ids: reordered.map((r) => r.id) });
      toast({ kind: "success", text: "Порядок сохранён" });
    } catch (e) {
      toast({ kind: "error", text: errMsg(e) });
      load();
    }
  };

  const remove = async (r: Rubric) => {
    const ok = await confirm({
      title: `Удалить рубрику «${r.name}»?`,
      body: r.items > 0 ? `Материалы (${r.items}) останутся на сайте, но потеряют привязку к рубрике.` : "Рубрика будет удалена без возможности восстановления.",
      cancelLabel: "Оставить рубрику",
      confirmLabel: "Удалить рубрику",
      danger: true,
    });
    if (!ok) return;
    try {
      await api("DELETE", `/content/rubrics/${r.id}`);
      if (editing?.id === r.id) startCreate();
      toast({ kind: "success", text: "Рубрика удалена" });
      load();
    } catch (e) {
      toast({ kind: "error", text: errMsg(e) });
    }
  };

  return (
    <>
      <div className="top">
        <h1>Рубрики</h1>
      </div>
      {err && (
        <div className="err-box" role="alert">
          Не удалось загрузить рубрики: {err}
        </div>
      )}
      {list === null && !err && (
        <div className="card" role="status" aria-busy="true" aria-label="Загрузка рубрик" style={{ display: "flex", flexDirection: "column", gap: 14 }}>
          <div className="skel" style={{ height: 18, width: "45%" }} />
          <div className="skel" style={{ height: 18, width: "65%" }} />
        </div>
      )}
      {list && list.length === 0 && (
        <div className="empty">
          <h2>Рубрик пока нет</h2>
          <p>Добавьте рубрики для разделов газеты — они появятся в шапке сайта и в редакторе.</p>
        </div>
      )}
      {list && list.length > 0 && (
        <table className="stack">
          <thead>
            <tr>
              <th>Рубрика</th>
              <th>Адрес</th>
              <th>Материалы</th>
              {(canEdit || canDelete) && <th />}
            </tr>
          </thead>
          <tbody>
            {list.map((r, i) => (
              <tr key={r.id}>
                <td>
                  <span className={"rubric-badge r-" + r.color}>
                    <i className="r-dot" aria-hidden="true" />
                    {r.name}
                  </span>
                </td>
                <td className="muted">/rubric/{r.slug}</td>
                <td>{r.items}</td>
                {(canEdit || canDelete) && (
                  <td className="wide">
                    <div className="actions">
                      {canEdit && (
                        <>
                          <button type="button" className="ghost sm ico" aria-label={`Поднять ${r.name}`} disabled={i === 0} onClick={() => void move(i, -1)}>
                            <Icon name="up" small />
                          </button>
                          <button type="button" className="ghost sm ico" aria-label={`Опустить ${r.name}`} disabled={i === list.length - 1} onClick={() => void move(i, 1)}>
                            <Icon name="down" small />
                          </button>
                          <button type="button" className="sm" onClick={() => startEdit(r)}>
                            Изменить
                          </button>
                        </>
                      )}
                      {canDelete && (
                        <button type="button" className="danger sm" onClick={() => void remove(r)}>
                          Удалить
                        </button>
                      )}
                    </div>
                  </td>
                )}
              </tr>
            ))}
          </tbody>
        </table>
      )}

      {canEdit && (
        <form className="card" onSubmit={(e) => void submit(e)} style={{ maxWidth: "44rem" }}>
          <h2>{editing ? `Редактировать «${editing.name}»` : "Новая рубрика"}</h2>
          <div className="inline-form">
            <label>
              Название
              <input value={name} onChange={(e) => setName(e.target.value)} required maxLength={60} placeholder="Например, Город" />
            </label>
            <label>
              Адрес (slug)
              <input value={slug} onChange={(e) => setSlug(e.target.value)} pattern="[a-z0-9]+(-[a-z0-9]+)*" maxLength={60} placeholder="gorod" />
            </label>
          </div>
          <div style={{ marginTop: "var(--space-4)" }}>
            <div style={{ fontSize: "var(--text-sm)", fontWeight: "var(--weight-medium)", marginBottom: 8 }}>Цвет рубрики</div>
            <div className="swatches" role="group" aria-label="Цвет рубрики">
              {RUBRIC_COLORS.map((c) => (
                <button
                  key={c.id}
                  type="button"
                  className={"sw r-" + c.id + (color === c.id ? " on" : "")}
                  aria-pressed={color === c.id}
                  onClick={() => setColor(c.id)}
                >
                  <i className="r-dot" aria-hidden="true" />
                  {c.label}
                </button>
              ))}
            </div>
          </div>
          <div className="row" style={{ marginTop: "var(--space-5)", justifyContent: "flex-start" }}>
            <button className="primary" disabled={saving}>
              {editing ? "Сохранить рубрику" : "Создать рубрику"}
            </button>
            {editing && (
              <button type="button" className="ghost" onClick={startCreate}>
                Отмена
              </button>
            )}
          </div>
        </form>
      )}
    </>
  );
}
