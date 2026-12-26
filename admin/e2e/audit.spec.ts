import { expect, test, type BrowserContext, type Page } from "@playwright/test";
import { spawn, execFileSync, type ChildProcess } from "node:child_process";
import fs from "node:fs";
import net from "node:net";
import os from "node:os";
import path from "node:path";

const BIN = path.resolve(process.cwd(), "../bin/oblivion");
const ADMIN_PASS = "TestAdminPass!12345";

function getFreePort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.listen(0, "127.0.0.1", () => {
      const addr = srv.address();
      if (!addr || typeof addr === "string") return reject(new Error("no port"));
      const port = addr.port;
      srv.close(() => resolve(port));
    });
    srv.on("error", reject);
  });
}

async function waitForHealth(baseURL: string) {
  const deadline = Date.now() + 10_000;
  while (Date.now() < deadline) {
    try {
      const r = await fetch(`${baseURL}/healthz`);
      if (r.ok) return;
    } catch {
      // retry
    }
    await new Promise((r) => setTimeout(r, 100));
  }
  throw new Error("oblivion server did not become healthy in time");
}

let tmpDir = "";
let baseURL = "";
let adminURL = "";
let server: ChildProcess | null = null;
let authState: Awaited<ReturnType<BrowserContext["storageState"]>> | undefined;

test.beforeAll(async ({ browser }) => {
  if (!fs.existsSync(BIN)) {
    throw new Error(`Missing binary at ${BIN}. Run "make admin && make build" first.`);
  }
  tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "oblivion-e2e-"));
  const port = await getFreePort();
  baseURL = `http://127.0.0.1:${port}`;

  const logs: string[] = [];
  server = spawn(BIN, [], {
    env: {
      ...process.env,
      OBLIVION_LISTEN: `127.0.0.1:${port}`,
      OBLIVION_DATA_DIR: tmpDir,
      OBLIVION_SECURE_COOKIE: "false",
      OBLIVION_LOG_LEVEL: "info",
    },
    stdio: ["ignore", "pipe", "pipe"],
  });
  server.stdout?.on("data", (d) => logs.push(String(d)));
  server.stderr?.on("data", (d) => logs.push(String(d)));

  await waitForHealth(baseURL);
  const setupMatch = logs.join("").match(/token=([a-zA-Z0-9_-]+)/);
  if (!setupMatch) {
    throw new Error(`Could not find setup_token in server logs:\n${logs.join("")}`);
  }
  const setupToken = setupMatch[1];

  const adminPath = execFileSync(BIN, ["admin-path"], {
    env: { ...process.env, OBLIVION_DATA_DIR: tmpDir },
    encoding: "utf8",
  }).trim();
  adminURL = `${baseURL}${adminPath}`;

  // Create the first admin through the real setup form and reuse session cookies.
  const ctx = await browser.newContext({ locale: "ru-RU" });
  const page = await ctx.newPage();
  await page.goto(adminURL);
  await page.getByLabel("Код установки").fill(setupToken);
  await page.getByLabel("Имя пользователя").fill("admin");
  await page.getByLabel("Пароль").fill(ADMIN_PASS);
  await page.getByRole("button", { name: "Создать аккаунт" }).click();
  await page.getByRole("heading", { name: "Здравствуйте, admin" }).waitFor({ timeout: 10_000 });
  authState = await ctx.storageState();
  await ctx.close();
});

test.afterAll(async () => {
  if (server && !server.killed) {
    server.kill("SIGTERM");
    await new Promise((resolve) => {
      server!.once("exit", resolve);
      setTimeout(resolve, 3_000);
    });
  }
  if (tmpDir) {
    fs.rmSync(tmpDir, { recursive: true, force: true });
  }
});

async function openAdmin(page: Page, hash = "#/") {
  await page.goto(`${adminURL}${hash}`);
}

