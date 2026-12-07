// Isolated browser regression: API routes are fixtures, never real mutations.
// CLI: node scripts/test-standalone-ui.mjs <loopback-admin-origin> [playwright-directory]
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { createServer } from "node:http";
import { readFile, readdir, mkdir, writeFile } from "node:fs/promises";
import { homedir } from "node:os";

export async function verifyWorkbench(browser, origin) {
  const endpoint = new URL(origin);
  assert(["127.0.0.1", "localhost", "[::1]"].includes(endpoint.hostname), "A loopback UI origin is required");
  const context = await browser.newContext({ viewport: { width: 1440, height: 1000 } });
  const page = await context.newPage();
  const uncaught = [];
  const geometryEvidence = [], evidenceDir = process.env.ZAMAP_UI_EVIDENCE_DIR;
  if (evidenceDir) await mkdir(evidenceDir, { recursive: true });
  page.on("pageerror", (error) => uncaught.push(error.message));
  let readsFail = false, readsInvalid = false, posts = 0, sessionRequests = 0, agentsFixture = false;
  const productWrites = [];
  const models = ["small", "vision"].map((id) => ({ id, provider_id: "p", public_id: "fixture/" + id, upstream_model: id, enabled: true, vision: id === "vision" }));
  const providers = [{ id: "p", slug: "fixture", name: "UI Fixture", base_url: "http://127.0.0.1:9/v1", enabled: true, auth_type: "none" }];
  const agents = [
    { id: "codex", name: "Codex", protocol: "codex", exists: true, support: "full", config_path: "~/.codex/config.toml", current: { model: "fixture/small", base_url: "http://127.0.0.1:19080/v1" }, notes: [] },
    { id: "opencode", name: "OpenCode", protocol: "opencode", exists: true, support: "full", config_path: "~/.config/opencode/opencode.json", current: { model: "fixture/small", base_url: "http://127.0.0.1:19080/v1" }, notes: [] }
  ];
  const fixtures = {
    "/admin/session": { csrf_token: "csrf_ui_fixture" },
    "/admin/state": { generation: 1, ready: true, repair: "", providers: 1, models: 2, enabled_models: 2, client_keys: 0 },
    "/admin/providers": { providers },
    "/admin/models": { models },
    "/admin/client-keys": { client_keys: [] },
    "/admin/routing-groups": { routing_groups: [] },
    "/admin/usage": { window: { minute_requests: 0, day_requests: 0, day_tokens: 0 }, rows: [], cooldowns: [] },
    "/admin/privacy": { settings: { enabled: false, action: "mask", categories: ["email"], custom_words: [] }, events: [], available_categories: ["email"] },
    "/admin/middleware": { settings: { enabled: false, model_mappings: {}, system_prompt: "" } },
    "/admin/agents": { data: [], models: [], default_base_url: "http://127.0.0.1:19080" },
    "/admin/sessions": { sessions: [], sources: [] },
    "/admin/library": { assets: [], targets: [], bindings: [] },
    "/admin/profiles": { data: [] },
    "/admin/presets": { data: [{ slug: "deepseek", name: "DeepSeek", kind: "openai_compatible", auth_type: "bearer", base_url: "https://api.deepseek.com/v1", category: "vendor" }] },
    "/admin/bills": { data: [{ model: "fixture/small", requests: 4, usd: 1, cny: 7.2, unpriced_requests: 2 }] },
    "/admin/prices": { data: [] },
    "/admin/memory": [],
    "/admin/sync/config": {},
    "/admin/otlp": { enabled: false },
    "/admin/tools/config": { sources: [] },
    "/admin/routing/trace": { traces: [{ requested_model: "auto", selected_model: "fixture/small", strategy: "cheap", matched_rule: "code-intent", intent: "coding", affinity_hit: true, latency_ms: 42, status: "success" }] },
    "/admin/privacy/records": { records: [{ key_id: "key_1", action: "mask", categories: ["email"], count: 1, masked_preview: "{\"text\":\"[REDACTED]\"}" }] },
    "/admin/lan/info": { lan_enabled: false, primary_url: "http://127.0.0.1:19080", urls: ["http://127.0.0.1:19080"], snippets: {}, qr_svg: "<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 21 21\" width=\"160\" height=\"160\"><rect width=\"21\" height=\"21\" fill=\"#fff\"/></svg>" },
    "/admin/platform/status": { os: "windows", version: "0.1.0", autostart: { enabled: false }, keepawake: { enabled: false } },
    "/admin/platform/check-update": { current_version: "0.1.0", latest_version: "0.2.0", update_available: true },
    "/admin/agents/versions": { data: [{ agent: "claude-code", binary: "claude", installed: true, version: "2.1.0", upgrade_command: "npm i -g @anthropic-ai/claude-code@latest" }] }
  };
  await page.route("**/admin/**", async (route) => {
    const url = new URL(route.request().url());
    const path = url.pathname;
    if (["/admin/", "/admin/index.html", "/admin/style.css", "/admin/workbench.js", "/admin/app.js", "/admin/icon.svg", "/admin/manifest.webmanifest"].includes(path)) return route.continue();
    const method = route.request().method();
    if (["POST", "PUT", "PATCH", "DELETE"].includes(method) && path !== "/admin/session" && path !== "/admin/providers") {
      const body = route.request().postDataJSON() || {};
      productWrites.push({ path, method, body, csrf: route.request().headers()["x-csrf-token"] });
      if (path === "/admin/profiles" && method === "POST") fixtures[path].data = [{ name: body.name, agents: { codex: { model: "fixture/small" } } }];
      if (path.startsWith("/admin/profiles/") && method === "DELETE") fixtures["/admin/profiles"].data = [];
      if (path === "/admin/presets/import-link" && !body.confirm) return route.fulfill({ json: { preview: { slug: "import-fixture", name: "Import fixture", kind: "openai_compatible", base_url: "https://example.invalid/v1", api_key: "never-display-this-key" } } });
      if (path === "/admin/library" && method === "POST") fixtures[path].assets.push({ ...body, id: body.kind, enabled: true });
      if (path === "/admin/routing-groups" && method === "POST") fixtures[path].routing_groups = [body];
      if (path === "/admin/prices" && method === "PUT") fixtures[path].data = [body];
      return route.fulfill({ json: { saved: true, synced: true } });
    }
    if (path === "/admin/providers" && route.request().method() === "POST") {
      posts++;
      await new Promise((done) => setTimeout(done, 180));
      return route.fulfill({ status: 422, json: { error: { code: "fixture_invalid", message: "Fixture validation" } } });
    }
    if (path === "/admin/providers" && readsFail) return route.fulfill({ status: 503, json: { error: { code: "fixture_unavailable" } } });
    if (path === "/admin/providers" && readsInvalid) return route.fulfill({ status: 200, contentType: "text/html", body: "<h1>Not JSON</h1>" });
    if (path === "/admin/agents" && agentsFixture) return route.fulfill({ json: { data: [...agents, { id: "missing-agent", name: "Undetected", exists: false }], drift: { codex: { connected: true, drifted: true } }, models: ["fixture/small", "fixture/vision"], default_base_url: "http://127.0.0.1:19080" } });
    if (path === "/admin/agents/codex/backups") {
      await new Promise((done) => setTimeout(done, 350));
      return route.fulfill({ json: { data: [{ id: "backup-codex-old", existed: true }] } });
    }
    if (path === "/admin/agents/opencode/backups") {
      await new Promise((done) => setTimeout(done, 10));
      return route.fulfill({ json: { data: [{ id: "backup-opencode-new", existed: true }] } });
    }
    if (path === "/admin/sessions" && url.searchParams.has("q")) {
      sessionRequests++;
      const query = url.searchParams.get("q");
      await new Promise((done) => setTimeout(done, query === "old" ? 350 : 10));
      return route.fulfill({ json: { sessions: [{ title: query, source: "codex", turns: 1 }], sources: [] } });
    }
    if (fixtures[path]) return route.fulfill({ json: fixtures[path] });
    return route.fulfill({ status: 404, json: { error: { code: "ui_fixture_route_missing" } } });
  });
  await page.addInitScript(() => {
    window.__soundProbe = { starts: 0, gains: [], frequencies: [] };
    const Native = window.AudioContext;
    if (!Native) return;
    window.AudioContext = class extends Native {
      createOscillator() {
        const node = super.createOscillator(), start = node.start.bind(node);
        node.start = (time) => { window.__soundProbe.starts++; start(time); };
        for (const key of ["setValueAtTime", "exponentialRampToValueAtTime"]) {
          const call = node.frequency[key].bind(node.frequency);
          node.frequency[key] = (...args) => { window.__soundProbe.frequencies.push([key, ...args]); return call(...args); };
        }
        return node;
      }
      createGain() {
        const node = super.createGain();
        for (const key of ["setValueAtTime", "exponentialRampToValueAtTime"]) {
          const call = node.gain[key].bind(node.gain);
          node.gain[key] = (...args) => { window.__soundProbe.gains.push([key, ...args]); return call(...args); };
        }
        return node;
      }
    };
  });
  const nav = async (view) => {
    await page.locator('#app-nav button[data-view="' + view + '"]').click();
    await page.waitForFunction((view) => document.querySelector('.app-section[data-view="' + view + '"]').hidden === false && document.querySelector("#pixel-transition").hidden, view);
  };
  const soundCount = () => page.evaluate(() => window.__soundProbe.starts);
  try {
    await page.goto(new URL("/admin/", endpoint).href);
    await page.locator("#console-view").waitFor({ state: "visible" });
    await page.waitForFunction(() => document.querySelector("#gateway-base-url").textContent.includes("19080/v1"));
    assert.equal(await page.locator("#stat-repair").innerText(), "无需");
    assert.equal(await page.locator("#stat-models-hint").innerText(), "启用 2");
    const views = await page.locator("#app-nav button").evaluateAll((nodes) => nodes.map((node) => node.dataset.view));
    assert.equal(views.length, 12);
    await page.locator('#app-nav button[data-view="agents"]').click();
    await page.waitForFunction(() => document.querySelector("#pixel-transition").dataset.phase === "cover");
    assert.equal(await page.locator('.app-section[data-view="overview"]').evaluate((node) => node.hidden), false, "old view must remain until the grid covers it");
    await page.waitForFunction(() => document.querySelector("#pixel-transition").hidden);
    assert.equal(await page.evaluate(() => document.querySelector("#main") === document.activeElement), true);
    await nav("overview");
    for (const width of [1440, 1024, 768, 430, 390, 360, 320]) {
      await page.setViewportSize({ width, height: 900 });
      for (const view of views) {
        if (width <= 720) await page.locator("#menu-toggle").click();
        await nav(view);
        const layout = await page.evaluate(() => ({
          visible: [...document.querySelectorAll(".app-section")].filter((node) => !node.hidden).map((node) => node.dataset.view),
          overflow: document.querySelector("#main").scrollWidth > document.querySelector("#main").clientWidth + 1,
          locked: document.querySelector(".app-workspace").inert,
          viewport: [innerWidth, innerHeight],
          main: document.querySelector("#main").getBoundingClientRect().toJSON(),
          controls: [...document.querySelectorAll(".product-panel button")].filter((node) => node.getClientRects().length).map((node) => ({ text: node.textContent, ...node.getBoundingClientRect().toJSON() }))
        }));
        assert.deepEqual(layout.visible, [view]);
        assert.equal(layout.overflow, false, width + " " + view);
        assert.equal(layout.locked, false);
        geometryEvidence.push({ width, view, ...layout });
        if (width <= 430) for (const control of layout.controls) { assert(control.width >= 44 && control.height >= 44, control.text + " touch target"); assert(control.left >= -1 && control.right <= width + 1, control.text + " must fit viewport"); }
        if (evidenceDir && [1440, 320].includes(width) && ["agents", "providers", "usage", "host"].includes(view)) await page.screenshot({ path: resolve(evidenceDir, `${view}-${width}.png`) });
      }
    }
    await page.locator("#menu-toggle").click();
    await page.keyboard.press("Escape");
    assert.equal(await page.locator("#menu-toggle").evaluate((node) => document.activeElement === node), true);
    await page.setViewportSize({ width: 1440, height: 1000 });
    await nav("middleware");
    assert((await page.locator("#middleware-prompt").boundingBox()).width > 400, "Prompt editor must not collapse into a single grid column");

    await nav("models");
    await page.locator("#model-search").fill("vision");
    assert.equal(await page.locator("#model-search-count").innerText(), "1 / 2 个模型");
    await page.locator("#model-search").fill("<script>");
    assert(await page.locator("#model-search-empty").isVisible());
    await page.locator("#model-search").fill("");

    await nav("providers");
    await page.locator("#provider-slug").fill("draft");
    await page.locator("#provider-name").fill("Keep my draft");
    await page.locator("#provider-base-url").fill("http://127.0.0.1:9/v1");
    await page.locator("#provider-submit").click();
    assert(await page.locator("#provider-slug").isDisabled());
    await page.locator("#provider-form").dispatchEvent("submit");
    await page.waitForFunction(() => !document.querySelector("#provider-submit").disabled);
    assert.equal(posts, 1);
    assert.equal(await page.locator("#provider-name").inputValue(), "Keep my draft");
    readsFail = true;
    await page.locator("#refresh-providers").click();
    await page.locator("#providers-body [data-refresh-error]").waitFor();
    assert.equal(await page.locator("#providers-body").getByText("UI Fixture", { exact: true }).count(), 1);
    readsFail = false; readsInvalid = true;
    await page.locator("#refresh-providers").click();
    await page.waitForFunction(() => document.querySelector("#providers-body [data-refresh-error]").textContent.includes("invalid_api_response"));
    assert.equal(await page.locator("#providers-body").getByText("UI Fixture", { exact: true }).count(), 1);
    readsInvalid = false;
    await page.locator("#refresh-providers").click();
    await page.waitForFunction(() => !document.querySelector("#providers-body [data-refresh-error]"));
    await nav("sessions");
    await page.locator("#session-query").fill("old");
    await page.locator("#session-query").press("Enter");
    await page.locator("#session-query").fill("new");
    await page.locator("#session-query").press("Enter");
    await page.waitForTimeout(450);
    assert((await page.locator("#sessions-body").innerText()).includes("new"));
    assert(!(await page.locator("#sessions-body").innerText()).includes("old"));
    assert.equal(sessionRequests, 2);

    agentsFixture = true;
    await nav("agents");
    await page.locator("#refresh-agents").click();
    await page.locator('button[data-agent-action="configure"][data-agent-id="codex"]').waitFor();
    await page.locator('button[data-agent-action="configure"][data-agent-id="codex"]').click();
    await page.waitForTimeout(20);
    await page.locator('button[data-agent-action="configure"][data-agent-id="opencode"]').click();
    await page.waitForFunction(() => document.querySelector("#agent-backups").innerText.includes("backup-opencode-new"));
    await page.waitForTimeout(450);
    const backupText = await page.locator("#agent-backups").innerText();
    assert(backupText.includes("backup-opencode-new"), "latest Agent backups must remain rendered");
    assert(!backupText.includes("backup-codex-old"), "stale Agent backup response must be discarded");
    await page.locator("#agent-cancel").click();

    await nav("providers");
    assert.equal(await page.locator("#provider-name").inputValue(), "Keep my draft");

    // New product surfaces must actually call the protected admin endpoints.
    page.on("dialog", (dialog) => dialog.accept());
    await nav("agents");
    assert(await page.locator("#agents-body").getByText("Drift · 外部修改").isVisible());
    assert.equal(await page.locator("#agents-body tr").count(), 2);
    await page.locator("#agent-scope").selectOption("all");
    assert.equal(await page.locator("#agents-body tr").count(), 3);
    await page.locator("#agent-search").fill("codex");
    assert.equal(await page.locator("#agents-body tr").count(), 1);
    await page.locator("#agents-body").getByText("Disconnect 还原", { exact: true }).click();
    await page.locator("#profile-name").fill("work");
    await page.locator("#profile-form button").click();
    await page.locator("#profiles-list").getByText("切换方案", { exact: true }).click();
    await page.locator("#profiles-list").getByText("删除方案", { exact: true }).click();
    await page.waitForFunction(() => document.querySelector("#profiles-list").textContent.includes("暂无记录"));
    await nav("providers");
    await page.locator("#provider-preset").selectOption("deepseek");
    assert.equal(await page.locator("#provider-slug").inputValue(), "deepseek");
    assert.equal(await page.locator("#provider-kind").inputValue(), "openai_compatible");
    await page.locator("#import-link").fill("zamap://import?slug=fixture&base_url=https://example.invalid/v1");
    await page.locator("#import-link-form button[type=submit]").click();
    await page.waitForFunction(() => !document.querySelector("#import-link-confirm").disabled);
    assert(!(await page.locator("#import-link-preview").innerText()).includes("never-display-this-key"));
    await page.locator("#import-link-confirm").click();
    await page.waitForFunction(() => document.querySelector("#import-link-confirm").disabled);
    await nav("library");
    for (const kind of ["instruction", "mcp_server", "skill", "subagent"]) {
      await page.locator("#library-kind").selectOption(kind);
      await page.locator("#library-name").fill(kind + "-fixture");
      await page.locator("#library-content").fill(kind === "mcp_server" ? '{"command":"fixture"}' : "Fixture content");
      await page.locator("#library-create").click();
      await page.waitForFunction(() => !document.querySelector("#library-create").disabled);
      assert((await page.locator("#library-body").innerText()).includes(kind + "-fixture"));
    }
    await nav("routing");
    await page.locator("#routing-group-name").fill("product-fixture");
    await page.locator("#routing-strategy").selectOption("pace");
    await page.locator("#routing-affinity").selectOption("strict");
    await page.locator(".routing-member-select").first().check();
    await page.locator("#routing-group-submit").click();
    await page.waitForFunction(() => document.querySelector("#routing-groups-body").textContent.includes("product-fixture"));
    await page.locator("#routing-groups-body").getByText("编辑", { exact: true }).click();
    assert.equal(await page.locator("#routing-strategy").inputValue(), "pace");
    assert.equal(await page.locator("#routing-affinity").inputValue(), "strict");
    await page.locator("#routing-strategy").selectOption("rotate");
    await page.locator("#routing-group-submit").click();
    await nav("usage");
    await page.locator("#bill-currency").selectOption("CNY");
    assert((await page.locator("#bills-status").innerText()).includes("7.200000 CNY"));
    await page.locator("#price-form").locator("..").locator("summary").click();
    await page.locator("#price-model").fill("custom/model");
    await page.locator("#price-input").fill("1.25");
    await page.locator("#price-output").fill("5");
    await page.locator("#price-form button").click();
    await page.waitForFunction(() => document.querySelector("#prices-list").textContent.includes("custom/model"));
    await nav("host");
    assert((await page.locator("#mcp-address").innerText()).endsWith("19080/mcp"));
    await page.locator("#memory-query").fill("fixture");
    await page.locator("#memory-search-form button").click();
    await page.locator("#sync-form").locator("..").locator("summary").click();
    await page.locator("#sync-endpoint").fill("https://storage.example.invalid/zamap");
    await page.locator("#sync-username").fill("fixture");
    await page.locator("#sync-password").fill("fixture-password");
    await page.locator("#sync-form button").click();
    await page.waitForFunction(() => document.querySelector("#sync-status").textContent.includes("加密保存"));
    await page.locator("#sync-passphrase").fill("fixture-archive-password");
    await page.locator('#sync-action-form button[value="push"]').click();
    await page.waitForFunction(() => document.querySelector("#sync-passphrase").value === "");
    await page.locator("#sync-passphrase").fill("fixture-archive-password");
    await page.locator('#sync-action-form button[value="pull"]').click();
    await page.waitForFunction(() => document.querySelector("#sync-passphrase").value === "");
    await page.locator("#otlp-enabled").check();
    await page.locator("#otlp-endpoint").fill("http://127.0.0.1:4318");
    await page.locator("#otlp-form button").click();
    await page.waitForFunction(() => document.querySelector("#platform-status").textContent.includes("已保存"));
    const pathsWritten = new Set(productWrites.map((w) => w.path));
    for (const path of ["/admin/agents/codex/disconnect", "/admin/profiles", "/admin/profiles/work/apply", "/admin/profiles/work", "/admin/presets/import-link", "/admin/library", "/admin/routing-groups", "/admin/routing-groups/product-fixture", "/admin/prices", "/admin/sync/config", "/admin/sync/push", "/admin/sync/pull", "/admin/otlp"]) assert(pathsWritten.has(path), path + " must be wired");
    assert(productWrites.every((w) => w.csrf === "csrf_ui_fixture"));
    assert.deepEqual(productWrites.filter((w) => w.path === "/admin/library").map((w) => w.body.kind), ["instruction", "mcp_server", "skill", "subagent"]);
    await nav("providers");

    await page.locator("#open-preferences").click();
    await page.locator("#sound-volume").fill("25");
    await page.waitForTimeout(100);
    await page.locator("#preview-sound").click();
    const envelope = await page.evaluate(() => ({
      frequencies: window.__soundProbe.frequencies.slice(-2).map((item) => item[1]),
      gains: window.__soundProbe.gains.slice(-2).map((item) => item[1])
    }));
    assert.deepEqual(envelope.frequencies, [1100, 500]);
    assert.deepEqual(envelope.gains, [0.03, 0.00025]);
    await page.keyboard.press("Escape");
    await page.mouse.move(1300, 20); await page.waitForTimeout(100);
    const beforeHover = await soundCount();
    await page.locator("#app-nav [data-view=models]").hover();
    assert.equal(await soundCount() - beforeHover, 1);
    await page.locator("#app-nav [data-view=models] .nav-text").hover();
    assert.equal(await soundCount() - beforeHover, 1);
    await page.locator("#refresh-providers").focus();
    const beforeKey = await soundCount(); await page.keyboard.press("Enter");
    assert.equal(await soundCount() - beforeKey, 1);
    await page.locator("#open-preferences").click();
    await page.locator("#sound-enabled").uncheck();
    const muted = await soundCount();
    await page.keyboard.press("Escape"); await nav("models");
    assert.equal(await soundCount(), muted);
    await page.reload();
    await page.locator("#open-preferences").click();
    assert.equal(await page.locator("#sound-enabled").isChecked(), false);
    assert.equal(await page.locator("#sound-volume").inputValue(), "25");
    await page.keyboard.press("Escape");
    await page.emulateMedia({ reducedMotion: "reduce" }); await nav("models");
    assert.equal(await page.evaluate(() => document.getAnimations().length), 0);
    assert.equal(await page.evaluate(() => document.documentElement.dataset.motion), "off");
    assert.deepEqual(uncaught, []);
    if (evidenceDir) await writeFile(resolve(evidenceDir, "geometry.json"), JSON.stringify(geometryEvidence, null, 2));
    return { views: views.length, viewportChecks: views.length * 7, productWrites: productWrites.length, productEndpoints: pathsWritten.size, allWritesCSRFProtected: true, libraryKinds: 4, drafts: true, duplicateWriteBlocked: true, refreshRecovery: true, latestQuery: true, agentBackupRace: true, soundEnvelope: true, hoverDeduplicated: true, keyboardSound: true, muteAndPersistence: true, reducedMotion: true, uncaughtErrors: 0 };
  } finally { await context.close(); }
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  const candidates = [process.argv[3], process.env.PLAYWRIGHT_MODULE_DIR, process.cwd(), resolve(process.cwd(), "web")].filter(Boolean);
  const cache = process.env.LOCALAPPDATA ? resolve(process.env.LOCALAPPDATA, "npm-cache/_npx") : resolve(homedir(), ".npm/_npx");
  try { for (const name of await readdir(cache)) candidates.push(resolve(cache, name)); } catch { /* Optional existing tool cache. */ }
  let chromium;
  for (const path of candidates) { try { ({ chromium } = createRequire(resolve(path, "package.json"))("playwright")); break; } catch { /* Try the next installed test tool. */ } }
  if (!chromium) throw new Error("Playwright test tool missing: set PLAYWRIGHT_MODULE_DIR to its installation directory. No runtime dependency is required.");
  let server, browser;
  try {
    let origin = process.argv[2];
    if (!origin) {
      const root = resolve("internal/standalone/ui");
      server = createServer(async (req, res) => {
        const path = new URL(req.url, "http://127.0.0.1").pathname;
        const name = path === "/admin/" ? "index.html" : path.slice("/admin/".length);
        if (!path.startsWith("/admin/") || !/^[a-zA-Z0-9.-]+$/.test(name)) { res.writeHead(404).end(); return; }
        try {
          const body = await readFile(resolve(root, name));
          res.setHeader("Content-Type", name.endsWith(".js") ? "text/javascript" : name.endsWith(".css") ? "text/css" : name.endsWith(".svg") ? "image/svg+xml" : "text/html; charset=utf-8");
          res.setHeader("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'");
          res.end(body);
        } catch { res.writeHead(404).end(); }
      });
      await new Promise((done) => server.listen(0, "127.0.0.1", done));
      origin = "http://127.0.0.1:" + server.address().port;
    }
    browser = await chromium.launch(process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH ? { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH } : {});
    console.log(JSON.stringify(await verifyWorkbench(browser, origin), null, 2));
  } finally { if (browser) await browser.close(); if (server) { server.closeAllConnections(); await new Promise((done) => server.close(done)); } }
}
