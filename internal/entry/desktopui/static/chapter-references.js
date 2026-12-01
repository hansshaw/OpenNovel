(() => {
  "use strict";

  function create({ api, el, getContext }) {
    const byID = id => document.getElementById(id);
    const dialog = byID("chapter-references-dialog"), open = byID("open-chapter-references");
    const query = byID("chapter-references-search"), results = byID("chapter-references-results");
    const status = byID("chapter-references-count"), more = byID("chapter-references-more");
    const title = byID("chapter-references-title"), field = byID("edit-chapter-content");
    let request = null, entries = [], ready = false, limit = 24;
    const fold = value => value.normalize("NFKC").toLowerCase();
    const same = (a, b) => a && b.view === "chapters" && a.directory === b.directory && a.chapter === b.chapter && a.epoch === b.epoch;

    function index(kind, heading, lines) {
      lines = lines.filter(Boolean);
      return { kind, heading, lines, terms: fold([heading, ...lines].join("\n")) };
    }

    function render() {
      if (!ready) return;
      const words = fold(query.value.trim()).split(/\s+/).filter(Boolean);
      const matches = entries.filter(item => words.every(word => item.terms.includes(word)));
      results.replaceChildren();
      let previous = "";
      for (const item of matches.slice(0, limit)) {
        if (previous !== item.kind) results.append(el("h3", "", item.kind));
        previous = item.kind;
        const card = el("article", "reference-card");
        card.append(el("strong", "", item.heading));
        for (const line of item.lines) card.append(el("p", "", line));
        results.append(card);
      }
      status.textContent = matches.length ? `共 ${matches.length} 条${matches.length > limit ? "，已显示 " + limit + " 条" : ""}`
        : entries.length ? "没有匹配的资料，可更换关键词。" : "当前作品尚无人物档案或本章适用的世界规则。";
      more.classList.toggle("hidden", matches.length <= limit);
    }

    async function show() {
      const ctx = getContext();
      if (!ctx.chapter || !ctx.directory || ctx.view !== "chapters" || dialog.open) return;
      request = ctx;
      ready = false;
      entries = [];
      limit = 24;
      title.textContent = `第 ${ctx.chapter} 章 · 设定速查`;
      const length = field.selectionEnd - field.selectionStart;
      query.value = length > 0 && length <= 32 ? field.value.slice(field.selectionStart, field.selectionEnd).trim() : "";
      results.replaceChildren();
      more.classList.add("hidden");
      status.textContent = "正在读取人物与本章规则……";
      open.focus({ preventScroll: true });
      dialog.showModal();
      (window.matchMedia("(pointer: fine)").matches ? query : title).focus({ preventScroll: true });
      try {
        const data = await api(`/api/chapters/${ctx.chapter}/references?${new URLSearchParams({ directory: ctx.directory })}`);
        if (request !== ctx || !dialog.open || !same(ctx, getContext())) return;
        if (data.directory !== ctx.directory || data.chapter !== ctx.chapter) throw new Error("作品或章节已变化，请重新打开。");
        const people = (data.characters || []).map(p => index("人物档案", p.name, [
          p.aliases?.length && "又名 " + p.aliases.join("、"), p.role, p.description,
          p.traits?.length && p.traits.join(" · "), p.arc,
        ]));
        const rules = (data.rules || []).map(r => index("本章规则", r.rule, [
          r.boundary && "边界 · " + r.boundary, r.keywords?.join("、"), r.reason,
        ]));
        entries = [...people, ...rules];
        ready = true;
        render();
      } catch (error) {
        if (request === ctx && dialog.open) status.textContent = error.message;
      }
    }

    function sync() {
      const ctx = getContext();
      open.disabled = !ctx.chapter || !ctx.directory;
      if (dialog.open && !same(request, ctx)) dialog.close();
    }

    open.addEventListener("click", show);
    byID("close-chapter-references").addEventListener("click", () => dialog.close());
    query.addEventListener("input", () => { limit = 24; results.scrollTop = 0; render(); });
    more.addEventListener("click", () => { limit += 24; render(); });
    dialog.addEventListener("close", () => {
      if (dialog.open) return;
      entries = [];
      ready = false;
      request = null;
    });
    return { sync };
  }

  window.NovelChapterReferences = { create };
})();
