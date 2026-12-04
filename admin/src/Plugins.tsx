import { useEffect, useState } from "react";
import { api, errMsg, type PluginInfo } from "./api";
import { useToast } from "./ui";

const CAP_RU: Record<string, string> = {
  db: "БД",
  kv: "KV",
  http_api: "API",
  "http.api": "API",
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
  const [openSettings, setOpenSettings] = useState<string | null>(null);
  const [settingsVal, setSettingsVal] = useState<Record<string, unknown>>({});
  const [savingSettings, setSavingSettings] = useState(false);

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

  const toggleSettings = async (p: PluginInfo) => {
    if (openSettings === p.id) {
      setOpenSettings(null);
      return;
    }
    try {
      const data = await api<Record<string, unknown>>("GET", `/kernel/plugins/${p.id}/settings`);
      setSettingsVal(data ?? {});
      setOpenSettings(p.id);
    } catch (e) {
      toast({ kind: "error", text: errMsg(e) });
    }
  };

  const saveSettings = async (id: string) => {
    setSavingSettings(true);
    try {
      await api<Record<string, unknown>>("PUT", `/kernel/plugins/${id}/settings`, settingsVal);
      toast({ kind: "success", text: "Настройки плагина сохранены" });
    } catch (e) {
      toast({ kind: "error", text: errMsg(e) });
    } finally {
      setSavingSettings(false);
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
                    {p.wasm && <span className="tag">WASM</span>}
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
                <div style={{ display: "flex", flexDirection: "column", alignItems: "flex-end", gap: 6 }}>
                  <div style={{ display: "flex", gap: 8 }}>
                    {p.settings_schema?.properties && (
                      <button type="button" className="ghost sm" onClick={() => void toggleSettings(p)}>
                        {openSettings === p.id ? "Скрыть настройки" : "Настройки"}
                      </button>
                    )}
                    {!p.wasm && (
                      <button
                        type="button"
                        className={p.enabled ? "" : "primary"}
                        disabled={p.essential || busy === p.id}
                        aria-pressed={p.enabled}
                        onClick={() => void toggle(p)}
                      >
                        {busy === p.id ? "Сохраняем…" : p.enabled ? "Отключить" : "Включить"}
                      </button>
                    )}
                  </div>
                  {p.essential && <span className="help">Нельзя отключить</span>}
                  {p.wasm && <span className="help">Загружен в песочнице</span>}
                </div>
              </div>
              {openSettings === p.id && p.settings_schema?.properties && (
                <form
                  style={{ marginTop: 14, paddingTop: 14, borderTop: "1px solid var(--color-border-subtle)", display: "flex", flexDirection: "column", gap: 10 }}
                  onSubmit={(e) => {
                    e.preventDefault();
                    void saveSettings(p.id);
                  }}
                >
                  {Object.entries(p.settings_schema.properties).map(([key, prop]) => {
                    const label = prop.title || key;
                    const val = settingsVal[key] ?? prop.default ?? "";
                    if (prop.type === "boolean") {
                      return (
                        <label className="inline" key={key}>
                          <input
                            type="checkbox"
                            checked={Boolean(settingsVal[key] ?? prop.default ?? false)}
                            onChange={(e) => setSettingsVal((cur) => ({ ...cur, [key]: e.target.checked }))}
                          />
                          <span>{label}</span>
                          {prop.description && <span className="help">{prop.description}</span>}
                        </label>
                      );
                    }
                    if (prop.enum && prop.enum.length > 0) {
                      return (
                        <label key={key}>
                          {label}
                          <select
                            value={String(val)}
                            onChange={(e) => setSettingsVal((cur) => ({ ...cur, [key]: e.target.value }))}
                          >
                            {prop.enum.map((opt) => (
                              <option key={opt} value={opt}>
                                {opt}
                              </option>
                            ))}
                          </select>
                          {prop.description && <span className="help">{prop.description}</span>}
                        </label>
                      );
                    }
                    const isNum = prop.type === "number" || prop.type === "integer";
                    return (
                      <label key={key}>
                        {label}
                        <input
                          type={isNum ? "number" : "text"}
                          value={String(val)}
                          onChange={(e) =>
                            setSettingsVal((cur) => {
                              const raw = e.target.value;
                              if (isNum) {
                                if (raw === "") {
                                  const next = { ...cur };
                                  delete next[key];
                                  return next;
                                }
                                return { ...cur, [key]: Number(raw) };
                              }
                              return { ...cur, [key]: raw };
                            })
                          }
                        />
                        {prop.description && <span className="help">{prop.description}</span>}
                      </label>
                    );
                  })}
                  <div>
                    <button type="submit" className="primary sm" disabled={savingSettings}>
                      {savingSettings ? "Сохраняем…" : "Сохранить настройки"}
                    </button>
                  </div>
                </form>
              )}
            </section>
          );
        })}
      </div>
    </>
  );
}
