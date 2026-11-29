import { useEffect, useState } from "react";
import { api, errMsg, type PluginInfo } from "./api";
import { useToast } from "./ui";

const CAP_RU: Record<string, string> = {
  db: "БД",
  kv: "KV",
  http_api: "API",
  http_public: "Сайт",
  hooks: "Хуки",
  files: "Файлы",
  identity: "Идентификация",
};

export function PluginsPage() {
  const toast = useToast();
  const [items, setItems] = useState<PluginInfo[] | null>(null);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState<string | null>(null);

  useEffect(() => {
    api<PluginInfo[]>("GET", "/kernel/plugins").then(
      (list) => {
        setItems(list);
        setErr("");
      },
      (e) => setErr(errMsg(e)),
    );
  }, []);

  const toggle = async (p: PluginInfo) => {
    setBusy(p.id);
    setErr("");
    try {
      const updated = await api<PluginInfo>("PUT", `/kernel/plugins/${p.id}`, { enabled: !p.enabled });
      setItems((cur) => (cur ? cur.map((x) => (x.id === p.id ? updated : x)) : cur));
      toast({
        kind: "success",
        text: updated.enabled ? `Плагин «${p.name}» будет включён после перезапуска` : `Плагин «${p.name}» будет отключён после перезапуска`,
      });
    } catch (e) {
      const msg = errMsg(e);
      setErr(msg);
      toast({ kind: "error", text: msg });
    } finally {
      setBusy(null);
    }
  };

  if (err && !items) return <p className="error">{err}</p>;
  if (!items) return <p className="muted">Загрузка…</p>;

  return (
    <>
      <div className="top">
        <h1>Плагины</h1>
      </div>
      <div className="info" role="status">
        Изменение состояния плагинов вступит в силу после перезапуска сервера.
      </div>
      {err && <p className="error">{err}</p>}
      <div style={{ display: "flex", flexDirection: "column", gap: 12 }}>
        {items.map((p) => {
          const pendingRestart = p.enabled !== p.active;
          return (
            <section className="card" key={p.id} style={{ marginBottom: 0 }}>
              <div className="row" style={{ margin: 0, alignItems: "flex-start", gap: 16 }}>
                <div style={{ flex: 1, minWidth: 0 }}>
                  <div style={{ display: "flex", flexWrap: "wrap", alignItems: "center", gap: 8 }}>
                    <strong style={{ fontSize: "var(--text-base)" }}>{p.name}</strong>
                    <span className="muted" style={{ fontSize: "var(--text-xs)" }}>
                      {p.id} · v{p.version}
                    </span>
                    <span className={"tag " + (p.active ? "active" : "disabled")}>{p.active ? "Активен" : "Отключён"}</span>
                    {pendingRestart && <span className="tag">Ожидает перезапуска</span>}
                    {p.essential && <span className="tag">Обязательный</span>}
                  </div>
                  {p.description && (
                    <p className="muted" style={{ margin: "6px 0 8px", fontSize: "var(--text-sm)" }}>
                      {p.description}
                    </p>
                  )}
                  {p.capabilities.length > 0 && (
                    <div style={{ display: "flex", flexWrap: "wrap", gap: 6 }}>
                      {p.capabilities.map((c) => (
                        <span className="tag" key={c} style={{ height: 22, fontSize: 12, fontWeight: 500 }}>
                          {CAP_RU[c] ?? c}
                        </span>
                      ))}
                    </div>
                  )}
                </div>
                <div style={{ display: "flex", flexDirection: "column", alignItems: "flex-end", gap: 4 }}>
                  <button
                    type="button"
                    className={p.enabled ? "" : "primary"}
                    disabled={p.essential || busy === p.id}
                    aria-pressed={p.enabled}
                    onClick={() => void toggle(p)}
                  >
                    {busy === p.id ? "Сохраняем…" : p.enabled ? "Отключить" : "Включить"}
                  </button>
                  {p.essential && <span className="help">Нельзя отключить</span>}
                </div>
              </div>
            </section>
          );
        })}
      </div>
    </>
  );
}
