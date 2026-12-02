"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

class Element {
  constructor(tag = "div", className = "", textContent = "") {
    Object.assign(this, { tag, className, textContent, children: [], value: "", checked: false, disabled: false, listeners: new Map(), attributes: {} });
    this.classList = {
      contains: (name) => this.className.split(" ").includes(name),
      add: (name) => { this.className += ` ${name}`; },
      remove: (name) => { this.className = this.className.split(" ").filter((item) => item !== name).join(" "); },
      toggle: (name, enabled) => enabled ? this.classList.add(name) : this.classList.remove(name),
    };
  }
  append(...nodes) { this.children.push(...nodes); }
  setSelectionRange(start, end, direction) { Object.assign(this, { selectionStart: start, selectionEnd: end, selectionDirection: direction }); }
  replaceChildren(...nodes) { this.children = nodes; }
  addEventListener(name, callback) { this.listeners.set(name, callback); }
  setAttribute(name, value) { this.attributes[name] = value; }
  removeAttribute(name) { delete this.attributes[name]; }
  focus(options) { this.focusOptions = options; this.focused = true; }
  scrollIntoView(options) { this.scrollOptions = options; }
  showModal() { this.open = true; }
  close() { this.open = false; this.listeners.get("close")?.(); }
}

const completed = (number) => ({ number, source: "final", status: "completed", hasContent: true });
const edit = (chapter = 1, extra = {}) => ({ directory: "/books/one", chapter, revision: `revision-${chapter}`, title: `章节${chapter}`, volumeTitle: "第一卷", coreEvent: "原始事件", hook: "原始悬念", scenes: ["场景一"], content: `正文${chapter}`, hasPlan: true, hasContent: true, ...extra });
const versions = (chapter = 1, extra = {}) => ({ directory: "/books/one", chapter, currentContentHash: `hash-${chapter}`, syncRequired: false, versions: [
  { id: "original", number: 1, title: "原稿", content: "原稿正文", active: true },
  { id: "candidate", number: 2, title: "新稿", content: "新稿正文", active: false, instruction: "改写结尾" },
], ...extra });

function harness({ androidStorage = null, desktop = null } = {}) {
  const nodes = new Map(), calls = [], notices = [];
  const $ = (id) => { if (!nodes.has(id)) nodes.set(id, new Element()); return nodes.get(id); };
  const lifecycle = new Map();
  const browser = { window: {}, document: { getElementById: $, addEventListener: (name, callback) => lifecycle.set(name, callback) }, URLSearchParams, Date, structuredClone, setTimeout, clearTimeout };
  browser.document.querySelector = selector => selector.includes("dialog[open]") && [...nodes].find(([id, node]) =>
    id.endsWith("-dialog") && node.open && !(selector.includes(":not") && id === "chapter-focus-dialog"))?.[1];
  browser.document.querySelectorAll = () => [...nodes].filter(([id, node]) =>
    ["selection-dialog", "chapter-references-dialog"].includes(id) && node.open).map(([, node]) => node);
  if (androidStorage) Object.assign(browser.window, {
    ainovelAndroid: {}, confirm: () => true, addEventListener: (name, callback) => lifecycle.set(name, callback),
    localStorage: { getItem: (key) => androidStorage.get(key) ?? null, setItem: (key, value) => androidStorage.set(key, value), removeItem: (key) => androidStorage.delete(key) },
  });
  if (desktop) Object.assign(browser.window, {
    ainovelDesktop: desktop, confirm: () => true, addEventListener: (name, callback) => lifecycle.set(name, callback),
  });
  for (const name of ["chapter-comparison.js", "chapter-workbench.js"]) {
    vm.runInNewContext(fs.readFileSync(path.resolve(__dirname, "../../internal/entry/desktopui/static", name), "utf8"), browser);
  }
  let context = { directory: "/books/one", chapter: 1, epoch: 0, approved: true };
  let chapters = [completed(1), completed(2), { number: 3, source: "planned" }];
  let visible = null;
  let busy = false;
  let respond = async (url, options) => options?.method ? {} : url.includes("/versions") ? versions() : edit();
  const el = (tag, name = "", text = "") => new Element(tag, name, text);
  const button = (text, name, callback) => { const node = el("button", name, text); node.addEventListener("click", callback); return node; };
  const panel = browser.window.NovelChapterWorkbench.create({
    api: async (url, options) => { calls.push({ url, options }); return respond(url, options); },
    el, button, getContext: () => context, getChapters: () => chapters, getFilteredChapters: () => visible || chapters,
    canRewrite: (chapter) => Boolean(chapter?.hasContent && chapter.source === "final"),
    isBusy: () => busy, setBusy: (_name, value) => { busy = value; },
    refresh: async () => {}, repaint: () => panel.sync(), syncRevisions: () => { notices.push("sync"); }, toast: (message) => notices.push(message),
  });
  panel.bindEvents();
  const flush = () => new Promise((resolve) => setImmediate(resolve));
  return { $, panel, calls, notices, flush,
    keydown: event => lifecycle.get("keydown")(event),
    flushBackups: () => lifecycle.get("pagehide")?.(),
    beforeUnload: () => {
      const event = { preventDefault() { this.defaultPrevented = true; } };
      lifecycle.get("beforeunload")?.(event);
      return event;
    },
    respond: (callback) => { respond = callback; },
    context: (value) => { context = { ...context, ...value }; },
    chapters: (value) => { chapters = value; },
    visible: (value) => { visible = value; },
    busy: (value) => { busy = value; },
    input: async (id, value) => { $(id).value = value; await $(id).listeners.get("input")(); },
    choose: async (chapter, checked) => { const row = panel.chapterRow(chapter, new Element("button")); const checkbox = row.children[0].children[0]; checkbox.checked = checked; await checkbox.listeners.get("change")(); return checkbox; },
    click: async (id) => $(id).listeners.get("click")(),
  };
}

test("a selected passage creates one reviewable candidate independently of the batch controls", async () => {
  const h = harness();
  const original = "原稿😀正文";
  h.respond(async (url, options) => options?.method ? {} : url.includes("/versions") ? versions() : edit(1, { content: original, selectionBaseHash: "exact-1" }));
  h.panel.sync(); await h.flush();
  await h.choose(completed(2), true);
  h.$("rewrite-auto-apply").checked = true;
  const field = h.$("edit-chapter-content");
  field.selectionStart = 2; field.selectionEnd = 4;
  await h.click("rewrite-text-selection");
  assert.equal(h.$("selection-quote").textContent, "😀");
  h.$("selection-instruction").value = "换成一句对白";
  await h.$("selection-form").listeners.get("submit")({ preventDefault() {} });
  const request = h.calls.find(({ url }) => url === "/api/chapter-rewrites");
  assert.deepEqual(JSON.parse(JSON.stringify(request.options.body)), {
    directory: "/books/one", chapters: [1], instruction: "换成一句对白", autoApply: false,
    selection: { chapter: 1, baseHash: "exact-1", start: 2, end: 4 },
  });
  assert.equal(field.value, original);
});

