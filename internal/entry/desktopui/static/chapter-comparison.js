(() => {
  "use strict";

  function compareParagraphs(original, candidate) {
    const paragraphs = text => (text || "").split(/\r\n|[\r\n]/).filter(line => line.trim());
    const before = paragraphs(original), after = paragraphs(candidate);
    let start = 0, beforeEnd = before.length, afterEnd = after.length;
    while (start < beforeEnd && start < afterEnd && before[start] === after[start]) start++;
    while (beforeEnd > start && afterEnd > start && before[beforeEnd - 1] === after[afterEnd - 1]) {
      beforeEnd--;
      afterEnd--;
    }
    const changes = [];
    const rows = beforeEnd - start, cols = afterEnd - start;
    const grouped = rows > 0 && cols > 0 && (rows + 1) * (cols + 1) > 500000;
    // Bound the LCS table in the renderer. Large replacements can still be
    // inspected in full as one range between the unchanged prefix and suffix.
    if (!rows || !cols || grouped) {
      if (rows || cols) changes.push({ from: start, to: beforeEnd, otherFrom: start, otherTo: afterEnd });
      return { before, after, changes, grouped };
    }

    const width = cols + 1;
    const lengths = new Uint16Array((rows + 1) * width);
    for (let row = rows - 1; row >= 0; row--) {
      for (let col = cols - 1; col >= 0; col--) {
        const index = row * width + col;
        lengths[index] = before[start + row] === after[start + col]
          ? lengths[index + width + 1] + 1 : Math.max(lengths[index + width], lengths[index + 1]);
      }
    }
    let row = 0, col = 0, from = start, otherFrom = start;
    function appendChange() {
      const to = start + row, otherTo = start + col;
      if (from < to || otherFrom < otherTo) changes.push({ from, to, otherFrom, otherTo });
    }
    while (row < rows || col < cols) {
      if (row < rows && col < cols && before[start + row] === after[start + col]) {
        appendChange();
        row++;
        col++;
        from = start + row;
        otherFrom = start + col;
      } else if (col === cols || (row < rows && lengths[(row + 1) * width + col] >= lengths[row * width + col + 1])) row++;
      else col++;
    }
    appendChange();
    return { before, after, changes, grouped };
  }

  function compareSelection(chapter, original, version, baseHash) {
    const selection = version.selection;
    if (!baseHash || selection?.baseHash !== baseHash || selection.chapter !== chapter) return null;
    const { start, end } = selection;
    if (!Number.isSafeInteger(start) || !Number.isSafeInteger(end) || start < 0 || end <= start) return null;

    // The browser counts CRLF as one unit and an astral character as two.
    // Find both boundaries in the untouched source before testing its prefix and suffix.
    let from = -1;
    for (let raw = 0, offset = 0; offset <= end; ) {
      if (offset === start) from = raw;
      if (offset === end && from >= 0) {
        const candidate = version.content;
        const suffixLength = original.length - raw;
        if (candidate.length < from + suffixLength || !candidate.startsWith(original.slice(0, from)) ||
            !candidate.endsWith(original.slice(raw))) return null;
        return { before: original.slice(from, raw), after: candidate.slice(from, candidate.length - suffixLength) };
      }
      if (raw >= original.length) break;
      const units = original.codePointAt(raw) > 0xffff ? 2 : 1;
      raw += original.startsWith("\r\n", raw) ? 2 : units;
      offset += units;
    }
    return null;
  }

  window.NovelChapterComparison = {
    create({ api, onMerged } = {}) {
      const $ = id => document.getElementById(id);
      const dialog = $("chapter-compare-dialog");
      let preview = null, position = 0, review = null;
      const rawDisplay = text => text === "" ? "（空）" : text.replace(/\ufeff/g, "⟦BOM⟧")
        .replace(/\r\n|\r|\n/g, end => end === "\r\n" ? "⟦CRLF⟧\n" : end === "\r" ? "⟦CR⟧\n" : "⟦LF⟧\n");

      function invalidateReview(message = "正式稿或候选已更新，请重新读取并勾选改动。") {
        if (!review) return;
        review = null;
        position = 0;
        render();
        $("chapter-merge-status").textContent = message;
        $("start-chapter-merge").textContent = "重新读取改动";
      }

      async function mergeOperation(action) {
        const source = preview;
        if (!source || review?.busy) return;
        if (action === "compare") review = { changes: [], selected: new Set(), status: "" };
        const state = review;
        if (!state || (action !== "compare" && !state.selected.size) || (action === "apply" && !state.proof)) return;
        state.busy = true;
        state.status = action === "apply" ? "正在保存新版本……" : "正在核对两版原文……";
        render();
        const merge = { versionId: source.version.id, baseHash: state.baseHash, candidateHash: state.candidateHash,
          selected: [...state.selected].sort((a, b) => a - b), previewHash: state.proof?.previewHash };
        try {
          if (action === "apply") {
            const result = await api(`/api/chapters/${source.chapter}/edit`, { method: "POST", body: {
              directory: source.directory, expectedRevision: state.revision, saveContent: true, merge,
            } });
            if (preview === source && dialog.open) dialog.close();
            await onMerged(result);
            return;
          }
          const result = await api(`/api/chapters/${source.chapter}/versions/${encodeURIComponent(source.version.id)}/merge`,
            { method: "POST", body: { directory: source.directory, action, ...merge } });
          if (review !== state || preview !== source) return;
          if (action === "compare") {
            Object.assign(state, { changes: result.changes || [], revision: result.revision, baseHash: result.baseHash, candidateHash: result.candidateHash });
            position = 0;
            state.status = state.changes.length ? "勾选要采用的改动，可用上一处和下一处继续核对。" : "两份正文逐字节相同。";
          } else {
            state.proof = result;
            state.status = `已预览 ${state.selected.size} 处改动，确认后将保存为新版本。`;
          }
        } catch (error) {
          if (review !== state || preview !== source) return;
          if (error.status === 409 || error.status === 404 || action === "compare") {
            invalidateReview(`${error.message}。请重新读取改动。`);
            return;
          }
          state.proof = null;
          state.status = `未完成：${error.message}`;
        } finally {
          state.busy = false;
          if (preview === source && review === state) render();
        }
      }

      function render() {
        const controls = $("chapter-merge-controls"), start = $("start-chapter-merge");
        controls.classList.toggle("hidden", !review);
        start.classList.toggle("hidden", Boolean(review) || !api || !preview.directory);
        $("chapter-merge-preview").classList.toggle("hidden", !review?.proof);
        $("chapter-merge-content").textContent = review?.proof?.content || "";
        if (review) {
          const part = review.changes[position];
          $("previous-chapter-change").disabled = position === 0;
          $("next-chapter-change").disabled = position + 1 >= review.changes.length;
          $("chapter-compare-panels").classList.toggle("hidden", !part);
          $("chapter-compare-panels").classList.toggle("selection-comparison", true);
          $("choose-chapter-change").checked = review.selected.has(position);
          $("choose-chapter-change").disabled = !part || review.busy;
          $("preview-chapter-merge").disabled = review.busy || !review.selected.size;
          $("apply-chapter-merge").disabled = review.busy || !review.proof;
          $("chapter-merge-status").textContent = review.status;
          $("chapter-compare-position").textContent = part ? `第 ${position + 1} / ${review.changes.length} 处 · 已选 ${review.selected.size} 处` : "";
          if (part) {
            $("chapter-compare-before-label").textContent = "当前正式版";
            $("chapter-compare-after-label").textContent = `版本 ${preview.number}`;
            $("chapter-compare-before").textContent = rawDisplay(part.before);
            $("chapter-compare-after").textContent = rawDisplay(part.after);
          }
          return;
        }
        const { before, after, changes, grouped, number, selection, note } = preview;
        const part = changes[position];
        $("previous-chapter-change").disabled = position === 0;
        $("next-chapter-change").disabled = position + 1 >= changes.length;
        $("chapter-compare-panels").classList.toggle("hidden", !part && !selection);
        $("chapter-compare-panels").classList.toggle("selection-comparison", Boolean(selection));
        $("chapter-compare-panels").scrollTop = 0;
        if (selection) {
          $("chapter-compare-position").textContent = selection.before === selection.after ? "局部改写 · 选中文字相同" : "局部改写 · 选区外正文逐字一致";
          $("chapter-compare-before-label").textContent = "当前正式版 · 原选区";
          $("chapter-compare-after-label").textContent = `版本 ${number} · ${selection.after ? "替换文字" : "已删除选中文字"}`;
          $("chapter-compare-before").textContent = selection.before;
          $("chapter-compare-after").textContent = selection.after;
          return;
        }
        if (!part) {
          $("chapter-compare-position").textContent = note + "两版正文的非空段落一致。";
          return;
        }
        const kind = part.from === part.to ? "新增" : part.otherFrom === part.otherTo ? "删除" : "修改";
        $("chapter-compare-position").textContent = note + (grouped ? "改动范围较长，已合并展示首尾之间的段落。" : `第 ${position + 1} / ${changes.length} 处 · ${kind}`);
        function show(id, title, lines, from, to) {
          const range = to === from ? "" : to === from + 1 ? ` · 第 ${to} 段` : ` · 第 ${from + 1}–${to} 段`;
          $(id + "-label").textContent = title + range;
          $(id).textContent = lines.slice(from, to).join("\n\n") || "此处没有对应段落";
        }
        show("chapter-compare-before", "当前正式版", before, part.from, part.to);
        show("chapter-compare-after", `所选版本 ${number}`, after, part.otherFrom, part.otherTo);
      }
      $("previous-chapter-change").addEventListener("click", () => { if (preview && position > 0) { position--; render(); } });
      $("next-chapter-change").addEventListener("click", () => { if (preview && position + 1 < (review || preview).changes.length) { position++; render(); } });
      $("start-chapter-merge").addEventListener("click", () => mergeOperation("compare"));
      $("preview-chapter-merge").addEventListener("click", () => mergeOperation("preview"));
      $("apply-chapter-merge").addEventListener("click", () => mergeOperation("apply"));
      $("choose-chapter-change").addEventListener("change", () => {
        if (!review || review.busy || !review.changes[position]) return;
        if ($("choose-chapter-change").checked) review.selected.add(position);
        else review.selected.delete(position);
        review.proof = null;
        review.status = review.selected.size ? "预览后可确认保存。" : "请勾选要采用的改动。";
        render();
      });
      $("close-chapter-compare").addEventListener("click", () => dialog.close());
      dialog.addEventListener("close", () => {
        if (dialog.open) return;
        preview = review = null;
        $("chapter-merge-content").textContent = "";
        $("chapter-compare-before").textContent = $("chapter-compare-after").textContent = "";
      });
      return {
        open(chapter, original, version, baseHash, directory) {
          const scoped = version.kind === "selection";
          const selection = scoped ? compareSelection(chapter, original.content, version, baseHash) : null;
          const note = scoped && !selection ? "局部改写的底稿或选区无法与当前正文核对，已按段落对照。 " : "";
          preview = selection ? { changes: [], selection, number: version.number } : { ...compareParagraphs(original.content, version.content), number: version.number, note };
          Object.assign(preview, { chapter, version, directory });
          review = null;
          $("start-chapter-merge").textContent = "逐处采纳改动";
          $("chapter-merge-status").textContent = "";
          position = 0;
          $("chapter-compare-title").textContent = `第 ${chapter} 章 · 正式版与版本 ${version.number} 对照`;
          render();
          dialog.showModal();
        },
        close() { if (dialog.open) dialog.close(); },
        invalidate() {
          if (!dialog.open || review?.busy && review.proof) return;
          if (review) invalidateReview();
          else dialog.close();
        },
      };
    },
  };
})();
