let csrf = "";
export const setCsrf = (t: string) => {
  csrf = t;
};

let unauthorized: () => void = () => {};
export const onUnauthorized = (fn: () => void) => {
  unauthorized = fn;
};

export class ApiError extends Error {
  constructor(public status: number, message: string) {
    super(message);
  }
}

export async function api<T = void>(method: string, path: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = {};
  let payload: BodyInit | undefined;
  if (body instanceof FormData) {
    payload = body;
  } else if (body !== undefined) {
    headers["Content-Type"] = "application/json";
    payload = JSON.stringify(body);
  }
  if (method !== "GET") headers["X-CSRF-Token"] = csrf;
  const res = await fetch("/api/v1" + path, { method, headers, body: payload, credentials: "same-origin" });
  if (res.status === 204) return undefined as T;
  const data = await res.json().catch(() => null);
  if (!res.ok) {
    // A 401 on anything but the login/setup/me probes means the session ended.
    if (res.status === 401 && !path.startsWith("/auth/")) unauthorized();
    throw new ApiError(res.status, (data && data.error) || res.statusText);
  }
  return data as T;
}

export interface Me {
  id: number;
  username: string;
  role: string;
  perms?: Record<string, boolean>;
  default_byline?: string;
}
export interface Session {
  user: Me;
  csrf: string;
}
export interface Item {
  id: number;
  kind: "post" | "page";
  slug: string;
  title: string;
  body_md?: string;
  status: "draft" | "published";
  version: number; // counts saves; updates must send the one that was loaded
  byline: string; // the author's nickname shown on the site; the login (author_name) is never public
  author_name: string;
  updated_at: number;
  published_at: number | null;
  rubric_id: number | null;
  dek?: string;
  cover_media?: string;
  cover_caption?: string;
  placement: number;
}
export type RubricColor = "blue" | "green" | "purple" | "teal" | "brown" | "olive" | "slate" | "crimson";
export interface Rubric {
  id: number;
  slug: string;
  name: string;
  color: RubricColor;
  position: number;
  items: number;
}
export interface SiteSettings {
  site_title: string;
  site_description: string;
  base_url: string;
  content_lang: string;
  timezone: string;
}
export const RUBRIC_COLORS: { id: RubricColor; label: string }[] = [
  { id: "blue", label: "Синий" },
  { id: "green", label: "Зелёный" },
  { id: "purple", label: "Сливовый" },
  { id: "teal", label: "Морской" },
  { id: "brown", label: "Терракота" },
  { id: "olive", label: "Оливковый" },
  { id: "slate", label: "Индиго" },
  { id: "crimson", label: "Бордовый" },
];
export const PLACEMENT_RU: Record<number, string> = { 0: "Нет", 1: "Главное", 2: "Важное" };
export interface MediaItem {
  id: number;
  url: string;
  filename: string;
  mime: string;
  size: number;
  width: number;
  height: number;
  uploader_id: number;
}
export interface User {
  id: number;
  username: string;
  role: string;
  disabled: boolean;
  created_at: number;
}
export interface PluginSchemaProp {
  type?: string;
  title?: string;
  description?: string;
  enum?: string[];
  default?: unknown;
}

export interface PluginSettingsSchema {
  properties?: Record<string, PluginSchemaProp>;
}

export interface PluginInfo {
  id: string;
  name: string;
  version: string;
  description: string;
  capabilities: string[];
  provides?: string[];
  requires?: string[];
  enabled: boolean;
  active: boolean;
  essential: boolean;
  wasm?: boolean;
  source?: string;
  pubkey?: string;
  load_error?: string;
  settings_schema?: PluginSettingsSchema;
}

export interface PluginCapabilities {
  install_enabled: boolean;
  max_plugin_mb: number;
}

export interface InstallPlanNode {
  id: string;
  name: string;
  version: string;
  source: string;
  pubkey?: string;
  content_sha256: string;
  signed: boolean;
  capabilities?: string[];
  memory_mb: number;
  update?: boolean;
  prev_version?: string;
}

export interface InstallPlan {
  plan_id: string;
  root_id: string;
  nodes: InstallPlanNode[];
  warnings?: string[];
  ram_warnings?: string[];
  expires_at: string;
}

export interface CatalogPlugin {
  id: string;
  name: string;
  description?: string;
  version: string;
  source: string;
  pubkey: string;
  min_host_ram_mb?: number;
}

export interface CatalogInfo {
  id: string;
  name: string;
  url: string;
  pubkey: string;
  serial: number;
  expires_at: string;
  expired: boolean;
  plugins: CatalogPlugin[];
}

// Alt text proposed for an uploaded image: the file name without its extension.
// It is only a start: the text stays editable in the editor.
export const altText = (filename: string) => filename.replace(/\.[^.]+$/, "").replace(/[[\]]/g, "").trim() || "изображение";

// mergeById appends a fetched page to what is shown, skipping rows that moved
// between pages while the list was open.
export function mergeById<T extends { id: number }>(have: T[], more: T[]): T[] {
  const seen = new Set(have.map((x) => x.id));
  return have.concat(more.filter((x) => !seen.has(x.id)));
}

export const can = (me: Me, perm: string) => !!(me.perms && (me.perms["*"] || me.perms[perm]));
export const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));
export const ROLE_RU: Record<string, string> = { admin: "администратор", editor: "редактор", author: "автор" };

// fmtDate shows "сегодня, 09:40", "вчера, 21:10", or "24 ноября" (with the year for another year).
export function fmtDate(ts: number | null): string {
  if (!ts) return "—";
  const d = new Date(ts * 1000);
  const now = new Date();
  const day = (x: Date) => Math.floor(new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime() / 86400000);
  const time = d.toLocaleTimeString("ru-RU", { hour: "2-digit", minute: "2-digit" });
  if (day(d) === day(now)) return `сегодня, ${time}`;
  if (day(d) === day(now) - 1) return `вчера, ${time}`;
  const date = d.toLocaleDateString("ru-RU", d.getFullYear() === now.getFullYear() ? { day: "numeric", month: "long" } : { day: "numeric", month: "long", year: "numeric" });
  return date;
}