test("focus writing retains the live draft, selection direction and scroll across nested dialogs and F8", async () => {
  const h = harness();
  h.panel.sync(); await h.flush();
  await h.input("edit-chapter-content", "仍在编辑的😀正文");
  const field = h.$("edit-chapter-content"), focus = h.$("chapter-focus-dialog");
  field.setSelectionRange(1, 6, "backward");
  field.scrollTop = 246;
  h.$("chapter-editor-fields").scrollTop = 73;
  h.$("chapter-workspace").scrollTop = 134;
  const event = () => ({ key: "F8", preventDefault() { this.defaultPrevented = true; } });
  h.keydown(event());
  assert.equal(focus.open, true);
  assert.equal(focus.attributes.role, "dialog");
  assert.deepEqual([field.selectionStart, field.selectionEnd, field.selectionDirection, field.scrollTop], [1, 6, "backward", 246]);
  const nested = h.$("chapter-references-dialog");
  nested.showModal();
  const blocked = event(); h.keydown(blocked);
  assert.equal(blocked.defaultPrevented, undefined);
  assert.equal(focus.open, true);
  nested.close();
  await h.input("edit-chapter-content", field.value + "。");
  field.setSelectionRange(3, 5, "forward");
  field.scrollTop = 194;
  h.keydown(event());
  assert.equal(focus.open, false);
  assert.equal(focus.attributes.role, "presentation");
  assert.equal(field.value, "仍在编辑的😀正文。");
  assert.deepEqual([field.selectionStart, field.selectionEnd, field.selectionDirection, field.scrollTop], [3, 5, "forward", 194]);
  assert.equal(h.$("chapter-workspace").scrollTop, 134);
  assert.equal(h.$("chapter-editor-fields").scrollTop, 73);
  assert.equal(h.calls.some(call => call.options?.method), false);
});

test("native cancel and project navigation leave focus mode without accepting or losing phone drafts", async () => {
  const h = harness({ androidStorage: new Map() });
  h.panel.sync(); await h.flush();
  await h.input("edit-chapter-content", "手机草稿");
  const focus = h.$("chapter-focus-dialog");
  await h.click("chapter-focus-toggle");
  const cancel = { preventDefault() { this.defaultPrevented = true; } };
  focus.listeners.get("cancel")(cancel);
  assert.ok(cancel.defaultPrevented && !focus.open);
  assert.equal(h.$("edit-chapter-content").value, "手机草稿");
  await h.click("chapter-focus-toggle");
  h.$("chapter-references-dialog").showModal();
  h.context({ chapter: 2 }); h.panel.sync();
  assert.ok(!focus.open && !h.$("chapter-references-dialog").open);
  h.context({ chapter: 1 }); h.panel.sync();
  assert.equal(h.$("edit-chapter-content").value, "手机草稿");
  h.$("view-chapters").classList.add("hidden");
  h.keydown({ key: "F8", preventDefault() { assert.fail("F8 intercepted outside chapters"); } });
  assert.equal(focus.open, false);
  h.flushBackups();
});

test("pending selection dialogs close on chapter changes and unsaved edits cannot start a scoped rewrite", async () => {
  const h = harness();
  h.respond(async url => {
    const ch = Number(url.match(/chapters\/(\d+)/)?.[1]);
    return url.includes("/versions") ? versions(ch) : edit(ch, { selectionBaseHash: "exact-" + ch });
  });
  h.panel.sync(); await h.flush();
  const field = h.$("edit-chapter-content");
  field.selectionStart = 0; field.selectionEnd = 1;
  await h.click("rewrite-text-selection");
  assert.equal(h.$("selection-dialog").open, true);
  h.context({ chapter: 2 }); h.panel.sync(); await h.flush();
  assert.equal(h.$("selection-dialog").open, false);
  await h.input("edit-chapter-content", "尚未保存的新正文");
  field.selectionStart = 0; field.selectionEnd = 2;
  await h.click("rewrite-text-selection");
  assert.equal(h.$("rewrite-text-selection").disabled, true);
  assert.equal(h.calls.some(({ url }) => url === "/api/chapter-rewrites"), false);
});

test("Android restores unsaved chapter text and plan after process restart without saving official content", async () => {
  const androidStorage = new Map();
  const first = harness({ androidStorage }); first.panel.sync(); await first.flush();
  await first.input("edit-chapter-content", "手机退出前尚未保存的正文");
  await first.input("edit-core-event", "手机草稿中的核心事件");
  first.flushBackups();
  assert.equal(androidStorage.size, 1);
  const reopened = harness({ androidStorage }); reopened.panel.sync(); await reopened.flush();
  assert.equal(reopened.$("edit-chapter-content").value, "手机退出前尚未保存的正文");
  assert.equal(reopened.$("edit-core-event").value, "手机草稿中的核心事件");
  assert.match(reopened.$("chapter-editor-status").textContent, /已恢复.*手机草稿/);
  assert.equal(reopened.calls.some((call) => call.options?.method), false);
  assert.equal(reopened.$("save-chapter-content").disabled, false);
  assert.equal(reopened.$("save-chapter-plan").disabled, false);
});

test("desktop recovery survives SQLite reopen, isolates books, and preserves the remaining edit after a partial save", async (t) => {
  const { openDatabase } = require("../database");
  const root = fs.mkdtempSync(path.join(require("node:os").tmpdir(), "ainovel-drafts-"));
  const file = path.join(root, "desktop.sqlite");
  let database = openDatabase(file);
  t.after(() => { database.close(); fs.rmSync(root, { recursive: true, force: true }); });
  const desktop = {
    getChapterDraft: (...args) => Promise.resolve(database.getChapterDraft(...args)),
    setChapterDraft: (...args) => database.setChapterDraft(...args),
  };
  const first = harness({ desktop }); first.panel.sync(); await first.flush();
  await first.input("edit-core-event", "新规划");
  await first.input("edit-chapter-content", "重开后继续写的草稿");
  first.flushBackups();
  database.close(); database = openDatabase(file);
  const ui = harness({ desktop });
  ui.context({ directory: "/books/two" });
  ui.respond(async url => url.includes("/edit") ? edit(1, { directory: "/books/two" }) : versions(1, { directory: "/books/two" }));
  ui.panel.sync(); await ui.flush();
  assert.equal(ui.$("edit-chapter-content").value, "正文1");
  ui.context({ directory: "/books/one" });
  ui.respond(async url => url.includes("/edit") ? edit() : versions());
  ui.panel.sync(); await ui.flush();
  assert.equal(ui.$("edit-chapter-content").value, "重开后继续写的草稿");
  assert.equal(ui.$("edit-core-event").value, "新规划");
  assert.equal(ui.calls.some(call => call.options?.method), false);
  ui.respond(async (url, options) => options?.method ? edit(1, { revision: "plan-saved", coreEvent: "新规划" }) : versions());
  await ui.panel.saveEdits(true);
  const remaining = JSON.parse(database.getChapterDraft("/books/one", 1));
  assert.equal(remaining.revision, "plan-saved");
  assert.equal(remaining.value.content, "重开后继续写的草稿");
  ui.respond(async (url, options) => options?.method ? edit(1, { revision: "body-saved", coreEvent: "新规划", content: remaining.value.content }) : versions());
  await ui.panel.saveEdits(false);
  assert.equal(database.getChapterDraft("/books/one", 1), null);
});

