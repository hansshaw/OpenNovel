/* Appearance is independent of project state and never reloads the workbench. */
(() => {
  "use strict";
  const names = { original: "原始静态", folio: "纸间 · 编务", nocturne: "夜读 · 工作室", ink: "水墨 · 远山", fresh: "清爽 · 晨间", romance: "暧昧 · 微醺", genshin: "原神风 · 星旅", starry: "星空 · 深空", aurora: "极光 · 夜幕", silk: "流光 · 丝绸" };
  const staticThemes = new Set(["original", "folio", "nocturne"]);
  const lightThemes = new Set(["folio", "ink", "fresh", "genshin"]);
  const dynamicThemes = new Set(["starry", "aurora", "silk"]);
  const cacheKey = "ainovel.appearance.v1";
  const root = document.documentElement;
  const reducedMotion = window.matchMedia("(prefers-reduced-motion: reduce)");
  const desktop = window.ainovelDesktop;
  let revision = 0;
  let saveQueue = Promise.resolve();
  let status = "";
  let settings = normalize(null);
  let measureHeaders = () => {};

  function normalize(value) {
    const theme = value && Object.hasOwn(names, value.theme) ? value.theme : "original";
    return { theme, motion: !staticThemes.has(theme) && value?.motion === true };
  }

  function cache() {
    try { window.localStorage.setItem(cacheKey, JSON.stringify(settings)); }
    catch (_) { /* Desktop SQLite remains the durable source of preferences. */ }
  }

  function apply() {
    root.dataset.theme = settings.theme;
    root.dataset.motion = settings.motion && !reducedMotion.matches ? "on" : "off";
    root.dataset.appearancePaused = document.hidden ? "true" : "false";
    root.dataset.dynamicSkin = dynamicThemes.has(settings.theme) ? "true" : "false";
    window.NovelDynamicBackground?.sync();
    const meta = document.querySelector('meta[name="color-scheme"]');
    if (meta) meta.content = lightThemes.has(settings.theme) ? "light" : "dark";
    const chrome = document.querySelector('meta[name="theme-color"]');
    const canvas = window.getComputedStyle?.(root).getPropertyValue("--canvas").trim();
    if (chrome && canvas) chrome.content = canvas;
    const label = document.getElementById("appearance-label");
    if (!label) return;
    label.textContent = names[settings.theme];
    for (const radio of document.querySelectorAll('input[name="appearance-theme"]')) radio.checked = radio.value === settings.theme;
    const toggle = document.getElementById("appearance-motion");
    toggle.checked = settings.motion;
    toggle.disabled = staticThemes.has(settings.theme) || reducedMotion.matches;
    document.getElementById("appearance-motion-help").textContent = reducedMotion.matches
      ? "已遵循系统的“减少动态效果”设置，所有流光保持静止。"
      : staticThemes.has(settings.theme) ? "此皮肤使用静态界面。"
        : dynamicThemes.has(settings.theme)
          ? "星光、光幕与褶影缓缓流动。关闭后保留静态风景，正文始终清晰。"
          : "在页眉和总览边缘显示缓慢移动的光效。";
    document.getElementById("appearance-status").textContent = status;
    measureHeaders();
  }

  function choose(value) {
    settings = normalize(value);
    const currentRevision = ++revision;
    const snapshot = { ...settings };
    status = "";
    cache();
    apply();
    // Serialize IPC writes, including rapid theme changes, without blocking preview.
    if (typeof desktop?.setAppearance === "function") {
      saveQueue = saveQueue.then(() => desktop.setAppearance(snapshot)).then(() => {
        if (currentRevision === revision) { status = "外观已保存"; apply(); }
      }).catch(() => {
        if (currentRevision === revision) { status = "外观已应用，但未能保存。请重新选择以重试。"; apply(); }
      });
    }
  }

  try { settings = normalize(JSON.parse(window.localStorage.getItem(cacheKey))); }
  catch (_) { /* A missing or corrupt cache must not prevent app startup. */ }
  apply();
  if (typeof desktop?.getAppearance === "function") {
    const initialRevision = revision;
    Promise.resolve().then(() => desktop.getAppearance()).then((saved) => {
      if (revision !== initialRevision) return;
      settings = normalize(saved);
      cache();
      apply();
    }).catch(() => {
      if (revision === initialRevision) { status = "未能读取已保存的外观，可以重新选择皮肤。"; apply(); }
    });
  }

  reducedMotion.addEventListener("change", apply);
  document.addEventListener("visibilitychange", apply);
  document.addEventListener("DOMContentLoaded", () => {
    // Windows scaling and theme fonts change the navigation's actual height.
    // Measure it instead of assuming a fixed mobile header offset; otherwise
    // the sticky title bar can slide under the navigation after scrolling.
    const sidebar = document.querySelector(".sidebar");
    const topbar = document.querySelector(".topbar");
    if (sidebar && topbar && typeof ResizeObserver === "function") {
      measureHeaders = () => {
        const stacked = window.matchMedia("(max-width: 860px)").matches && !window.ainovelMobile?.isMobile();
        const navigationHeight = stacked ? sidebar.getBoundingClientRect().height : 0;
        root.style.setProperty("--navigation-height", `${navigationHeight}px`);
        root.style.setProperty("--sticky-header-height", `${navigationHeight + topbar.getBoundingClientRect().height}px`);
      };
      const observer = new ResizeObserver(measureHeaders);
      observer.observe(sidebar);
      observer.observe(topbar);
      window.addEventListener("resize", measureHeaders);
      measureHeaders();
    }
    const dialog = document.getElementById("appearance-dialog");
    document.getElementById("open-appearance").addEventListener("click", () => {
      if (!dialog.open) dialog.showModal();
      dialog.querySelector('input[name="appearance-theme"]:checked').focus();
    });
    document.getElementById("close-appearance").addEventListener("click", () => dialog.close());
    for (const radio of document.querySelectorAll('input[name="appearance-theme"]')) {
      radio.addEventListener("change", () => {
        if (radio.checked) choose({ ...settings, theme: radio.value,
          motion: dynamicThemes.has(radio.value) && radio.value !== settings.theme ? true : settings.motion });
      });
    }
    document.getElementById("appearance-motion").addEventListener("change", (event) => choose({ ...settings, motion: event.target.checked }));
    document.getElementById("reset-appearance").addEventListener("click", () => choose(null));
    apply();
  }, { once: true });
})();
