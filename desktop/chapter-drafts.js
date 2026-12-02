"use strict";

const path = require("node:path");
const { assertTrustedSender } = require("./security");

function registerChapterDraftIPC({ ipcMain, getWindow, getBaseURL, database }) {
  function check(event, directory, chapter) {
    assertTrustedSender(event, getWindow(), getBaseURL());
    if (typeof directory !== "string" || !path.isAbsolute(directory) || directory.includes("\0") ||
        !Number.isSafeInteger(chapter) || chapter < 1) throw new Error("无效的章节草稿位置");
  }
  ipcMain.handle("desktop:get-chapter-draft", (event, directory, chapter) => {
    check(event, directory, chapter);
    return database.getChapterDraft(directory, chapter);
  });
  // The renderer debounces edits. A lifecycle flush must finish before its
  // window goes away, and earlier writes must never overtake a later delete.
  ipcMain.on("desktop:set-chapter-draft", (event, directory, chapter, record) => {
    try {
      check(event, directory, chapter);
      if (record !== null && (typeof record !== "string" || Buffer.byteLength(record) > 64 * 1024 * 1024)) {
        throw new Error("章节草稿过大或格式无效");
      }
      database.setChapterDraft(directory, chapter, record);
      event.returnValue = true;
    } catch (error) {
      event.returnValue = error.message;
    }
  });
}

function protectChapterDraftsOnClose(window, dialog) {
  window.webContents.on("will-prevent-unload", event => {
    const choice = dialog.showMessageBoxSync(window, {
      type: "warning", title: "章节草稿尚未暂存",
      message: "本机未能写入或清除部分章节草稿。",
      detail: "返回编辑器可重试。若直接离开，本次未暂存的修改将丢失，先前的备份可能在重开后出现。",
      buttons: ["返回编辑器重试", "放弃未暂存修改并离开"], defaultId: 0, cancelId: 0, noLink: true,
    });
    // In Electron, preventing this native event overrides the renderer's veto.
    if (choice === 1) event.preventDefault();
  });
}

module.exports = { registerChapterDraftIPC, protectChapterDraftsOnClose };
