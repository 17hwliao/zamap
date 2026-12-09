(() => {
  "use strict";

  const app = {
    csrf: "",
    state: null,
    providers: [],
    providersLoaded: false,
    models: [],
    modelsLoaded: false,
    usage: null,
    usageLoaded: false,
    privacySettings: null,
    middlewareSettings: null,
    middlewareLoaded: false,
    privacyEvents: [],
    privacyCategories: [],
    privacyLoaded: false,
    hostAgents: [],
    localSources: [],
    hostLoaded: false,
    agents: [],
    agentModels: [],
    agentDefaultBase: "",
    agentSelected: "",
    agentPreviewKey: "",
    agentBackups: [],
    agentBackupsVersion: 0,
    agentsLoaded: false,
    sessions: null,
    sessionsLoaded: false,
    sessionsVersion: 0,
    sessionsQuery: "",
    library: null,
    libraryLoaded: false,
    libraryTargets: [],
    routingGroups: [],
    routingGroupsLoaded: false,
    clientKeys: [],
    clientKeysLoaded: false,
    localKeyText: "",
    createdKeyText: "",
    noticeTimer: 0,
    cooldownTimer: 0,
    cooldownItems: [],
    currentView: "overview",
    scrollPositions: new Map(),
    sessionPromise: null,
    recovering: false,
  };

  const ui = {};
  const pendingForms = new WeakMap();
  const pageMeta = {
    overview: { title: "概览", eyebrow: "Gateway overview" },
    agents: { title: "Agents", eyebrow: "Local agent config" },
    sessions: { title: "会话", eyebrow: "Local session index" },
    library: { title: "资源库", eyebrow: "Shared instructions" },
    providers: { title: "服务商", eyebrow: "Provider catalog" },
    models: { title: "模型目录", eyebrow: "Model catalog" },
    routing: { title: "路由组", eyebrow: "Routing policy" },
    usage: { title: "用量", eyebrow: "Usage & health" },
    privacy: { title: "脱敏", eyebrow: "Privacy guard" },
    middleware: { title: "插件", eyebrow: "Request middleware" },
    host: { title: "本机资源", eyebrow: "Host discovery" },
    keys: { title: "接入 Key", eyebrow: "Client access" },
  };
  const privacyCategoryLabels = Object.freeze({
    api_key: "API Key",
    private_key: "私钥",
    jwt: "JWT",
    email: "邮箱",
    bank_card: "银行卡",
    cn_id: "身份证",
    phone: "手机号",
    ipv4: "公网 IPv4",
    password: "密码赋值",
    custom: "自定义词",
  });

  class ApiError extends Error {
    constructor(code, message, status = 0) {
      super(message || code || "request_failed");
      this.name = "ApiError";
      this.code = code || "request_failed";
      this.status = status;
    }
  }

  const productReads = new Map(), productData = new Map();
  let libraryEditID = "", routingEditName = "", importPreviewLink = "";
  const byID = (id) => document.getElementById(id);
  async function productRead(key, path, render) {
    const version = (productReads.get(key) || 0) + 1;
    productReads.set(key, version);
    try {
      const value = await request(path);
      if (productReads.get(key) !== version) return;
      productData.set(key, value); render(value);
    } catch (error) {
      if (productReads.get(key) !== version) return;
      const status = byID(key + "-status") || byID(key + "-list");
      if (status) status.textContent = `读取失败，已有设置仍保留：${errorText(error)}`;
      else showError(error);
    }
  }
  function productList(id, items, describe) {
    const target = byID(id), fragment = document.createDocumentFragment();
    if (!items.length) { const p = document.createElement("p"); p.className = "hint"; p.textContent = "暂无记录。"; fragment.append(p); }
    for (const item of items) { const row = document.createElement("div"); row.className = "product-row"; const copy = document.createElement("span"); copy.textContent = describe(item); row.append(copy); fragment.append(row); }
    target.replaceChildren(fragment);
  }
  function bindProductForm(id, task) {
    byID(id).addEventListener("submit", (event) => {
      event.preventDefault(); const button = event.submitter || byID(id).querySelector("button[type=submit]");
      void runAction(button, () => task(event), "处理中…").finally(() => {
        if (id === "import-link-form") byID("import-link-confirm").disabled = !importPreviewLink;
      });
    });
  }
  function loadProfiles() {
    return productRead("profiles", "/admin/profiles", (value) => {
      const profiles = extractList(value, ["data"]); productList("profiles-list", profiles, (p) => `${p.name} · ${Object.keys(p.agents || {}).length} 个 Agent`);
      [...byID("profiles-list").children].forEach((row, i) => {
        const profile = profiles[i]; if (!profile) return;
        const apply = rowButton("切换方案", ""), remove = rowButton("删除方案", "button-danger");
        apply.addEventListener("click", () => {
          if (!window.confirm(`切换到方案“${profile.name}”？将写入对应 Agent 的本机配置。`)) return;
          void runAction(apply, async () => { await api(`/admin/profiles/${encodeURIComponent(profile.name)}/apply`, { method: "POST", body: {} }); await loadAgents({ throwOnError: true }); showNotice("方案已切换。"); }, "切换中…");
        });
        remove.addEventListener("click", () => {
          if (!window.confirm(`删除方案“${profile.name}”？`)) return;
          void runAction(remove, async () => { await api(`/admin/profiles/${encodeURIComponent(profile.name)}`, { method: "DELETE" }); await loadProfiles(); }, "删除中…");
        }); row.append(apply, remove);
      });
    });
  }
  function renderBills(value) {
    const currency = byID("bill-currency").value, bills = extractList(value, ["data"]);
    let total = 0, unpriced = 0;
    productList("bills-list", bills, (bill) => {
      const amount = Number(currency === "CNY" ? bill.cny : bill.usd) || 0; total += amount; unpriced += Number(bill.unpriced_requests) || 0;
      return `${bill.model || bill.provider_id || bill.key_id || "合计"} · ${bill.requests} 请求 · ${amount.toFixed(6)} ${currency} · 未定价 ${bill.unpriced_requests || 0}`;
    });
    byID("bills-status").textContent = `已估算 ${total.toFixed(6)} ${currency} · ${unpriced} 条请求未定价（不计入合计）`;
  }
  function loadBills() { return productRead("bills", "/admin/bills", renderBills); }
  function loadPrices() { return productRead("prices", "/admin/prices", (v) => {
    const prices = extractList(v, ["data"]);
    productList("prices-list", prices, (p) => `${p.model} · ${p.currency} / 百万 token · 输入 ${p.input} · 输出 ${p.output} · 缓存读 ${p.cache_read} / 写 ${p.cache_write}${p.custom ? " · 自定义" : ""}`);
    [...byID("prices-list").children].forEach((row, i) => { const price = prices[i]; if (!price) return; const edit = rowButton("编辑价格", "button-quiet"); edit.addEventListener("click", () => { for (const key of ["model", "currency", "input", "output", "cache_read", "cache_write"]) byID("price-" + key.replaceAll("_", "-")).value = price[key]; byID("price-model").focus(); }); row.append(edit); });
  }); }
  async function loadProductView(view) {
    if (view === "agents") await loadProfiles();
    if (view === "providers" && !productData.has("presets")) await productRead("presets", "/admin/presets", (v) => {
      for (const p of extractList(v, ["data"])) { const option = document.createElement("option"); option.value = p.slug; option.textContent = `${p.name} · ${p.category}`; byID("provider-preset").append(option); }
    });
    if (view === "usage") await Promise.allSettled([loadBills(), loadPrices()]);
    if (view === "routing") await loadRoutingTrace();
    if (view === "privacy") await loadPrivacyRecords();
    if (view === "host") {
      byID("mcp-address").textContent = (app.agentDefaultBase || "http://127.0.0.1:18080").replace(/\/$/, "") + "/mcp";
      await Promise.allSettled([
        loadMemory(),
        productRead("sync", "/admin/sync/config", (v) => { if (byID("sync-form").dataset.dirty) return; for (const key of ["backend", "endpoint", "username", "password", "bucket", "region", "access_key", "secret_key", "session_token", "owner", "repo", "branch", "token", "name"]) { const node = byID("sync-" + key.replaceAll("_", "-")); if (node) node.value = v[key] || (key === "name" ? "zamap.zmb" : key === "backend" ? "webdav" : ""); } byID("sync-status").textContent = (v.endpoint || v.repo) ? "已加载加密同步设置。" : "尚未配置云同步。"; }),
        productRead("platform", "/admin/otlp", (v) => { if (byID("otlp-form").dataset.dirty) return; byID("otlp-enabled").checked = v.enabled === true; byID("otlp-endpoint").value = v.endpoint || ""; byID("platform-status").textContent = v.enabled ? "遥测导出已开启。" : "遥测导出已关闭。"; }),
        productRead("tools", "/admin/tools/config", (v) => { if (!byID("tools-form").dataset.dirty) byID("tools-sources").value = JSON.stringify(v.sources || [], null, 2); }),
        loadLANInfo(),
        loadPlatformService(),
      ]);
    }
  }
  function loadRoutingTrace() {
    return productRead("routing-trace", "/admin/routing/trace?limit=50", (v) => {
      const items = extractList(v, ["traces"]);
      productList("routing-trace-list", items, (t) => `${t.requested_model || "-"} → ${t.selected_model || "-"} · ${t.strategy || "direct"}${t.matched_rule ? " · rule:" + t.matched_rule : ""}${t.intent ? " · intent:" + t.intent : ""}${t.affinity_hit ? " · 亲和" : ""} · ${t.latency_ms ?? 0}ms · ${t.status || "ok"}`);
    });
  }
  function loadPrivacyRecords() {
    return productRead("privacy-records", "/admin/privacy/records?limit=50", (v) => {
      const items = extractList(v, ["records"]);
      productList("privacy-records-list", items, (r) => `[${r.action || "mask"}] ${r.key_id || "-"} · ${(r.categories || []).join(",")} (${r.count || 0}) · ${r.masked_preview || ""}`);
    });
  }
  function loadLANInfo() {
    return productRead("lan-info", "/admin/lan/info", (v) => {
      byID("lan-primary-url").textContent = v.primary_url || "-";
      const box = byID("lan-qr-box");
      if (box && typeof v.qr_svg === "string" && v.qr_svg.trim().startsWith("<svg")) {
        const doc = new DOMParser().parseFromString(v.qr_svg, "image/svg+xml");
        const svg = doc.documentElement;
        if (svg && svg.tagName.toLowerCase() === "svg") box.replaceChildren(document.importNode(svg, true));
      }
    });
  }
  function renderPlatformUpdateStatus(res) {
    const statusEl = byID("platform-update-status");
    const applyBtn = byID("platform-apply-update");
    if (!statusEl) return;
    if (!res) return;
    if (res.update_available) {
      statusEl.textContent = `发现新版本 ${res.latest_version}（当前 ${res.current_version || "dev"}），可点击“安装更新”校验并升级。`;
      if (applyBtn) applyBtn.disabled = false;
    } else {
      statusEl.textContent = `已是最新版本（${res.current_version || "dev"}）。`;
      if (applyBtn) applyBtn.disabled = true;
    }
  }
  function loadPlatformService() {
    return productRead("platform-service", "/admin/platform/status", (v) => {
      if (byID("platform-keepawake")) byID("platform-keepawake").checked = !!v.keepawake?.enabled;
      if (byID("platform-autostart")) byID("platform-autostart").checked = !!v.autostart?.enabled;
      if (v.update_status?.result) renderPlatformUpdateStatus(v.update_status.result);
    });
  }
  function loadMemory() { return productRead("memory", "/admin/memory?q=" + encodeURIComponent(byID("memory-query").value), (v) => {
    const list = Array.isArray(v) ? v : extractList(v, ["data"]);
    productList("memory-list", list, (m) => `${m.title || m.id} · ${m.project || "共享"} · ${m.content || ""}`);
  }); }
  function editRoutingGroup(group) {
    routingEditName = group.name; ui.routingGroupName.value = group.name; ui.routingGroupName.readOnly = true;
    ui.routingGroupDescription.value = group.description; ui.routingGroupEnabled.value = String(group.enabled);
    byID("routing-strategy").value = group.strategy; byID("routing-affinity").value = group.affinityMode;
    renderRoutingModelPicker();
    for (const row of ui.routingModelPicker.querySelectorAll("tr[data-model-id]")) {
      const member = group.members.find((m) => m.modelID === row.dataset.modelId || "group/" + m.modelID === row.dataset.modelId), selected = row.querySelector(".routing-member-select");
      selected.checked = !!member; selected.dispatchEvent(new Event("change"));
      if (member) { row.querySelector(".routing-priority").value = member.priority; row.querySelector(".routing-weight").value = member.weight; row.querySelector(".routing-member-enabled").checked = member.enabled; }
    }
    ui.routingGroupName.focus(); showNotice(`正在编辑 ${group.name}，提交表单保存。`);
  }
  function bindProduct() {
    for (const id of ["agent-scope", "agent-search"]) byID(id).addEventListener(id === "agent-search" ? "input" : "change", renderAgents);
    function syncLibraryKind() {
      const kind = byID("library-kind").value;
      if (kind === "instruction") ui.libraryName.removeAttribute("pattern");
      else ui.libraryName.pattern = "[a-z0-9][a-z0-9_-]{0,63}";
      ui.libraryName.maxLength = kind === "instruction" ? 80 : 64;
      ui.libraryName.placeholder = kind === "instruction" ? "例如：团队回答规范" : "例如：team-helper（小写字母、数字、下划线、短横线）";
      ui.libraryContent.maxLength = kind === "mcp_server" ? 16384 : kind === "instruction" ? 65536 : 262144;
      ui.libraryContent.placeholder = kind === "mcp_server" ? '{"command":"npx","args":["-y","your-mcp-server"]}' : "输入要共享的文本或 Markdown 内容。";
      byID("library-kind-help").textContent = kind === "instruction" ? "指令支持自由名称与纯文本内容。" : kind === "mcp_server" ? "名称须为 1–64 位小写标识；内容为含 command 或 url 的 MCP 服务 JSON，最大 16 KiB。" : "名称须为 1–64 位小写标识；内容为非空 Markdown，最大 256 KiB。";
    }
    byID("library-kind").addEventListener("change", () => { libraryEditID = ""; syncLibraryKind(); renderLibrary(); });
    syncLibraryKind();
    ui.libraryBody.addEventListener("click", (e) => { const b = e.target.closest("[data-library-action=edit]"); if (!b) return; const asset = app.library?.assets?.find((a) => a.id === b.dataset.libraryId); if (!asset) return; libraryEditID = asset.id; byID("library-kind").value = asset.kind; ui.libraryName.value = asset.name; ui.libraryDescription.value = asset.description || ""; ui.libraryContent.value = asset.content; ui.libraryName.focus(); showNotice("编辑资产后点击保存。"); });
    bindProductForm("profile-form", async () => { await api("/admin/profiles", { method: "POST", body: { name: byID("profile-name").value.trim() } }); await loadProfiles(); showNotice("当前方案已保存。"); });
    byID("provider-preset").addEventListener("change", () => { const p = productData.get("presets")?.data?.find((p) => p.slug === byID("provider-preset").value); if (!p) return; ui.providerSlug.value = p.slug; ui.providerName.value = p.name; ui.providerBaseUrl.value = p.base_url; ui.providerKind.value = p.kind; ui.providerAuthType.value = p.auth_type; });
    byID("import-link").addEventListener("input", () => { importPreviewLink = ""; byID("import-link-confirm").disabled = true; byID("import-link-preview").textContent = "链接已更改，请重新预览。"; });
    bindProductForm("import-link-form", async () => { const link = byID("import-link").value.trim(); const v = await api("/admin/presets/import-link", { method: "POST", body: { link, confirm: false } }); if (link !== byID("import-link").value.trim()) return; const p = v.preview; byID("import-link-preview").textContent = `${p.name} · ${p.slug} · ${p.kind} · ${p.base_url} · ${p.api_key ? "含凭据（已隐藏）" : "无凭据"}`; importPreviewLink = link; byID("import-link-confirm").disabled = false; });
    byID("import-link-confirm").addEventListener("click", () => { if (!importPreviewLink || importPreviewLink !== byID("import-link").value.trim()) return; void runAction(byID("import-link-confirm"), async () => { await api("/admin/presets/import-link", { method: "POST", body: { link: importPreviewLink, confirm: true } }); importPreviewLink = ""; byID("import-link").value = ""; byID("import-link-preview").textContent = "服务商已导入。"; await loadProviders({ throwOnError: true }); }, "导入中…").finally(() => { byID("import-link-confirm").disabled = !importPreviewLink; }); });
    byID("bill-currency").addEventListener("change", () => { if (productData.has("bills")) renderBills(productData.get("bills")); });
    byID("refresh-bills").addEventListener("click", () => { void runAction(byID("refresh-bills"), loadBills, "刷新中…"); });
    bindProductForm("price-form", async () => { const body = { model: byID("price-model").value.trim(), currency: byID("price-currency").value }; for (const key of ["input", "output", "cache_read", "cache_write"]) body[key] = Number(byID("price-" + key.replaceAll("_", "-")).value); await api("/admin/prices", { method: "PUT", body }); await Promise.allSettled([loadPrices(), loadBills()]); showNotice("模型价格已保存。"); });
    bindProductForm("memory-search-form", loadMemory);
    for (const id of ["sync-form", "otlp-form", "tools-form"]) byID(id).addEventListener("input", () => { byID(id).dataset.dirty = "true"; });
    bindProductForm("sync-form", async () => { const body = {}; for (const key of ["backend", "endpoint", "username", "password", "bucket", "region", "access_key", "secret_key", "session_token", "owner", "repo", "branch", "token", "name"]) { const node = byID("sync-" + key.replaceAll("_", "-")); if (node) body[key] = node.value; } await api("/admin/sync/config", { method: "PUT", body }); delete byID("sync-form").dataset.dirty; byID("sync-status").textContent = "同步设置已加密保存。"; for (const key of ["password", "access-key", "secret-key", "session-token", "token"]) { const node = byID("sync-" + key); if (node && node.value) node.value = "********"; } });
    bindProductForm("sync-action-form", async (event) => { const action = event.submitter?.value || "push"; if (action === "pull" && !window.confirm("Pull 会用云端归档还原网关配置。已备份并继续？")) return; const passphrase = byID("sync-passphrase").value; try { await api("/admin/sync/" + action, { method: "POST", body: { passphrase } }); byID("sync-status").textContent = action === "pull" ? "云端配置已还原。" : "加密归档已上传。"; } finally { byID("sync-passphrase").value = ""; } });
    bindProductForm("otlp-form", async () => { await api("/admin/otlp", { method: "PUT", body: { enabled: byID("otlp-enabled").checked, endpoint: byID("otlp-endpoint").value, timeout_ms: 3000 } }); delete byID("otlp-form").dataset.dirty; byID("platform-status").textContent = "遥测设置已保存。"; });
    bindProductForm("tools-form", async () => { const sources = JSON.parse(byID("tools-sources").value); if (!Array.isArray(sources)) throw new Error("搜索来源必须是 JSON 数组。"); await api("/admin/tools/config", { method: "PUT", body: { sources } }); delete byID("tools-form").dataset.dirty; await productRead("tools", "/admin/tools/config", (v) => { byID("tools-sources").value = JSON.stringify(v.sources || [], null, 2); }); showNotice("搜索工具来源已保存。"); });
    byID("sync-modelsdev-btn")?.addEventListener("click", () => { void runAction(byID("sync-modelsdev-btn"), async () => { const res = await api("/admin/presets/sync-modelsdev", { method: "POST", body: {} }); byID("modelsdev-status").textContent = `已同步 ${res.catalog_models || 0} 条目录，更新 ${res.models_updated || 0} 个模型与 ${res.prices_updated || 0} 条参考价。`; showNotice("models.dev 同步完成。"); }, "同步中…"); });
    byID("refresh-routing-trace")?.addEventListener("click", () => { void runAction(byID("refresh-routing-trace"), loadRoutingTrace, "刷新中…"); });
    byID("refresh-privacy-records")?.addEventListener("click", () => { void runAction(byID("refresh-privacy-records"), loadPrivacyRecords, "刷新中…"); });
    byID("refresh-lan-btn")?.addEventListener("click", () => { void runAction(byID("refresh-lan-btn"), loadLANInfo, "刷新中…"); });
    byID("platform-keepawake")?.addEventListener("change", (e) => { const enabled = e.target.checked; void api("/admin/platform/keepawake", { method: "POST", body: { enabled } }).then(() => showNotice(enabled ? "Keep Awake 已开启。" : "Keep Awake 已关闭。")).catch((err) => { e.target.checked = !enabled; showError(err); }); });
    byID("platform-autostart")?.addEventListener("change", (e) => { const enabled = e.target.checked; void api("/admin/platform/autostart", { method: "POST", body: { enabled } }).then(() => showNotice(enabled ? "开机自启已启用。" : "开机自启已关闭。")).catch((err) => { e.target.checked = !enabled; showError(err); }); });
    byID("platform-check-update")?.addEventListener("click", () => { void runAction(byID("platform-check-update"), async () => { const res = await request("/admin/platform/check-update"); renderPlatformUpdateStatus(res); }, "检查中…"); });
    byID("platform-apply-update")?.addEventListener("click", () => {
      if (!window.confirm("确认下载、校验 SHA-256 并替换当前 Zamap 可执行文件？升级完成后需重启生效。")) return;
      void runAction(byID("platform-apply-update"), async () => {
        const res = await api("/admin/platform/apply-update", { method: "POST", body: { confirm: true } });
        const statusEl = byID("platform-update-status");
        if (res.updated) {
          if (statusEl) statusEl.textContent = `已升级至 ${res.latest_version}（SHA-256 已校验${res.backup_path ? "，旧版本已备份" : ""}），请重启 Zamap 生效。`;
          if (byID("platform-apply-update")) byID("platform-apply-update").disabled = true;
          showNotice(`Zamap 已更新至 ${res.latest_version}，请重启生效。`);
        } else {
          if (statusEl) statusEl.textContent = `已是最新版本（${res.current_version || "dev"}）。`;
          if (byID("platform-apply-update")) byID("platform-apply-update").disabled = true;
          showNotice("当前已是最新版本。");
        }
      }, "升级中…");
    });
    byID("platform-agent-versions")?.addEventListener("click", () => { void runAction(byID("platform-agent-versions"), () => productRead("agent-versions", "/admin/agents/versions", (v) => { const items = extractList(v, ["data"]); productList("agent-versions-list", items, (a) => `${a.agent} · ${a.installed ? "已安装 " + (a.version || "") : "未安装"} · ${a.upgrade_command || ""}`); }), "检测中…"); });
  }

  function init() {
    cacheElements();
    bindEvents();
    bindProduct();
    void boot();
  }

  function cacheElements() {
    const get = (id) => {
      const node = document.getElementById(id);
      if (!node) {
        throw new Error(`missing element: ${id}`);
      }
      return node;
    };

    Object.assign(ui, {
      globalAlert: get("global-alert"),
      globalAlertText: get("global-alert-text"),
      alertDismiss: get("alert-dismiss"),
      globalNotice: get("global-notice"),
      consoleView: get("console-view"),
      navItems: Array.from(document.querySelectorAll("#app-nav [data-view]")),
      sections: Array.from(document.querySelectorAll("#console-view [data-view]")),
      pageEyebrow: get("page-eyebrow"),
      pageTitle: get("page-title"),
      shellReady: get("shell-ready"),
      sidebarStatus: get("sidebar-status"),
      sidebarStatusDot: get("sidebar-status-dot"),
      refreshState: get("refresh-state"),
      stateTimestamp: get("state-timestamp"),
      statReady: get("stat-ready"),
      statReadyHint: get("stat-ready-hint"),
      statRepair: get("stat-repair"),
      statRepairHint: get("stat-repair-hint"),
      statGeneration: get("stat-generation"),
      statGenerationHint: get("stat-generation-hint"),
      statProviders: get("stat-providers"),
      statProvidersHint: get("stat-providers-hint"),
      statModels: get("stat-models"),
      statModelsHint: get("stat-models-hint"),
      statKeys: get("stat-keys"),
      statKeysHint: get("stat-keys-hint"),
      lastErrorWrap: get("last-error-wrap"),
      lastError: get("last-error"),
      refreshUsage: get("refresh-usage"),
      refreshSessions: get("refresh-sessions"),
      sessionSource: get("session-source"),
      sessionQuery: get("session-query"),
      sessionSearch: get("session-search"),
      sessionsStatus: get("sessions-status"),
      sessionsWarning: get("sessions-warning"),
      sessionsBody: get("sessions-body"),
      sessionSources: get("session-sources"),
      refreshLibrary: get("refresh-library"),
      libraryForm: get("library-form"),
      libraryName: get("library-name"),
      libraryDescription: get("library-description"),
      libraryContent: get("library-content"),
      libraryCreate: get("library-create"),
      libraryStatus: get("library-status"),
      libraryError: get("library-error"),
      libraryTargets: get("library-targets"),
      libraryBody: get("library-body"),
      libraryDiff: get("library-diff"),
      libraryBindingsBody: get("library-bindings-body"),
      scanAgents: get("scan-agents"),
      scanLocalModels: get("scan-local-models"),
      hostStatus: get("host-status"),
      hostAgentsBody: get("host-agents-body"),
      localModelsBody: get("local-models-body"),
      localModelImportForm: get("local-model-import-form"),
      localModelKind: get("local-model-kind"),
      localModelBaseUrl: get("local-model-base-url"),
      localModelSlug: get("local-model-slug"),
      localModelName: get("local-model-name"),
      localModelConfirm: get("local-model-confirm"),
      localModelImportSubmit: get("local-model-import-submit"),
      usageTimestamp: get("usage-timestamp"),
      usageError: get("usage-error"),
      usageMinuteRequests: get("usage-minute-requests"),
      usageDayRequests: get("usage-day-requests"),
      usageDayTokens: get("usage-day-tokens"),
      usageBody: get("usage-body"),
      cooldownsBody: get("cooldowns-body"),
      refreshPrivacy: get("refresh-privacy"),
      privacyStatus: get("privacy-status"),
      privacyForm: get("privacy-form"),
      privacyEnabled: get("privacy-enabled"),
      privacyAction: get("privacy-action"),
      privacyCustomWords: get("privacy-custom-words"),
      privacyCategories: get("privacy-categories"),
      privacySave: get("privacy-save"),
      privacyTestForm: get("privacy-test-form"),
      privacyTestText: get("privacy-test-text"),
      privacyTestButton: get("privacy-test-button"),
      privacyTestSummary: get("privacy-test-summary"),
      privacyTestOutput: get("privacy-test-output"),
      privacyEventsBody: get("privacy-events-body"),
      refreshMiddleware: get("refresh-middleware"),
      middlewareStatus: get("middleware-status"),
      middlewareForm: get("middleware-form"),
      middlewareEnabled: get("middleware-enabled"),
      middlewarePrompt: get("middleware-prompt"),
      middlewareMappingsBody: get("middleware-mappings-body"),
      middlewareAddMapping: get("middleware-add-mapping"),
      middlewareSave: get("middleware-save"),
      localKeyWrap: get("local-key-wrap"),
      localKeyOnce: get("local-key-once"),
      copyLocalKey: get("copy-local-key"),
      dismissLocalKey: get("dismiss-local-key"),
      refreshProviders: get("refresh-providers"),
      providerForm: get("provider-form"),
      providerSlug: get("provider-slug"),
      providerName: get("provider-name"),
      providerBaseUrl: get("provider-base-url"),
      providerKind: get("provider-kind"),
      providerAuthType: get("provider-auth-type"),
      providerApiKey: get("provider-api-key"),
      providerTlsInsecure: get("provider-tls-insecure"),
      providerSubmit: get("provider-submit"),
      importWorkbuddyCn: get("import-workbuddy-cn"),
      importWorkbuddyAi: get("import-workbuddy-ai"),
      providerActionStatus: get("provider-action-status"),
      providerResult: get("provider-result"),
      providersBody: get("providers-body"),
      refreshModels: get("refresh-models"),
      modelsBody: get("models-body"),
      refreshRoutingGroups: get("refresh-routing-groups"),
      routingGroupsError: get("routing-groups-error"),
      routingGroupForm: get("routing-group-form"),
      routingGroupName: get("routing-group-name"),
      routingGroupDescription: get("routing-group-description"),
      routingGroupEnabled: get("routing-group-enabled"),
      routingGroupSubmit: get("routing-group-submit"),
      routingModelPicker: get("routing-model-picker"),
      routingGroupsBody: get("routing-groups-body"),
      refreshKeys: get("refresh-keys"),
      clientKeyForm: get("client-key-form"),
      clientKeyName: get("client-key-name"),
      clientKeyRpm: get("client-key-rpm"),
      clientKeyDailyRequests: get("client-key-daily-requests"),
      clientKeyDailyTokens: get("client-key-daily-tokens"),
      clientKeyAllowlist: get("client-key-allowlist"),
      clientKeySubmit: get("client-key-submit"),
      createdKeyWrap: get("created-key-wrap"),
      createdKeyPlaintext: get("created-key-plaintext"),
      copyCreatedKey: get("copy-created-key"),
      dismissCreatedKey: get("dismiss-created-key"),
      clientKeysBody: get("client-keys-body"),
      refreshAgents: get("refresh-agents"),
      agentsBody: get("agents-body"),
      agentForm: get("agent-form"),
      agentFormTitle: get("agent-form-title"),
      agentFormPath: get("agent-form-path"),
      agentFormHint: get("agent-form-hint"),
      agentModel: get("agent-model"),
      agentBaseURL: get("agent-base-url"),
      agentEffortField: get("agent-effort-field"),
      agentKeyField: get("agent-key-field"),
      agentReasoningEffort: get("agent-reasoning-effort"),
      agentAPIKey: get("agent-api-key"),
      agentPreviewButton: get("agent-preview"),
      agentApplyButton: get("agent-apply"),
      agentCancel: get("agent-cancel"),
      agentPreviewWrap: get("agent-preview-wrap"),
      agentPreviewPath: get("agent-preview-path"),
      agentPreviewWarnings: get("agent-preview-warnings"),
      agentPreviewDiff: get("agent-preview-diff"),
      agentBackupWrap: get("agent-backup-wrap"),
      agentBackups: get("agent-backups"),
    });
  }

  function bindEvents() {
    ui.alertDismiss.addEventListener("click", hideError);
    for (const item of ui.navItems) {
      item.addEventListener("click", () => {
        navigateTo(item.dataset.view);
      });
    }
    window.addEventListener("hashchange", () => {
      navigateFromHash(false);
    });
    document.addEventListener("keydown", (event) => {
      if (!event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) {
        return;
      }
      if (event.isComposing || document.querySelector("dialog[open]")) return;
      const target = event.target;
      if (
        target instanceof HTMLElement &&
        (target.isContentEditable ||
          ["INPUT", "SELECT", "TEXTAREA"].includes(target.tagName))
      ) {
        return;
      }
      const index = Number.parseInt(event.key, 10);
      const item = ui.navItems[index - 1];
      if (!item) {
        return;
      }
      event.preventDefault();
      navigateTo(item.dataset.view);
    });

    ui.refreshAgents.addEventListener("click", () => {
      void runAction(
        ui.refreshAgents,
        async () => {
          await loadAgents();
          showNotice("本机 Agent 已重新检测。");
        },
        "检测中…",
      );
    });

    ui.agentsBody.addEventListener("click", (event) => {
      const button = event.target.closest("button[data-agent-action]");
      if (!button) {
        return;
      }
      const agent = app.agents.find((item) => item.id === button.dataset.agentId);
      if (!agent) {
        return;
      }
      if (button.dataset.agentAction === "configure") {
        openAgentForm(agent);
      }
    });

    ui.agentPreviewButton.addEventListener("click", () => {
      void runAction(ui.agentPreviewButton, previewAgent, "预览中…");
    });

    ui.agentCancel.addEventListener("click", () => {
      closeAgentForm();
    });

    ui.agentForm.addEventListener("submit", (event) => {
      event.preventDefault();
      void runAction(ui.agentApplyButton, applyAgent, "写入中…");
    });

    ui.refreshState.addEventListener("click", () => {
      void runAction(
        ui.refreshState,
        async () => {
          await loadState();
          showNotice("运行状态已刷新。");
        },
        "刷新中…",
      );
    });

    ui.refreshUsage.addEventListener("click", () => {
      void runAction(
        ui.refreshUsage,
        async () => {
          await loadUsage({ throwOnError: true });
          showNotice("用量与冷却已刷新。");
        },
        "刷新中…",
      );
    });

    ui.refreshSessions.addEventListener("click", () => {
      void runAction(
        ui.refreshSessions,
        async () => {
          if (await loadSessions({ throwOnError: true })) showNotice("本机会话已刷新。");
        },
        "扫描中…",
      );
    });

    ui.sessionSearch.addEventListener("click", () => {
      void runAction(
        ui.sessionSearch,
        async () => {
          await loadSessions({ throwOnError: true });
        },
        "筛选中…",
      );
    });

    ui.sessionSource.addEventListener("change", () => {
      void loadSessions();
    });

    ui.sessionQuery.addEventListener("keydown", (event) => {
      if (event.key === "Enter" && !event.isComposing && event.keyCode !== 229) {
        event.preventDefault();
        void loadSessions();
      }
    });

    ui.sessionsBody.addEventListener("click", (event) => {
      const button = event.target.closest("button[data-session-resume]");
      if (!button) {
        return;
      }
      void copyText(button.dataset.sessionResume || "");
    });

    ui.refreshLibrary.addEventListener("click", () => {
      void runAction(
        ui.refreshLibrary,
        async () => {
          await loadLibrary({ throwOnError: true });
          showNotice("资源库已刷新。");
        },
        "刷新中…",
      );
    });

    ui.libraryForm.addEventListener("submit", (event) => {
      event.preventDefault();
      void handleLibraryCreate();
    });

    ui.libraryBody.addEventListener("click", (event) => {
      const button = event.target.closest("button[data-library-action]");
      if (!button) {
        return;
      }
      const id = button.dataset.libraryId || "";
      switch (button.dataset.libraryAction) {
        case "preview":
          void previewLibraryAsset(id);
          break;
        case "apply":
          void applyLibraryAsset(id, button);
          break;
        case "rollback":
          void rollbackLibraryAsset(id, button);
          break;
        case "delete":
          void deleteLibraryAsset(id, button);
          break;
      }
    });

    ui.refreshPrivacy.addEventListener("click", () => {
      void runAction(
        ui.refreshPrivacy,
        async () => {
          await loadPrivacy({ throwOnError: true });
          showNotice("脱敏状态已刷新。");
        },
        "刷新中…",
      );
    });

    ui.privacyForm.addEventListener("submit", (event) => {
      event.preventDefault();
      void runAction(ui.privacySave, savePrivacy, "保存中…");
    });

    ui.privacyTestForm.addEventListener("submit", (event) => {
      event.preventDefault();
      void runAction(ui.privacyTestButton, testPrivacy, "检测中…");
    });

    ui.refreshMiddleware.addEventListener("click", () => {
      void runAction(
        ui.refreshMiddleware,
        async () => {
          await loadMiddleware({ throwOnError: true });
          showNotice("插件设置已刷新。");
        },
        "刷新中…",
      );
    });

    ui.middlewareAddMapping.addEventListener("click", () => {
      ui.middlewareMappingsBody.append(middlewareMappingRow("", ""));
    });

    ui.middlewareMappingsBody.addEventListener("click", (event) => {
      const button = event.target.closest("button[data-middleware-remove]");
      if (!button) return;
      button.closest("tr")?.remove();
      if (ui.middlewareMappingsBody.children.length === 0) {
        ui.middlewareMappingsBody.append(middlewareMappingRow("", ""));
      }
    });

    ui.middlewareForm.addEventListener("submit", (event) => {
      event.preventDefault();
      void runAction(ui.middlewareSave, saveMiddleware, "保存中…");
    });

    ui.scanAgents.addEventListener("click", () => {
      void runAction(
        ui.scanAgents,
        async () => {
          await scanHostAgents();
          showNotice("本机 Agent 扫描完成。");
        },
        "扫描中…",
      );
    });

    ui.scanLocalModels.addEventListener("click", () => {
      void runAction(
        ui.scanLocalModels,
        async () => {
          await scanLocalModels();
          showNotice("本地模型发现完成。");
        },
        "发现中…",
      );
    });

    ui.localModelImportForm.addEventListener("submit", handleLocalModelImport);

    ui.providerForm.addEventListener("submit", handleProviderCreate);
    ui.providerKind.addEventListener("change", applyProviderKindDefaults);
    ui.importWorkbuddyCn.addEventListener("click", () => {
      void runAction(
        ui.importWorkbuddyCn,
        () => importWorkBuddyDesktop("workbuddy"),
        "导入中…",
      );
    });
    ui.importWorkbuddyAi.addEventListener("click", () => {
      void runAction(
        ui.importWorkbuddyAi,
        () => importWorkBuddyDesktop("workbuddy-ai"),
        "导入中…",
      );
    });
    ui.refreshProviders.addEventListener("click", () => {
      void runAction(
        ui.refreshProviders,
        async () => {
          await loadProviders({ throwOnError: true });
          showNotice("服务商列表已刷新。");
        },
        "刷新中…",
      );
    });

    ui.refreshModels.addEventListener("click", () => {
      void runAction(
        ui.refreshModels,
        async () => {
          await loadModels({ throwOnError: true });
          showNotice("模型列表已刷新。");
        },
        "刷新中…",
      );
    });

    ui.routingGroupForm.addEventListener("submit", handleRoutingGroupCreate);
    ui.refreshRoutingGroups.addEventListener("click", () => {
      void runAction(
        ui.refreshRoutingGroups,
        async () => {
          await loadRoutingGroups({ throwOnError: true });
          showNotice("路由组列表已刷新。");
        },
        "刷新中…",
      );
    });

    ui.clientKeyForm.addEventListener("submit", handleClientKeyCreate);
    ui.refreshKeys.addEventListener("click", () => {
      void runAction(
        ui.refreshKeys,
        async () => {
          await loadClientKeys({ throwOnError: true });
          showNotice("客户端 Key 列表已刷新。");
        },
        "刷新中…",
      );
    });

    ui.copyLocalKey.addEventListener("click", () => {
      void copyText(app.localKeyText);
    });
    ui.copyCreatedKey.addEventListener("click", () => {
      void copyText(app.createdKeyText);
    });
    ui.dismissLocalKey.addEventListener("click", dismissLocalKey);
    ui.dismissCreatedKey.addEventListener("click", dismissCreatedKey);
  }

  async function boot() {
    try {
      await establishSession();
      const payload = await request("/admin/state");
      applyState(payload);
      enterConsole();
      await loadAllData();
    } catch (error) {
      enterConsole();
      markShellStatus("离线", false, "管理服务不可用");
      showError(error);
    }
  }

  async function establishSession() {
    if (app.csrf) {
      return;
    }
    if (!app.sessionPromise) {
      app.sessionPromise = request("/admin/session", {
        method: "POST",
        body: {},
      })
        .then((payload) => {
          rememberCsrf(payload);
          return payload;
        })
        .finally(() => {
          app.sessionPromise = null;
        });
    }
    await app.sessionPromise;
  }

  function enterConsole() {
    ui.consoleView.hidden = false;
    navigateFromHash(true);
  }

  function navigateFromHash(forceOverview = false) {
    const view = window.location.hash.replace(/^#\/?/, "");
    if (forceOverview && !pageMeta[view]) {
      navigateTo("overview", true);
      return;
    }
    navigateTo(view || "overview", false);
  }

  function navigateTo(view, updateHash = true, covered = false) {
    const resolved = pageMeta[view] ? view : "overview";
    if (!covered && app.currentView !== resolved && window.ZamapTransition) {
      void window.ZamapTransition(() => navigateTo(resolved, updateHash, true));
      return;
    }
    const meta = pageMeta[resolved];
    const changed = app.currentView !== resolved;
    const main = document.getElementById("main");
    if (changed) app.scrollPositions.set(app.currentView, main.scrollTop);
    app.currentView = resolved;
    if (resolved === "agents" && !app.agentsLoaded) {
      void loadAgents();
    }
    if (resolved === "sessions" && !app.sessionsLoaded) {
      void loadSessions();
    }
    if (resolved === "library" && !app.libraryLoaded) {
      void loadLibrary();
    }
    if (resolved === "privacy" && !app.privacyLoaded) {
      void loadPrivacy();
    }
    if (resolved === "middleware" && !app.middlewareLoaded) {
      void loadMiddleware();
    }
    for (const section of ui.sections) {
      section.hidden = section.dataset.view !== resolved;
    }
    for (const item of ui.navItems) {
      const active = item.dataset.view === resolved;
      item.classList.toggle("is-active", active);
      if (active) {
        item.setAttribute("aria-current", "page");
      } else {
        item.removeAttribute("aria-current");
      }
    }
    ui.pageTitle.textContent = meta.title;
    ui.pageEyebrow.textContent = meta.eyebrow;
    document.title = `${meta.title} · Zamap`;
    if (updateHash && window.location.hash !== `#${resolved}`) {
      window.history.pushState(null, "", `#${resolved}`);
    }
    if (changed) {
      main.scrollTop = app.scrollPositions.get(resolved) || 0;
      if (document.activeElement?.closest(".app-section")?.hidden) main.focus({ preventScroll: true });
    }
    document.dispatchEvent(new CustomEvent("agentmesh:view", { detail: { view: resolved } }));
    void loadProductView(resolved);
  }

  function markShellStatus(label, ready, hint = label) {
    ui.shellReady.textContent = label;
    ui.shellReady.dataset.state = ready ? "ready" : "idle";
    ui.sidebarStatus.textContent = hint;
    ui.sidebarStatusDot.dataset.state = ready ? "ready" : "idle";
  }

  async function loadAllData() {
    await Promise.allSettled([
      loadUsage(),
      loadProviders(),
      loadModels(),
      loadRoutingGroups(),
      loadClientKeys(),
      loadPrivacy(),
      loadMiddleware(),
      loadAgents(),
    ]);
    if (app.usageLoaded) {
      renderUsage();
    }
    if (app.modelsLoaded) {
      renderModels();
      renderRoutingModelPicker();
      renderMiddlewareMappingTargets();
    }
    if (app.routingGroupsLoaded) {
      renderRoutingGroups();
    }
  }

  async function loadState() {
    const payload = await request("/admin/state");
    applyState(payload);
    return payload;
  }

  function applyState(payload) {
    rememberCsrf(payload);
    const state = stateObject(payload);
    app.state = state;
    renderState(state);
    return state;
  }

  function renderState(stateValue) {
    const state = isObject(stateValue) ? stateValue : {};
    const ready = readBoolean(state.ready);
    const repairFlag = firstDefined(state.repair_required, state.repairRequired);
    const repair = repairFlag === null && typeof state.repair === "string"
      ? state.repair.length > 0
      : readBoolean(firstDefined(repairFlag, state.repair));
    const generation = firstNumber(
      state.generation,
      state.current_generation,
      state.snapshot_generation,
      state.snapshot?.generation,
    );

    const providerCounts = mergeCounts(
      state.providers,
      state.provider_stats,
      state.stats?.providers,
      state.counts?.providers,
    );
    const modelCounts = mergeCounts(
      state.models,
      state.model_stats,
      state.stats?.models,
      state.counts?.models,
    );
    const keyCounts = mergeCounts(
      state.keys,
      state.client_keys,
      state.client_key_stats,
      state.stats?.keys,
      state.stats?.client_keys,
      state.counts?.keys,
      state.counts?.client_keys,
    );

    const providerPrimary = firstNumber(
      providerCounts.total,
      state.provider_count,
      state.providerCount,
      state.counts?.provider_count,
      providerCounts.enabled,
    );
    const modelPrimary = firstNumber(
      modelCounts.total,
      state.model_count,
      state.modelCount,
      state.counts?.model_count,
      modelCounts.enabled,
    );
    const keyPrimary = firstNumber(
      keyCounts.total,
      state.key_count,
      state.client_key_count,
      state.counts?.key_count,
      keyCounts.enabled,
      state.local_key ? 1 : null,
    );

    markShellStatus(
      ready === true ? "网关运行中" : "等待配置",
      ready === true,
      ready === true ? "本机网关已就绪" : "添加服务商并启用模型",
    );

    setStat(
      ui.statReady,
      ui.statReadyHint,
      ready === null ? "—" : ready ? "已就绪" : "待配置",
      ready === null ? [] : [ready ? "数据面可服务" : "数据面未就绪"],
    );
    setStat(
      ui.statRepair,
      ui.statRepairHint,
      repair === null ? "—" : repair ? "需要" : "无需",
      repair === null ? [] : [repair ? "请检查配置错误" : "快照编译正常"],
    );
    setStat(
      ui.statGeneration,
      ui.statGenerationHint,
      generation === null ? "—" : generation,
      generation === null ? [] : ["当前快照代次"],
    );
    setStat(
      ui.statProviders,
      ui.statProvidersHint,
      providerPrimary,
      countHints(providerCounts, "启用", { unreadable: "不可读" }),
    );
    setStat(
      ui.statModels,
      ui.statModelsHint,
      modelPrimary,
      countHints({ ...modelCounts, enabled: firstNumber(modelCounts.enabled, state.enabled_models) }, "启用", { stale: "已移除" }),
    );
    setStat(
      ui.statKeys,
      ui.statKeysHint,
      keyPrimary,
      countHints(keyCounts, "启用", { revoked: "已撤销" }),
    );

    ui.stateTimestamp.textContent = `更新于 ${formatClock(new Date())}`;

    const lastError = firstDefined(state.last_error, state.lastError);
    if (isMissing(lastError)) {
      ui.lastErrorWrap.hidden = true;
      ui.lastError.textContent = "";
    } else {
      ui.lastError.textContent = formatErrorValue(lastError);
      ui.lastErrorWrap.hidden = false;
    }

    if (
      Object.prototype.hasOwnProperty.call(state, "local_key_once") &&
      !isMissing(state.local_key_once)
    ) {
      const localKey = oneTimeText(state.local_key_once);
      if (localKey) {
        app.localKeyText = localKey;
        ui.localKeyOnce.textContent = localKey;
        ui.localKeyWrap.hidden = false;
      }
    }
  }

  function countHints(counts, enabledLabel, labels = {}) {
    const hints = [];
    if (counts.enabled !== null && counts.enabled !== undefined) {
      hints.push(`${enabledLabel} ${counts.enabled}`);
    }
    if (counts.unreadable) {
      hints.push(`${labels.unreadable || "不可读"} ${counts.unreadable}`);
    }
    if (counts.stale) {
      hints.push(`${labels.stale || "stale"} ${counts.stale}`);
    }
    if (counts.revoked) {
      hints.push(`${labels.revoked || "已撤销"} ${counts.revoked}`);
    }
    return hints;
  }

  function setStat(valueNode, hintNode, value, hints) {
    valueNode.textContent =
      value === null || value === undefined ? "—" : String(value);
    hintNode.textContent = Array.isArray(hints) && hints.length > 0
      ? hints.join(" · ")
      : "";
  }

  async function loadProviders(options = {}) {
    try {
      const payload = await request("/admin/providers");
      app.providers = extractList(payload, ["providers"]);
      app.providersLoaded = true;
      renderProviders();
      if (app.modelsLoaded) {
        renderModels();
      }
      if (app.usageLoaded) {
        renderUsage();
      }
      return true;
    } catch (error) {
      if (!preserveReadError(ui.providersBody, 5, error, app.providersLoaded)) {
        app.providers = [];
        app.providersLoaded = false;
      }
      if (options.throwOnError) {
        throw error;
      }
      return false;
    }
  }

  async function loadModels(options = {}) {
    try {
      const payload = await request("/admin/models");
      app.models = extractList(payload, ["models", "model_routes"]);
      app.modelsLoaded = true;
      renderModels();
      renderRoutingModelPicker();
      if (app.routingGroupsLoaded) {
        renderRoutingGroups();
      }
      return true;
    } catch (error) {
      if (!preserveReadError(ui.modelsBody, 6, error, app.modelsLoaded)) {
        app.models = [];
        app.modelsLoaded = false;
        renderRoutingModelPicker();
      }
      if (options.throwOnError) {
        throw error;
      }
      return false;
    }
  }

  async function loadClientKeys(options = {}) {
    try {
      const payload = await request("/admin/client-keys");
      app.clientKeys = extractList(payload, [
        "client_keys",
        "clientKeys",
        "keys",
      ]);
      app.clientKeysLoaded = true;
      renderClientKeys();
      if (app.usageLoaded) {
        renderUsage();
      }
      return true;
    } catch (error) {
      if (!preserveReadError(ui.clientKeysBody, 6, error, app.clientKeysLoaded)) {
        app.clientKeys = [];
        app.clientKeysLoaded = false;
      }
      if (options.throwOnError) {
        throw error;
      }
      return false;
    }
  }

  async function loadAgents(options = {}) {
    try {
      const payload = await request("/admin/agents");
      app.agents = extractList(payload, ["data", "agents"]);
        app.agentDrift = payload.drift || {};
      app.agentModels = Array.isArray(payload.models) ? payload.models : [];
      app.agentDefaultBase = payload.default_base_url || "";
      document.dispatchEvent(new CustomEvent("agentmesh:connection", { detail: { baseURL: app.agentDefaultBase } }));
      app.agentsLoaded = true;
      renderAgents();
      return true;
    } catch (error) {
      if (!preserveReadError(ui.agentsBody, 6, error, app.agentsLoaded)) {
        app.agents = [];
        app.agentsLoaded = false;
      }
      if (options.throwOnError) {
        throw error;
      }
      return false;
    }
  }

  function renderAgents() {
    if (app.agents.length === 0) {
      renderEmpty(ui.agentsBody, 6, "未检测到受支持的 Agent。");
      return;
    }
    const fragment = document.createDocumentFragment();
      for (const agent of app.agents.filter((agent) =>
        (document.getElementById("agent-scope").value === "all" || agent.exists) &&
        [agent.id, agent.name, agent.protocol].join(" ").toLowerCase().includes(document.getElementById("agent-search").value.toLowerCase()))) {
      const row = document.createElement("tr");

      const nameCell = document.createElement("td");
      const nameStack = document.createElement("div");
      nameStack.className = "cell-stack";
      const name = document.createElement("strong");
      name.className = "cell-title";
      name.textContent = agent.name || agent.id;
      const meta = document.createElement("span");
      meta.className = "cell-meta";
      meta.textContent = agent.protocol || agent.id;
      nameStack.append(name, meta);
      nameCell.append(nameStack);

      const statusCell = document.createElement("td");
      const statuses = document.createElement("div");
      statuses.className = "badge-stack";
      statuses.append(agent.exists ? badge("已配置") : badge("未配置", true));
        const drift = app.agentDrift?.[agent.id];
        if (drift?.drifted || drift?.modified_externally) statuses.append(badge("Drift · 外部修改", true));
        else if (drift?.connected) statuses.append(badge("已连接"));
      if (agent.error) {
        statuses.append(badge(agent.error, true));
      }
      statusCell.append(statuses);

      const modelCell = document.createElement("td");
      modelCell.className = "url-cell";
      modelCell.textContent = agent.current?.model || "—";
      if (agent.current?.base_url) {
        modelCell.append(document.createElement("br"));
        const base = document.createElement("span");
        base.className = "cell-meta";
        base.textContent = agent.current.base_url;
        modelCell.append(base);
      }

      const pathCell = document.createElement("td");
      pathCell.className = "url-cell";
      pathCell.textContent = agent.config_path || "—";
      if (agent.config_path) {
        pathCell.title = agent.config_path;
      }

      const supportCell = document.createElement("td");
      const supportStack = document.createElement("div");
      supportStack.className = "badge-stack";
      supportStack.append(supportBadge(agent.support));
      if (Array.isArray(agent.notes) && agent.notes.length > 0) {
        const note = document.createElement("span");
        note.className = "cell-meta";
        note.textContent = agent.notes[0];
        supportStack.append(note);
      }
      supportCell.append(supportStack);

      const actionsCell = document.createElement("td");
      const actions = document.createElement("div");
      actions.className = "row-actions";
      const configure = rowButton("配置", "");
      configure.dataset.agentAction = "configure";
      configure.dataset.agentId = agent.id;
      if (agent.support === "read_only") {
        configure.disabled = true;
        configure.title = "协议尚未实现，只能读取现状";
      }
      actions.append(configure);
        if (drift?.connected) {
          const disconnect = rowButton("Disconnect 还原", "button-danger");
          disconnect.addEventListener("click", () => {
            if (!window.confirm(`还原 ${agent.name || agent.id} 连接前的配置？当前配置将被备份替换。`)) return;
            void runAction(disconnect, async () => {
              await api(`/admin/agents/${encodeURIComponent(agent.id)}/disconnect`, { method: "POST", body: { confirm: true } });
              await loadAgents({ throwOnError: true }); showNotice("Agent 已还原。");
            }, "还原中…");
          });
          actions.append(disconnect);
        }
      actionsCell.append(actions);

      row.append(nameCell, statusCell, modelCell, pathCell, supportCell, actionsCell);
      fragment.append(row);
    }
    ui.agentsBody.replaceChildren(fragment);
  }

  function supportBadge(support) {
    if (support === "full") {
      return badge("可写");
    }
    if (support === "partial") {
      return badge("部分支持", true);
    }
    return badge("只读", true);
  }

  function openAgentForm(agent) {
    app.agentSelected = agent.id;
    app.agentPreviewKey = "";
    ui.agentFormTitle.textContent = `配置 ${agent.name || agent.id}`;
    ui.agentFormPath.textContent = agent.config_path
      ? `配置文件：${agent.config_path}`
      : "尚未找到配置文件，将在默认路径创建。";

    ui.agentModel.replaceChildren();
    const models = app.agentModels.slice();
    let current = agent.current?.model || "";
    if (current.startsWith("agentmesh/")) {
      current = current.slice("agentmesh/".length);
    }
    if (current && !models.includes(current)) {
      models.unshift(current);
    }
    for (const model of models) {
      const option = document.createElement("option");
      option.value = model;
      option.textContent = model;
      ui.agentModel.append(option);
    }
    if (current) {
      ui.agentModel.value = current;
    }
    ui.agentBaseURL.value =
      app.agentDefaultBase || "http://127.0.0.1:18080";
    ui.agentAPIKey.value = "";
    const isCodex = agent.id === "codex";
    ui.agentEffortField.hidden = !isCodex;
    ui.agentKeyField.className = isCodex ? "field span-8" : "field span-12";
    ui.agentReasoningEffort.value = isCodex
      ? agent.current?.reasoning_effort || ""
      : "";

    const readOnly = agent.support === "read_only";
    ui.agentPreviewButton.disabled = readOnly;
    ui.agentApplyButton.disabled = readOnly;
    const notes = Array.isArray(agent.notes) ? agent.notes : [];
    ui.agentFormHint.textContent = readOnly
      ? notes.join(" ") || "当前只支持读取，不支持写入。"
      : notes.join(" ") || "先预览，再写入。写入前会自动备份原文件。";

    ui.agentPreviewWrap.hidden = true;
    ui.agentPreviewDiff.textContent = "";
    ui.agentPreviewWarnings.replaceChildren();
    ui.agentPreviewWarnings.hidden = true;
    ui.agentForm.hidden = false;
    ui.agentBackupWrap.hidden = false;
    void loadAgentBackups(agent.id);
    ui.agentForm.scrollIntoView({ behavior: "smooth", block: "nearest" });
  }

  function closeAgentForm() {
    app.agentSelected = "";
    app.agentPreviewKey = "";
    app.agentBackups = [];
    app.agentBackupsVersion += 1;
    ui.agentForm.hidden = true;
    ui.agentPreviewWrap.hidden = true;
    ui.agentBackupWrap.hidden = true;
    ui.agentPreviewDiff.textContent = "";
    ui.agentPreviewWarnings.replaceChildren();
    ui.agentBackups.replaceChildren();
  }

  function agentTarget() {
    const out = {
      model: ui.agentModel.value,
      base_url: ui.agentBaseURL.value.trim(),
      api_key: ui.agentAPIKey.value.trim(),
    };
    if (app.agentSelected === "codex" && ui.agentReasoningEffort.value) {
      out.reasoning_effort = ui.agentReasoningEffort.value;
    }
    return out;
  }

  function agentSignature(target) {
    return JSON.stringify([
      target.model,
      target.base_url,
      target.api_key,
      target.reasoning_effort || "",
    ]);
  }

  async function previewAgent() {
    if (!app.agentSelected) {
      throw new ApiError("agent_not_selected", "请先选择一个 Agent。");
    }
    const target = agentTarget();
    if (!target.model) {
      throw new ApiError("agent_model_required", "请选择一个模型。");
    }
    const change = await request(
      `/admin/agents/${encodeURIComponent(app.agentSelected)}/preview`,
      { method: "POST", body: target },
    );
    ui.agentPreviewWrap.hidden = false;
    ui.agentPreviewPath.textContent = change.changed
      ? change.path
      : `${change.path}（已经是目标状态）`;
    ui.agentPreviewDiff.textContent = change.changed
      ? change.diff
      : "配置已经是目标状态，无需写入。";
    ui.agentPreviewWarnings.replaceChildren();
    const warnings = Array.isArray(change.warnings) ? change.warnings : [];
    for (const warning of warnings) {
      const item = document.createElement("li");
      item.textContent = warning;
      ui.agentPreviewWarnings.append(item);
    }
    ui.agentPreviewWarnings.hidden = warnings.length === 0;
    app.agentPreviewKey = agentSignature(target);
    showNotice("预览已生成，确认后写入。");
  }

  async function applyAgent() {
    if (!app.agentSelected) {
      throw new ApiError("agent_not_selected", "请先选择一个 Agent。");
    }
    const target = agentTarget();
    if (!app.agentPreviewKey || app.agentPreviewKey !== agentSignature(target)) {
      throw new ApiError("agent_preview_required", "请先预览当前参数，再写入。");
    }
    const result = await request(
      `/admin/agents/${encodeURIComponent(app.agentSelected)}/apply`,
      { method: "POST", body: { ...target, confirm: true } },
    );
    app.agentPreviewKey = "";
    showNotice(
      result.changed
        ? `已写入 ${result.path}，备份 ${result.backup_id}。`
        : "配置已经是目标状态，无需写入。",
    );
    await loadAgents();
    await loadAgentBackups(app.agentSelected);
  }

  async function loadAgentBackups(agentId) {
    if (!agentId) {
      return;
    }
    const version = ++app.agentBackupsVersion;
    try {
      const payload = await request(
        `/admin/agents/${encodeURIComponent(agentId)}/backups`,
      );
      if (version !== app.agentBackupsVersion || app.agentSelected !== agentId) {
        return;
      }
      app.agentBackups = extractList(payload, ["data", "backups"]);
    } catch (error) {
      if (version !== app.agentBackupsVersion || app.agentSelected !== agentId) {
        return;
      }
      app.agentBackups = [];
      showError(error);
    }
    renderAgentBackups(agentId);
  }

  function renderAgentBackups(agentId) {
    ui.agentBackups.replaceChildren();
    if (app.agentBackups.length === 0) {
      const empty = document.createElement("p");
      empty.className = "hint";
      empty.textContent = "暂无备份。";
      ui.agentBackups.append(empty);
      return;
    }
    for (const backup of app.agentBackups) {
      const row = document.createElement("div");
      row.className = "agent-backup-row";
      const meta = document.createElement("div");
      meta.className = "cell-stack";
      const title = document.createElement("strong");
      title.className = "cell-title";
      title.textContent = backup.existed ? "写入前已有配置" : "写入前文件不存在";
      const time = document.createElement("span");
      time.className = "cell-meta";
      time.textContent = backup.created_at
        ? new Date(backup.created_at).toLocaleString("zh-CN")
        : backup.id;
      meta.append(title, time);
      const revert = rowButton("回滚", "");
      revert.addEventListener("click", () => {
        if (!window.confirm("回滚会用这份备份覆盖当前配置，继续？")) {
          return;
        }
        void runAction(
          revert,
          async () => {
            await request(
              `/admin/agents/${encodeURIComponent(agentId)}/rollback`,
              {
                method: "POST",
                body: { backup_id: backup.id, confirm: true },
              },
            );
            showNotice("已回滚到所选备份。");
            await loadAgents();
            await loadAgentBackups(agentId);
          },
          "回滚中…",
        );
      });
      row.append(meta, revert);
      ui.agentBackups.append(row);
    }
  }

  async function loadSessions(options = {}) {
    const params = new URLSearchParams();
    const source = ui.sessionSource.value;
    if (source) {
      params.set("source", source);
    }
    const query = ui.sessionQuery.value.trim();
    if (query) {
      params.set("q", query);
    }
    params.set("limit", "100");
    const version = ++app.sessionsVersion;
    const queryKey = params.toString();
    if (app.sessionsQuery !== queryKey) {
      app.sessions = null;
      app.sessionsLoaded = false;
      renderEmpty(ui.sessionsBody, 7, "正在读取当前筛选的会话…");
    }
    app.sessionsQuery = queryKey;
    ui.sessionsStatus.textContent = "正在扫描本机会话目录…";
    try {
      const payload = await request(`/admin/sessions?${params.toString()}`);
      if (version !== app.sessionsVersion) return false;
      app.sessions = isObject(payload) ? payload : {};
      app.sessionsLoaded = true;
      renderSessions();
      return true;
    } catch (error) {
      if (version !== app.sessionsVersion) return false;
      const kept = preserveReadError(ui.sessionsBody, 7, error, app.sessionsLoaded);
      if (!kept) { app.sessions = null; app.sessionsLoaded = false; }
      ui.sessionsStatus.textContent = "会话索引读取失败。";
      ui.sessionsWarning.hidden = false;
      ui.sessionsWarning.textContent = errorText(error);
      if (options.throwOnError) {
        throw error;
      }
      return false;
    }
  }

  function renderSessions() {
    const payload = isObject(app.sessions) ? app.sessions : {};
    const sessions = Array.isArray(payload.sessions) ? payload.sessions : [];
    const sources = Array.isArray(payload.sources) ? payload.sources : [];
    ui.sessionsWarning.hidden = true;
    ui.sessionsWarning.textContent = "";

    const scannedAt = payload.scanned_at ? formatDate(payload.scanned_at) : "刚刚";
    const warnings = Array.isArray(payload.warnings) ? payload.warnings : [];
    const limited = warnings.includes("limit_reached");
    const degraded =
      payload.partial === true &&
      (!limited ||
        warnings.some(
          (warning) =>
            warning === "scan_deadline" || String(warning).startsWith("source_partial"),
        ));
    const limitText = limited ? ` · 显示前 ${sessions.length} 个` : "";
    const partialText = degraded ? " · 部分结果（达到时间或数量上限）" : "";
    ui.sessionsStatus.textContent = `最近扫描 ${scannedAt} · ${sessions.length} 个会话${limitText}${partialText}`;

    const body = document.createDocumentFragment();
    if (sessions.length === 0) {
      const row = document.createElement("tr");
      const cell = document.createElement("td");
      cell.className = "empty-cell";
      cell.colSpan = 7;
      cell.textContent = "没有找到会话。确认对应 Agent 已在本机运行过，或调整筛选条件。";
      row.append(cell);
      body.append(row);
    }
    for (const session of sessions) {
      const row = document.createElement("tr");
      const title = document.createElement("td");
      const titleText = document.createElement("strong");
      titleText.textContent = session.title || "(未命名会话)";
      title.append(titleText);
      if (session.model) {
        const meta = document.createElement("span");
        meta.className = "cell-meta";
        meta.textContent = session.model;
        title.append(meta);
      }
      row.append(title, textCell(session.source_label || session.source));

      const project = document.createElement("td");
      project.className = "session-project";
      project.textContent = shortenProject(session.project);
      if (session.project) {
        project.title = session.project;
      }
      row.append(project);
      row.append(textCell(session.updated_at ? formatDate(session.updated_at) : "—"));
      row.append(textCell(session.turns ? String(session.turns) : "—"));
      row.append(
        textCell(
          session.tokens_known
            ? `${countText(session.input_tokens)} / ${countText(session.output_tokens)}`
            : "—",
        ),
      );

      const action = document.createElement("td");
      if (session.resume_command) {
        const button = document.createElement("button");
        button.type = "button";
        button.className = "button button-small";
        button.dataset.sessionResume = session.resume_command;
        button.textContent = "复制恢复命令";
        action.append(button);
      } else if (session.resume_hint) {
        const hint = document.createElement("span");
        hint.className = "cell-meta";
        hint.textContent = session.resume_hint;
        action.append(hint);
      } else {
        action.textContent = "—";
      }
      row.append(action);
      body.append(row);
    }
    ui.sessionsBody.replaceChildren(body);

    const chips = document.createDocumentFragment();
    for (const source of sources) {
      const chip = document.createElement("div");
      chip.className = "session-source";
      const name = document.createElement("strong");
      name.textContent = source.label || source.id;
      const state = document.createElement("span");
      if (!source.found) {
        state.textContent = "未检测到本机会话目录";
      } else if (source.error) {
        state.textContent = `读取失败：${source.error}`;
      } else {
        state.textContent = `${source.sessions || 0} 个会话${source.partial ? " · 部分" : ""}`;
      }
      chip.append(name, state);
      chips.append(chip);
    }
    if (sources.length === 0) {
      const empty = document.createElement("p");
      empty.className = "meta-line";
      empty.textContent = "没有来源状态。";
      chips.append(empty);
    }
    ui.sessionSources.replaceChildren(chips);
  }

  async function loadLibrary(options = {}) {
    try {
      const payload = await request("/admin/library");
      app.library = isObject(payload) ? payload : {};
      app.libraryLoaded = true;
      ui.libraryError.hidden = true;
      ui.libraryError.textContent = "";
      renderLibrary();
      return true;
    } catch (error) {
      app.library = null;
      app.libraryLoaded = false;
      ui.libraryStatus.textContent = "资源库读取失败。";
      ui.libraryError.hidden = false;
      ui.libraryError.textContent = errorText(error);
      renderTableError(ui.libraryBody, 6, error);
      if (options.throwOnError) {
        throw error;
      }
      return false;
    }
  }

  function renderLibrary() {
    const payload = isObject(app.library) ? app.library : {};
    const assets = (Array.isArray(payload.assets) ? payload.assets : []).filter((asset) => asset.kind === document.getElementById("library-kind").value);
    const bindings = Array.isArray(payload.bindings) ? payload.bindings : [];
    const targets = Array.isArray(payload.targets) ? payload.targets : [];
    app.libraryTargets = targets;
    ui.libraryStatus.textContent = `共 ${assets.length} 个资产 · ${bindings.length} 条应用记录`;
    renderLibraryTargets(targets);
    renderLibraryAssets(assets, bindings);
    renderLibraryBindings(bindings, assets);
  }

  function renderLibraryTargets(targets) {
    const previous = new Set(selectedLibraryTargets());
    const fragment = document.createDocumentFragment();
    for (const target of targets) {
      const label = document.createElement("label");
      label.className = "library-target";
      const input = document.createElement("input");
      input.type = "checkbox";
      input.value = target.id;
      input.dataset.libraryTarget = target.id;
      input.disabled = target.available !== true;
      input.checked =
        target.available === true &&
        (previous.size === 0 ? true : previous.has(target.id));
      const copy = document.createElement("span");
      copy.className = "library-target-copy";
      const name = document.createElement("strong");
      name.textContent = target.label || target.id;
      const path = document.createElement("span");
      path.className = "cell-meta";
      path.textContent = target.available
        ? target.path
        : `${target.path || target.id}（未检测到目录）`;
      copy.append(name, path);
      label.append(input, copy);
      fragment.append(label);
    }
    if (targets.length === 0) {
      const empty = document.createElement("p");
      empty.className = "meta-line";
      empty.textContent = "没有可用的本机 Agent 目标。";
      fragment.append(empty);
    }
    ui.libraryTargets.replaceChildren(fragment);
  }

  function selectedLibraryTargets() {
    return Array.from(
      ui.libraryTargets.querySelectorAll("input[data-library-target]:checked"),
    ).map((input) => input.dataset.libraryTarget);
  }

  function renderLibraryAssets(assets, bindings) {
    const counts = new Map();
    for (const binding of bindings) {
      counts.set(binding.asset_id, (counts.get(binding.asset_id) || 0) + 1);
    }
    const fragment = document.createDocumentFragment();
    if (assets.length === 0) {
      const row = document.createElement("tr");
      const cell = document.createElement("td");
      cell.className = "empty-cell";
      cell.colSpan = 6;
      cell.textContent = "资源库还是空的。先在上方保存一条指令资产。";
      row.append(cell);
      fragment.append(row);
      ui.libraryBody.replaceChildren(fragment);
      return;
    }
    for (const asset of assets) {
      const row = document.createElement("tr");
      const name = document.createElement("td");
      const strong = document.createElement("strong");
      strong.textContent = asset.name || asset.id;
      name.append(strong);
      if (asset.description) {
        const meta = document.createElement("span");
        meta.className = "cell-meta";
        meta.textContent = asset.description;
        name.append(meta);
      }
      row.append(name, textCell(asset.kind === "instruction" ? "指令" : asset.kind));

      const status = document.createElement("td");
      status.append(badge(asset.enabled ? "启用" : "停用", asset.enabled !== true));
      row.append(status, textCell(asset.updated_at ? formatDate(asset.updated_at) : "—"));
      row.append(textCell(String(counts.get(asset.id) || 0)));

      const actions = document.createElement("td");
      const actionWrap = document.createElement("div");
      actionWrap.className = "table-actions";
      for (const [action, label, style] of [
        ["edit", "编辑", "button-quiet"],
        ["preview", "预览", "button-quiet"],
        ["apply", "应用", ""],
        ["rollback", "回滚", "button-quiet"],
        ["delete", "删除", "button-danger"],
      ]) {
        const button = document.createElement("button");
        button.type = "button";
        button.className = `button button-small ${style}`.trim();
        button.dataset.libraryAction = action;
        button.dataset.libraryId = asset.id;
        button.textContent = label;
        actionWrap.append(button);
      }
      actions.append(actionWrap);
      row.append(actions);
      fragment.append(row);
    }
    ui.libraryBody.replaceChildren(fragment);
  }

  function renderLibraryBindings(bindings, assets) {
    const names = new Map(assets.map((asset) => [asset.id, asset.name || asset.id]));
    const labels = new Map(app.libraryTargets.map((target) => [target.id, target.label || target.id]));
    const fragment = document.createDocumentFragment();
    if (bindings.length === 0) {
      const row = document.createElement("tr");
      const cell = document.createElement("td");
      cell.className = "empty-cell";
      cell.colSpan = 4;
      cell.textContent = "暂无应用记录。";
      row.append(cell);
      fragment.append(row);
      ui.libraryBindingsBody.replaceChildren(fragment);
      return;
    }
    for (const binding of bindings) {
      const row = document.createElement("tr");
      row.append(
        textCell(names.get(binding.asset_id) || binding.asset_id),
        textCell(labels.get(binding.agent_id) || binding.agent_id),
      );
      const path = document.createElement("td");
      path.className = "session-project";
      path.textContent = binding.path;
      path.title = binding.path;
      row.append(path, textCell(binding.applied_at ? formatDate(binding.applied_at) : "—"));
      fragment.append(row);
    }
    ui.libraryBindingsBody.replaceChildren(fragment);
  }

  async function handleLibraryCreate() {
    await runAction(
      ui.libraryCreate,
      async () => {
        await api(libraryEditID ? `/admin/library/${encodeURIComponent(libraryEditID)}` : "/admin/library", {
          method: libraryEditID ? "PATCH" : "POST",
          body: {
            kind: document.getElementById("library-kind").value,
            name: ui.libraryName.value.trim(),
            description: ui.libraryDescription.value.trim(),
            content: ui.libraryContent.value,
          },
        });
        const kind = document.getElementById("library-kind").value;
        ui.libraryForm.reset(); libraryEditID = "";
        document.getElementById("library-kind").value = kind;
        await loadLibrary({ throwOnError: true });
        showNotice("指令资产已保存。");
      },
      "保存中…",
    );
  }

  async function previewLibraryAsset(id) {
    const agents = selectedLibraryTargets();
    if (agents.length === 0) {
      showError(new ApiError("library_target_required", "先勾选至少一个应用目标。"));
      return;
    }
    ui.libraryDiff.textContent = "正在计算差异…";
    try {
      const parts = [];
      for (const agent of agents) {
        const payload = await api(
          `/admin/library/${encodeURIComponent(id)}/preview`,
          { method: "POST", body: { agent } },
        );
        const change = isObject(payload?.change) ? payload.change : {};
        const label =
          app.libraryTargets.find((target) => target.id === agent)?.label || agent;
        parts.push(`### ${label}\n${change.diff || "（没有变化）"}`);
      }
      ui.libraryDiff.textContent = parts.join("\n\n");
    } catch (error) {
      ui.libraryDiff.textContent = errorText(error);
      showError(error);
    }
  }

  async function applyLibraryAsset(id, button) {
    const agents = selectedLibraryTargets();
    if (agents.length === 0) {
      showError(new ApiError("library_target_required", "先勾选至少一个应用目标。"));
      return;
    }
    const asset = (app.library?.assets || []).find((item) => item.id === id);
    const confirmed = window.confirm(
      `将把“${asset?.name || id}”写入 ${agents.length} 个 Agent 的全局指令文件。是否继续？`,
    );
    if (!confirmed) {
      return;
    }
    await runAction(
      button,
      async () => {
        const payload = await api(
          `/admin/library/${encodeURIComponent(id)}/apply`,
          { method: "POST", body: { agents, confirm: true } },
        );
        await loadLibrary({ throwOnError: true });
        const applied = Array.isArray(payload?.results) ? payload.results.length : agents.length;
        showNotice(`已应用到 ${applied} 个目标。`);
      },
      "写入中…",
    );
  }

  async function rollbackLibraryAsset(id, button) {
    const agents = selectedLibraryTargets();
    if (agents.length === 0) {
      showError(new ApiError("library_target_required", "先勾选至少一个应用目标。"));
      return;
    }
    if (!window.confirm(`从 ${agents.length} 个目标移除该资产的托管块？`)) {
      return;
    }
    await runAction(
      button,
      async () => {
        try {
          await api(`/admin/library/${encodeURIComponent(id)}/rollback`, {
            method: "POST",
            body: { agents },
          });
        } catch (error) {
          if (!(error instanceof ApiError) || error.code !== "library_block_modified") {
            throw error;
          }
          if (!window.confirm("检测到托管块被手工修改。仍要删除这个块吗？")) {
            return;
          }
          await api(`/admin/library/${encodeURIComponent(id)}/rollback`, {
            method: "POST",
            body: { agents, force: true },
          });
        }
        await loadLibrary({ throwOnError: true });
        ui.libraryDiff.textContent = "回滚完成。再次预览可确认目标文件已恢复。";
        showNotice("已回滚选中的目标。");
      },
      "回滚中…",
    );
  }

  async function deleteLibraryAsset(id, button) {
    if (
      !window.confirm(
        "删除资源库条目不会自动回滚已经写入的文件。确定删除吗？",
      )
    ) {
      return;
    }
    await runAction(
      button,
      async () => {
        await api(`/admin/library/${encodeURIComponent(id)}`, { method: "DELETE" });
        await loadLibrary({ throwOnError: true });
        ui.libraryDiff.textContent = "先勾选目标，再点击某个资产的“预览”。";
        showNotice("资源库条目已删除。");
      },
      "删除中…",
    );
  }

  async function loadUsage(options = {}) {
    try {
      const payload = await request("/admin/usage");
      app.usage = isObject(payload) ? payload : {};
      app.usageLoaded = true;
      ui.usageError.hidden = true;
      ui.usageError.textContent = "";
      renderUsage();
      return true;
    } catch (error) {
      if (app.usageLoaded && ![401, 403].includes(error.status)) {
        ui.usageError.hidden = false;
        ui.usageError.textContent = `刷新失败，当前保留上次读取的用量：${errorText(error)}`;
      } else {
        app.usage = null;
        app.usageLoaded = false;
        renderUsageError(error);
      }
      if (options.throwOnError) {
        throw error;
      }
      return false;
    }
  }

  async function loadPrivacy(options = {}) {
    try {
      const payload = await request("/admin/privacy");
      app.privacySettings = isObject(payload?.settings) ? payload.settings : {};
      app.privacyEvents = Array.isArray(payload?.events) ? payload.events : [];
      app.privacyCategories = Array.isArray(payload?.available_categories)
        ? payload.available_categories
        : [];
      app.privacyLoaded = true;
      renderPrivacy();
      return true;
    } catch (error) {
      app.privacySettings = null;
      app.privacyEvents = [];
      app.privacyLoaded = false;
      ui.privacyStatus.textContent = `脱敏状态读取失败：${errorText(error)}`;
      renderTableError(ui.privacyEventsBody, 5, error);
      if (options.throwOnError) {
        throw error;
      }
      return false;
    }
  }

  function renderPrivacy() {
    const settings = isObject(app.privacySettings) ? app.privacySettings : {};
    const categories = Array.isArray(settings.categories)
      ? settings.categories
      : [];
    const available = app.privacyCategories.length > 0
      ? app.privacyCategories
      : Object.keys(privacyCategoryLabels);

    ui.privacyEnabled.checked = readBoolean(settings.enabled) === true;
    ui.privacyAction.value =
      settings.action === "block" ? "block" : "mask";
    ui.privacyCustomWords.value = Array.isArray(settings.custom_words)
      ? settings.custom_words.join("\n")
      : "";

    const selected = new Set(categories);
    const fragment = document.createDocumentFragment();
    for (const category of available) {
      const label = document.createElement("label");
      label.className = "privacy-category";
      const input = document.createElement("input");
      input.type = "checkbox";
      input.value = category;
      input.dataset.privacyCategory = category;
      input.checked = selected.has(category);
      const text = document.createElement("span");
      text.textContent = privacyCategoryLabel(category);
      label.append(input, text);
      fragment.append(label);
    }
    ui.privacyCategories.replaceChildren(fragment);

    const enabled = readBoolean(settings.enabled) === true;
    const action = settings.action === "block" ? "拒绝请求" : "替换后转发";
    ui.privacyStatus.textContent = enabled
      ? `已启用 · ${action} · ${categories.length} 个检测类别`
      : "脱敏已关闭；请求会原样转发。";
    renderPrivacyEvents();
  }

  function privacyCategoryLabel(category) {
    return privacyCategoryLabels[category] || category;
  }

  function renderPrivacyEvents() {
    if (!Array.isArray(app.privacyEvents) || app.privacyEvents.length === 0) {
      renderEmpty(ui.privacyEventsBody, 5, "暂无命中记录。");
      return;
    }
    const fragment = document.createDocumentFragment();
    for (const event of app.privacyEvents) {
      const row = document.createElement("tr");

      const timeCell = document.createElement("td");
      timeCell.className = "cell-meta";
      timeCell.textContent = event.at ? formatDate(event.at) : "—";

      const keyCell = document.createElement("td");
      keyCell.className = "cell-meta";
      keyCell.textContent = event.key_id || "—";

      const actionCell = document.createElement("td");
      actionCell.append(
        event.action === "block"
          ? badge("已阻止")
          : badge("已替换", true),
      );

      const categoriesCell = document.createElement("td");
      categoriesCell.textContent =
        Array.isArray(event.categories) && event.categories.length > 0
          ? event.categories.map(privacyCategoryLabel).join(" · ")
          : "—";

      const matchesCell = document.createElement("td");
      matchesCell.textContent = String(event.matches ?? 0);

      row.append(timeCell, keyCell, actionCell, categoriesCell, matchesCell);
      fragment.append(row);
    }
    ui.privacyEventsBody.replaceChildren(fragment);
  }

  async function loadMiddleware(options = {}) {
    try {
      const payload = await request("/admin/middleware");
      app.middlewareSettings = isObject(payload?.settings) ? payload.settings : {};
      app.middlewareLoaded = true;
      renderMiddleware();
      return true;
    } catch (error) {
      app.middlewareSettings = null;
      app.middlewareLoaded = false;
      ui.middlewareStatus.textContent = `插件状态读取失败：${errorText(error)}`;
      return false;
    }
  }

  function middlewareMappings(value) {
    return isObject(value) ? value : {};
  }

  function middlewareMappingRow(source = "", target = "") {
    const row = document.createElement("tr");
    const sourceInput = document.createElement("input");
    sourceInput.className = "middleware-source";
    sourceInput.value = source;
    sourceInput.placeholder = "old-model";
    sourceInput.setAttribute("aria-label", "原模型");
    const targetInput = document.createElement("input");
    targetInput.className = "middleware-target";
    targetInput.value = target;
    targetInput.placeholder = "mock/mock-small";
    targetInput.setAttribute("aria-label", "目标模型");
    const remove = document.createElement("button");
    remove.type = "button";
    remove.className = "button button-small";
    remove.dataset.middlewareRemove = "";
    remove.textContent = "删除";
    row.append(cellNode(sourceInput), cellNode(targetInput), cellNode(remove));
    return row;
  }

  function cellNode(node) {
    const cell = document.createElement("td");
    cell.append(node);
    return cell;
  }

  function renderMiddleware() {
    const settings = isObject(app.middlewareSettings) ? app.middlewareSettings : {};
    ui.middlewareEnabled.checked = readBoolean(settings.enabled) === true;
    ui.middlewarePrompt.value = typeof settings.system_prompt === "string"
      ? settings.system_prompt
      : "";
    renderMiddlewareMappings(middlewareMappings(settings.model_mappings));
    ui.middlewareStatus.textContent = readBoolean(settings.enabled) === true
      ? `已启用 · ${Object.keys(middlewareMappings(settings.model_mappings)).length} 条映射`
      : "插件已关闭；请求会原样进入路由。";
  }

  function renderMiddlewareMappings(mappings) {
    const rows = Object.entries(mappings)
      .sort(([left], [right]) => left.localeCompare(right))
      .map(([source, target]) => middlewareMappingRow(source, String(target)));
    if (rows.length === 0) {
      rows.push(middlewareMappingRow());
    }
    ui.middlewareMappingsBody.replaceChildren(...rows);
  }

  function renderMiddlewareMappingTargets() {
    for (const target of ui.middlewareMappingsBody.querySelectorAll(".middleware-target")) {
      target.setAttribute("list", "middleware-target-list");
    }
    let list = document.getElementById("middleware-target-list");
    if (!list) {
      list = document.createElement("datalist");
      list.id = "middleware-target-list";
      document.body.append(list);
    }
    const fragment = document.createDocumentFragment();
    for (const modelValue of app.models) {
      const model = modelView(modelValue);
      if (!model.enabled) continue;
      const option = document.createElement("option");
      option.value = model.publicId;
      fragment.append(option);
    }
    list.replaceChildren(fragment);
  }

  function collectMiddlewareMappings() {
    const mappings = {};
    const seen = new Set();
    for (const row of ui.middlewareMappingsBody.querySelectorAll("tr")) {
      const source = row.querySelector(".middleware-source")?.value.trim();
      const target = row.querySelector(".middleware-target")?.value.trim();
      if (!source && !target) continue;
      if (!source || !target) {
        throw new ApiError("middleware_mapping_empty", "模型映射的原模型和目标都必须填写。");
      }
      if (seen.has(source)) {
        throw new ApiError("middleware_mapping_duplicate", "同一个原模型只能有一条映射。");
      }
      seen.add(source);
      mappings[source] = target;
    }
    return mappings;
  }

  async function saveMiddleware() {
    const payload = await api("/admin/middleware", {
      method: "PUT",
      body: {
        enabled: ui.middlewareEnabled.checked,
        model_mappings: collectMiddlewareMappings(),
        system_prompt: ui.middlewarePrompt.value,
      },
    });
    app.middlewareSettings = isObject(payload?.settings) ? payload.settings : {};
    app.middlewareLoaded = true;
    renderMiddleware();
    showNotice(ui.middlewareEnabled.checked ? "插件设置已保存，新请求立即生效。" : "插件已关闭，新请求不改写。");
  }

  async function savePrivacy() {
    const categories = Array.from(
      ui.privacyCategories.querySelectorAll(
        "input[data-privacy-category]:checked",
      ),
      (input) => input.dataset.privacyCategory,
    );
    const customWords = ui.privacyCustomWords.value
      .split(/\r?\n/)
      .map((word) => word.trim())
      .filter((word) => word.length > 0);
    const payload = await api("/admin/privacy", {
      method: "PUT",
      body: {
        enabled: ui.privacyEnabled.checked,
        action: ui.privacyAction.value,
        categories,
        custom_words: customWords,
      },
    });
    app.privacySettings = isObject(payload?.settings) ? payload.settings : {};
    app.privacyLoaded = true;
    renderPrivacy();
    showNotice(
      ui.privacyEnabled.checked
        ? "脱敏设置已保存，新请求立即生效。"
        : "脱敏已关闭，新请求会原样转发。",
    );
  }

  async function testPrivacy() {
    const text = ui.privacyTestText.value;
    if (!text) {
      throw new ApiError("privacy_test_text_required", "请先输入待检测文本。");
    }
    const result = await api("/admin/privacy/test", {
      method: "POST",
      body: { text },
    });
    const matches = Number(result?.matches) || 0;
    const categories = Array.isArray(result?.categories)
      ? result.categories.map(privacyCategoryLabel)
      : [];
    ui.privacyTestOutput.textContent =
      typeof result?.masked === "string" ? result.masked : "";
    ui.privacyTestOutput.hidden = false;
    if (matches === 0) {
      ui.privacyTestSummary.textContent = "未检测到匹配。";
      return;
    }
    const action =
      result.enabled === false
        ? "当前未启用；预览仍显示可能命中的内容"
        : result.action === "block"
          ? "启用后该请求会被拒绝"
          : "启用后该请求会替换后转发";
    ui.privacyTestSummary.textContent =
      `检测到 ${matches} 处：${categories.join("、")} · ${action}`;
  }

  async function scanHostAgents() {
    try {
      const payload = await api("/admin/host/scan", {
        method: "POST",
        body: {},
      });
      app.hostAgents = extractList(payload, ["agents"]);
      app.hostLoaded = true;
      renderHostAgents(payload);
      return true;
    } catch (error) {
      app.hostAgents = [];
      app.hostLoaded = true;
      renderTableError(ui.hostAgentsBody, 3, error);
      ui.hostStatus.textContent = `扫描失败：${errorText(error)}`;
      throw error;
    }
  }

  async function scanLocalModels() {
    try {
      const payload = await api("/admin/host/local-models/scan", {
        method: "POST",
        body: {},
      });
      app.localSources = extractList(payload, ["sources"]);
      renderLocalSources();
      return true;
    } catch (error) {
      app.localSources = [];
      renderTableError(ui.localModelsBody, 3, error);
      ui.hostStatus.textContent = `本地模型发现失败：${errorText(error)}`;
      throw error;
    }
  }

  async function handleLocalModelImport(event) {
    event.preventDefault();
    hideError();
    hideNotice();
    if (!ui.localModelConfirm.checked) {
      showError(
        new ApiError(
          "local_model_import_confirm_required",
          "请先勾选确认后再导入本地模型目录。",
        ),
      );
      return;
    }
    const body = {
      kind: ui.localModelKind.value,
      base_url: ui.localModelBaseUrl.value.trim(),
      slug: ui.localModelSlug.value.trim(),
      name: ui.localModelName.value.trim(),
      confirm: true,
    };
    setButtonBusy(ui.localModelImportSubmit, true, "导入中…");
    try {
      const payload = await api("/admin/host/local-models/import", {
        method: "POST",
        body,
      });
      const provider = isObject(payload?.provider) ? payload.provider : {};
      await Promise.allSettled([loadProviders(), loadModels()]);
      ui.hostStatus.textContent = `已导入 ${provider.name || provider.slug || "本地来源"}；模型默认禁用。`;
      showNotice("本地模型目录已导入。");
    } catch (error) {
      showError(error);
    } finally {
      setButtonBusy(ui.localModelImportSubmit, false);
    }
  }

  async function loadRoutingGroups(options = {}) {
    try {
      const payload = await request("/admin/routing-groups");
      app.routingGroups = extractList(payload, [
        "routing_groups",
        "routingGroups",
        "groups",
      ]);
      app.routingGroupsLoaded = true;
      ui.routingGroupsError.hidden = true;
      ui.routingGroupsError.textContent = "";
      renderRoutingGroups();
      return true;
    } catch (error) {
      app.routingGroups = [];
      app.routingGroupsLoaded = false;
      ui.routingGroupsError.textContent = errorText(error);
      ui.routingGroupsError.hidden = false;
      renderTableError(ui.routingGroupsBody, 5, error);
      if (options.throwOnError) {
        throw error;
      }
      return false;
    }
  }

  function renderUsage() {
    stopCooldownTicker();
    app.cooldownItems = [];

    const usage = isObject(app.usage) ? app.usage : {};
    const windowSummary = isObject(usage.window) ? usage.window : {};
    ui.usageMinuteRequests.textContent = countText(
      firstNumber(windowSummary.minute_requests),
    );
    ui.usageDayRequests.textContent = countText(
      firstNumber(windowSummary.day_requests),
    );
    ui.usageDayTokens.textContent = countText(
      firstNumber(windowSummary.day_tokens),
    );
    ui.usageTimestamp.textContent = `更新于 ${formatClock(new Date())}`;

    const rows = Array.isArray(usage.rows) ? usage.rows : [];
    if (rows.length === 0) {
      renderEmpty(ui.usageBody, 6, "当前窗口暂无用量记录。");
    } else {
      const fragment = document.createDocumentFragment();
      for (const rowValue of rows) {
        const row = isObject(rowValue) ? rowValue : {};
        const keyID = firstText(row.key_id, row.keyId, row.key);
        const providerID = firstText(
          row.provider_id,
          row.providerId,
          row.provider,
        );
        const key = clientKeyIdentity(keyID);
        const provider = providerIdentity(providerID);
        const tableRow = document.createElement("tr");
        tableRow.append(
          stackCell(key.title, key.meta),
          stackCell(provider.title, provider.meta),
          codeCell(firstText(row.model, row.public_id, "—")),
          numberCell(firstNumber(row.requests, row.count)),
          numberCell(firstNumber(row.input_tokens, row.inputTokens)),
          numberCell(firstNumber(row.output_tokens, row.outputTokens)),
        );
        fragment.append(tableRow);
      }
      ui.usageBody.replaceChildren(fragment);
    }

    const cooldowns = Array.isArray(usage.cooldowns) ? usage.cooldowns : [];
    if (cooldowns.length === 0) {
      renderEmpty(ui.cooldownsBody, 5, "当前没有活跃冷却。");
    } else {
      const fragment = document.createDocumentFragment();
      for (const cooldownValue of cooldowns) {
        const cooldown = isObject(cooldownValue) ? cooldownValue : {};
        const providerID = firstText(
          cooldown.provider_id,
          cooldown.providerId,
          cooldown.provider,
        );
        const provider = providerIdentity(providerID);
        const untilMs = parseTimeMillis(cooldown.until);
        const tableRow = document.createElement("tr");
        const countdown = document.createElement("strong");
        countdown.className = "countdown";
        countdown.textContent = cooldownCountdown(untilMs, Date.now());
        const countdownCell = document.createElement("td");
        countdownCell.append(countdown);
        tableRow.append(
          stackCell(provider.title, provider.meta),
          codeCell(firstText(cooldown.model, "—")),
          countdownCell,
          textCell(formatDate(cooldown.until)),
          textCell(firstText(cooldown.reason, "—")),
        );
        app.cooldownItems.push({ node: countdown, untilMs });
        fragment.append(tableRow);
      }
      ui.cooldownsBody.replaceChildren(fragment);
      startCooldownTicker();
    }
  }

  function renderUsageError(error) {
    stopCooldownTicker();
    app.cooldownItems = [];
    ui.usageMinuteRequests.textContent = "—";
    ui.usageDayRequests.textContent = "—";
    ui.usageDayTokens.textContent = "—";
    ui.usageTimestamp.textContent = "用量加载失败。";
    ui.usageError.textContent = errorText(error);
    ui.usageError.hidden = false;
    renderTableError(ui.usageBody, 6, error);
    renderTableError(ui.cooldownsBody, 5, error);
  }

  function startCooldownTicker() {
    if (app.cooldownItems.length === 0) {
      return;
    }
    updateCooldownTicker();
    app.cooldownTimer = window.setInterval(updateCooldownTicker, 1000);
  }

  function stopCooldownTicker() {
    if (app.cooldownTimer) {
      window.clearInterval(app.cooldownTimer);
      app.cooldownTimer = 0;
    }
  }

  function updateCooldownTicker() {
    let active = false;
    const now = Date.now();
    for (const item of app.cooldownItems) {
      if (!item || !item.node) {
        continue;
      }
      const text = cooldownCountdown(item.untilMs, now);
      item.node.textContent = text;
      item.node.classList.toggle("is-expired", text === "已结束");
      if (text !== "已结束" && text !== "—") {
        active = true;
      }
    }
    if (!active) {
      stopCooldownTicker();
    }
  }

  function cooldownCountdown(untilMs, nowMs) {
    if (!Number.isFinite(untilMs)) {
      return "—";
    }
    const seconds = Math.ceil((untilMs - nowMs) / 1000);
    if (seconds <= 0) {
      return "已结束";
    }
    const hours = Math.floor(seconds / 3600);
    const minutes = Math.floor((seconds % 3600) / 60);
    const remainder = seconds % 60;
    if (hours > 0) {
      return `${hours}时${pad2(minutes)}分${pad2(remainder)}秒`;
    }
    if (minutes > 0) {
      return `${minutes}分${pad2(remainder)}秒`;
    }
    return `${remainder}秒`;
  }

  function renderProviders() {
    if (app.providers.length === 0) {
      renderEmpty(
        ui.providersBody,
        5,
        "暂无服务商。请在上方表单添加第一个 OpenAI 兼容服务商。",
      );
      return;
    }

    const fragment = document.createDocumentFragment();
    for (const providerValue of app.providers) {
      const provider = providerView(providerValue);
      const row = document.createElement("tr");

      const nameCell = document.createElement("td");
      const nameStack = document.createElement("div");
      nameStack.className = "cell-stack";
      const name = document.createElement("strong");
      name.className = "cell-title";
      name.textContent = provider.name;
      const meta = document.createElement("span");
      meta.className = "cell-meta";
      meta.textContent = provider.slug
        ? `slug: ${provider.slug}${provider.kind ? ` · ${provider.kind}` : ""}`
        : provider.id || "缺少内部 ID";
      nameStack.append(name, meta);
      nameCell.append(nameStack);

      const baseCell = document.createElement("td");
      baseCell.className = "url-cell";
      baseCell.textContent = provider.baseUrl || "—";

      const authCell = document.createElement("td");
      authCell.textContent = authLabel(provider.authType);
      if (provider.tlsInsecure) {
        authCell.append(document.createElement("br"), badge("TLS 跳过校验", true));
      }

      const statusCell = document.createElement("td");
      const statusBadges = document.createElement("div");
      statusBadges.className = "badge-stack";
      if (provider.enabled === true) {
        statusBadges.append(badge("启用"));
      } else if (provider.enabled === false) {
        statusBadges.append(badge("停用", true));
      } else {
        statusBadges.append(badge("状态未知", true));
      }
      if (provider.unreadable) {
        statusBadges.append(badge("凭据不可读", true));
      }
      statusCell.append(statusBadges);

      const actionsCell = document.createElement("td");
      const actions = document.createElement("div");
      actions.className = "row-actions";

      const testButton = rowButton("测试 /models", "");
      testButton.addEventListener("click", () => {
        void runAction(
          testButton,
          async () => {
            await testProvider(provider);
          },
          "测试中…",
          (error) => {
            setProviderActionStatus(
              `测试 /models 失败：${errorText(error)}`,
            );
          },
        );
      });

      const discoverButton = rowButton("发现模型", "");
      discoverButton.addEventListener("click", () => {
        void runAction(
          discoverButton,
          async () => {
            await discoverProvider(provider);
          },
          "发现中…",
          (error) => {
            setProviderActionStatus(
              `发现模型失败：${errorText(error)}`,
            );
          },
        );
      });

      const toggleButton = rowButton(
        provider.enabled === true ? "停用" : "启用",
        "button-quiet",
      );
      toggleButton.addEventListener("click", () => {
        void runAction(
          toggleButton,
          async () => {
            await toggleProvider(provider);
          },
          "更新中…",
          (error) => {
            setProviderActionStatus(
              `更新服务商失败：${errorText(error)}`,
            );
          },
        );
      });

      const deleteButton = rowButton("删除", "button-danger");
      deleteButton.addEventListener("click", () => {
        void runAction(
          deleteButton,
          async () => {
            await deleteProvider(provider);
          },
          "删除中…",
          (error) => {
            setProviderActionStatus(
              `删除服务商失败：${errorText(error)}`,
            );
          },
        );
      });

      actions.append(
        testButton,
        discoverButton,
        toggleButton,
        deleteButton,
      );
      actionsCell.append(actions);
      row.append(nameCell, baseCell, authCell, statusCell, actionsCell);
      fragment.append(row);
    }

    ui.providersBody.replaceChildren(fragment);
  }

  function renderHostAgents(payload) {
    const result = isObject(payload) ? payload : {};
    if (app.hostAgents.length === 0) {
      renderEmpty(
        ui.hostAgentsBody,
        3,
        "未发现当前的 Codex、Claude Code、Gemini CLI 或 OpenCode 安装。",
      );
    } else {
      const fragment = document.createDocumentFragment();
      for (const agentValue of app.hostAgents) {
        const agent = isObject(agentValue) ? agentValue : {};
        const paths = [];
        if (agent.executable_path) {
          paths.push(agent.executable_path);
        }
        if (Array.isArray(agent.config_paths)) {
          paths.push(...agent.config_paths);
        }
        const row = document.createElement("tr");
        row.append(
          stackCell(agent.name || agent.id, agent.id),
          statusCell(agent.status, agent.reason),
          stackCell(paths.length > 0 ? "已定位" : "未定位", paths.join(" · ") || "无"),
        );
        fragment.append(row);
      }
      ui.hostAgentsBody.replaceChildren(fragment);
    }
    if (result.truncated) {
      ui.hostStatus.textContent = "扫描已截断：达到目录、候选或时间上限。减少显式根目录后重试。";
    } else {
      ui.hostStatus.textContent = `扫描完成于 ${formatClock(new Date())}；结果仅包含元数据，不读取凭据文件。`;
    }
  }

  function renderLocalSources() {
    if (app.localSources.length === 0) {
      renderEmpty(ui.localModelsBody, 3, "未发现本地模型来源。");
    } else {
      const fragment = document.createDocumentFragment();
      for (const sourceValue of app.localSources) {
        const source = isObject(sourceValue) ? sourceValue : {};
        const models = Array.isArray(source.models) ? source.models : [];
        const row = document.createElement("tr");
        row.append(
          stackCell(localSourceLabel(source.kind), source.base_url || "—"),
          statusCell(
            source.reachable ? "reachable" : "unreachable",
            source.error || "",
          ),
          stackCell(
            models.length > 0 ? `${models.length} 个模型` : "未发现模型",
            models.join(" · ") || "—",
          ),
        );
        fragment.append(row);
      }
      ui.localModelsBody.replaceChildren(fragment);
    }
    ui.hostStatus.textContent = `本地模型发现完成于 ${formatClock(new Date())}；仅检查 loopback 服务。`;
  }

  function localSourceLabel(kind) {
    return String(kind || "") === "lmstudio" ? "LM Studio" : "Ollama";
  }

  function statusCell(status, reason) {
    const cell = document.createElement("td");
    const value = String(status || "unknown");
    const node = badge(value, !["config_found", "detected", "reachable"].includes(value));
    cell.append(node);
    if (reason) {
      const meta = document.createElement("span");
      meta.className = "cell-meta";
      meta.textContent = String(reason);
      cell.append(document.createElement("br"), meta);
    }
    return cell;
  }

  function applyProviderKindDefaults() {
    const kind = ui.providerKind.value;
    if (kind === "workbuddy") {
      if (!ui.providerSlug.value.trim() || ui.providerSlug.value === "workbuddy-ai") {
        ui.providerSlug.value = "workbuddy";
      }
      if (!ui.providerName.value.trim() || ui.providerName.value === "WorkBuddy AI") {
        ui.providerName.value = "WorkBuddy";
      }
      if (!ui.providerBaseUrl.value.trim() || ui.providerBaseUrl.value === "https://www.workbuddy.ai") {
        ui.providerBaseUrl.value = "https://copilot.tencent.com";
      }
      ui.providerAuthType.value = "bearer";
    } else if (kind === "workbuddy-ai") {
      if (!ui.providerSlug.value.trim() || ui.providerSlug.value === "workbuddy") {
        ui.providerSlug.value = "workbuddy-ai";
      }
      if (!ui.providerName.value.trim() || ui.providerName.value === "WorkBuddy") {
        ui.providerName.value = "WorkBuddy AI";
      }
      if (!ui.providerBaseUrl.value.trim() || ui.providerBaseUrl.value === "https://copilot.tencent.com") {
        ui.providerBaseUrl.value = "https://www.workbuddy.ai";
      }
      ui.providerAuthType.value = "bearer";
    }
  }

  async function importWorkBuddyDesktop(site) {
    hideError();
    hideNotice();
    const label = site === "workbuddy-ai" ? "WorkBuddy AI 国际版" : "WorkBuddy 国内版";
    setProviderActionStatus(`正在只读读取本机 ${label} 桌面登录态…`);
    clearProviderResult();
    const result = await api("/admin/providers/workbuddy/import-desktop", {
      method: "POST",
      body: { site, confirm: true },
    });
    setProviderResult(`已导入 ${label} · ${result.account || ""}`, result);
    await refreshAfterMutation({ providers: true, models: true });
    showNotice(`${label}本机登录态已只读导入并启用内置模型。`);
  }

  async function handleProviderCreate(event) {
    event.preventDefault();
    if (ui.providerSubmit.disabled) return;
    hideError();
    hideNotice();

    const slug = ui.providerSlug.value.trim();
    const name = ui.providerName.value.trim();
    const baseUrl = ui.providerBaseUrl.value.trim();
    const kind = ui.providerKind.value;
    const authType = ui.providerAuthType.value;
    const apiKey = ui.providerApiKey.value.trim();

    if (!slug || !name || !baseUrl) {
      showError(
        new ApiError(
          "provider_form_invalid",
          "请填写 Slug、名称和 Base URL。",
        ),
      );
      return;
    }

    const body = {
      kind,
      slug,
      name,
      base_url: baseUrl,
      auth_type: authType,
      tls_insecure: ui.providerTlsInsecure.checked,
      enabled: true,
    };
    if (apiKey) {
      body.api_key = apiKey;
    }

    setButtonBusy(ui.providerSubmit, true, "添加中…");
    try {
      await api("/admin/providers", { method: "POST", body });
      ui.providerForm.reset();
      ui.providerKind.value = "openai_compatible";
      ui.providerAuthType.value = "bearer";
      ui.providerTlsInsecure.checked = false;
      setProviderActionStatus(`已添加服务商“${name}”。`);
      await refreshAfterMutation({ providers: true });
      showNotice(`服务商“${name}”已添加。`);
    } catch (error) {
      showError(error);
    } finally {
      setButtonBusy(ui.providerSubmit, false);
    }
  }

  async function testProvider(provider) {
    requireId(provider.id, "服务商");
    setProviderActionStatus(`正在测试“${provider.name}”的 /models…`);
    clearProviderResult();
    const result = await api(
      `/admin/providers/${encodeURIComponent(provider.id)}/test`,
      {
        method: "POST",
        body: { kind: "models" },
      },
    );
    setProviderResult(`/models 测试完成 · ${provider.name}`, result);
    await refreshAfterMutation({ providers: true });
    showNotice(`“${provider.name}”的 /models 测试完成。`);
  }

  async function discoverProvider(provider) {
    requireId(provider.id, "服务商");
    setProviderActionStatus(`正在发现“${provider.name}”的上游模型…`);
    clearProviderResult();
    const result = await api(
      `/admin/providers/${encodeURIComponent(provider.id)}/discover`,
      { method: "POST" },
    );
    setProviderResult(`模型发现完成 · ${provider.name}`, result);
    await refreshAfterMutation({ providers: true, models: true });
    showNotice(`“${provider.name}”的模型发现已完成。`);
  }

  async function toggleProvider(provider) {
    requireId(provider.id, "服务商");
    const nextEnabled = provider.enabled !== true;
    const body = { enabled: nextEnabled };
    if (provider.revision !== null) {
      body.revision = provider.revision;
    }
    setProviderActionStatus(
      `${nextEnabled ? "启用" : "停用"}服务商“${provider.name}”…`,
    );
    await api(`/admin/providers/${encodeURIComponent(provider.id)}`, {
      method: "PATCH",
      body,
    });
    setProviderActionStatus(
      `服务商“${provider.name}”已${nextEnabled ? "启用" : "停用"}。`,
    );
    await refreshAfterMutation({ providers: true, models: true });
    showNotice(`服务商“${provider.name}”已更新。`);
  }

  async function deleteProvider(provider) {
    requireId(provider.id, "服务商");
    const confirmed = window.confirm(
      `确定删除服务商“${provider.name}”吗？其模型将不再参与路由。`,
    );
    if (!confirmed) {
      return;
    }
    setProviderActionStatus(`正在删除服务商“${provider.name}”…`);
    await api(`/admin/providers/${encodeURIComponent(provider.id)}`, {
      method: "DELETE",
    });
    setProviderActionStatus(`服务商“${provider.name}”已删除。`);
    clearProviderResult();
    await refreshAfterMutation({ providers: true, models: true });
    showNotice(`服务商“${provider.name}”已删除。`);
  }

  function setProviderActionStatus(message) {
    ui.providerActionStatus.textContent = message;
  }

  function setProviderResult(message, value) {
    setProviderActionStatus(message);
    const text = formatResult(value);
    if (!text) {
      clearProviderResult();
      return;
    }
    ui.providerResult.textContent = text;
    ui.providerResult.hidden = false;
  }

  function clearProviderResult() {
    ui.providerResult.textContent = "";
    ui.providerResult.hidden = true;
  }

  function renderModels() {
    if (app.models.length === 0) {
      renderEmpty(
        ui.modelsBody,
        6,
        "暂无模型。添加服务商后执行“发现模型”，或通过管理 API 手工创建。",
      );
      return;
    }

    const fragment = document.createDocumentFragment();
    for (const modelValue of app.models) {
      const model = modelView(modelValue);
      const row = document.createElement("tr");

      const idCell = document.createElement("td");
      const idStack = document.createElement("div");
      idStack.className = "cell-stack";
      const modelId = document.createElement("code");
      modelId.className = "model-id";
      modelId.textContent = model.publicId;
      idStack.append(modelId);
      if (model.source) {
        const source = document.createElement("span");
        source.className = "cell-meta";
        source.textContent = `来源: ${model.source}`;
        idStack.append(source);
      }
      idCell.append(idStack);

      const providerCell = document.createElement("td");
      providerCell.textContent = model.provider || "—";

      const enabledCell = document.createElement("td");
      enabledCell.append(
        toggleNode(
          model.enabled,
          `启用模型 ${model.publicId}`,
          (input) => patchModelField(model, "enabled", input),
          !model.id,
        ),
      );

      const staleCell = document.createElement("td");
      staleCell.append(
        model.stale ? badge("上游已移除", true) : badge("正常"),
      );

      const toolsCell = document.createElement("td");
      toolsCell.append(
        toggleNode(
          model.tools,
          `标记模型 ${model.publicId} 支持 Tools`,
          (input) => patchModelField(model, "tools", input),
          !model.id,
        ),
      );

      const visionCell = document.createElement("td");
      visionCell.append(
        toggleNode(
          model.vision,
          `标记模型 ${model.publicId} 支持 Vision`,
          (input) => patchModelField(model, "vision", input),
          !model.id,
        ),
      );

      row.append(
        idCell,
        providerCell,
        enabledCell,
        staleCell,
        toolsCell,
        visionCell,
      );
      fragment.append(row);
    }

    ui.modelsBody.replaceChildren(fragment);
  }

  function renderRoutingModelPicker() {
    if (app.models.length === 0) {
      renderEmpty(
        ui.routingModelPicker,
        6,
        "暂无可选模型。请先加载模型目录。",
      );
      return;
    }

    const models = [...app.models.map(modelView), ...app.routingGroups.map((g) => ({ id: "group/" + g.name, publicId: "group/" + g.name, enabled: g.enabled, provider: "路由组" }))]
      .sort((left, right) => left.publicId.localeCompare(right.publicId));
    const fragment = document.createDocumentFragment();

    for (const model of models) {
      const row = document.createElement("tr");
      row.dataset.modelId = model.id;

      const selectCell = document.createElement("td");
      const select = document.createElement("input");
      select.type = "checkbox";
      select.className = "toggle routing-member-select";
      select.disabled = !model.id;
      select.setAttribute(
        "aria-label",
        `将模型 ${model.publicId} 加入路由组`,
      );
      selectCell.append(select);

      const modelCell = document.createElement("td");
      const modelStack = document.createElement("div");
      modelStack.className = "cell-stack";
      const publicID = document.createElement("code");
      publicID.className = "model-id";
      publicID.textContent = model.publicId;
      modelStack.append(publicID);
      const modelMeta = document.createElement("span");
      modelMeta.className = "cell-meta";
      const states = [];
      if (!model.enabled) {
        states.push("模型停用");
      }
      if (model.stale) {
        states.push("上游已移除");
      }
      modelMeta.textContent = states.length > 0
        ? states.join(" · ")
        : model.id || "缺少内部 ID";
      modelStack.append(modelMeta);
      modelCell.append(modelStack);

      const providerCell = textCell(model.provider || "—");
      const priorityInput = numberInput("routing-priority", "0", 0, 1);
      const weightInput = numberInput("routing-weight", "1", 1, 1);
      const memberEnabled = document.createElement("input");
      memberEnabled.type = "checkbox";
      memberEnabled.className = "toggle routing-member-enabled";
      memberEnabled.checked = true;
      memberEnabled.setAttribute(
        "aria-label",
        `启用模型 ${model.publicId} 的组成员`,
      );

      const dependentInputs = [priorityInput, weightInput, memberEnabled];
      dependentInputs.forEach((input) => {
        input.disabled = true;
      });
      select.addEventListener("change", () => {
        dependentInputs.forEach((input) => {
          input.disabled = !select.checked;
        });
      });

      const priorityCell = document.createElement("td");
      priorityCell.append(priorityInput);
      const weightCell = document.createElement("td");
      weightCell.append(weightInput);
      const memberEnabledCell = document.createElement("td");
      memberEnabledCell.append(memberEnabled);

      row.append(
        selectCell,
        modelCell,
        providerCell,
        priorityCell,
        weightCell,
        memberEnabledCell,
      );
      fragment.append(row);
    }

    ui.routingModelPicker.replaceChildren(fragment);
  }

  async function handleRoutingGroupCreate(event) {
    event.preventDefault();
    if (ui.routingGroupSubmit.disabled) return;
    hideError();
    hideNotice();

    const name = ui.routingGroupName.value.trim();
    const description = ui.routingGroupDescription.value.trim();
    if (!/^[a-z0-9][a-z0-9_-]{0,62}$/.test(name)) {
      showError(
        new ApiError(
          "routing_group_name_invalid",
          "路由组名称须为小写字母、数字、下划线或短横线，且以小写字母或数字开头。",
        ),
      );
      return;
    }

    let members;
    try {
      members = collectRoutingMembers();
    } catch (error) {
      showError(error);
      return;
    }
    if (members.length === 0) {
      showError(
        new ApiError(
          "routing_group_members_required",
          "请至少选择一个路由组成员。",
        ),
      );
      return;
    }

    const body = {
      name,
      description,
      strategy: document.getElementById("routing-strategy").value,
      affinity_mode: document.getElementById("routing-affinity").value,
      enabled: ui.routingGroupEnabled.value === "true",
      members,
    };
    const intentModel = (document.getElementById("routing-intent-model")?.value || "").trim();
    if (intentModel) body.intent_model = intentModel;
    const rawRules = (document.getElementById("routing-rules-json")?.value || "").trim();
    if (rawRules) {
      try {
        const parsed = JSON.parse(rawRules);
        if (!Array.isArray(parsed)) throw new Error("rules_not_array");
        body.rules = parsed;
      } catch {
        showError(new ApiError("routing_rules_invalid", "条件规则必须是合法的 JSON 数组。"));
        return;
      }
    }

    setButtonBusy(ui.routingGroupSubmit, true, "创建中…");
    try {
        await api(routingEditName ? `/admin/routing-groups/${encodeURIComponent(routingEditName)}` : "/admin/routing-groups", { method: routingEditName ? "PATCH" : "POST", body });
        routingEditName = ""; ui.routingGroupName.readOnly = false;
      ui.routingGroupForm.reset();
      ui.routingGroupEnabled.value = "true";
      renderRoutingModelPicker();
      await refreshAfterMutation({ routingGroups: true });
      showNotice(`路由组“${name}”已创建。`);
    } catch (error) {
      showError(error);
    } finally {
      setButtonBusy(ui.routingGroupSubmit, false);
    }
  }

  function collectRoutingMembers() {
    const rows = Array.from(
      ui.routingModelPicker.querySelectorAll("tr[data-model-id]"),
    );
    const members = [];
    const seen = new Set();

    for (const row of rows) {
      const select = row.querySelector(".routing-member-select");
      if (!select || !select.checked) {
        continue;
      }
      const modelID = row.dataset.modelId || "";
      if (!modelID || seen.has(modelID)) {
        throw new ApiError(
          "routing_group_member_invalid",
          "路由组成员缺少有效的内部模型 ID。",
        );
      }
      const priority = readIntegerInput(
        row.querySelector(".routing-priority"),
        0,
      );
      const weight = readIntegerInput(
        row.querySelector(".routing-weight"),
        1,
      );
      if (priority === null || priority < 0) {
        throw new ApiError(
          "routing_group_priority_invalid",
          "Priority 必须为非负整数。",
        );
      }
      if (weight === null || weight < 1) {
        throw new ApiError(
          "routing_group_weight_invalid",
          "Weight 必须为正整数。",
        );
      }
      const enabled = row.querySelector(".routing-member-enabled");
      seen.add(modelID);
      members.push({
        model_id: modelID,
        priority,
        weight,
        enabled: Boolean(enabled && enabled.checked),
      });
    }
    return members;
  }

  function renderRoutingGroups() {
    if (app.routingGroups.length === 0) {
      renderEmpty(
        ui.routingGroupsBody,
        5,
        "暂无路由组。使用上方表单选择模型并创建。",
      );
      return;
    }

    const groups = app.routingGroups
      .map(routingGroupView)
      .sort((left, right) => left.name.localeCompare(right.name));
    const fragment = document.createDocumentFragment();

    for (const group of groups) {
      const row = document.createElement("tr");

      const nameCell = document.createElement("td");
      const nameStack = document.createElement("div");
      nameStack.className = "cell-stack";
      const name = document.createElement("strong");
      name.className = "cell-title";
      name.textContent = group.name;
      nameStack.append(name);
      const nameMeta = document.createElement("span");
      nameMeta.className = "cell-meta";
      nameMeta.textContent = group.members.length > 0
        ? `${group.members.length} 个成员`
        : "无成员";
      nameStack.append(nameMeta);
      nameCell.append(nameStack);

      const descriptionCell = document.createElement("td");
      descriptionCell.className = "group-description";
      descriptionCell.textContent = `${group.description || "—"} · ${group.strategy} / ${group.affinityMode}`;

      const statusCell = document.createElement("td");
      statusCell.append(
        group.enabled ? badge("启用") : badge("停用", true),
      );

      const membersCell = document.createElement("td");
      const memberList = document.createElement("div");
      memberList.className = "member-list";
      if (group.members.length === 0) {
        memberList.textContent = "—";
      } else {
        for (const member of group.members) {
          const item = document.createElement("div");
          item.className = "member-item";
          const publicID = document.createElement("span");
          publicID.textContent = modelPublicLabel(member.modelID);
          const meta = document.createElement("span");
          meta.className = "member-meta";
          meta.textContent = `P${member.priority} · W${member.weight}${
            member.enabled ? "" : " · 停用"
          }`;
          item.append(publicID, meta);
          memberList.append(item);
        }
      }
      membersCell.append(memberList);

      const actionsCell = document.createElement("td");
      const actions = document.createElement("div");
      actions.className = "row-actions row-actions-compact";

      const toggleButton = rowButton(
        group.enabled ? "停用" : "启用",
        "button-quiet",
      );
      toggleButton.addEventListener("click", () => {
        void runAction(toggleButton, async () => {
          await toggleRoutingGroup(group);
        }, "更新中…");
      });

      const deleteButton = rowButton("删除", "button-danger");
      deleteButton.addEventListener("click", () => {
        void runAction(deleteButton, async () => {
          await deleteRoutingGroup(group);
        }, "删除中…");
      });

      const edit = rowButton("编辑", "button-quiet");
      edit.addEventListener("click", () => editRoutingGroup(group));
      actions.append(edit, toggleButton, deleteButton);
      actionsCell.append(actions);
      row.append(
        nameCell,
        descriptionCell,
        statusCell,
        membersCell,
        actionsCell,
      );
      fragment.append(row);
    }

    ui.routingGroupsBody.replaceChildren(fragment);
  }

  async function toggleRoutingGroup(group) {
    const nextEnabled = !group.enabled;
    await api(
      `/admin/routing-groups/${encodeURIComponent(group.name)}`,
      {
        method: "PATCH",
        body: routingGroupBody(group, nextEnabled),
      },
    );
    await refreshAfterMutation({ routingGroups: true });
    showNotice(
      `路由组“${group.name}”已${nextEnabled ? "启用" : "停用"}。`,
    );
  }

  async function deleteRoutingGroup(group) {
    const confirmed = window.confirm(
      `确定删除路由组“${group.name}”吗？成员配置也会删除。`,
    );
    if (!confirmed) {
      return;
    }
    await api(
      `/admin/routing-groups/${encodeURIComponent(group.name)}`,
      { method: "DELETE" },
    );
    await refreshAfterMutation({ routingGroups: true });
    showNotice(`路由组“${group.name}”已删除。`);
  }

  function routingGroupView(value) {
    const raw = isObject(value) ? value : {};
    const members = Array.isArray(raw.members) ? raw.members : [];
    return {
      name: firstText(raw.name, "未命名路由组"),
        strategy: firstText(raw.strategy, "smart"),
        affinityMode: firstText(raw.affinity_mode, "auto"),
      description: firstText(raw.description),
      enabled: readBoolean(raw.enabled) === true,
      members: members.map((value) => {
        const member = isObject(value) ? value : {};
        return {
          modelID: firstText(member.model_id, member.modelId),
          priority: firstNumber(member.priority) ?? 0,
          weight: firstNumber(member.weight) ?? 1,
          enabled: readBoolean(member.enabled) !== false,
        };
      }),
    };
  }

  function routingGroupBody(group, enabled) {
    return {
      name: group.name,
      description: group.description,
        strategy: group.strategy,
        affinity_mode: group.affinityMode,
      enabled,
      members: group.members.map((member) => ({
        model_id: member.modelID,
        priority: member.priority,
        weight: member.weight,
        enabled: member.enabled,
      })),
    };
  }

  function modelPublicLabel(modelID) {
    if (!modelID) {
      return "—";
    }
    const match = app.models.find((value) => {
      const raw = isObject(value) ? value : {};
      return firstText(raw.id, raw.model_id, raw.modelId) === modelID;
    });
    return match ? modelView(match).publicId : modelID;
  }

  async function patchModelField(model, field, input) {
    if (!model.id) {
      input.checked = !input.checked;
      showError(
        new ApiError("model_id_missing", "模型响应缺少内部 ID，无法更新。"),
      );
      return;
    }

    hideError();
    const row = input.closest("tr");
    const toggles = row ? Array.from(row.querySelectorAll(".toggle")) : [input];
    const nextChecked = input.checked;
    toggles.forEach((node) => {
      node.disabled = true;
    });

    try {
      await api(`/admin/models/${encodeURIComponent(model.id)}`, {
        method: "PATCH",
        body: { [field]: nextChecked },
      });
      await refreshAfterMutation({ models: true });
      showNotice(`模型“${model.publicId}”的 ${modelFieldLabel(field)} 已更新。`);
    } catch (error) {
      input.checked = !nextChecked;
      showError(error);
    } finally {
      toggles.forEach((node) => {
        if (node.isConnected) {
          node.disabled = false;
        }
      });
    }
  }

  async function handleClientKeyCreate(event) {
    event.preventDefault();
    if (ui.clientKeySubmit.disabled) return;
    hideError();
    hideNotice();

    const name = ui.clientKeyName.value.trim();
    if (!name) {
      showError(
        new ApiError("client_key_name_required", "请输入客户端 Key 名称。"),
      );
      return;
    }

    let rpm;
    let dailyRequests;
    let dailyTokens;
    try {
      rpm = readLimitInput(ui.clientKeyRpm, "RPM");
      dailyRequests = readLimitInput(
        ui.clientKeyDailyRequests,
        "每日请求",
      );
      dailyTokens = readLimitInput(ui.clientKeyDailyTokens, "每日 Token");
    } catch (error) {
      showError(error);
      return;
    }
    const modelAllowlist = parseModelAllowlist(ui.clientKeyAllowlist.value);

    setButtonBusy(ui.clientKeySubmit, true, "创建中…");
    try {
      const result = await api("/admin/client-keys", {
        method: "POST",
        body: {
          name,
          rpm,
          daily_requests: dailyRequests,
          daily_tokens: dailyTokens,
          model_allowlist: modelAllowlist,
        },
      });
      ui.clientKeyForm.reset();

      const plaintextKey = extractPlaintextKey(result);
      if (plaintextKey) {
        showCreatedKey(plaintextKey);
      }

      await refreshAfterMutation({ keys: true });
      if (plaintextKey) {
        showNotice(`客户端 Key“${name}”已创建，明文只显示这一次。`);
      } else {
        showNotice("客户端 Key 已创建；响应未包含一次性明文。");
      }
    } catch (error) {
      showError(error);
    } finally {
      setButtonBusy(ui.clientKeySubmit, false);
    }
  }

  function renderClientKeys() {
    if (app.clientKeys.length === 0) {
      renderEmpty(
        ui.clientKeysBody,
        6,
        "暂无客户端 Key。使用上方表单创建一个新的调用凭据。",
      );
      return;
    }

    const fragment = document.createDocumentFragment();
    for (const keyValue of app.clientKeys) {
      const key = clientKeyView(keyValue);
      const row = document.createElement("tr");

      const nameCell = document.createElement("td");
      const nameStack = document.createElement("div");
      nameStack.className = "cell-stack";
      const name = document.createElement("strong");
      name.className = "cell-title";
      name.textContent = key.name;
      nameStack.append(name);
      if (key.id) {
        const id = document.createElement("span");
        id.className = "cell-meta";
        id.textContent = key.id;
        nameStack.append(id);
      }
      nameCell.append(nameStack);

      const prefixCell = document.createElement("td");
      const prefix = document.createElement("code");
      prefix.className = "key-prefix";
      prefix.textContent = key.prefix || "—";
      prefixCell.append(prefix);

      const statusCell = document.createElement("td");
      const statusBadges = document.createElement("div");
      statusBadges.className = "badge-stack";
      if (key.revoked) {
        statusBadges.append(badge("已撤销", true));
      } else if (key.enabled === true) {
        statusBadges.append(badge("启用"));
      } else if (key.enabled === false) {
        statusBadges.append(badge("停用", true));
      } else {
        statusBadges.append(badge("状态未知", true));
      }
      statusCell.append(statusBadges);

      const usedCell = document.createElement("td");
      usedCell.textContent = formatDate(key.lastUsedAt);

      const limitsCell = document.createElement("td");
      limitsCell.className = "limits-cell";
      limitsCell.textContent = formatLimits(key.limits);

      const actionsCell = document.createElement("td");
      if (key.revoked) {
        const unavailable = document.createElement("span");
        unavailable.className = "cell-meta";
        unavailable.textContent = "已撤销";
        actionsCell.append(unavailable);
      } else {
        const actions = document.createElement("div");
        actions.className = "row-actions row-actions-compact";

        const toggleButton = rowButton(
          key.enabled === true ? "停用" : "启用",
          "button-quiet",
        );
        toggleButton.addEventListener("click", () => {
          void runAction(toggleButton, async () => {
            await toggleClientKey(key);
          }, "更新中…");
        });

        const rotateButton = rowButton("轮换", "button-quiet");
        rotateButton.addEventListener("click", () => {
          void runAction(rotateButton, async () => {
            await rotateClientKey(key);
          }, "轮换中…");
        });

        const revokeButton = rowButton("撤销", "button-danger");
        revokeButton.addEventListener("click", () => {
          void runAction(revokeButton, async () => {
            await revokeClientKey(key);
          }, "撤销中…");
        });

        actions.append(toggleButton, rotateButton, revokeButton);
        actionsCell.append(actions);
      }

      row.append(
        nameCell,
        prefixCell,
        statusCell,
        usedCell,
        limitsCell,
        actionsCell,
      );
      fragment.append(row);
    }

    ui.clientKeysBody.replaceChildren(fragment);
  }

  async function toggleClientKey(key) {
    requireId(key.id, "客户端 Key");
    const nextEnabled = key.enabled !== true;
    await api(`/admin/client-keys/${encodeURIComponent(key.id)}`, {
      method: "PATCH",
      body: { enabled: nextEnabled },
    });
    await refreshAfterMutation({ keys: true });
    showNotice(
      `客户端 Key“${key.name}”已${nextEnabled ? "启用" : "停用"}。`,
    );
  }

  async function revokeClientKey(key) {
    requireId(key.id, "客户端 Key");
    const confirmed = window.confirm(
      `确定撤销客户端 Key“${key.name}”吗？撤销后不可恢复。`,
    );
    if (!confirmed) {
      return;
    }
    await api(`/admin/client-keys/${encodeURIComponent(key.id)}`, {
      method: "DELETE",
    });
    await refreshAfterMutation({ keys: true });
    showNotice(`客户端 Key“${key.name}”已撤销。`);
  }

  async function rotateClientKey(key) {
    requireId(key.id, "客户端 Key");
    const confirmed = window.confirm(
      `确定轮换客户端 Key“${key.name}”吗？旧 Key 将立即失效。`,
    );
    if (!confirmed) {
      return;
    }
    const result = await api(
      `/admin/client-keys/${encodeURIComponent(key.id)}/rotate`,
      { method: "POST" },
    );
    const plaintextKey = extractPlaintextKey(result);
    if (plaintextKey) {
      showCreatedKey(plaintextKey);
    }
    await refreshAfterMutation({ keys: true });
    if (plaintextKey) {
      showNotice(`客户端 Key“${key.name}”已轮换，明文只显示这一次。`);
    } else {
      showNotice("客户端 Key 已轮换；响应未包含一次性明文。");
    }
  }

  async function refreshAfterMutation(options = {}) {
    const jobs = [
      loadState().catch((error) => {
        if (error.status !== 401) {
          showError(error);
        }
      }),
    ];
    if (options.providers) {
      jobs.push(loadProviders());
    }
    if (options.models) {
      jobs.push(loadModels());
    }
    if (options.keys) {
      jobs.push(loadClientKeys());
    }
    if (options.routingGroups) {
      jobs.push(loadRoutingGroups());
    }
    if (options.providers || options.models || options.routingGroups) {
      jobs.push(loadAgents());
    }
    await Promise.allSettled(jobs);
  }

  async function api(path, options = {}) {
    const method = String(options.method || "GET").toUpperCase();
    if (!["GET", "HEAD"].includes(method)) {
      await ensureCsrf();
    }
    return request(path, {
      method,
      body: options.body,
    });
  }

  async function request(path, options = {}) {
    const method = String(options.method || "GET").toUpperCase();
    const unsafe = !["GET", "HEAD"].includes(method);
    const headers = {
      Accept: "application/json",
    };
    let body;

    if (unsafe && app.csrf) {
      headers["X-CSRF-Token"] = app.csrf;
    }
    if (options.body !== undefined && options.body !== null) {
      headers["Content-Type"] = "application/json";
      body = JSON.stringify(options.body);
    }

    let response;
    let raw;
    const controller = new AbortController();
    const timeout = window.setTimeout(() => controller.abort(), unsafe ? 60000 : 20000);
    try {
      response = await fetch(path, {
        method,
        credentials: "same-origin",
        headers,
        body,
        cache: "no-store",
        referrerPolicy: "no-referrer",
        signal: controller.signal,
      });
      raw = await response.text();
    } catch {
      throw new ApiError(
        unsafe ? "write_result_unknown" : controller.signal.aborted ? "request_timeout" : "network_error",
        unsafe ? "请求结果尚未确认。请先刷新对应列表核对，勿直接重复提交；输入已保留。" : "无法读取管理服务，请确认服务正在运行并重试。",
      );
    } finally {
      window.clearTimeout(timeout);
    }

    let data = null;
    if (raw) {
      try {
        data = JSON.parse(raw);
      } catch {
        data = raw;
      }
    }

    if (!response.ok) {
      const error = apiErrorFromResponse(data, response.status);
      if (
        response.status === 401 &&
        path !== "/admin/session" &&
        !options.retried
      ) {
        app.csrf = "";
        await establishSession();
        return request(path, { ...options, retried: true });
      }
      throw error;
    }

    if (raw && (data === null || typeof data !== "object")) {
      throw new ApiError("invalid_api_response", unsafe ? "服务返回了无法确认的结果，请刷新列表核对；输入已保留。" : "服务返回格式异常，请重试。原有数据未被空结果替换。");
    }

    return data;
  }

  function apiErrorFromResponse(data, status) {
    let code = "";
    let message = "";
    const nested = isObject(data) ? data.error : null;

    if (isObject(nested)) {
      if (typeof nested.code === "string") {
        code = nested.code;
      }
      if (typeof nested.message === "string") {
        message = nested.message;
      }
    } else if (typeof nested === "string") {
      code = nested;
    }

    if (!code && isObject(data) && typeof data.code === "string") {
      code = data.code;
    }
    if (!message && isObject(data) && typeof data.message === "string") {
      message = data.message;
    }
    if (!code) {
      code = `http_${status}`;
    }
    if (!message) {
      message = code;
    }
    return new ApiError(code, message, status);
  }

  async function ensureCsrf() {
    if (app.csrf) {
      return app.csrf;
    }

    await establishSession();
    if (!app.csrf) {
      throw new ApiError(
        "admin_csrf_missing",
        "管理服务未返回 CSRF Token，请刷新页面后重试。",
      );
    }
    return app.csrf;
  }

  function expireSession() {
    app.csrf = "";
    if (ui.consoleView && !ui.consoleView.hidden && !app.recovering) {
      void recoverSession();
    }
  }

  async function recoverSession() {
    app.recovering = true;
    try {
      await establishSession();
      await loadState();
      await loadAllData();
    } catch (error) {
      markShellStatus("离线", false, "管理会话不可用");
      showError(error);
    } finally {
      app.recovering = false;
    }
  }

  function rememberCsrf(payload) {
    const candidates = [
      payload,
      payload?.data,
      payload?.session,
      payload?.result,
    ];
    for (const candidate of candidates) {
      if (!isObject(candidate)) {
        continue;
      }
      const value = firstText(
        candidate.csrf_token,
        candidate.csrfToken,
        candidate.csrf,
      );
      if (value) {
        app.csrf = value;
        return;
      }
    }
  }

  function stateObject(payload) {
    if (!isObject(payload)) {
      return {};
    }
    if (
      "ready" in payload ||
      "generation" in payload ||
      "repair_required" in payload ||
      "providers" in payload ||
      "models" in payload
    ) {
      return payload;
    }
    if (isObject(payload.state)) {
      return payload.state;
    }
    if (isObject(payload.data)) {
      return payload.data;
    }
    return payload;
  }

  function inlineState(payload) {
    if (!isObject(payload)) {
      return null;
    }
    if (
      "ready" in payload ||
      "generation" in payload ||
      "repair_required" in payload
    ) {
      return payload;
    }
    if (isObject(payload.state)) {
      return payload.state;
    }
    if (isObject(payload.data?.state)) {
      return payload.data.state;
    }
    return null;
  }

  function providerView(value) {
    const raw = isObject(value) ? value : {};
    const id = firstText(raw.id, raw.provider_id, raw.providerId);
    const slug = firstText(raw.slug, raw.provider_slug);
    return {
      raw,
      id,
      slug,
      name: firstText(raw.name, raw.display_name, raw.label, slug, id, "未命名服务商"),
      baseUrl: firstText(raw.base_url, raw.baseUrl, raw.url),
      kind: firstText(raw.kind, raw.provider_kind),
      authType: firstText(raw.auth_type, raw.authType, raw.auth),
      tlsInsecure: readBoolean(raw.tls_insecure) === true,
      enabled: readBoolean(raw.enabled),
      unreadable:
        readBoolean(
          firstDefined(
            raw.credential_unreadable,
            raw.unreadable,
            raw.credential_error,
          ),
        ) === true,
      revision: firstNumber(raw.revision),
    };
  }

  function modelView(value) {
    const raw = isObject(value) ? value : {};
    const capabilities = isObject(raw.capabilities)
      ? raw.capabilities
      : isObject(raw.caps)
        ? raw.caps
        : {};
    const provider = raw.provider;
    let providerLabel = "";
    if (typeof provider === "string") {
      providerLabel = providerLabelForID(provider) || provider;
    } else if (isObject(provider)) {
      providerLabel = firstText(
        provider.slug,
        provider.name,
        provider.id,
      );
    }
    if (!providerLabel) {
      providerLabel = firstText(raw.provider_slug, raw.provider_name);
    }
    if (!providerLabel) {
      providerLabel = providerLabelForID(
        firstText(raw.provider_id, raw.providerId),
      );
    }

    return {
      raw,
      id: firstText(raw.id, raw.model_id, raw.modelId),
      publicId: firstText(
        raw.public_id,
        raw.publicId,
        raw.upstream_id,
        raw.upstreamId,
        raw.id,
        "—",
      ),
      provider: providerLabel,
      enabled: readBoolean(raw.enabled) === true,
      stale: readBoolean(firstDefined(raw.stale, raw.is_stale)) === true,
      tools:
        readBoolean(firstDefined(raw.tools, capabilities.tools)) === true,
      vision:
        readBoolean(firstDefined(raw.vision, capabilities.vision)) === true,
      source: firstText(raw.source),
    };
  }

  function clientKeyView(value) {
    const raw = isObject(value) ? value : {};
    const rawLimits = firstDefined(
      raw.limits_summary,
      raw.limitsSummary,
      raw.limits,
      raw.limit,
      raw.quota,
      raw.rate_limits,
      raw.rate_limit,
      raw.constraints,
    );
    const nestedLimits = isObject(rawLimits) ? rawLimits : {};
    const limits = {
      rpm: firstNumber(raw.rpm, nestedLimits.rpm) ?? 0,
      daily_requests:
        firstNumber(
          raw.daily_requests,
          raw.dailyRequests,
          nestedLimits.daily_requests,
          nestedLimits.dailyRequests,
        ) ?? 0,
      daily_tokens:
        firstNumber(
          raw.daily_tokens,
          raw.dailyTokens,
          nestedLimits.daily_tokens,
          nestedLimits.dailyTokens,
        ) ?? 0,
      model_allowlist: parseModelAllowlist(
        firstDefined(
          raw.model_allowlist,
          raw.modelAllowlist,
          nestedLimits.model_allowlist,
          nestedLimits.modelAllowlist,
          nestedLimits.allowed_models,
        ),
      ),
    };
    return {
      raw,
      id: firstText(raw.id, raw.key_id, raw.client_key_id),
      name: firstText(raw.name, raw.label, "未命名 Key"),
      prefix: firstText(raw.prefix, raw.key_prefix),
      enabled: readBoolean(raw.enabled),
      revoked:
        readBoolean(firstDefined(raw.revoked, raw.is_revoked)) === true ||
        !isMissing(firstDefined(raw.revoked_at, raw.revokedAt)),
      lastUsedAt: firstDefined(
        raw.last_used_at,
        raw.lastUsedAt,
        raw.last_used,
      ),
      limits,
    };
  }

  function extractList(payload, preferredKeys) {
    const keys = [...preferredKeys, "items", "results", "rows", "data"];

    function search(value, depth) {
      if (Array.isArray(value)) {
        return value;
      }
      if (!isObject(value) || depth > 2) {
        return null;
      }
      for (const key of keys) {
        if (Array.isArray(value[key])) {
          return value[key];
        }
      }
      for (const container of ["data", "result", "payload"]) {
        if (isObject(value[container])) {
          const found = search(value[container], depth + 1);
          if (found) {
            return found;
          }
        }
      }
      return null;
    }

    return search(payload, 0) || [];
  }

  function extractPlaintextKey(payload) {
    const candidates = [
      payload?.plaintext_key,
      payload?.data?.plaintext_key,
      payload?.result?.plaintext_key,
      payload?.key?.plaintext_key,
      payload?.data?.key?.plaintext_key,
    ];
    for (const candidate of candidates) {
      const value = typeof candidate === "string" ? candidate.trim() : "";
      if (value) {
        return value;
      }
    }
    return "";
  }

  function countText(value) {
    const count = firstNumber(value);
    return count === null
      ? "—"
      : new Intl.NumberFormat("zh-CN", {
          maximumFractionDigits: 0,
        }).format(count);
  }

  function textCell(text) {
    const cell = document.createElement("td");
    cell.textContent = isMissing(text) ? "—" : String(text);
    return cell;
  }

  function shortenProject(value) {
    const project = typeof value === "string" ? value.trim() : "";
    if (!project) {
      return "—";
    }
    if (project.length <= 28) {
      return project;
    }
    const parts = project.split(/[\\/]+/).filter(Boolean);
    if (parts.length <= 1) {
      return project;
    }
    return `…\\${parts.slice(-2).join("\\")}`;
  }

  function codeCell(text) {
    const cell = document.createElement("td");
    const code = document.createElement("code");
    code.className = "model-id";
    code.textContent = isMissing(text) ? "—" : String(text);
    cell.append(code);
    return cell;
  }

  function numberCell(value) {
    const cell = document.createElement("td");
    cell.textContent = countText(value);
    return cell;
  }

  function stackCell(title, meta) {
    const cell = document.createElement("td");
    const stack = document.createElement("div");
    stack.className = "cell-stack";
    const titleNode = document.createElement("strong");
    titleNode.className = "cell-title";
    titleNode.textContent = isMissing(title) ? "—" : String(title);
    stack.append(titleNode);
    if (!isMissing(meta)) {
      const metaNode = document.createElement("span");
      metaNode.className = "cell-meta";
      metaNode.textContent = String(meta);
      stack.append(metaNode);
    }
    cell.append(stack);
    return cell;
  }

  function pad2(value) {
    return String(Math.max(0, Number(value) || 0)).padStart(2, "0");
  }

  function parseTimeMillis(value) {
    if (typeof value === "number") {
      if (!Number.isFinite(value)) {
        return Number.NaN;
      }
      return value < 1000000000000 ? value * 1000 : value;
    }
    if (typeof value !== "string" || !value.trim()) {
      return Number.NaN;
    }
    const text = value.trim();
    if (/^-?\d+(?:\.\d+)?$/.test(text)) {
      const numeric = Number(text);
      return numeric < 1000000000000 ? numeric * 1000 : numeric;
    }
    const normalized = text.replace(/(\.\d{3})\d+/, "$1");
    return Date.parse(normalized);
  }

  function clientKeyIdentity(keyID) {
    if (!keyID) {
      return { title: "—", meta: "" };
    }
    const match = app.clientKeys.find((value) => {
      const raw = isObject(value) ? value : {};
      return firstText(raw.id, raw.key_id, raw.client_key_id) === keyID;
    });
    if (!match) {
      return { title: keyID, meta: "未在 Key 列表中" };
    }
    const key = clientKeyView(match);
    return {
      title: key.name,
      meta: [key.prefix ? `前缀 ${key.prefix}` : "", key.id]
        .filter(Boolean)
        .join(" · "),
    };
  }

  function providerLabelForID(providerID) {
    if (!providerID) {
      return "";
    }
    const match = app.providers.find((value) => {
      const raw = isObject(value) ? value : {};
      return firstText(raw.id, raw.provider_id, raw.providerId) === providerID;
    });
    if (!match) {
      return providerID;
    }
    const provider = providerView(match);
    return provider.slug || provider.name || provider.id || providerID;
  }

  function providerIdentity(providerID) {
    if (!providerID) {
      return { title: "—", meta: "" };
    }
    const match = app.providers.find((value) => {
      const raw = isObject(value) ? value : {};
      return firstText(raw.id, raw.provider_id, raw.providerId) === providerID;
    });
    if (!match) {
      return { title: providerID, meta: "未在服务商列表中" };
    }
    const provider = providerView(match);
    return {
      title: provider.name || provider.slug || provider.id,
      meta: provider.slug
        ? `slug: ${provider.slug}`
        : provider.id || providerID,
    };
  }

  function numberInput(className, value, min, step) {
    const input = document.createElement("input");
    input.type = "number";
    input.className = `mini-input ${className}`.trim();
    input.value = String(value);
    input.min = String(min);
    input.step = String(step);
    input.inputMode = "numeric";
    return input;
  }

  function readIntegerInput(input, fallback) {
    if (!input) {
      return fallback;
    }
    const text = String(input.value || "").trim();
    if (!text) {
      return fallback;
    }
    if (!/^\d+$/.test(text)) {
      return null;
    }
    const value = Number(text);
    return Number.isSafeInteger(value) ? value : null;
  }

  function readLimitInput(input, label) {
    const value = readIntegerInput(input, 0);
    if (value === null) {
      throw new ApiError(
        "client_key_limit_invalid",
        `${label}必须为非负整数。`,
      );
    }
    return value;
  }

  function parseModelAllowlist(value) {
    if (Array.isArray(value)) {
      return uniqueStrings(value);
    }
    if (typeof value !== "string") {
      return [];
    }
    return uniqueStrings(value.split(/[,，\n]/));
  }

  function uniqueStrings(values) {
    const result = [];
    const seen = new Set();
    for (const value of values) {
      const text = typeof value === "string" ? value.trim() : "";
      if (!text || seen.has(text)) {
        continue;
      }
      seen.add(text);
      result.push(text);
    }
    return result;
  }

  function mergeCounts(...values) {
    const result = {
      total: null,
      enabled: null,
      stale: null,
      unreadable: null,
      revoked: null,
    };
    for (const value of values) {
      const counts = asCounts(value);
      for (const key of Object.keys(result)) {
        if (result[key] === null && counts[key] !== null) {
          result[key] = counts[key];
        }
      }
    }
    return result;
  }

  function asCounts(value) {
    const result = {
      total: null,
      enabled: null,
      stale: null,
      unreadable: null,
      revoked: null,
    };
    if (Array.isArray(value)) {
      result.total = value.length;
      return result;
    }
    if (typeof value === "number" && Number.isFinite(value)) {
      result.total = value;
      return result;
    }
    if (!isObject(value)) {
      return result;
    }
    result.total = firstNumber(
      value.total,
      value.count,
      value.all,
    );
    result.enabled = firstNumber(
      value.enabled,
      value.active,
      value.ready,
    );
    result.stale = firstNumber(value.stale, value.removed);
    result.unreadable = firstNumber(
      value.unreadable,
      value.invalid,
      value.error,
    );
    result.revoked = firstNumber(value.revoked, value.disabled);
    return result;
  }

  function oneTimeText(value) {
    if (typeof value === "string") {
      return value.trim();
    }
    if (isObject(value)) {
      for (const key of [
        "plaintext_key",
        "local_key",
        "key",
        "token",
        "secret",
        "value",
        "text",
      ]) {
        if (typeof value[key] === "string" && value[key].trim()) {
          return value[key].trim();
        }
      }
      return formatResult(value);
    }
    if (value === null || value === undefined) {
      return "";
    }
    return String(value);
  }

  function formatLimits(value) {
    if (isMissing(value) || value === "") {
      return "未设置";
    }
    if (typeof value === "string") {
      return value;
    }
    if (typeof value === "number") {
      return value === 0 ? "不限" : String(value);
    }
    if (typeof value === "boolean") {
      return String(value);
    }
    if (Array.isArray(value)) {
      return value.length > 0
        ? value.map(formatLimitValue).join("；")
        : "不限";
    }
    if (!isObject(value)) {
      return String(value);
    }

    const entries = Object.entries(value).filter(
      ([, entry]) => entry !== null && entry !== undefined && entry !== "",
    );
    if (entries.length === 0) {
      return "未设置";
    }
    return entries
      .map(([key, entry]) => `${limitLabel(key)}: ${formatLimitValue(entry)}`)
      .join(" · ");
  }

  function formatLimitValue(value) {
    if (
      (typeof value === "number" && value === 0) ||
      (typeof value === "string" && value.trim() === "0")
    ) {
      return "不限";
    }
    if (Array.isArray(value)) {
      return value.length > 0
        ? value.map(formatLimitValue).join("、")
        : "不限";
    }
    if (isObject(value)) {
      return Object.entries(value)
        .map(([key, entry]) => `${limitLabel(key)} ${formatLimitValue(entry)}`)
        .join("、");
    }
    return String(value);
  }

  function limitLabel(key) {
    const labels = {
      rpm: "每分钟",
      rpd: "每日",
      daily: "每日",
      monthly: "每月",
      requests: "请求",
      max_requests: "最大请求",
      tokens: "Token",
      max_tokens: "最大 Token",
      concurrency: "并发",
      rate: "速率",
      cost: "额度",
      budget: "预算",
      daily_requests: "每日请求",
      daily_tokens: "每日 Token",
      model_allowlist: "白名单",
      max_input_tokens: "最大输入 Token",
      max_output_tokens: "最大输出 Token",
    };
    return labels[key] || key;
  }

  function formatDate(value) {
    if (isMissing(value) || value === "" || value === 0) {
      return "从未使用";
    }
    let date;
    if (typeof value === "number") {
      date = new Date(value < 1000000000000 ? value * 1000 : value);
    } else {
      date = new Date(value);
    }
    if (Number.isNaN(date.getTime())) {
      return String(value);
    }
    return new Intl.DateTimeFormat("zh-CN", {
      year: "numeric",
      month: "2-digit",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
      hour12: false,
    }).format(date);
  }

  function formatClock(date) {
    return new Intl.DateTimeFormat("zh-CN", {
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
      hour12: false,
    }).format(date);
  }

  function formatErrorValue(value) {
    if (typeof value === "string") {
      return value;
    }
    if (Array.isArray(value)) {
      return value.map(formatErrorValue).join("\n");
    }
    if (isObject(value)) {
      if (isObject(value.error)) {
        return formatErrorValue(value.error);
      }
      const code = firstText(value.code, value.error_code);
      const message = firstText(value.message, value.msg);
      if (code) {
        return `[${code}] ${message || code}`;
      }
    }
    return formatResult(value);
  }

  function formatResult(value) {
    if (isMissing(value)) {
      return "";
    }
    const clean = redactForDisplay(value);
    if (typeof clean === "string") {
      return clean;
    }
    try {
      const text = JSON.stringify(clean, null, 2);
      return text === undefined ? String(clean) : text;
    } catch {
      return String(clean);
    }
  }

  function redactForDisplay(value, depth = 0, seen = new WeakSet()) {
    if (value === null || typeof value !== "object") {
      return value;
    }
    if (depth > 8) {
      return "[内容已截断]";
    }
    if (seen.has(value)) {
      return "[循环引用]";
    }
    seen.add(value);

    if (Array.isArray(value)) {
      return value.map((entry) =>
        redactForDisplay(entry, depth + 1, seen)
      );
    }

    const output = {};
    for (const [key, entry] of Object.entries(value)) {
      if (isSensitiveKey(key)) {
        output[key] = "[已隐藏]";
      } else {
        output[key] = redactForDisplay(entry, depth + 1, seen);
      }
    }
    return output;
  }

  function isSensitiveKey(key) {
    return /(token|secret|password|authorization|api[_-]?key|plaintext[_-]?key|csrf|credential)/i.test(
      key,
    );
  }

  function renderEmpty(tbody, colspan, message) {
    const row = document.createElement("tr");
    const cell = document.createElement("td");
    cell.colSpan = colspan;
    cell.className = "empty-cell";
    cell.textContent = message;
    row.append(cell);
    tbody.replaceChildren(row);
  }

  function renderTableError(tbody, colspan, error) {
    const row = document.createElement("tr");
    const cell = document.createElement("td");
    cell.colSpan = colspan;
    cell.className = "section-error";
    cell.textContent = errorText(error);
    row.append(cell);
    tbody.replaceChildren(row);
  }

  function preserveReadError(tbody, colspan, error, loaded) {
    if (!loaded || [401, 403].includes(error.status)) {
      renderTableError(tbody, colspan, error);
      return false;
    }
    tbody.querySelector("[data-refresh-error]")?.remove();
    const row = document.createElement("tr");
    row.dataset.refreshError = "true";
    const cell = document.createElement("td");
    cell.colSpan = colspan;
    cell.className = "section-error";
    cell.textContent = `刷新失败；以下为上次读取的数据。请使用本页刷新按钮重试。${errorText(error)}`;
    row.append(cell);
    tbody.prepend(row);
    return true;
  }

  function badge(text, muted = false) {
    const node = document.createElement("span");
    node.className = muted ? "badge badge-muted" : "badge";
    node.textContent = text;
    return node;
  }

  function rowButton(label, extraClass) {
    const button = document.createElement("button");
    button.type = "button";
    button.className = "button button-small";
    if (extraClass) {
      button.className += ` ${extraClass}`;
    }
    button.textContent = label;
    return button;
  }

  function toggleNode(checked, label, onChange, disabled) {
    const input = document.createElement("input");
    input.type = "checkbox";
    input.className = "toggle";
    input.checked = checked;
    input.disabled = disabled;
    input.setAttribute("aria-label", label);
    input.title = disabled ? "缺少可用的内部 ID" : label;
    input.addEventListener("change", () => {
      onChange(input);
    });
    return input;
  }

  function modelFieldLabel(field) {
    if (field === "enabled") {
      return "启用状态";
    }
    if (field === "tools") {
      return "Tools 能力";
    }
    if (field === "vision") {
      return "Vision 能力";
    }
    return field;
  }

  function authLabel(value) {
    if (!value) {
      return "—";
    }
    const normalized = String(value).toLowerCase();
    if (normalized === "bearer") {
      return "Bearer";
    }
    if (normalized === "none") {
      return "无认证";
    }
    return String(value);
  }

  async function runAction(button, task, busyLabel, onError) {
    if (!button || button.disabled) {
      return;
    }
    hideError();
    setButtonBusy(button, true, busyLabel);
    try {
      await task();
    } catch (error) {
      if (typeof onError === "function") {
        try {
          onError(error);
        } catch {
          // Keep the primary API error visible.
        }
      }
      showError(error);
    } finally {
      setButtonBusy(button, false);
    }
  }

  function setButtonBusy(button, busy, label) {
    if (!button) {
      return;
    }
    if (busy) {
      if (button.type === "submit" && button.form && !pendingForms.has(button)) {
        const fields = [...button.form.elements].map((field) => [field, field.disabled]);
        pendingForms.set(button, fields);
        for (const [field] of fields) field.disabled = true;
      }
      if (!button.dataset.idleLabel) {
        button.dataset.idleLabel = button.textContent;
      }
      button.disabled = true;
      button.setAttribute("aria-busy", "true");
      if (label) {
        button.textContent = label;
      }
      return;
    }

    const fields = pendingForms.get(button);
    if (fields) {
      for (const [field, disabled] of fields) field.disabled = disabled;
      pendingForms.delete(button);
    }
    button.disabled = false;
    button.removeAttribute("aria-busy");
    if (button.dataset.idleLabel) {
      button.textContent = button.dataset.idleLabel;
      delete button.dataset.idleLabel;
    }
  }

  function requireId(id, label) {
    if (!id) {
      throw new ApiError(
        "id_missing",
        `${label}响应缺少内部 ID，无法执行操作。`,
      );
    }
  }

  function showError(error) {
    hideNotice();
    ui.globalAlertText.textContent = errorText(error);
    ui.globalAlert.hidden = false;
  }

  function hideError() {
    ui.globalAlert.hidden = true;
    ui.globalAlertText.textContent = "";
  }

  function showNotice(message) {
    window.clearTimeout(app.noticeTimer);
    ui.globalNotice.textContent = message;
    ui.globalNotice.hidden = false;
    app.noticeTimer = window.setTimeout(() => {
      ui.globalNotice.hidden = true;
      ui.globalNotice.textContent = "";
    }, 8000);
  }

  function hideNotice() {
    window.clearTimeout(app.noticeTimer);
    ui.globalNotice.hidden = true;
    ui.globalNotice.textContent = "";
  }

  function errorText(error) {
    if (error instanceof ApiError) {
      return `[${error.code}] ${error.message || error.code}`;
    }
    if (error && typeof error.message === "string" && error.message) {
      return `[ui_error] ${error.message}`;
    }
    return "[ui_error] 操作未完成。";
  }

  async function copyText(text) {
    if (!text) {
      showError(
        new ApiError("nothing_to_copy", "没有可复制的一次性文本。"),
      );
      return;
    }
    if (!navigator.clipboard || !navigator.clipboard.writeText) {
      showError(
        new ApiError(
          "clipboard_unavailable",
          "当前浏览器无法自动复制，请手动选择文本。",
        ),
      );
      return;
    }
    try {
      await navigator.clipboard.writeText(text);
      showNotice("已复制到剪贴板。");
    } catch {
      showError(
        new ApiError(
          "clipboard_unavailable",
          "复制失败，请手动选择文本。",
        ),
      );
    }
  }

  function dismissLocalKey() {
    app.localKeyText = "";
    ui.localKeyOnce.textContent = "";
    ui.localKeyWrap.hidden = true;
  }

  function dismissCreatedKey() {
    app.createdKeyText = "";
    ui.createdKeyPlaintext.textContent = "";
    ui.createdKeyWrap.hidden = true;
  }

  function showCreatedKey(text) {
    const value = String(text || "").trim();
    if (!value) {
      return false;
    }
    app.createdKeyText = value;
    ui.createdKeyPlaintext.textContent = value;
    ui.createdKeyWrap.hidden = false;
    return true;
  }

  function firstText(...values) {
    for (const value of values) {
      if (typeof value === "string" && value.trim()) {
        return value.trim();
      }
      if (typeof value === "number" && Number.isFinite(value)) {
        return String(value);
      }
      if (typeof value === "boolean") {
        return String(value);
      }
    }
    return "";
  }

  function firstNumber(...values) {
    for (const value of values) {
      if (typeof value === "number" && Number.isFinite(value)) {
        return value;
      }
      if (typeof value === "string" && value.trim() !== "") {
        const parsed = Number(value);
        if (Number.isFinite(parsed)) {
          return parsed;
        }
      }
    }
    return null;
  }

  function firstDefined(...values) {
    for (const value of values) {
      if (value !== null && value !== undefined) {
        return value;
      }
    }
    return null;
  }

  function readBoolean(value) {
    if (value === null || value === undefined || value === "") {
      return null;
    }
    if (typeof value === "boolean") {
      return value;
    }
    if (value === 1 || value === "1" || value === "true") {
      return true;
    }
    if (value === 0 || value === "0" || value === "false") {
      return false;
    }
    return Boolean(value);
  }

  function isObject(value) {
    return value !== null && typeof value === "object" && !Array.isArray(value);
  }

  function isMissing(value) {
    return value === null || value === undefined || value === "";
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", init, { once: true });
  } else {
    init();
  }
})();