test("desktop write failure retains a retryable draft; a changed manuscript allows an explicit discard", async () => {
  let record = null, fail = true;
  const desktop = { getChapterDraft: async () => record, setChapterDraft: (_dir, _chapter, value) => {
    if (fail) throw new Error("磁盘已满");
    record = value;
  } };
  const first = harness({ desktop });
  first.panel.sync(); await first.flush();
  await first.input("edit-chapter-content", "不能丢失的草稿");
  first.flushBackups();
  assert.equal(record, null);
  assert.match(first.$("chapter-editor-status").textContent, /备份未成功/);
  fail = false; await first.click("retry-chapter-draft-backup");
  assert.equal(JSON.parse(record).value.content, "不能丢失的草稿");
  const changed = harness({ desktop });
  changed.respond(async url => url.includes("/edit") ? edit(1, { revision: "changed", content: "正式稿已更新" }) : versions());
  changed.panel.sync(); await changed.flush();
  assert.equal(changed.$("edit-chapter-content").value, "正式稿已更新");
  assert.equal(changed.$("chapter-draft-recovery").classList.contains("hidden"), false);
  await changed.click("discard-local-chapter-draft");
  assert.equal(record, null);
  assert.equal(changed.calls.some(call => call.options?.method), false);
});

test("a delayed desktop draft read cannot replace a subsequently opened chapter", async () => {
  let finishOldRead;
  const desktop = {
    getChapterDraft: (_dir, chapter) => chapter === 1 ? new Promise(resolve => { finishOldRead = resolve; }) : Promise.resolve(null),
    setChapterDraft: () => {},
  };
  const h = harness({ desktop }); h.panel.sync(); await h.flush();
  h.context({ chapter: 2 });
  h.respond(async url => url.includes("/edit") ? edit(2) : versions(2));
  h.panel.sync(); await h.flush();
  await h.input("edit-chapter-content", "第二章的新草稿");
  finishOldRead(null); await h.flush();
  assert.equal(h.$("edit-chapter-content").value, "第二章的新草稿");
  h.flushBackups();
});

test("resetting an ordinary desktop draft removes it from storage and reopens the saved manuscript", async () => {
  let record = null;
  const desktop = {
    getChapterDraft: async () => record,
    setChapterDraft: (_directory, _chapter, value) => { record = value; },
  };
  const ui = harness({ desktop }); ui.panel.sync(); await ui.flush();
  await ui.input("edit-chapter-content", "将放弃的修改");
  await ui.input("edit-core-event", "将放弃的规划");
  assert.match(ui.$("chapter-editor-status").textContent, /正在本机暂存/);
  ui.flushBackups();
  assert.match(ui.$("chapter-editor-status").textContent, /草稿已暂存到本机/);
  assert.ok(record);
  await ui.click("reset-chapter-edits");
  assert.equal(record, null);
  const reopened = harness({ desktop }); reopened.panel.sync(); await reopened.flush();
  assert.equal(reopened.$("edit-chapter-content").value, "正文1");
  assert.equal(reopened.$("edit-core-event").value, "原始事件");
  assert.equal(ui.calls.some(call => call.options?.method), false);
});

test("failed initial draft read cannot overwrite unknown manuscript edits when draft writes are available", async () => {
  let unavailable = false, record = null;
  const desktop = {
    getChapterDraft: async () => { if (unavailable) throw new Error("暂时不可读"); return record; },
    setChapterDraft: (_directory, _chapter, value) => { record = value; },
  };
  const first = harness({ desktop }); first.panel.sync(); await first.flush();
  await first.input("edit-chapter-content", "待读取的正文草稿"); first.flushBackups();
  const saved = record;
  unavailable = true;
  const ui = harness({ desktop }); ui.panel.sync(); await ui.flush();
  assert.equal(ui.$("edit-core-event").disabled, true);
  assert.match(ui.$("chapter-editor-status").textContent, /请重试读取/);
  await ui.input("edit-core-event", "尝试写入新规划"); ui.flushBackups();
  await ui.panel.saveEdits(true);
  assert.equal(record, saved);
  assert.equal(ui.calls.some(call => call.options?.method), false);
  unavailable = false; await ui.click("retry-read-chapter-draft");
  assert.equal(ui.$("edit-chapter-content").value, "待读取的正文草稿");
  assert.equal(ui.$("edit-core-event").value, "原始事件");
  assert.equal(ui.$("edit-core-event").disabled, false);
});

test("a failed desktop draft write or removal blocks unload until it succeeds", async () => {
  let fail = true, record = null;
  const desktop = {
    getChapterDraft: async () => record,
    setChapterDraft: (_directory, _chapter, value) => { if (fail) throw new Error("磁盘已满"); record = value; },
  };
  const ui = harness({ desktop }); ui.panel.sync(); await ui.flush();
  await ui.input("edit-chapter-content", "不能失去的修改");
  assert.equal(ui.beforeUnload().defaultPrevented, true);
  fail = false;
  assert.equal(ui.beforeUnload().defaultPrevented, undefined);
  assert.equal(JSON.parse(record).value.content, "不能失去的修改");
  const changed = harness({ desktop });
  changed.respond(async url => url.includes("/edit") ? edit(1, { revision: "changed", content: "新的正式稿" }) : versions());
  changed.panel.sync(); await changed.flush();
  fail = true;
  await changed.click("discard-local-chapter-draft");
  assert.match(changed.$("chapter-editor-status").textContent, /备份尚未清除/);
  assert.doesNotMatch(changed.$("chapter-editor-status").textContent, /已放弃/);
  assert.equal(changed.beforeUnload().defaultPrevented, true);
  assert.notEqual(record, null);
  fail = false; await changed.click("retry-chapter-draft-backup");
  assert.equal(record, null);
  assert.equal(changed.beforeUnload().defaultPrevented, undefined);
});

test("resolving a newer recovery entry preserves the older draft across reopen for both restore and discard", async () => {
  for (const action of ["restore", "discard"]) {
    let record = null;
    const desktop = { getChapterDraft: async () => record, setChapterDraft: (_dir, _chapter, value) => { record = value; } };
    async function openRevision(revision) {
      const ui = harness({ desktop });
      ui.respond(async url => url.includes("/edit") ? edit(1, { revision, content: `正式稿${revision}` }) : versions());
      ui.panel.sync(); await ui.flush();
      return ui;
    }
    const a = await openRevision("A"); await a.input("edit-chapter-content", "A 未采用的正文"); a.flushBackups();
    const b = await openRevision("B"); await b.input("edit-core-event", "B 未采用的规划"); b.flushBackups();
    const c = await openRevision("C");
    await c.click(`${action}-local-chapter-draft`);
    assert.equal(c.$("chapter-draft-recovery").classList.contains("hidden"), false);
    const reopened = await openRevision("C");
    assert.equal(reopened.$("edit-core-event").value, action === "restore" ? "B 未采用的规划" : "原始事件");
    await reopened.click("restore-local-chapter-draft");
    assert.equal(reopened.$("edit-chapter-content").value, "A 未采用的正文");
    assert.equal(reopened.$("chapter-draft-recovery").classList.contains("hidden"), true);
  }
});

