// Isolated browser regression: API routes are fixtures, never real mutations.
// CLI: node scripts/test-standalone-ui.mjs <loopback-admin-origin> [playwright-directory]
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { resolve } from "node:path";
import { pathToFileURL } from "node:url";

export async function verifyWorkbench(browser, origin) {
  const endpoint = new URL(origin);
  assert(["127.0.0.1", "localhost", "[::1]"].includes(endpoint.hostname), "A loopback UI origin is required");
  const context = await browser.newContext({ viewport: { width: 1440, height: 1000 } });
  const page = await context.newPage();
  const uncaught = [];
  page.on("pageerror", (error) => uncaught.push(error.message));
  let readsFail = false, readsInvalid = false, posts = 0, sessionRequests = 0, agentsFixture = false;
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
    "/admin/library": { assets: [], targets: [], bindings: [] }
  };
  await page.route("**/admin/**", async (route) => {
    const url = new URL(route.request().url());
    const path = url.pathname;
    if (["/admin/", "/admin/index.html", "/admin/style.css", "/admin/workbench.js", "/admin/app.js", "/admin/icon.svg", "/admin/manifest.webmanifest"].includes(path)) return route.continue();
    if (path === "/admin/providers" && route.request().method() === "POST") {
      posts++;
      await new Promise((done) => setTimeout(done, 180));
      return route.fulfill({ status: 422, json: { error: { code: "fixture_invalid", message: "Fixture validation" } } });
    }
    if (path === "/admin/providers" && readsFail) return route.fulfill({ status: 503, json: { error: { code: "fixture_unavailable" } } });
    if (path === "/admin/providers" && readsInvalid) return route.fulfill({ status: 200, contentType: "text/html", body: "<h1>Not JSON</h1>" });
    if (path === "/admin/agents" && agentsFixture) return route.fulfill({ json: { data: agents, models: ["fixture/small", "fixture/vision"], default_base_url: "http://127.0.0.1:19080" } });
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
  const nav = (view) => page.locator('#app-nav button[data-view="' + view + '"]').click();
  const soundCount = () => page.evaluate(() => window.__soundProbe.starts);
  try {
    await page.goto(new URL("/admin/", endpoint).href);
    await page.locator("#console-view").waitFor({ state: "visible" });
    await page.waitForFunction(() => document.querySelector("#gateway-base-url").textContent.includes("19080/v1"));
    assert.equal(await page.locator("#stat-repair").innerText(), "无需");
    assert.equal(await page.locator("#stat-models-hint").innerText(), "启用 2");
    const views = await page.locator("#app-nav button").evaluateAll((nodes) => nodes.map((node) => node.dataset.view));
    assert.equal(views.length, 12);
    for (const width of [1440, 1024, 768, 390]) {
      await page.setViewportSize({ width, height: 900 });
      for (const view of views) {
        if (width <= 720) await page.locator("#menu-toggle").click();
        await nav(view);
        const layout = await page.evaluate(() => ({
          visible: [...document.querySelectorAll(".app-section")].filter((node) => !node.hidden).map((node) => node.dataset.view),
          overflow: document.querySelector("#main").scrollWidth > document.querySelector("#main").clientWidth + 1,
          locked: document.querySelector(".app-workspace").inert
        }));
        assert.deepEqual(layout.visible, [view]);
        assert.equal(layout.overflow, false, width + " " + view);
        assert.equal(layout.locked, false);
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
    return { views: views.length, viewportChecks: views.length * 4, drafts: true, duplicateWriteBlocked: true, refreshRecovery: true, latestQuery: true, agentBackupRace: true, soundEnvelope: true, hoverDeduplicated: true, keyboardSound: true, muteAndPersistence: true, reducedMotion: true, uncaughtErrors: 0 };
  } finally { await context.close(); }
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  const require = createRequire(resolve(process.argv[3] || process.cwd(), "package.json"));
  const { chromium } = require("playwright");
  const browser = await chromium.launch();
  try { console.log(JSON.stringify(await verifyWorkbench(browser, process.argv[2]), null, 2)); }
  finally { await browser.close(); }
}
