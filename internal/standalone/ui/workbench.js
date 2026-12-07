/* Presentation only; authentication and mutations remain in app.js. */
(() => {
  "use strict";
  const get = (id) => document.getElementById(id);
  const storageKey = "agentmesh.workbench.preferences.v1";
  const prefs = { sound: true, volume: 0.4, motion: true };
  let storageOK = true;
  try {
    const saved = JSON.parse(localStorage.getItem(storageKey) || "null");
    if (saved && typeof saved === "object") {
      if (typeof saved.sound === "boolean") prefs.sound = saved.sound;
      if (typeof saved.motion === "boolean") prefs.motion = saved.motion;
      if (typeof saved.volume === "number" && Number.isFinite(saved.volume)) prefs.volume = Math.max(0, Math.min(1, saved.volume));
    }
  } catch { storageOK = false; }
  const lifecycle = new AbortController();
  const on = (node, event, callback, options = {}) => node.addEventListener(event, callback, { ...options, signal: lifecycle.signal });
  const reduced = matchMedia("(prefers-reduced-motion: reduce)");
  const mobile = matchMedia("(max-width: 720px)");
  const animations = new Set();
  const voices = new Set();
  let audio = null, unlocked = false, lastHover = -Infinity, lastClick = -Infinity;
  let drawerOpen = false, currentView = "", gatewayURL = "";

  function stopVoices() {
    for (const voice of voices) {
      try { voice.oscillator.stop(); } catch { /* Already ended. */ }
      voice.oscillator.disconnect(); voice.gain.disconnect();
    }
    voices.clear();
  }
  function cancelAnimations() {
    for (const animation of animations) animation.cancel();
    animations.clear();
  }
  function syncPreferences() {
    get("sound-enabled").checked = prefs.sound;
    get("sound-volume").value = String(Math.round(prefs.volume * 100));
    get("sound-volume-value").value = Math.round(prefs.volume * 100) + "%";
    get("preview-sound").disabled = !prefs.sound || prefs.volume === 0;
    get("motion-enabled").checked = prefs.motion;
    get("motion-enabled").disabled = reduced.matches;
    get("motion-hint").textContent = reduced.matches ? "已遵循系统的减少动态效果设置。" : "短暂的像素网格切换，随时可以关闭";
    get("preference-storage-status").textContent = storageOK ? "" : "浏览器禁止保存偏好，本次会话仍可使用。";
    document.documentElement.dataset.motion = prefs.motion && !reduced.matches ? "on" : "off";
    if (!prefs.motion || reduced.matches) cancelAnimations();
    if (!prefs.sound || prefs.volume === 0) stopVoices();
  }
  function persist() {
    try { localStorage.setItem(storageKey, JSON.stringify(prefs)); storageOK = true; }
    catch { storageOK = false; }
    syncPreferences();
  }
  function unlockAudio() {
    unlocked = true;
    if (!prefs.sound || prefs.volume === 0) return;
    try {
      const Audio = window.AudioContext || window.webkitAudioContext;
      if (!Audio) return;
      if (!audio || audio.state === "closed") audio = new Audio();
      if (audio.state === "suspended") void audio.resume().catch(() => {});
    } catch { /* Sound is optional; never block an action. */ }
  }
  function tick(kind) {
    if (!prefs.sound || prefs.volume === 0 || document.hidden || !unlocked) return false;
    const now = performance.now();
    if (kind === "hover") {
      if (now - lastHover < 90 || !audio || audio.state !== "running") return false;
      lastHover = now;
    } else {
      if (now - lastClick < 60) return false;
      lastClick = now;
    }
    try {
      if (!audio || audio.state !== "running") return false;
      // Blog CARD_HOVER: github.com/17hwliao/17hwliao-blog/blob/main/src/lib/sound.ts
      // Equivalent synthesis: no normalization; volume multiplies the original envelope.
      const oscillator = audio.createOscillator(), gain = audio.createGain(), start = audio.currentTime;
      oscillator.type = "sine";
      oscillator.frequency.setValueAtTime(1100, start);
      oscillator.frequency.exponentialRampToValueAtTime(500, start + 0.018);
      gain.gain.setValueAtTime(0.12 * prefs.volume, start);
      gain.gain.exponentialRampToValueAtTime(0.001 * prefs.volume, start + 0.018);
      oscillator.connect(gain); gain.connect(audio.destination);
      const voice = { oscillator, gain };
      voices.add(voice);
      oscillator.onended = () => { voices.delete(voice); oscillator.disconnect(); gain.disconnect(); };
      oscillator.start(start); oscillator.stop(start + 0.023);
      return true;
    } catch { return false; }
  }
  function controlFrom(event) {
    if (!(event.target instanceof Element)) return null;
    const node = event.target.closest("button, a[href], summary, input[type='checkbox']");
    return node && !node.matches(":disabled, [aria-disabled='true'], [aria-busy='true']") &&
      !node.closest("[inert]") && node.getClientRects().length ? node : null;
  }
  on(document, "pointerdown", unlockAudio, { capture: true });
  on(document, "keydown", unlockAudio, { capture: true });
  on(document, "pointerover", (event) => {
    if (!["mouse", "pen"].includes(event.pointerType)) return;
    const node = controlFrom(event);
    if (node && !(event.relatedTarget instanceof Node && node.contains(event.relatedTarget))) tick("hover");
  }, { capture: true });
  // Native click covers mouse, touch and keyboard once; no duplicate pointerup sound.
  on(document, "click", (event) => {
    const node = controlFrom(event);
    if (!node || (node.id === "sound-enabled" && !node.checked)) return;
    const played = tick("click");
    if (node.id === "preview-sound") get("sound-status").textContent = played ? "已播放轻触声。" : "当前浏览器未启用音频，请再次试听。";
  }, { capture: true });
  on(get("sound-enabled"), "change", (event) => { prefs.sound = event.target.checked; persist(); if (prefs.sound) unlockAudio(); });
  on(get("sound-volume"), "input", (event) => { prefs.volume = Number(event.target.value) / 100; persist(); if (prefs.volume > 0) unlockAudio(); });
  on(get("motion-enabled"), "change", (event) => { prefs.motion = event.target.checked; persist(); });
  on(reduced, "change", syncPreferences);
  function animate(element, frames, options) {
    if (!element?.animate) return;
    const animation = element.animate(frames, options);
    animations.add(animation);
    void animation.finished.catch(() => {}).finally(() => animations.delete(animation));
  }
  const veil = get("pixel-transition");
  veil.hidden = true;
  const pixels = Array.from({ length: 160 }, () => { const cell = document.createElement("span"); veil.append(cell); return cell; });
  let transitionBusy = false, nextSwap = null;
  window.ZamapTransition = async (swap) => {
    if (transitionBusy) { nextSwap = swap; return; }
    if (drawerOpen) closeDrawer(false);
    if (!prefs.motion || reduced.matches || !currentView) { swap(); get("main").focus({ preventScroll: true }); return; }
    transitionBusy = true;
    const shell = document.querySelector(".app-shell"), inert = shell.inert;
    const overflow = document.body.style.overflow;
    shell.inert = true; document.body.style.overflow = "hidden";
    veil.hidden = false; veil.dataset.phase = "cover";
    const phase = async (cover) => {
      const running = pixels.map((cell, i) => {
        const animation = cell.animate(cover ? [{ transform: "scale(0)" }, { transform: "scale(1)" }] : [{ transform: "scale(1)" }, { transform: "scale(0)" }], { duration: 170, delay: (cover ? i % 16 : 15 - i % 16) * 4, easing: "steps(4, end)", fill: "forwards" });
        animations.add(animation); return animation;
      });
      await Promise.allSettled(running.map((a) => a.finished));
      for (const a of running) animations.delete(a);
      return running;
    };
    let covered = [], revealed = [];
    try {
      covered = await phase(true); veil.dataset.phase = "swap";
      swap(); veil.dataset.phase = "reveal";
      revealed = await phase(false);
    } finally {
      for (const a of [...covered, ...revealed]) a.cancel();
      veil.hidden = true; delete veil.dataset.phase; shell.inert = inert;
      document.body.style.overflow = overflow; transitionBusy = false;
      get("main").focus({ preventScroll: true });
      const pending = nextSwap; nextSwap = null;
      if (pending) void window.ZamapTransition(pending);
    }
  };
  on(document, "agentmesh:view", (event) => {
    currentView = event.detail.view;
    if (drawerOpen) closeDrawer(false);
  });

  const workspace = document.querySelector(".app-workspace"), sidebar = get("app-sidebar");
  function closeDrawer(returnFocus = true) {
    if (!drawerOpen) return;
    drawerOpen = false; document.body.classList.remove("nav-open");
    workspace.inert = false; get("sidebar-backdrop").hidden = true;
    sidebar.removeAttribute("role"); sidebar.removeAttribute("aria-modal");
    get("menu-toggle").setAttribute("aria-expanded", "false");
    get("menu-toggle").setAttribute("aria-label", "打开导航");
    if (returnFocus && mobile.matches) get("menu-toggle").focus();
    else if (mobile.matches) get("main").focus({ preventScroll: true });
  }
  on(get("menu-toggle"), "click", () => {
    if (!mobile.matches) return;
    if (drawerOpen) { closeDrawer(); return; }
    drawerOpen = true; document.body.classList.add("nav-open");
    get("sidebar-backdrop").hidden = false; workspace.inert = true;
    sidebar.setAttribute("role", "dialog"); sidebar.setAttribute("aria-modal", "true");
    get("menu-toggle").setAttribute("aria-expanded", "true"); get("menu-toggle").setAttribute("aria-label", "关闭导航");
    sidebar.querySelector("[aria-current='page']")?.focus();
  });
  on(get("sidebar-backdrop"), "click", () => closeDrawer());
  on(sidebar, "click", (event) => { if (event.target.closest("button[data-view]")) closeDrawer(false); });
  on(document, "keydown", (event) => {
    if (!drawerOpen) return;
    if (event.key === "Escape") { event.preventDefault(); closeDrawer(); }
    if (event.key === "Tab") {
      const nodes = [...sidebar.querySelectorAll("button:not(:disabled), a[href]")].filter((node) => node.getClientRects().length);
      if (event.shiftKey && document.activeElement === nodes[0]) { event.preventDefault(); nodes.at(-1)?.focus(); }
      if (!event.shiftKey && document.activeElement === nodes.at(-1)) { event.preventDefault(); nodes[0]?.focus(); }
    }
  });
  on(mobile, "change", () => closeDrawer(false));
  const dialog = get("preferences-dialog");
  on(document.querySelector(".skip-link"), "click", (event) => { event.preventDefault(); get("main").focus(); });
  on(get("open-preferences"), "click", () => { closeDrawer(false); syncPreferences(); dialog.showModal(); });
  on(get("close-preferences"), "click", () => dialog.close());
  on(dialog, "close", () => { if (mobile.matches) get("menu-toggle").focus(); else get("open-preferences").focus(); });
  on(dialog, "click", (event) => {
    if (event.target !== dialog) return;
    const b = dialog.getBoundingClientRect();
    if (event.clientX < b.left || event.clientX > b.right || event.clientY < b.top || event.clientY > b.bottom) dialog.close();
  });

  on(document, "agentmesh:connection", (event) => {
    try {
      const url = new URL(event.detail.baseURL);
      if (!["http:", "https:"].includes(url.protocol) || url.username || url.password) throw new Error("invalid endpoint");
      url.pathname = url.pathname.replace(/\/+$/, "").replace(/\/v1$/, "") + "/v1"; url.search = ""; url.hash = "";
      gatewayURL = url.toString().replace(/\/$/, "");
      get("gateway-base-url").textContent = gatewayURL; get("appbar-address").textContent = url.host;
      get("appbar-address").title = gatewayURL; get("copy-gateway-url").disabled = false;
    } catch {
      gatewayURL = ""; get("gateway-base-url").textContent = "无法读取网关地址，请刷新 Agents 数据重试。";
      get("appbar-address").textContent = "地址不可用"; get("appbar-address").removeAttribute("title");
      get("copy-gateway-url").disabled = true;
    }
  });
  on(get("copy-gateway-url"), "click", async () => {
    if (!gatewayURL) return;
    try { await navigator.clipboard.writeText(gatewayURL); get("connection-copy-status").textContent = "地址已复制。"; }
    catch { get("connection-copy-status").textContent = "复制未完成，请选中地址复制。"; }
  });

  const modelBody = get("models-body"), searchEmpty = document.createElement("p");
  searchEmpty.id = "model-search-empty"; searchEmpty.className = "search-empty"; searchEmpty.hidden = true;
  searchEmpty.textContent = "没有匹配的模型。试试其他名称，或清空搜索。";
  modelBody.closest(".table-shell").after(searchEmpty);
  function filterModels() {
    const query = get("model-search").value.trim().toLocaleLowerCase();
    const rows = [...modelBody.rows].filter((row) => row.cells.length === 6);
    let visible = 0;
    for (const row of rows) {
      row.hidden = query !== "" && !(row.cells[0].textContent + " " + row.cells[1].textContent).toLocaleLowerCase().includes(query);
      if (!row.hidden) visible++;
    }
    get("model-search-count").textContent = rows.length ? visible + " / " + rows.length + " 个模型" : "";
    searchEmpty.hidden = !rows.length || visible !== 0;
  }
  on(get("model-search"), "input", filterModels);
  const modelObserver = new MutationObserver(filterModels);
  modelObserver.observe(modelBody, { childList: true });
  function updateTableAccess() {
    for (const shell of document.querySelectorAll(".table-shell")) {
      const overflow = shell.scrollWidth > shell.clientWidth + 1;
      shell.tabIndex = overflow ? 0 : -1;
      if (overflow) {
        shell.setAttribute("role", "region");
        shell.setAttribute("aria-label", (shell.querySelector("caption")?.textContent || "数据表格") + "，可横向滚动");
      } else { shell.removeAttribute("role"); shell.removeAttribute("aria-label"); }
    }
  }
  on(document, "agentmesh:view", updateTableAccess); on(window, "resize", updateTableAccess);
  const tableObserver = new MutationObserver(updateTableAccess);
  tableObserver.observe(get("console-view"), { childList: true, subtree: true });

  const paths = {
    overview: "M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z",
    agents: "m12 3 9 5v8l-9 5-9-5V8zM3 8l9 5 9-5M12 13v8",
    sessions: "M4 6h16v11H9l-5 4V6zM8 10h8M8 13h5",
    library: "M4 4h13v16H4zM17 7h3v13H7M8 8h5M8 12h5",
    providers: "M4 8h6v6H4zM14 3h6v6h-6zM14 15h6v6h-6zM10 11h2l2-5M12 11l2 7",
    models: "m12 3 9 9-9 9-9-9zM12 7l5 5-5 5-5-5z",
    routing: "M4 5h6v5H4zM14 14h6v5h-6zM7 10v7h7M10 7h7v7",
    usage: "M4 20h17M6 16v-5M12 16V4M18 16V8",
    privacy: "M12 3 4 6v6c0 4 4 7 8 9 4-2 8-5 8-9V6zM8 12l3 3 5-6",
    middleware: "M8 3v5M16 3v5M6 8h12v5a6 6 0 0 1-12 0zM12 19v3",
    host: "M3 4h18v13H3zM8 21h8M12 17v4",
    keys: "M14 10a5 5 0 1 0-3 4l7 7h3v-3h-3v-3h-3z"
  };
  for (const button of document.querySelectorAll("#app-nav button[data-view]")) {
    const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    svg.setAttribute("viewBox", "0 0 24 24"); svg.setAttribute("aria-hidden", "true");
    const path = document.createElementNS(svg.namespaceURI, "path");
    path.setAttribute("d", paths[button.dataset.view] || ""); svg.append(path);
    button.querySelector(".nav-icon").replaceChildren(svg);
  }
  function updateConnectivity() { get("connection-banner").hidden = navigator.onLine; }
  on(window, "offline", updateConnectivity); on(window, "online", updateConnectivity);
  on(document, "visibilitychange", () => { if (document.hidden) { cancelAnimations(); stopVoices(); } });
  on(window, "pagehide", (event) => {
    cancelAnimations(); stopVoices(); closeDrawer(false);
    if (audio) void audio.suspend().catch(() => {});
    if (!event.persisted) {
      modelObserver.disconnect(); tableObserver.disconnect(); lifecycle.abort();
      if (audio) void audio.close().catch(() => {});
    }
  });
  syncPreferences(); updateConnectivity();
})();