test("adopting another version or receiving a save conflict preserves live drafts for recovery without restarting", async () => {
  for (const change of ["adoption", "conflict"]) {
    let record = null, revision = "A", savedWith = null;
    const desktop = { getChapterDraft: async () => record, setChapterDraft: (_dir, _ch, value) => { record = value; } };
    const ui = harness({ desktop });
    ui.respond(async (url, options) => {
      if (url.endsWith("/apply")) { revision = "B"; return {}; }
      if (url.includes("/versions")) return versions(1, { currentContentHash: revision });
      if (options?.method) {
        if (options.body.expectedRevision !== revision) throw Object.assign(new Error("正式稿已变化"), { status: 409 });
        savedWith = options.body.expectedRevision;
        return edit(1, { revision: "C", content: options.body.content });
      }
      return edit(1, { revision, content: `正式稿${revision}` });
    });
    ui.panel.sync(); await ui.flush();
    await ui.input("edit-chapter-content", "A 的修改"); await ui.input("edit-core-event", "A 的规划");
    if (change === "adoption") {
      ui.panel.selectVersion("candidate"); await ui.panel.applyVersion();
      ui.panel.onResult({ action: "apply-chapter-version", directory: "/books/one" });
      await ui.flush();
    } else {
      revision = "B";
      await ui.panel.saveEdits(false);
    }
    assert.equal(ui.$("edit-chapter-content").value, "正式稿B");
    assert.equal(ui.$("chapter-draft-recovery").classList.contains("hidden"), false);
    await ui.click("restore-local-chapter-draft");
    assert.equal(ui.$("edit-core-event").value, "A 的规划");
    assert.equal(ui.$("edit-chapter-content").value, "A 的修改");
    await ui.panel.saveEdits(false);
    assert.equal(savedWith, "B");
  }
});

test("old phone draft keeps the current thread markers and a manual change submits one name per line", async () => {
  const androidStorage = new Map(), first = harness({ androidStorage });
  first.panel.sync(); await first.flush(); await first.input("edit-chapter-content", "原手机草稿"); first.flushBackups();
  const [key, encoded] = [...androidStorage.entries()][0], legacy = JSON.parse(encoded);
  delete legacy.value.setups; delete legacy.value.payoffs; androidStorage.set(key, JSON.stringify(legacy));
  const h = harness({ androidStorage });
  h.respond(async url => url.includes("/edit") ? edit(1, { setups: ["旧车票"] }) : versions());
  h.panel.sync(); await h.flush();
  assert.equal(h.$("edit-chapter-setups").value, "旧车票");
  assert.equal(h.$("save-chapter-plan").disabled, true);
  await h.input("edit-chapter-payoffs", "  风铃  \n\n灯号");
  await h.panel.saveEdits(true);
  const saved = h.calls.find(call => call.options?.body?.savePlan).options.body;
  assert.deepEqual([...saved.payoffs], ["风铃", "灯号"]); assert.deepEqual([...saved.setups], ["旧车票"]);
});

test("changed backend revision keeps Android recovery explicit and survives editing the newer manuscript", async () => {
  const androidStorage = new Map();
  const first = harness({ androidStorage }); first.panel.sync(); await first.flush();
  await first.input("edit-chapter-content", "旧版本基础上的手机草稿"); first.flushBackups();
  const changed = harness({ androidStorage });
  changed.respond(async (url) => url.includes("/edit") ? edit(1, { revision: "server-updated", content: "已更新的正式版" }) : versions());
  changed.panel.sync(); await changed.flush();
  assert.equal(changed.$("edit-chapter-content").value, "已更新的正式版");
  assert.equal(changed.$("chapter-draft-recovery").className.includes("hidden"), false);
  assert.equal(changed.$("save-chapter-content").disabled, true);
  await changed.input("edit-chapter-content", "基于新正式版的修改"); changed.flushBackups();
  const reopened = harness({ androidStorage });
  reopened.respond(async (url) => url.includes("/edit") ? edit(1, { revision: "server-updated", content: "已更新的正式版" }) : versions());
  reopened.panel.sync(); await reopened.flush();
  assert.equal(reopened.$("edit-chapter-content").value, "基于新正式版的修改");
  assert.equal(reopened.$("chapter-draft-recovery").className.includes("hidden"), false);
  await reopened.click("restore-local-chapter-draft");
  assert.equal(reopened.$("edit-chapter-content").value, "旧版本基础上的手机草稿");
  assert.equal(reopened.$("chapter-draft-recovery").className.includes("hidden"), true);
  assert.equal(reopened.calls.some((call) => call.options?.method), false);
  assert.match(reopened.$("chapter-editor-status").textContent, /正式内容尚未改变/);
});

test("Android partial saves retain remaining draft fields with the new revision and clear fully saved backups", async () => {
  const androidStorage = new Map();
  const h = harness({ androidStorage }); h.panel.sync(); await h.flush();
  await h.input("edit-core-event", "更新规划");
  await h.input("edit-chapter-content", "未保存正文"); h.flushBackups();
  h.respond(async (url, options) => options?.method ? edit(1, { revision: "after-plan", coreEvent: "更新规划" }) : versions());
  await h.panel.saveEdits(true);
  const saved = JSON.parse([...androidStorage.values()][0]);
  assert.equal(saved.revision, "after-plan");
  assert.equal(saved.value.content, "未保存正文");
  h.respond(async (url, options) => options?.method ? edit(1, { revision: "after-body", coreEvent: "更新规划", content: "未保存正文" }) : versions());
  await h.panel.saveEdits(false);
  assert.equal(androidStorage.size, 0);
});

test("one Android backup failure remains visible when another chapter succeeds and can be retried", async () => {
  const androidStorage = new Map();
  const h = harness({ androidStorage }); h.panel.sync(); await h.flush();
  await h.input("edit-chapter-content", "第一章未保存内容");
  h.context({ chapter: 2 });
  h.respond(async (url) => url.includes("/edit") ? edit(2) : versions(2));
  h.panel.sync(); await h.flush();
  await h.input("edit-chapter-content", "第二章未保存内容");
  androidStorage.set = function (key, value) { if (key.endsWith("%0A1")) throw new Error("storage full"); return Map.prototype.set.call(this, key, value); };
  h.flushBackups();
  assert.equal(androidStorage.size, 1);
  assert.match(h.$("chapter-editor-status").textContent, /备份未成功/);
  androidStorage.set = Map.prototype.set;
  h.flushBackups();
  assert.equal(androidStorage.size, 2);
});

test("batch rewrite sends explicit selection and instruction, preserving original versions by default", async () => {
  const h = harness();
  h.panel.sync(); await h.flush();
  await h.choose(completed(2), true);
  await h.choose(completed(1), true);
  await h.input("chapter-feedback", "让两章结尾衔接更自然");
  await h.panel.rewrite();
  assert.deepEqual(JSON.parse(JSON.stringify(h.calls.find((call) => call.url === "/api/chapter-rewrites").options.body)), {
    directory: "/books/one", chapters: [1, 2], instruction: "让两章结尾衔接更自然", autoApply: false,
  });
  assert.match(h.$("chapter-feedback-status").textContent, /候选版本.*原稿保持/);
  assert.match(h.$("rewrite-selected-count").textContent, /2 章/);
});

