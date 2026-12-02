"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");

// Run through the installed workbench in two separate Electron processes.
// All writing is manual so a new machine can exercise it without credentials.
async function runProjectRoundTrip({ window, options, database, phase, fixturePath, step, api, waitForUI }) {
  const run = source => window.webContents.executeJavaScript(source);
  const saved = "海雾举起一盏灯。\n\n岸上的旅人举手回应。";
  const draft = saved + "\n作者尚未保存的结尾。";
  const continuation = draft + "\n船终于靠岸了。";
  const field = "document.getElementById('edit-chapter-content')";
  const edit = text => run(`${field}.value=${JSON.stringify(text)}; ${field}.dispatchEvent(new Event('input'))`);
  async function save(directory, text) {
    await edit(text);
    await waitForUI("!document.getElementById('save-chapter-content').disabled", "Chapter save is unavailable");
    await run("document.getElementById('save-chapter-content').click()");
    await waitForUI(`fetch('/api/chapters/1/edit?directory=' + encodeURIComponent(${JSON.stringify(directory)})).then(r=>r.json()).then(ch=>ch.content===${JSON.stringify(text)})`, "The workbench did not save the chapter");
    assert.equal(fs.readFileSync(path.join(directory, "chapters", "01.md"), "utf8"), text);
    await waitForUI(`!${field}.disabled && document.getElementById('save-chapter-content').disabled`, "Editor did not finish saving");
  }

  await step("renderer-security-and-local-model-configuration", async () => {
    const settings = window.webContents.getLastWebPreferences();
    assert.equal(settings.contextIsolation, true);
    assert.equal(settings.sandbox, true);
    assert.equal(settings.nodeIntegration, false);
    const csp = await run("fetch('/').then(r => r.headers.get('Content-Security-Policy'))");
    assert.match(csp, /script-src 'self'/);
    assert.match(csp, /frame-ancestors 'none'/);
    assert.deepEqual((await api("/api/config")).providers, []);
  });
  if (phase === "initial") {
    await step("create-manual-book-save-chapter-and-back-up-draft", async () => {
      await waitForUI("!document.getElementById('project-empty').classList.contains('hidden')", "First launch did not open the empty project center");
      await run("document.getElementById('empty-create-project').click(); document.getElementById('new-project-mode').value='manual'; document.getElementById('new-project-name').value='海雾中的灯'; document.getElementById('create-project-form').requestSubmit()");
      await waitForUI("!document.getElementById('project-dialog').open && !document.getElementById('manual-add-chapter').disabled", "Manual book was not created");
      const state = await api("/api/state");
      assert.equal(state.project.mode, "manual");
      assert.equal(state.project.name, "海雾中的灯");
      const directory = state.directory;
      assert.ok(fs.realpathSync(directory).startsWith(options.root + path.sep), "Project must be inside the isolated test root");
      await run("document.getElementById('manual-add-chapter').click(); document.getElementById('manual-chapter-title').value='归航'; document.getElementById('manual-chapter-form').requestSubmit()");
      await waitForUI(`!document.getElementById('manual-chapter-dialog').open && !document.getElementById('chapter-editor').classList.contains('hidden') && !${field}.disabled`, "New chapter did not open for editing");
      await save(directory, saved);
      await edit(draft);
      await waitForUI(`window.ainovelDesktop.getChapterDraft(${JSON.stringify(directory)}, 1).then(raw => JSON.parse(raw)?.value.content===${JSON.stringify(draft)})`, "Unsaved draft was not backed up");
      assert.equal(fs.readFileSync(path.join(directory, "chapters", "01.md"), "utf8"), saved);
      fs.writeFileSync(fixturePath, JSON.stringify({ original: directory, created: directory }));
    });
  } else {
    assert.equal(phase, "restart");
    await step("reopen-manual-book-recover-draft-and-save-continuation", async () => {
      const directory = JSON.parse(fs.readFileSync(fixturePath, "utf8")).created;
      assert.equal(database.getSetting("lastProjectPath"), directory);
      assert.equal((await api("/api/state")).directory, directory);
      assert.equal(fs.readFileSync(path.join(directory, "chapters", "01.md"), "utf8"), saved);
      await run("document.querySelector('[data-view=chapters]').click()");
      await waitForUI(`${field}.value===${JSON.stringify(draft)} && !${field}.disabled`, "Workbench did not restore the private draft after restart");
      await save(directory, continuation);
      await waitForUI(`window.ainovelDesktop.getChapterDraft(${JSON.stringify(directory)}, 1).then(raw => raw==null)`, "Saved draft is still pending");
    });
  }
}

module.exports = { runProjectRoundTrip };
