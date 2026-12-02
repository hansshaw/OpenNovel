"use strict";

const fs = require("node:fs");
const path = require("node:path");
const { randomUUID } = require("node:crypto");
const { pipeline } = require("node:stream/promises");
const { assertTrustedSender } = require("./security");

const formats = new Map([
  ["txt", "导出小说"], ["epub", "导出小说"], ["zip", "导出章节素材包"],
  ["mp3", "保存章节朗读"], ["wav", "保存章节朗读"], ["mp4", "保存章节视频"],
  ...["png", "jpg", "jpeg", "webp", "gif"].map(format => [format, "保存章节配图"]),
]);

function registerExportIPC({ ipcMain, getWindow, getBaseURL, getDocumentsPath, dialog, fetchBackend, isSmokeTest = false }) {
  ipcMain.handle("desktop:save-project-bundle", async (event, { directory, filename }) => {
    const window = getWindow(), baseURL = getBaseURL();
    assertTrustedSender(event, window, baseURL);
    if (typeof directory !== "string" || !directory.trim()) throw new Error("请选择要迁移的项目");
    if (isSmokeTest) return { saved: false, smokeTest: true };
    const name = String(filename || "").replace(/[\\/:*?"<>|\u0000-\u001f]/g, "_");
    const result = await dialog.showSaveDialog(window, {
      title: "导出作品迁移包",
      defaultPath: path.join(getDocumentsPath(), name.endsWith(".ainovel") ? name : "OpenNovel.ainovel"),
      filters: [{ name: "OpenNovel 作品迁移包", extensions: ["ainovel"] }],
      properties: ["createDirectory", "showOverwriteConfirmation"],
    });
    if (result.canceled || !result.filePath) return { saved: false };
    const url = new URL("/api/workspaces/transfer/export", baseURL);
    url.searchParams.set("directory", directory);
    const response = await fetchBackend(url, { redirect: "error" });
    if (!response.ok) throw new Error((await response.json().catch(() => null))?.error || "生成作品迁移包失败");
    const temporary = path.join(path.dirname(result.filePath), `.opennovel-${randomUUID()}.tmp`);
    try {
      await pipeline(response.body, fs.createWriteStream(temporary, { flags: "wx", mode: 0o600 }));
      await fs.promises.rename(temporary, result.filePath);
    } finally {
      await fs.promises.rm(temporary, { force: true });
    }
    return { saved: true, path: result.filePath };
  });
  ipcMain.handle("desktop:save-export", async (event, payload) => {
    const window = getWindow();
    assertTrustedSender(event, window, getBaseURL());
    const format = String(payload?.format || "").toLowerCase();
    if (!formats.has(format)) throw new Error("不支持的导出格式");
    let data;
    if (payload?.data instanceof Uint8Array) data = Buffer.from(payload.data);
    else if (payload?.data instanceof ArrayBuffer) data = Buffer.from(new Uint8Array(payload.data));
    else if (Array.isArray(payload?.data)) data = Buffer.from(payload.data);
    else throw new Error("导出内容无效");
    // Test mode still validates the real format and data contract, while never
    // opening a dialog or writing into the user's Documents folder.
    if (isSmokeTest) return { saved: false, smokeTest: true };
    let suggested = path.basename(String(payload?.filename || ""));
    if (!suggested || !suggested.toLowerCase().endsWith(`.${format}`)) suggested = `chapter.${format}`;
    const options = {
      title: formats.get(format),
      defaultPath: path.join(getDocumentsPath(), suggested),
      filters: [{ name: format.toUpperCase(), extensions: [format] }],
      properties: ["createDirectory", "showOverwriteConfirmation"],
    };
    const result = await dialog.showSaveDialog(window, options);
    if (result.canceled || !result.filePath) return { saved: false };
    await fs.promises.writeFile(result.filePath, data);
    return { saved: true, path: result.filePath };
  });
}

module.exports = { registerExportIPC };