test("single chapter fallback and automatic adoption are explicit, and empty instructions never submit", async () => {
  const h = harness(); h.panel.sync(); await h.flush();
  await h.panel.rewrite();
  assert.equal(h.calls.some((call) => call.options?.method), false);
  await h.input("chapter-feedback", "收紧第一章开头");
  h.$("rewrite-auto-apply").checked = true;
  await h.panel.rewrite();
  const payload = h.calls.find((call) => call.url === "/api/chapter-rewrites").options.body;
  assert.deepEqual(Array.from(payload.chapters), [1]);
  assert.equal(payload.autoApply, true);
});

test("viewing a candidate is read-only and adoption includes the current content hash", async () => {
  const h = harness(); h.panel.sync(); await h.flush();
  assert.match(h.$("reader-content").textContent, /原稿正文/);
  h.panel.selectVersion("candidate");
  assert.match(h.$("reader-content").textContent, /新稿正文/);
  assert.match(h.$("reader-meta").textContent, /候选版，尚未覆盖/);
  assert.equal(h.calls.some((call) => call.options?.method), false);
  assert.equal(h.$("apply-chapter-version").disabled, false);
  await h.panel.applyVersion();
  const call = h.calls.find((request) => request.url.endsWith("/candidate/apply"));
  assert.equal(call.options.body.expectedContentHash, "hash-1");
  assert.equal(call.options.body.directory, "/books/one");
});

test("the current manuscript displays its saved chapter name while historical candidate titles stay intact", async () => {
  const h = harness(); h.panel.sync(); await h.flush();
  await h.input("edit-chapter-title", "尚未保存的标题");
  h.panel.renderReading();
  assert.equal(h.$("reader-title").textContent, "章节1");
  h.chapters([{ ...completed(1), title: "雨夜来信" }, completed(2)]);
  h.panel.sync(); await h.flush();
  h.panel.renderReading();
  assert.equal(h.$("reader-title").textContent, "雨夜来信");
  h.panel.selectVersion("candidate");
  assert.equal(h.$("reader-title").textContent, "新稿");
});

test("manual plan save uses the loaded revision and retains an unsaved body draft", async () => {
  const h = harness(); h.panel.sync(); await h.flush();
  await h.input("edit-core-event", "手动调整的核心事件");
  await h.input("edit-volume-title", "归途");
  await h.input("edit-chapter-content", "尚未保存的正文草稿");
  h.respond(async (url, options) => options?.method ? edit(1, { revision: "revision-new", coreEvent: "手动调整的核心事件", volumeTitle: "归途" }) : versions());
  await h.panel.saveEdits(true);
  const payload = h.calls.find((call) => call.options?.method === "POST").options.body;
  assert.equal(payload.expectedRevision, "revision-1");
  assert.equal(payload.savePlan, true); assert.equal(payload.saveContent, false);
  assert.equal(payload.coreEvent, "手动调整的核心事件");
  assert.equal(h.$("edit-chapter-content").value, "尚未保存的正文草稿");
  assert.equal(h.$("save-chapter-content").disabled, false);
  assert.match(h.$("chapter-editor-status").textContent, /重新审查并确认/);
});

test("failed manual saves retain drafts and do not show success", async () => {
  const h = harness(); h.panel.sync(); await h.flush();
  await h.input("edit-chapter-content", "手工修改正文");
  h.respond(async () => { throw new Error("章节已被其他操作修改"); });
  await h.panel.saveEdits(false);
  assert.equal(h.$("edit-chapter-content").value, "手工修改正文");
  assert.match(h.$("chapter-editor-status").textContent, /保存失败.*未保存修改已保留/);
  assert.equal(h.$("save-chapter-content").disabled, false);
  assert.equal(h.notices.length, 0);
});

test("late chapter reads cannot replace another chapter and dirty drafts survive project switches", async () => {
  const h = harness(); let resolveOld;
  h.respond(async (url) => url.includes("/edit") ? new Promise((resolve) => { resolveOld = resolve; }) : versions());
  h.panel.sync(); await h.flush();
  h.context({ chapter: 2 });
  h.respond(async (url) => url.includes("/edit") ? edit(2) : versions(2));
  h.panel.sync(); await h.flush();
  resolveOld(edit(1)); await h.flush();
  assert.equal(h.$("edit-chapter-title").value, "章节2");
  await h.input("edit-core-event", "保留第二章修改");
  h.context({ directory: "/books/two", chapter: 1, epoch: 1 });
  h.respond(async (url) => url.includes("/edit") ? edit(1, { directory: "/books/two", coreEvent: "另一个项目的规划" }) : versions(1, { directory: "/books/two" }));
  h.panel.sync(); await h.flush();
  assert.equal(h.$("edit-core-event").value, "另一个项目的规划");
  h.context({ directory: "/books/one", chapter: 2, epoch: 2 });
  h.respond(async (url) => url.includes("/edit") ? edit(2) : versions(2));
  h.panel.sync(); await h.flush();
  assert.equal(h.$("edit-core-event").value, "保留第二章修改");
  assert.equal(h.$("save-chapter-plan").disabled, false);
});

test("polling does not overwrite unsaved edits and a stale save cannot mutate the new project's form", async () => {
  const h = harness(); h.panel.sync(); await h.flush();
  await h.input("edit-chapter-title", "未保存标题");
  h.panel.sync(); await h.flush();
  assert.equal(h.$("edit-chapter-title").value, "未保存标题");
  let resolveSave;
  h.respond(async (_url, options) => options?.method ? new Promise((resolve) => { resolveSave = resolve; }) : {});
  const pending = h.panel.saveEdits(true);
  h.context({ directory: "/books/two", chapter: 1, epoch: 1 });
  h.respond(async (url) => url.includes("/edit") ? edit(1, { directory: "/books/two", title: "项目二标题" }) : versions(1, { directory: "/books/two" }));
  h.panel.sync(); await h.flush();
  resolveSave(edit(1, { title: "已保存旧项目标题" })); await pending;
  assert.equal(h.$("edit-chapter-title").value, "项目二标题");
  assert.equal(h.notices.length, 0);
});

test("unwritten plans remain editable while body saves are disabled; adopted bodies expose the sync action", async () => {
  const h = harness();
  h.respond(async (url) => url.includes("/edit") ? edit(1, { hasContent: false, content: "" }) : versions(1, { versions: [], syncRequired: true }));
  h.panel.sync(); await h.flush();
  assert.equal(h.$("edit-core-event").disabled, false);
  assert.equal(h.$("edit-chapter-content").disabled, true);
  assert.equal(h.$("save-chapter-content").disabled, true);
  assert.equal(h.$("chapter-sync-required").className.includes("hidden"), false);
  await h.click("sync-chapter-revisions");
  assert.deepEqual(h.notices, ["sync"]);
});