test.describe("Oblivion audit regressions", () => {
  test.use({ storageState: undefined });

  test.beforeEach(async ({ context }) => {
    if (authState?.cookies?.length) {
      await context.addCookies(authState.cookies);
    }
  });

  test("#1 settings save does not overwrite newer typing", async ({ page }) => {
    await openAdmin(page, "#/settings");
    const titleInput = page.getByLabel("Название сайта");
    await titleInput.waitFor();
    await titleInput.fill("Первая версия");

    let releasePut!: () => void;
    const putStarted = new Promise<void>((resolve) => {
      page.route("**/api/v1/content/settings", async (route) => {
        if (route.request().method() !== "PUT") return route.continue();
        resolve();
        await new Promise<void>((r) => { releasePut = r; });
        await route.continue();
      });
    });

    await page.getByRole("button", { name: "Сохранить настройки" }).click();
    await putStarted;
    await titleInput.fill("Вторая версия");
    releasePut();

    await page.getByText("Сохранено").waitFor({ timeout: 5_000 });
    await expect(titleInput).toHaveValue("Вторая версия");

    await page.unroute("**/api/v1/content/settings");
    await page.getByRole("button", { name: "Сохранить настройки" }).click();
    await page.reload();
    await expect(page.getByLabel("Название сайта")).toHaveValue("Вторая версия");
  });

  test("#3 preview shows error and retry instead of stale text; no requests when closed", async ({ page }) => {
    let previewCalls = 0;
    let abortNext = false;
    await page.route("**/api/v1/content/preview", async (route) => {
      previewCalls++;
      if (abortNext) return route.abort("failed");
      return route.continue();
    });

    await openAdmin(page, "#/content/new?kind=post");
    const body = page.getByRole("textbox", { name: "Текст в Markdown" });
    await body.waitFor();
    await body.fill("Первый вариант");
    await page.waitForTimeout(600);
    expect(previewCalls).toBe(0);

    await page.getByRole("button", { name: "Предпросмотр" }).click();
    await expect(page.locator(".preview")).toContainText("Первый вариант", { timeout: 5_000 });

    abortNext = true;
    await page.getByRole("button", { name: "Назад к тексту" }).click();
    await body.fill("Второй вариант");
    await page.getByRole("button", { name: "Предпросмотр" }).click();
    await expect(page.getByRole("button", { name: "Повторить" })).toBeVisible({ timeout: 5_000 });
    await expect(page.locator(".preview")).not.toContainText("Первый вариант");

    abortNext = false;
    await page.getByRole("button", { name: "Повторить" }).click();
    await expect(page.locator(".preview")).toContainText("Второй вариант", { timeout: 5_000 });
  });

  test("#6 out-of-order list filter responses keep latest filter", async ({ page }) => {
    let releaseFirst!: () => void;
    let seenPublished = false;
    await page.route("**/api/v1/content/items?*", async (route) => {
      const url = new URL(route.request().url());
      const st = url.searchParams.get("status");
      if (st === "published" && !seenPublished) {
        seenPublished = true;
        await new Promise<void>((r) => { releaseFirst = r; });
        return route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify([{
            id: 9001, kind: "post", slug: "stale-a", title: "Устаревший ответ A",
            status: "published", author_id: 1, author_name: "admin",
            created_at: 1, updated_at: 1, published_at: 1, version: 1, byline: "",
            rubric_id: null, dek: "", cover_media: "", cover_caption: "", placement: 0,
          }]),
        });
      }
      if (st === "draft") {
        return route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify([{
            id: 9002, kind: "post", slug: "fresh-b", title: "Актуальный ответ B",
            status: "draft", author_id: 1, author_name: "admin",
            created_at: 2, updated_at: 2, published_at: null, version: 1, byline: "",
            rubric_id: null, dek: "", cover_media: "", cover_caption: "", placement: 0,
          }]),
        });
      }
      return route.continue();
    });

    await openAdmin(page, "#/content?kind=post");
    const statusFilter = page.getByLabel("Фильтр по статусу");
    await statusFilter.selectOption("published");
    await page.waitForTimeout(100);
    await statusFilter.selectOption("draft");
    await expect(page.getByText("Актуальный ответ B")).toBeVisible();
    releaseFirst?.();
    await page.waitForTimeout(200);
    await expect(page.getByText("Актуальный ответ B")).toBeVisible();
    await expect(page.getByText("Устаревший ответ A")).toHaveCount(0);
  });

  test("#7 version conflict shows diff comparison", async ({ page, context }) => {
    await openAdmin(page, "#/content/new?kind=post");
    const title = page.getByRole("textbox", { name: "Заголовок", exact: true });
    await title.fill("Исходный заголовок");
    await page.getByRole("textbox", { name: "Текст в Markdown" }).fill("Исходный текст");
    await page.getByRole("button", { name: "Сохранить", exact: true }).click();
    await page.waitForURL(/#\/content\/\d+/);
    const editHash = new URL(page.url()).hash;

    // Second tab modifies the same article first.
    const tab2 = await context.newPage();
    await tab2.goto(`${adminURL}${editHash}`);
    const title2 = tab2.getByRole("textbox", { name: "Заголовок", exact: true });
    await title2.waitFor();
    await title2.fill("Заголовок второго автора");
    await tab2.getByRole("button", { name: "Сохранить", exact: true }).click();
    await tab2.getByText("Все изменения сохранены").waitFor({ timeout: 5_000 });
    await tab2.close();

    // First tab tries to save stale version -> must show diff instead of blind overwrite.
    await title.fill("Заголовок первого автора");
    await page.getByRole("button", { name: "Сохранить", exact: true }).click();
    await expect(page.getByText("Материал уже изменили, пока вы его правили")).toBeVisible();
    await expect(page.locator(".warn pre").filter({ hasText: "Заголовок второго автора" })).toBeVisible();
    await expect(page.locator(".warn pre").filter({ hasText: "Заголовок первого автора" })).toBeVisible();
    await expect(page.getByRole("button", { name: "Скопировать мой текст" })).toBeVisible();
  });

  test("#8 mobile plugins page has no horizontal overflow and Russian descriptions", async ({ page }) => {
    for (const width of [360, 390]) {
      await page.setViewportSize({ width, height: 850 });
      await openAdmin(page, "#/plugins");
      await page.getByRole("heading", { name: "Плагины" }).waitFor();
      await expect(page.getByText("Пользователи, сеансы, роли и защита входа.")).toBeVisible();
      const overflow = await page.evaluate(() => ({
        scrollWidth: document.documentElement.scrollWidth,
        innerWidth: window.innerWidth,
      }));
      expect(overflow.scrollWidth).toBeLessThanOrEqual(overflow.innerWidth);
    }
  });

  test("mobile a11y: no horizontal overflow on core admin screens at 360px", async ({ page }) => {
    await page.setViewportSize({ width: 360, height: 850 });
    for (const hash of ["#/", "#/rubrics", "#/media", "#/users", "#/settings", "#/plugins", "#/account"]) {
      await openAdmin(page, hash);
      await page.waitForTimeout(250);
      const overflow = await page.evaluate(() => ({
        scrollWidth: document.documentElement.scrollWidth,
        innerWidth: window.innerWidth,
      }));
      expect(overflow.scrollWidth, `overflow on ${hash}`).toBeLessThanOrEqual(overflow.innerWidth);
    }
  });
});
