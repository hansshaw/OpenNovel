"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const script = fs.readFileSync(path.join(__dirname, "../../internal/entry/desktopui/static/android.js"), "utf8");

function load(native, document = { documentElement: { classList: { add() {} } } }, fetch) {
  const window = native ? { ainovelAndroid: native } : {};
  vm.runInNewContext(script, { window, document, Uint8Array, URLSearchParams, fetch, setTimeout, btoa: s => Buffer.from(s, "binary").toString("base64") });
  return window;
}

test("Android saves a project stream through the document picker in bounded chunks", async () => {
  const data = Buffer.alloc(160000, 198), chunks = [];
  const android = load({
    beginProjectExport() { return ""; },
    appendExport(id, encoded) { const part = Buffer.from(encoded, "base64"); assert.ok(part.length <= 48 * 1024); chunks.push(part); return ""; },
    finishExport(id, filename, format) {
      assert.equal(filename, "OpenNovel.ainovel"); assert.equal(format, "ainovel");
      queueMicrotask(() => android.ainovelAndroidExportComplete(id, true, null)); return "";
    },
    cancelExport() { assert.fail("valid export cancelled"); },
  }, undefined, async url => {
    assert.equal(new URL(url, "http://localhost").searchParams.get("directory"), "/books/a & b");
    return new Response(data);
  });
  const result = await android.ainovelDesktop.saveProjectBundle({ directory: "/books/a & b", filename: "OpenNovel.ainovel" });
  assert.equal(result.saved, true);
  assert.deepEqual(Buffer.concat(chunks), data);
});

test("Android adapter leaves the desktop bridge untouched", () => {
  assert.equal(load().ainovelDesktop, undefined);
});

test("Android background settings require an explicit tap after the DOM is ready", () => {
  let ready, tap, opened = 0;
  const panel = { hidden: true };
  const button = { addEventListener: (event, callback) => { assert.equal(event, "click"); tap = callback; } };
  const document = {
    documentElement: { classList: { add() {} } }, readyState: "loading",
    addEventListener(event, callback, options) {
      assert.equal(event, "DOMContentLoaded"); assert.equal(options.once, true); ready = callback;
    },
    getElementById: id => id === "android-background-settings" ? panel : button,
  };
  load({ openBackgroundSettings() { opened++; } }, document);
  assert.equal(panel.hidden, true);
  assert.equal(opened, 0);
  ready();
  assert.equal(panel.hidden, false);
  assert.equal(opened, 0);
  tap();
  assert.equal(opened, 1);
});

test("Android drafts survive a new WebView origin and report storage errors", () => {
  const saved = new Map();
  const native = {
    storageGet: key => saved.get(key) ?? null,
    storageSet: (key, value) => { saved.set(key, value); return ""; },
    storageKeys: () => JSON.stringify([...saved.keys()]),
    storageRemove: key => saved.delete(key), storageClear: () => saved.clear(),
  };
  load(native).localStorage.setItem("draft", "第二章：雨夜");
  const restarted = load(native);
  assert.equal(restarted.localStorage.getItem("draft"), "第二章：雨夜");
  assert.equal(restarted.localStorage.length, 1);
  assert.equal(restarted.localStorage.key(0), "draft");
  assert.equal(restarted.localStorage.key(1), null);
  native.storageSet = () => "存储空间不足";
  assert.throws(() => restarted.localStorage.setItem("draft", "新稿"), /存储空间不足/);
  restarted.localStorage.removeItem("draft");
  assert.equal(restarted.localStorage.getItem("draft"), null);
});

test("Android export chunks preserve binary bytes and waits for system save result", async () => {
  const chunks = [];
  let current, window;
  const native = {
    beginExport: id => { current = id; return ""; },
    appendExport: (id, base64) => { assert.equal(id, current); assert.ok(base64.length <= 65536); chunks.push(Buffer.from(base64, "base64")); return ""; },
    finishExport: (id, filename, format) => {
      assert.equal(filename, "长篇.epub"); assert.equal(format, "epub");
      setTimeout(() => window.ainovelAndroidExportComplete(id, true, null), 0);
      return "";
    }, cancelExport: () => assert.fail("unexpected cancel"),
  };
  window = load(native);
  const source = Uint8Array.from({ length: 175123 }, (_, i) => i % 256);
  const result = await window.ainovelDesktop.saveExport({ filename: "长篇.epub", format: "EPUB", data: source });
  assert.equal(result.saved, true);
  assert.equal(chunks.length, 4);
  assert.deepEqual(Buffer.concat(chunks), Buffer.from(source));
});

test("Android export cancels native temporary data when transfer fails", async () => {
  let canceled;
  const native = { beginExport: () => "", appendExport: () => "存储空间不足", cancelExport: id => { canceled = id; } };
  await assert.rejects(load(native).ainovelDesktop.saveExport({ filename: "a.txt", format: "txt", data: new Uint8Array([1]) }), /存储空间不足/);
  assert.match(canceled, /^export-/);
});

test("Android WAV downloads reach the native save flow with the original audio bytes", async () => {
  const chunks = [];
  let window, finish, ready;
  const reachedPicker = new Promise(resolve => { ready = resolve; });
  const native = {
    beginExport: () => "",
    appendExport: (_id, base64) => { chunks.push(Buffer.from(base64, "base64")); return ""; },
    finishExport: (id, filename, format) => {
      assert.equal(filename, "chapter-2.wav"); assert.equal(format, "wav");
      finish = () => window.ainovelAndroidExportComplete(id, true, null);
      ready();
      return "";
    }, cancelExport: () => assert.fail("unexpected cancel"),
  };
  window = load(native);
  const source = new Uint8Array([82, 73, 70, 70, 40, 0, 0, 0, 87, 65, 86, 69, 0, 128, 255, 127]);
  const pending = window.ainovelDesktop.saveExport({ filename: "chapter-2.wav", format: "WAV", data: source });
  await reachedPicker;
  assert.deepEqual(Buffer.concat(chunks), Buffer.from(source));
  finish();
  assert.equal((await pending).saved, true);
});

test("Android system picker cancellation resolves without claiming a saved file", async () => {
  let window;
  window = load({ beginExport: () => "", appendExport: () => "", cancelExport() {}, finishExport: id => {
    setTimeout(() => window.ainovelAndroidExportComplete(id, false, null), 0); return "";
  } });
  const result = await window.ainovelDesktop.saveExport({ filename: "a.txt", format: "txt", data: new Uint8Array() });
  assert.equal(result.saved, false);
});