test("a selected planned chapter becomes body-editable as generation completes without switching chapters", async () => {
  const h = harness();
  h.chapters([{ number: 1, source: "planned", title: "未完成章" }]);
  h.respond(async (url) => url.includes("/edit") ? edit(1, { hasContent: false, content: "" }) : versions(1, { versions: [] }));
  h.panel.sync(); await h.flush();
  assert.equal(h.$("edit-chapter-content").disabled, true);
  h.context({ busy: true }); h.busy(true); h.panel.sync(); await h.flush();
  const readsBefore = h.calls.length;
  h.chapters([{ ...completed(1), title: "已完成章", words: 500 }]);
  h.respond(async (url) => url.includes("/edit") ? edit(1, { content: "刚生成完成的正文", revision: "generated" }) : versions());
  h.context({ busy: false }); h.busy(false); h.panel.sync(); await h.flush();
  assert.equal(h.$("edit-chapter-content").disabled, false);
  assert.equal(h.$("edit-chapter-content").value, "刚生成完成的正文");
  assert.equal(h.calls.length > readsBefore, true);
});

test("clean editor revisions refresh after metadata changes and retry a read rejected during job completion", async () => {
  const h = harness(); h.panel.sync(); await h.flush();
  let fail = true;
  h.respond(async (url) => {
    if (!url.includes("/edit")) return versions();
    if (fail) throw new Error("本项目操作尚未结束");
    return edit(1, { title: "外部保存的新标题", revision: "external-new" });
  });
  h.context({ fingerprint: "new-plan" }); h.panel.sync(); await h.flush();
  assert.match(h.$("chapter-editor-status").textContent, /读取失败/);
  fail = false; h.panel.sync(); await h.flush();
  assert.equal(h.$("edit-chapter-title").value, "外部保存的新标题");
  await h.input("edit-core-event", "基于新规划修改");
  h.respond(async (_url, options) => options?.method ? edit(1, { title: "外部保存的新标题", revision: "saved", coreEvent: "基于新规划修改" }) : versions());
  await h.panel.saveEdits(true);
  assert.equal(h.calls.find((call) => call.options?.method === "POST").options.body.expectedRevision, "external-new");
});

test("the project sync warning survives selecting another chapter and clears after a successful sync", async () => {
  const h = harness(); h.panel.sync(); await h.flush();
  h.panel.onResult({ action: "apply-chapter-version", directory: "/books/one", syncRequired: true }); await h.flush();
  assert.equal(h.$("chapter-sync-required").className.includes("hidden"), false);
  h.context({ chapter: 2 });
  h.respond(async (url) => url.includes("/edit") ? edit(2) : versions(2));
  h.panel.sync(); await h.flush();
  assert.equal(h.$("chapter-sync-required").className.includes("hidden"), false);
  h.panel.onResult({ action: "sync", directory: "/books/one", ok: true }); await h.flush();
  assert.equal(h.$("chapter-sync-required").className.includes("hidden"), true);
});

test("a save finishing after chapter navigation advances the cached revision while preserving other draft edits", async () => {
  const h = harness(); h.panel.sync(); await h.flush();
  await h.input("edit-chapter-title", "保存后的标题");
  await h.input("edit-chapter-content", "尚未保存的正文");
  let finishSave;
  h.respond(async (_url, options) => options?.method ? new Promise((resolve) => { finishSave = resolve; }) : {});
  const pending = h.panel.saveEdits(true);
  h.context({ chapter: 2 });
  h.respond(async (url) => url.includes("/edit") ? edit(2) : versions(2));
  h.panel.sync(); await h.flush();
  finishSave(edit(1, { title: "保存后的标题", revision: "revision-saved" }));
  await pending;
  assert.equal(h.$("edit-chapter-title").value, "章节2");
  h.context({ chapter: 1 });
  h.respond(async (url) => url.includes("/edit") ? edit(1, { title: "保存后的标题", revision: "revision-saved" }) : versions(1));
  h.panel.sync(); await h.flush();
  assert.equal(h.$("save-chapter-plan").disabled, true);
  assert.equal(h.$("edit-chapter-content").value, "尚未保存的正文");
  assert.equal(h.$("save-chapter-content").disabled, false);
  h.respond(async (_url, options) => options?.method ? edit(1, { title: "保存后的标题", revision: "revision-body", content: "尚未保存的正文" }) : versions(1));
  await h.panel.saveEdits(false);
  const saves = h.calls.filter((call) => call.options?.method === "POST");
  assert.equal(saves[1].options.body.expectedRevision, "revision-saved");
});

test("read and edit modes preserve drafts, and command shortcuts do not scroll the manuscript", async () => {
  const h = harness(); h.panel.sync(); await h.flush();
  await h.click("chapter-edit-tab");
  assert.equal(h.$("chapter-editor").className.includes("hidden"), false);
  assert.equal(h.$("chapter-reader").className.includes("hidden"), true);
  assert.equal(h.$("chapter-edit-tab").attributes["aria-pressed"], "true");
  await h.input("edit-chapter-content", "这段修改尚未保存");
  h.$("edit-chapter-content").scrollTop = 123;
  await h.click("chapter-read-tab");
  assert.equal(h.$("chapter-reader").className.includes("hidden"), false);
  h.$("chapter-reader-scroll").scrollTop = 456;
  await h.click("chapter-jump-feedback");
  assert.equal(h.$("chapter-feedback").focused, true);
  assert.equal(h.$("chapter-actions").scrollTop, 0);
  assert.equal(h.$("chapter-actions").scrollOptions.block, "start");
  assert.equal(h.$("chapter-reader-scroll").scrollTop, 456);
  await h.click("chapter-edit-tab");
  assert.equal(h.$("edit-chapter-content").value, "这段修改尚未保存");
  assert.equal(h.$("edit-chapter-content").scrollTop, 123);
  assert.equal(h.calls.some(call => call.options?.method), false);
  h.panel.selectVersion("candidate");
  assert.equal(h.$("chapter-reader-scroll").scrollTop, 0);
  assert.equal(h.$("chapter-reader").className.includes("hidden"), false);
  assert.equal(h.$("edit-chapter-content").value, "这段修改尚未保存");
  h.$("chapter-reader-scroll").scrollTop = 234;
  h.panel.selectVersion("candidate");
  assert.equal(h.$("chapter-reader-scroll").scrollTop, 234);
});

test("switching chapter resets only reading and editor scroll while preserving independent control regions", async () => {
  const h = harness(); h.panel.sync(); await h.flush();
  for (const id of ["chapter-reader-scroll", "chapter-editor-fields", "edit-chapter-content", "chapter-workspace", "chapter-list", "chapter-actions"]) h.$(id).scrollTop = 432;
  h.context({ chapter: 2 });
  h.respond(async url => url.includes("/edit") ? edit(2) : versions(2));
  h.panel.sync(); await h.flush();
  for (const id of ["chapter-reader-scroll", "chapter-editor-fields", "edit-chapter-content"]) assert.equal(h.$(id).scrollTop, 0, id);
  for (const id of ["chapter-workspace", "chapter-list", "chapter-actions"]) assert.equal(h.$(id).scrollTop, 432, id);
});

