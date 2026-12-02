"use strict";

const { contextBridge, ipcRenderer } = require("electron");

contextBridge.exposeInMainWorld("ainovelDesktop", {
  getInfo: () => ipcRenderer.invoke("desktop:info"),
  getAppearance: () => ipcRenderer.invoke("desktop:get-appearance"),
  setAppearance: (preference) => ipcRenderer.invoke("desktop:set-appearance", preference),
  getChapterDraft: (directory, chapter) => ipcRenderer.invoke("desktop:get-chapter-draft", directory, chapter),
  setChapterDraft: (directory, chapter, record) => {
    const result = ipcRenderer.sendSync("desktop:set-chapter-draft", directory, chapter, record);
    if (result !== true) throw new Error(typeof result === "string" ? result : "章节草稿未写入");
  },
  saveExport: (payload) =>
    ipcRenderer.invoke("desktop:save-export", payload),
  saveProjectBundle: (payload) => ipcRenderer.invoke("desktop:save-project-bundle", payload),
});
