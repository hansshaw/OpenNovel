"use strict";

const assert = require("node:assert/strict");
const path = require("node:path");
const test = require("node:test");
const { registerChapterDraftIPC, protectChapterDraftsOnClose } = require("../chapter-drafts");

test("chapter draft IPC can access only a chapter record from the trusted main frame", () => {
  const handlers = new Map(), records = new Map();
  const baseURL = "http://127.0.0.1:4221", mainFrame = { url: baseURL };
  const sender = { mainFrame, isDestroyed: () => false };
  const trusted = { sender, senderFrame: mainFrame }, otherFrame = { sender, senderFrame: { url: baseURL } };
  const directory = path.resolve("example-book");
  const register = (name, handler) => handlers.set(name, handler);
  registerChapterDraftIPC({
    ipcMain: { handle: register, on: register }, getWindow: () => ({ webContents: sender }), getBaseURL: () => baseURL,
    database: {
      getChapterDraft: (dir, chapter) => records.get(dir)?.get(chapter) ?? null,
      setChapterDraft: (dir, chapter, value) => {
        if (!records.has(dir)) records.set(dir, new Map());
        if (value === null) records.get(dir).delete(chapter);
        else records.get(dir).set(chapter, value);
      },
    },
  });
  const read = handlers.get("desktop:get-chapter-draft"), write = handlers.get("desktop:set-chapter-draft");
  write(trusted, directory, 4, "example");
  assert.equal(trusted.returnValue, true);
  assert.equal(read(trusted, directory, 4), "example");
  assert.throws(() => read(otherFrame, directory, 4), /不可信/);
  write(otherFrame, directory, 4, null);
  assert.match(otherFrame.returnValue, /不可信/);
  for (const [target, chapter, record] of [["relative", 1, "x"], [directory, 0, "x"], [directory, 4, {}]]) {
    write(trusted, target, chapter, record);
    assert.equal(typeof trusted.returnValue, "string");
  }
  assert.equal(read(trusted, directory, 4), "example");
  write(trusted, directory, 4, null);
  assert.equal(read(trusted, directory, 4), null);
});

test("native close keeps unsaved drafts unless the author explicitly chooses to leave", () => {
  let closeHandler, choice = 0, allowClose = false;
  const window = { webContents: { on: (name, listener) => {
    assert.equal(name, "will-prevent-unload"); closeHandler = listener;
  } } };
  protectChapterDraftsOnClose(window, { showMessageBoxSync(target, options) {
    assert.equal(target, window);
    assert.equal(options.defaultId, 0); assert.equal(options.cancelId, 0);
    return choice;
  } });
  const event = { preventDefault() { allowClose = true; } };
  closeHandler(event);
  assert.equal(allowClose, false);
  choice = 1; closeHandler(event);
  assert.equal(allowClose, true);
});