test("a manual empty chapter is writable without planning approval and saving does not request AI synchronization", async () => {
  const h = harness();
  h.context({ manual: true, approved: false, chapter: 3 });
  h.chapters([{ number: 3, source: "planned", hasContent: false, title: "手写新章" }]);
  let body = "";
  h.respond(async (url, options) => {
    if (options?.method) {
      body = options.body.content;
      h.chapters([{ ...completed(3), title: "手写新章" }]);
    }
    return url.includes("/versions")
      ? versions(3, { currentContentHash: body ? "manual-first" : "manual-empty", versions: body ? [{ id: "manual-first", number: 1, content: body, active: true }] : [] })
      : edit(3, { manual: true, title: "手写新章", content: body, hasContent: Boolean(body), revision: body ? "saved-first" : "empty-first", syncRequired: false });
  });
  h.panel.sync(); await h.flush();
  assert.equal(h.$("edit-chapter-title").value, "手写新章");
  assert.equal(h.$("edit-chapter-content").disabled, false);
  assert.equal(h.$("save-chapter-content").disabled, true);
  assert.equal(h.$("send-chapter-feedback").disabled, true);
  assert.equal(h.$("chapter-sync-required").className.includes("hidden"), true);
  await h.input("edit-chapter-content", "无需模型即可写下第一段正文。");
  assert.equal(h.$("save-chapter-content").disabled, false);
  await h.panel.saveEdits(false);
  const saved = h.calls.find(call => call.options?.method === "POST");
  assert.equal(saved.url, "/api/chapters/3/edit");
  assert.equal(saved.options.body.expectedRevision, "empty-first");
  assert.equal(saved.options.body.saveContent, true);
  assert.equal(body, "无需模型即可写下第一段正文。");
  assert.equal(h.$("chapter-sync-required").className.includes("hidden"), true);
  assert.equal(h.$("sync-chapter-revisions").disabled, true);
  assert.doesNotMatch(h.$("chapter-editor-status").textContent, /同步修订|重新审查/);
  assert.equal(h.$("save-chapter-content").disabled, true);
});

test("manual chapters retain restorable versions after clearing and completion events bypass version throttling", async () => {
  const h = harness();
  h.context({ manual: true, approved: false });
  let body = "需要恢复的手写原文", revision = "manual-original";
  const versionView = () => versions(1, { currentContentHash: body ? "original-hash" : "empty-hash", versions: [
    { id: "original", number: 1, title: "手写章", content: "需要恢复的手写原文", active: Boolean(body) },
  ] });
  h.respond(async (url, options) => {
    if (url.endsWith("/original/apply")) return { ok: true };
    if (options?.method) {
      body = options.body.content;
      revision = "manual-empty";
      h.chapters([{ number: 1, source: "planned", hasContent: false, title: "手写章" }]);
    }
    return url.includes("/versions") ? versionView() : edit(1, { manual: true, title: "手写章", content: body, revision, hasContent: Boolean(body), syncRequired: false });
  });
  h.panel.sync(); await h.flush();
  await h.input("edit-chapter-content", "");
  await h.panel.saveEdits(false);
  assert.equal(h.$("edit-chapter-content").value, "");
  assert.equal(h.$("edit-chapter-content").disabled, false);
  assert.equal(h.$("chapter-version-list").children.some(node => /版本 1/.test(node.textContent)), true, "clearing must retain history in the version picker");
  h.panel.selectVersion("original");
  assert.equal(h.$("apply-chapter-version").disabled, false);
  await h.panel.applyVersion();
  const apply = h.calls.find(call => call.url.endsWith("/original/apply"));
  assert.equal(apply.options.body.expectedContentHash, "empty-hash");
  assert.doesNotMatch(h.$("chapter-version-status").textContent, /需同步修订/);
  const versionReads = h.calls.filter(call => call.url.includes("/versions?")).length;
  body = "需要恢复的手写原文";
  revision = "manual-restored";
  h.chapters([{ ...completed(1), title: "手写章" }]);
  h.panel.onResult({ action: "apply-chapter-version", directory: "/books/one", ok: true, syncRequired: false });
  await h.flush();
  assert.equal(h.calls.filter(call => call.url.includes("/versions?")).length > versionReads, true, "a completion event must immediately read the new active version");
  assert.equal(h.$("edit-chapter-content").value, body);
  assert.equal(h.$("reader-content").textContent, body);
  assert.equal(h.$("apply-chapter-version").disabled, true);
  assert.equal(h.$("chapter-sync-required").className.includes("hidden"), true);
  assert.equal(h.$("sync-chapter-revisions").disabled, true);
});

test("bulk rewrite selection only adds matching completed chapters and names hidden selections", async () => {
  const h = harness();
  const chapters = Array.from({ length: 108 }, (_, i) => completed(i + 1));
  h.chapters(chapters);
  h.panel.sync(); await h.flush();
  h.visible([chapters[5], chapters[13], { number: 120, source: "planned" }]);
  await h.click("select-rewrite-chapters");
  assert.match(h.$("rewrite-selected-count").textContent, /2 章：6、14$/);
  assert.equal(h.$("select-rewrite-chapters").disabled, true);
  h.visible([chapters[5]]);
  h.panel.syncDisabled();
  assert.match(h.$("rewrite-selected-count").textContent, /含筛选外 1 章/);
  h.visible(chapters);
  await h.click("select-rewrite-chapters");
  assert.match(h.$("rewrite-selected-count").textContent, /已勾选 100 章/);
  await h.click("clear-rewrite-chapters");
  assert.equal(h.$("clear-rewrite-chapters").disabled, true);
});

test("comparing a candidate navigates separate changes without saving or replacing an editor draft", async () => {
  const h = harness();
  const history = versions();
  history.versions[0].content = "共同开头\n\n旧钥匙\r\n保留的场景\n旧结尾";
  history.versions[1].content = "共同开头\n新暗号\n保留的场景";
  h.respond(async url => url.includes("/versions") ? history : edit());
  h.panel.sync(); await h.flush();
  assert.equal(h.$("compare-chapter-version").disabled, true);
  await h.input("edit-chapter-content", "未提交的私稿");
  h.panel.selectVersion("candidate");
  assert.equal(h.$("compare-chapter-version").disabled, false);
  await h.click("compare-chapter-version");
  assert.equal(h.$("chapter-compare-dialog").open, true);
  assert.match(h.$("chapter-compare-position").textContent, /1 \/ 2 处 · 修改/);
  assert.equal(h.$("chapter-compare-before").textContent, "旧钥匙");
  assert.equal(h.$("chapter-compare-after").textContent, "新暗号");
  await h.click("next-chapter-change");
  assert.match(h.$("chapter-compare-position").textContent, /2 \/ 2 处 · 删除/);
  assert.match(h.$("chapter-compare-before-label").textContent, /第 4 段/);
  assert.equal(h.$("chapter-compare-before").textContent, "旧结尾");
  assert.equal(h.$("next-chapter-change").disabled, true);
  await h.panel.loadVersions({ force: true });
  assert.equal(h.$("chapter-compare-dialog").open, true);
  await h.click("previous-chapter-change");
  assert.equal(h.$("previous-chapter-change").disabled, true);
  history.currentContentHash = "changed";
  await h.panel.loadVersions({ force: true });
  assert.equal(h.$("chapter-compare-dialog").open, false);
  assert.equal(h.$("edit-chapter-content").value, "未提交的私稿");
  assert.equal(h.calls.some(call => call.options?.method), false);
});

