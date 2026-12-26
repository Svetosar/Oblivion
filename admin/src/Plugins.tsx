import { useCallback, useEffect, useState } from "react";
import {
  api,
  errMsg,
  type CatalogInfo,
  type InstallPlan,
  type PluginCapabilities,
  type PluginInfo,
} from "./api";
import { useToast } from "./ui";

const CAP_RU: Record<string, string> = {
  db: "БД",
  kv: "KV",
  "storage.kv": "KV",
  http_api: "API",
  "http.api": "API",
  http_public: "Сайт",
  "http.public": "Сайт",
  hooks: "Хуки",
  files: "Файлы",
  "storage.files": "Файлы",
  identity: "Идентификация",
};

const BUILTIN_DESCRIPTION: Record<string, string> = {
  auth: "Пользователи, сеансы, роли и защита входа.",
  content: "Материалы и страницы в Markdown с встроенной темой сайта.",
  media: "Загрузка изображений с удалением метаданных.",
};

export function PluginsPage() {
  const toast = useToast();
  const [items, setItems] = useState<PluginInfo[] | null>(null);
  const [caps, setCaps] = useState<PluginCapabilities | null>(null);
  const [catalogs, setCatalogs] = useState<CatalogInfo[]>([]);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState<string | null>(null);

  const [openSettings, setOpenSettings] = useState<string | null>(null);
  const [settingsVal, setSettingsVal] = useState<Record<string, unknown>>({});
  const [savingSettings, setSavingSettings] = useState(false);

  // 2-click install state
  const [sourceInput, setSourceInput] = useState("");
  const [offlineFile, setOfflineFile] = useState<File | null>(null);
  const [planning, setPlanning] = useState(false);
  const [plan, setPlan] = useState<InstallPlan | null>(null);
  const [installPass, setInstallPass] = useState("");
  const [installing, setInstalling] = useState(false);

  // Remove confirmation state
  const [removeTarget, setRemoveTarget] = useState<string | null>(null);
  const [removePurge, setRemovePurge] = useState(false);
  const [removeCascade, setRemoveCascade] = useState(false);
  const [removePass, setRemovePass] = useState("");
  const [removing, setRemoving] = useState(false);

  // Catalog state
  const [catalogURL, setCatalogURL] = useState("");
  const [catalogBusy, setCatalogBusy] = useState(false);

  const loadAll = useCallback(async () => {
    try {
      const [list, capInfo, catList] = await Promise.all([
        api<PluginInfo[]>("GET", "/kernel/plugins"),
        api<PluginCapabilities>("GET", "/kernel/plugins/capabilities"),
        api<CatalogInfo[]>("GET", "/kernel/catalogs"),
      ]);
      setItems(list);
      setCaps(capInfo);
      setCatalogs(catList ?? []);
      setErr("");
    } catch (e) {
      setErr(errMsg(e));
    }
  }, []);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const toggle = async (p: PluginInfo) => {
    setBusy(p.id);
    setErr("");
    try {
      const updated = await api<PluginInfo>("PUT", `/kernel/plugins/${p.id}`, { enabled: !p.enabled });
      setItems((cur) => (cur ? cur.map((x) => (x.id === p.id ? updated : x)) : cur));
      toast({
        kind: "success",
        text: p.wasm
          ? updated.enabled
            ? `WASM-плагин «${p.name}» включён`
            : `WASM-плагин «${p.name}» отключён`
          : updated.enabled
            ? `Плагин «${p.name}» будет включён после перезапуска`
            : `Плагин «${p.name}» будет отключён после перезапуска`,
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

  const startPlanFromSource = async (src: string) => {
    setPlanning(true);
    setPlan(null);
    setInstallPass("");
    try {
      const res = await api<InstallPlan>("POST", "/kernel/plugins/plan", { source: src.trim() });
      setPlan(res);
    } catch (e) {
      toast({ kind: "error", text: errMsg(e) });
    } finally {
      setPlanning(false);
    }
  };

  const startPlanOffline = async () => {
    if (!offlineFile) return;
    setPlanning(true);
    setPlan(null);
    setInstallPass("");
    try {
      const fd = new FormData();
      fd.append("file", offlineFile);
      const res = await api<InstallPlan>("POST", "/kernel/plugins/plan", fd);
      setPlan(res);
    } catch (e) {
      toast({ kind: "error", text: errMsg(e) });
    } finally {
      setPlanning(false);
    }
  };

  const commitInstall = async () => {
    if (!plan) return;
    setInstalling(true);
    try {
      await api("POST", "/kernel/plugins/install", { plan_id: plan.plan_id, password: installPass });
      toast({ kind: "success", text: `Плагин «${plan.root_id}» установлен` });
      setPlan(null);
      setInstallPass("");
      setSourceInput("");
      setOfflineFile(null);
      await loadAll();
    } catch (e) {
      toast({ kind: "error", text: errMsg(e) });
    } finally {
      setInstalling(false);
    }
  };

  const confirmRemove = async (id: string) => {
    setRemoving(true);
    try {
      await api("DELETE", `/kernel/plugins/${id}`, {
        password: removePass,
        purge: removePurge,
        cascade: removeCascade,
      });
      toast({ kind: "success", text: `Плагин «${id}» удалён` });
      setRemoveTarget(null);
      setRemovePass("");
      setRemovePurge(false);
      setRemoveCascade(false);
      await loadAll();
    } catch (e) {
      toast({ kind: "error", text: errMsg(e) });
    } finally {
      setRemoving(false);
    }
  };

  const addCatalog = async () => {
    if (!catalogURL.trim()) return;
    setCatalogBusy(true);
    try {
      const c = await api<CatalogInfo>("POST", "/kernel/catalogs", { url: catalogURL.trim() });
      toast({ kind: "success", text: `Каталог «${c.name}» подключён` });
      setCatalogURL("");
      await loadAll();
    } catch (e) {
      toast({ kind: "error", text: errMsg(e) });
    } finally {
      setCatalogBusy(false);
    }
  };

  const refreshCatalog = async (id: string) => {
    setCatalogBusy(true);
    try {
      await api<CatalogInfo>("POST", `/kernel/catalogs/${id}/refresh`);
      toast({ kind: "success", text: `Каталог «${id}» обновлён` });
      await loadAll();
    } catch (e) {
      toast({ kind: "error", text: errMsg(e) });
    } finally {
      setCatalogBusy(false);
    }
  };

  const removeCatalog = async (id: string) => {
    setCatalogBusy(true);
    try {
      await api("DELETE", `/kernel/catalogs/${id}`);
      toast({ kind: "success", text: `Каталог «${id}» удалён` });
      await loadAll();
    } catch (e) {
      toast({ kind: "error", text: errMsg(e) });
    } finally {
      setCatalogBusy(false);
    }
  };

  if (err && !items) return <p className="error">{err}</p>;
  if (!items) return <p className="muted">Загрузка…</p>;

  const installEnabled = Boolean(caps?.install_enabled);

  return (
    <>
      <div className="top">
        <h1>Плагины</h1>
      </div>

      {!installEnabled ? (
        <div className="info" role="status">
          Установка и удаление плагинов через панель отключены. Обратитесь к оператору сервера.
          <details><summary>Информация для оператора</summary>
            Используйте <code style={{ overflowWrap: "anywhere" }}>/oblivion plugin install</code> или включите{" "}
            <code style={{ overflowWrap: "anywhere" }}>OBLIVION_PLUGIN_INSTALL_FROM_ADMIN=true</code>.
            <button type="button" className="sm" onClick={() => {
              void navigator.clipboard.writeText("OBLIVION_PLUGIN_INSTALL_FROM_ADMIN=true").then(
                () => toast({ kind: "success", text: "Настройка скопирована" }),
                () => toast({ kind: "error", text: "Не удалось скопировать настройку" }),
              );
            }}>Скопировать настройку</button>
          </details>
        </div>
      ) : (
        <section className="card">
          <h2 style={{ marginTop: 0 }}>Установить плагин (.wpkg)</h2>
          <div style={{ display: "flex", flexDirection: "column", gap: 12 }}>
            <div style={{ display: "flex", gap: 8, flexWrap: "wrap" }}>
              <input
                type="text"
                style={{ flex: 1, minWidth: 240 }}
                aria-label="Источник плагина (owner/repo[@tag] или HTTPS URL)"
                spellCheck={false}
                placeholder="owner/repo[@tag] или https://.../plugin.wpkg"
                value={sourceInput}
                onChange={(e) => setSourceInput(e.target.value)}
              />
              <button
                type="button"
                className="primary"
                disabled={planning || !sourceInput.trim()}
                onClick={() => void startPlanFromSource(sourceInput)}
              >
                {planning ? "Проверяем…" : "Проверить план"}
              </button>
            </div>
            <div style={{ display: "flex", gap: 8, flexWrap: "wrap", alignItems: "center" }}>
              <input
                type="file"
                accept=".wpkg"
                aria-label="Локальный файл .wpkg для офлайн-установки"
                onChange={(e) => setOfflineFile(e.target.files?.[0] ?? null)}
              />
              <button
                type="button"
                disabled={planning || !offlineFile}
                onClick={() => void startPlanOffline()}
              >
                Загрузить локальный .wpkg (офлайн, макс. {caps?.max_plugin_mb ?? 32} МБ)
              </button>
            </div>
          </div>

          {plan && (
            <div
              style={{
                marginTop: 16,
                padding: 14,
                border: "1px solid var(--color-border-subtle)",
                borderRadius: 8,
                display: "flex",
                flexDirection: "column",
                gap: 10,
              }}
            >
              <strong>План установки: {plan.root_id}</strong>
              {(plan.ram_warnings?.length ?? 0) > 0 && (
                <div className="error" role="alert">
                  {plan.ram_warnings!.map((w, i) => (
                    <div key={i}>{w}</div>
                  ))}
                </div>
              )}
              {(plan.warnings?.length ?? 0) > 0 && (
                <div className="info" role="alert">
                  {plan.warnings!.map((w, i) => (
                    <div key={i}>{w}</div>
                  ))}
                </div>
              )}
              {plan.nodes.map((n) => (
                <div key={n.id} style={{ padding: "8px 0", borderTop: "1px solid var(--color-border-subtle)" }}>
                  <div style={{ display: "flex", gap: 8, flexWrap: "wrap", alignItems: "center" }}>
                    <strong>{n.name}</strong>
                    <span className="muted">
                      {n.id} · v{n.version}
                      {n.update && n.prev_version ? ` (обновление с v${n.prev_version})` : ""}
                    </span>
                    <span className={"tag " + (n.signed ? "active" : "disabled")}>
                      {n.signed ? "Ed25519ph" : "Без подписи"}
                    </span>
                    <span className="tag">{n.memory_mb} МБ RAM</span>
                  </div>
                  <div className="muted" style={{ fontSize: "var(--text-xs)", marginTop: 4, wordBreak: "break-all" }}>
                    Источник: {n.source}
                    {n.pubkey ? ` · Ключ: ${n.pubkey}` : ""}
                  </div>
                  {(n.capabilities?.length ?? 0) > 0 && (
                    <div style={{ display: "flex", gap: 6, flexWrap: "wrap", marginTop: 6 }}>
                      {n.capabilities!.map((c) => (
                        <span className="tag" key={c} style={{ height: 22, fontSize: 12 }}>
                          {CAP_RU[c] ?? c}
                        </span>
                      ))}
                    </div>
                  )}
                </div>
              ))}
              <form
                onSubmit={(e) => {
                  e.preventDefault();
                  void commitInstall();
                }}
                style={{ display: "flex", gap: 8, flexWrap: "wrap", alignItems: "center", marginTop: 6 }}
              >
                <input
                  type="password"
                  aria-label="Пароль администратора для подтверждения установки"
                  autoComplete="current-password"
                  placeholder="Пароль администратора для подтверждения"
                  value={installPass}
                  onChange={(e) => setInstallPass(e.target.value)}
                  required
                />
                <button type="submit" className="primary" disabled={installing || !installPass}>
                  {installing ? "Устанавливаем…" : "Установить"}
                </button>
                <button type="button" className="ghost" onClick={() => setPlan(null)}>
                  Отмена
                </button>
              </form>
            </div>
          )}
        </section>
      )}

      <div className="info" role="status">
        Изменение встроенных плагинов вступает в силу после перезапуска сервера. WASM-плагины переключаются сразу.
      </div>
      {err && <p className="error">{err}</p>}

      <div style={{ display: "flex", flexDirection: "column", gap: 12 }}>
        {items.map((p) => {
          const pendingRestart = !p.wasm && p.enabled !== p.active;
          return (
            <section className="card" key={p.id} style={{ marginBottom: 0 }}>
              <div className="row" style={{ margin: 0, alignItems: "flex-start", gap: 16 }}>
                <div style={{ flex: 1, minWidth: 0 }}>
                  <div style={{ display: "flex", flexWrap: "wrap", alignItems: "center", gap: 8 }}>
                    <strong style={{ fontSize: "var(--text-base)" }}>{p.name || p.id}</strong>
                    <span className="muted" style={{ fontSize: "var(--text-xs)" }}>
                      {p.id} · v{p.version}
                    </span>
                    <span className={"tag " + (p.active ? "active" : "disabled")}>{p.active ? "Активен" : "Отключён"}</span>
                    {p.wasm && <span className="tag">WASM</span>}
                    {pendingRestart && <span className="tag">Ожидает перезапуска</span>}
                    {p.essential && <span className="tag">Обязательный</span>}
                  </div>
                  {p.load_error && (
                    <p className="error" style={{ margin: "6px 0" }}>
                      Изолирован при старте: {p.load_error}
                    </p>
                  )}
                  {p.description && (
                    <p className="muted" style={{ margin: "6px 0 8px", fontSize: "var(--text-sm)" }}>
                      {BUILTIN_DESCRIPTION[p.id] ?? p.description}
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
                    <button
                      type="button"
                      className={p.enabled ? "" : "primary"}
                      disabled={p.essential || busy === p.id}
                      aria-pressed={p.enabled}
                      onClick={() => void toggle(p)}
                    >
                      {busy === p.id ? "Сохраняем…" : p.enabled ? "Отключить" : "Включить"}
                    </button>
                    {p.wasm && installEnabled && (
                      <button
                        type="button"
                        className="ghost sm"
                        onClick={() => {
                          setRemoveTarget(removeTarget === p.id ? null : p.id);
                          setRemovePass("");
                        }}
                      >
                        Удалить
                      </button>
                    )}
                  </div>
                  {p.essential && <span className="help">Нельзя отключить</span>}
                  {p.wasm && <span className="help">Песочница wazero</span>}
                </div>
              </div>

              {removeTarget === p.id && (
                <form
                  style={{
                    marginTop: 12,
                    paddingTop: 12,
                    borderTop: "1px solid var(--color-border-subtle)",
                    display: "flex",
                    flexDirection: "column",
                    gap: 8,
                  }}
                  onSubmit={(e) => {
                    e.preventDefault();
                    void confirmRemove(p.id);
                  }}
                >
                  <label className="inline">
                    <input type="checkbox" checked={removePurge} onChange={(e) => setRemovePurge(e.target.checked)} />
                    <span>Удалить данные и настройки плагина (purge)</span>
                  </label>
                  <label className="inline">
                    <input type="checkbox" checked={removeCascade} onChange={(e) => setRemoveCascade(e.target.checked)} />
                    <span>Удалить зависимые плагины (cascade)</span>
                  </label>
                  <div style={{ display: "flex", gap: 8, flexWrap: "wrap" }}>
                    <input
                      type="password"
                      aria-label="Пароль администратора для подтверждения удаления"
                      autoComplete="current-password"
                      placeholder="Пароль администратора"
                      value={removePass}
                      onChange={(e) => setRemovePass(e.target.value)}
                      required
                    />
                    <button type="submit" className="primary sm" disabled={removing || !removePass}>
                      {removing ? "Удаляем…" : "Подтвердить удаление"}
                    </button>
                    <button type="button" className="ghost sm" onClick={() => setRemoveTarget(null)}>
                      Отмена
                    </button>
                  </div>
                </form>
              )}

              {openSettings === p.id && p.settings_schema?.properties && (
                <form
                  style={{
                    marginTop: 14,
                    paddingTop: 14,
                    borderTop: "1px solid var(--color-border-subtle)",
                    display: "flex",
                    flexDirection: "column",
                    gap: 10,
                  }}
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

      <section className="card" style={{ marginTop: 18 }}>
        <h2 style={{ marginTop: 0 }}>Каталоги плагинов (catalog.json)</h2>
        {installEnabled && (
          <div style={{ display: "flex", gap: 8, flexWrap: "wrap", marginBottom: 14 }}>
            <input
              type="url"
              style={{ flex: 1, minWidth: 240 }}
              aria-label="HTTPS URL подписанного каталога плагинов (catalog.json)"
              spellCheck={false}
              placeholder="https://.../catalog.json"
              value={catalogURL}
              onChange={(e) => setCatalogURL(e.target.value)}
            />
            <button type="button" disabled={catalogBusy || !catalogURL.trim()} onClick={() => void addCatalog()}>
              Подключить каталог
            </button>
          </div>
        )}
        {catalogs.length === 0 ? (
          <p className="muted">Подключённых каталогов нет.</p>
        ) : (
          <div style={{ display: "flex", flexDirection: "column", gap: 12 }}>
            {catalogs.map((c) => (
              <div key={c.id} style={{ paddingTop: 10, borderTop: "1px solid var(--color-border-subtle)" }}>
                <div style={{ display: "flex", gap: 8, flexWrap: "wrap", alignItems: "center", justifyContent: "space-between" }}>
                  <div style={{ display: "flex", gap: 8, flexWrap: "wrap", alignItems: "center" }}>
                    <strong>{c.name}</strong>
                    <span className="muted">
                      {c.id} · serial {c.serial}
                    </span>
                    {c.expired && <span className="tag disabled">Каталог просрочен</span>}
                  </div>
                  {installEnabled && (
                    <div style={{ display: "flex", gap: 6 }}>
                      <button type="button" className="ghost sm" disabled={catalogBusy} onClick={() => void refreshCatalog(c.id)}>
                        Обновить
                      </button>
                      <button type="button" className="ghost sm" disabled={catalogBusy} onClick={() => void removeCatalog(c.id)}>
                        Удалить
                      </button>
                    </div>
                  )}
                </div>
                {c.plugins.length > 0 && (
                  <div style={{ display: "flex", flexDirection: "column", gap: 6, marginTop: 8 }}>
                    {c.plugins.map((cp) => (
                      <div key={cp.id} style={{ display: "flex", gap: 8, alignItems: "center", justifyContent: "space-between" }}>
                        <span>
                          <strong>{cp.name}</strong> <span className="muted">v{cp.version}</span>
                          {cp.description ? ` — ${cp.description}` : ""}
                        </span>
                        {installEnabled && !c.expired && (
                          <button
                            type="button"
                            className="sm"
                            disabled={planning}
                            onClick={() => void startPlanFromSource(cp.source)}
                          >
                            Установить
                          </button>
                        )}
                      </div>
                    ))}
                  </div>
                )}
              </div>
            ))}
          </div>
        )}
      </section>
    </>
  );
}