for (const platform of ["desktop", "android"]) {
  test(`${platform} reviews exact changes, invalidates stale selections and commits only previewed IDs`, async () => {
    const h = harness(platform === "android" ? { androidStorage: new Map() } : { desktop: { getChapterDraft: () => null, setChapterDraft: () => true } });
    const source = "\ufeff旧茶。\r\n\r\n旧门😀。\r\n旧灯。", result = "\ufeff新茶。\r\n\r\n旧门😀。\r\n新灯。";
    const history = versions();
    history.versions[0].content = source;
    history.versions[1].content = result.replace("旧门", "新门");
    let saved = false, stale = false;
    const checked = body => Array.from(body.selected);
    h.respond(async (url, options) => {
      if (url.endsWith("/merge")) {
        if (options.body.action === "compare") return { revision: "examined", baseHash: "base", candidateHash: "proposed", changes: [
          { before: "旧茶。", after: "新茶。" }, { before: "旧门😀。", after: "新门😀。" }, { before: "旧灯。", after: "新灯。" },
        ] };
        assert.deepEqual(checked(options.body), [0, 2]);
        assert.equal(options.body.baseHash, "base");
        assert.equal(options.body.candidateHash, "proposed");
        if (stale) throw Object.assign(new Error("正式稿已变化"), { status: 409 });
        return { content: result, previewHash: "proof" };
      }
      if (url.includes("/versions")) return history;
      if (options?.method) {
        const body = options.body;
        assert.equal(body.expectedRevision, "examined");
        assert.equal(body.content, undefined);
        assert.deepEqual(checked(body.merge), [0, 2]);
        assert.equal(body.merge.previewHash, "proof");
        assert.equal(body.merge.versionId, "candidate");
        saved = true;
      }
      return edit(1, { content: saved ? result : source, syncRequired: saved });
    });
    h.panel.sync(); await h.flush();
    h.panel.selectVersion("candidate");
    await h.click("compare-chapter-version");
    async function choose(checked) {
      h.$("choose-chapter-change").checked = checked;
      await h.$("choose-chapter-change").listeners.get("change")();
    }
    async function selectFirstAndThird() {
      await h.click("start-chapter-merge");
      assert.equal(h.$("apply-chapter-merge").disabled, true);
      await choose(true); await h.click("next-chapter-change");
      assert.equal(h.$("choose-chapter-change").checked, false);
      assert.equal(h.$("chapter-compare-before").textContent, "旧门😀。");
      await h.click("next-chapter-change"); await choose(true);
    }
    await selectFirstAndThird();
    stale = true;
    await h.click("preview-chapter-merge");
    assert.match(h.$("chapter-merge-status").textContent, /重新读取/);
    assert.equal(h.$("chapter-merge-controls").classList.contains("hidden"), true);
    stale = false;
    await selectFirstAndThird(); await h.click("preview-chapter-merge");
    assert.equal(h.$("chapter-merge-content").textContent, result);
    assert.equal(saved, false);
    await choose(false);
    assert.equal(h.$("apply-chapter-merge").disabled, true);
    await choose(true); await h.click("preview-chapter-merge"); await h.click("apply-chapter-merge");
    assert.equal(saved, true);
    assert.equal(h.$("chapter-compare-dialog").open, false);
    assert.match(h.notices.at(-1), /同步章节事实/);
  });
}

test("comparison supports a cleared manuscript, formatting-only spacing and large separated edits", async () => {
  const h = harness(), history = versions();
  h.respond(async url => url.includes("/versions") ? history : edit());
  history.versions.shift();
  history.currentContent = "";
  const candidate = history.versions[0];
  h.panel.sync(); await h.flush();
  h.panel.selectVersion("candidate");
  await h.click("compare-chapter-version");
  assert.match(h.$("chapter-compare-position").textContent, /新增/);
  assert.equal(h.$("chapter-compare-after").textContent, candidate.content);
  await h.click("close-chapter-compare");
  history.currentContent = "空行之间\n\n仍然相同";
  candidate.content = "空行之间\r\n仍然相同\n";
  await h.panel.loadVersions({ force: true });
  await h.click("compare-chapter-version");
  assert.match(h.$("chapter-compare-position").textContent, /非空段落一致/);
  await h.click("close-chapter-compare");
  history.currentContent = ["相同开头", ...Array(1200).fill("旧场景"), "相同结尾"].join("\n");
  candidate.content = ["相同开头", ...Array(1200).fill("新场景"), "相同结尾"].join("\n");
  await h.panel.loadVersions({ force: true });
  await h.click("compare-chapter-version");
  assert.match(h.$("chapter-compare-position").textContent, /合并展示/);
  assert.match(h.$("chapter-compare-before-label").textContent, /第 2–1201 段/);
  assert.equal(h.$("chapter-compare-before").textContent.includes("相同开头"), false);
  h.context({ chapter: 2 });
  h.panel.sync();
  assert.equal(h.$("chapter-compare-dialog").open, false);
});

test("selection comparison shows the precise replacement on its original raw manuscript", async () => {
  const h = harness(), history = versions();
  const prefix = "\ufeff首😀\r\n他说：", selected = "原🙂\r旧语", suffix = "。\n尾句";
  const original = prefix + selected + suffix, replacement = "新句\n  ";
  const baseHash = "1".repeat(64);
  const range = { chapter: 1, baseHash, start: prefix.replace("\r\n", "\n").length };
  range.end = range.start + selected.length;
  history.versions[0].content = original;
  Object.assign(history.versions[1], { kind: "selection", selection: range, content: prefix + replacement + suffix });
  h.respond(async url => url.includes("/versions") ? history : edit(1, { content: original, selectionBaseHash: baseHash }));
  h.panel.sync(); await h.flush();
  h.panel.selectVersion("candidate");
  await h.click("compare-chapter-version");
  assert.match(h.$("chapter-compare-position").textContent, /局部改写.*选区外正文逐字一致/);
  assert.equal(h.$("chapter-compare-before").textContent, selected);
  assert.equal(h.$("chapter-compare-after").textContent, replacement);
  assert.equal(h.$("previous-chapter-change").disabled, true);
  assert.equal(h.$("next-chapter-change").disabled, true);

  for (const mutate of [
    candidate => { candidate.selection = { ...range, baseHash: "2".repeat(64) }; },
    candidate => { candidate.content = candidate.content.replace("\r\n", "\n"); },
    candidate => { candidate.selection = { ...range, start: range.start + 2 }; }, // splits 🙂.
  ]) {
    await h.click("close-chapter-compare");
    const candidate = history.versions[1];
    Object.assign(candidate, { selection: range, content: prefix + replacement + suffix });
    mutate(candidate);
    await h.panel.loadVersions({ force: true });
    await h.click("compare-chapter-version");
    assert.match(h.$("chapter-compare-position").textContent, /按段落对照/);
    assert.equal(h.$("chapter-compare-panels").className.includes("selection-comparison"), false);
  }
});
