(() => {
  "use strict";

  window.NovelChapterWorkbench = {
    create({ api, el, button, getContext, getChapters, getFilteredChapters = getChapters, canRewrite, isBusy, setBusy, refresh, repaint, syncRevisions, toast }) {
      const $ = (id) => document.getElementById(id);
      const comparison = window.NovelChapterComparison.create({
        api,
        onMerged: async result => {
          if (result.directory !== getContext().directory) return;
          if (!result.manual && result.syncRequired) projectSync.set(result.directory, true);
          await refresh();
          if (result.directory !== getContext().directory || result.chapter !== getContext().chapter) return;
          await loadEditor({ force: true });
          await loadVersions({ force: true });
          toast(result.manual || !result.syncRequired ? "已将所选改动保存为新版本。" : "所选改动已采用，请同步章节事实后继续生成。");
        },
      });
      const drafts = new Map(), selections = new Map(), projectSync = new Map();
      const androidDrafts = Boolean(window.ainovelAndroid), pendingBackups = new Map();
      const desktopDrafts = typeof window.ainovelDesktop?.getChapterDraft === "function" &&
        typeof window.ainovelDesktop?.setChapterDraft === "function" ? window.ainovelDesktop : null;
      const persistentDrafts = androidDrafts || Boolean(desktopDrafts);
      const draftLabel = androidDrafts ? "手机草稿" : "桌面草稿";
      let backupTimer = 0, backupFailed = false, backupReadFailed = false;
      const fields = { title: "edit-chapter-title", volumeTitle: "edit-volume-title", coreEvent: "edit-core-event", hook: "edit-chapter-hook", scenes: "edit-chapter-scenes", setups: "edit-chapter-setups", payoffs: "edit-chapter-payoffs", content: "edit-chapter-content" };
      let key = "", activeEpoch = -1, generation = 0, current = null, versions = [], selectedVersion = "", currentHash = "";
      let loading = false, loadingVersions = false, saving = false, syncRequired = false, lastVersionsAt = 0;
      let observedSource = "", observedBusy = false, editorNeedsRefresh = false;
      let original = null;
      let editorMode = false;
      let focusSession = null;
      let scopedRewrite = null, requestedEvidence = null, locatedEvidence = null;
      const editorText = () => $("edit-chapter-content");
      const contextKey = (context) => `${context.directory || ""}\n${context.chapter || 0}`;
      const valid = (context, token) => token === generation && key === contextKey(context) && contextKey(context) === contextKey(getContext()) && context.epoch === getContext().epoch;
      const selection = () => {
        const directory = getContext().directory || "";
        if (!selections.has(directory)) selections.set(directory, { chapters: new Set(), instruction: $("chapter-feedback").value || "", autoApply: false });
        return selections.get(directory);
      };
      const listFields = ["scenes", "setups", "payoffs"];
      const planValue = (value) => JSON.stringify([value.title, value.volumeTitle, value.coreEvent, value.hook, value.scenes, value.setups || [], value.payoffs || []]);
      const dirtyPlan = () => Boolean(current?.loaded && planValue(current.value) !== planValue(current.base));
      const dirtyContent = () => Boolean(current?.loaded && current.value.content !== current.base.content);
      const exactOriginalHash = () => current?.loaded && original?.content === current.base.content ? current.selectionBaseHash : "";
      const outdatedSelection = version => Boolean(version?.selection && exactOriginalHash() && version.selection.baseHash !== exactOriginalHash());
      const selectedNumbers = () => {
        const chosen = selection().chapters;
        if (!chosen.size) return [];
        return getChapters().filter(chapter => chosen.has(chapter.number) && canRewrite(chapter)).map(chapter => chapter.number).sort((a, b) => a - b);
      };
      const message = (value) => { $("chapter-editor-status").textContent = value + (backupFailed ? ` ${draftLabel}备份未成功，请及时保存已修改的正文或规划。` : ""); };

      const backupKey = (draftKey) => "ainovel.android.chapter-draft.v1:" + encodeURIComponent(draftKey);
      const validBackup = (record) => record?.version === 1 && typeof record.revision === "string" && record.value &&
        ["title", "volumeTitle", "coreEvent", "hook", "content"].every((field) => typeof record.value[field] === "string") &&
        Array.isArray(record.value.scenes) && listFields.every((field) => record.value[field] === undefined ||
          (Array.isArray(record.value[field]) && record.value[field].every((item) => typeof item === "string")));
      const draftDirty = (draft) => draft?.loaded && (planValue(draft.value) !== planValue(draft.base) || draft.value.content !== draft.base.content);
      const backupRecord = draft => draftDirty(draft) ? { version: 1, revision: draft.revision,
        value: draft.value, recovery: draft.recovery || null, updatedAt: Date.now() } : draft.recovery || null;

      async function readBackup(context) {
        const pending = pendingBackups.get(contextKey(context));
        if (pending) return backupRecord(pending);
        const encoded = desktopDrafts ? await desktopDrafts.getChapterDraft(context.directory, context.chapter)
          : window.localStorage.getItem(backupKey(contextKey(context)));
        const saved = JSON.parse(encoded || "null");
        if (saved && !validBackup(saved)) throw new Error("本机草稿格式无效");
        return saved;
      }

      function flushBackups() {
        if (!persistentDrafts) return true;
        clearTimeout(backupTimer);
        backupTimer = 0;
        const wasFailed = backupFailed;
        let savedCurrentDraft = false;
        for (const [draftKey, draft] of pendingBackups) {
          try {
            const snapshot = backupRecord(draft);
            const record = snapshot ? JSON.stringify(snapshot) : null;
            if (desktopDrafts) desktopDrafts.setChapterDraft(draft.directory, draft.chapter, record);
            else if (record === null) window.localStorage.removeItem(backupKey(draftKey));
            else window.localStorage.setItem(backupKey(draftKey), record);
            if (draft === current && draftDirty(draft)) savedCurrentDraft = true;
            pendingBackups.delete(draftKey);
          } catch (_) { /* Retain this entry so the next lifecycle flush retries it. */ }
        }
        backupFailed = pendingBackups.size > 0;
        if (backupFailed) message("当前编辑器内容仍保留。");
        else if (savedCurrentDraft) message("草稿已暂存到本机。写入作品请点击保存正文或规划。");
        else if (wasFailed) message("本机草稿存储已更新。");
        $("retry-chapter-draft-backup").classList.toggle("hidden", !backupFailed);
        return !backupFailed;
      }

      function backupDraft(draftKey = key, draft = current) {
        if (!draft?.loaded) return;
        draft.editCount = (draft.editCount || 0) + 1;
        if (!persistentDrafts) return;
        pendingBackups.set(draftKey, draft);
        if (!backupTimer) backupTimer = setTimeout(flushBackups, 300);
      }

      function resolveBackup(restore) {
        if (!current?.recovery || saving || isBusy()) return;
        if (restore && draftDirty(current) && !window.confirm(`载入${draftLabel}会替换编辑器内当前未保存的修改。继续载入？`)) return;
        if (!restore && !window.confirm(`删除这份旧${draftLabel}备份？`)) return;
        const selected = current.recovery;
        if (restore) current.value = { ...structuredClone(current.base), ...structuredClone(selected.value) };
        current.recovery = validBackup(selected.recovery) ? selected.recovery : null;
        fillEditor();
        backupDraft();
        flushBackups();
        if (pendingBackups.has(key)) message(restore ? "旧草稿已载入编辑器，请重试更新本机备份。" : "旧草稿备份尚未清除，请重试。");
        else {
          const decision = restore ? `${draftLabel}已载入编辑器，请核对标题、规划和正文后分别保存。正式内容尚未改变。` : "已放弃这份旧草稿。";
          message(decision + (current.recovery ? " 仍有更早的草稿可核对。" : ""));
        }
        syncDisabled();
      }

      function editorValues(result) {
        return { title: result.title || "", volumeTitle: result.volumeTitle || "", coreEvent: result.coreEvent || "", hook: result.hook || "",
          scenes: result.scenes || [], setups: result.setups || [], payoffs: result.payoffs || [], content: result.content || "" };
      }

      function fillEditor() {
        for (const [field, id] of Object.entries(fields)) {
          const value = listFields.includes(field) ? (current?.value[field] || []).join("\n") : current?.value[field] || "";
          if ($(id).value !== value.replace(/\r\n?/g, "\n")) $(id).value = value;
        }
      }

      function syncDisabled() {
        const context = getContext(), busy = isBusy() || saving;
        const loaded = Boolean(current?.loaded && context.chapter && !backupReadFailed);
        $("retry-read-chapter-draft").classList.toggle("hidden", !backupReadFailed);
        $("chapter-focus-toggle").disabled = !focusSession && (!loaded || busy || !(current?.hasContent || current?.manual));
        for (const [field, id] of Object.entries(fields)) $(id).disabled = !loaded || busy || (field === "content" ? !(current?.hasContent || current?.manual) : !current?.hasPlan);
        $("save-chapter-plan").disabled = !loaded || !current?.hasPlan || busy || !dirtyPlan();
        $("save-chapter-content").disabled = !loaded || !(current?.hasContent || current?.manual) || busy || !dirtyContent();
        $("reset-chapter-edits").disabled = !loaded || busy || (!dirtyPlan() && !dirtyContent());
        $("reload-chapter-versions").disabled = !context.chapter || loadingVersions;
        const viewed = versions.find(version => version.id === selectedVersion);
        $("apply-chapter-version").disabled = busy || !viewed || viewed.active || outdatedSelection(viewed);
        $("stale-selection-notice").classList.toggle("hidden", !viewed || viewed.active || !outdatedSelection(viewed));
        $("compare-chapter-version").disabled = !original || !versions.some(version => version.id === selectedVersion && !version.active);
        $("sync-chapter-revisions").disabled = busy || !syncRequired;
        $("chapter-draft-recovery").classList.toggle("hidden", !current?.recovery);
        $("restore-local-chapter-draft").disabled = busy || !current?.recovery;
        $("discard-local-chapter-draft").disabled = busy || !current?.recovery;
        $("chapter-sync-required").classList.toggle("hidden", !syncRequired);
        const numbers = selectedNumbers();
        const matches = getFilteredChapters().filter(canRewrite);
        const hidden = numbers.length - matches.filter(chapter => selection().chapters.has(chapter.number)).length;
        $("rewrite-selected-count").textContent = numbers.length ? `已勾选 ${numbers.length} 章${hidden > 0 ? `（含筛选外 ${hidden} 章）` : ""}：${numbers.join("、")}` : "勾选目录中的已完成章节，可一次重写多章；未勾选时使用当前章。";
        const fallback = canRewrite(getChapters().find((chapter) => chapter.number === context.chapter));
        $("send-chapter-feedback").disabled = busy || !context.approved || (!numbers.length && !fallback);
        $("chapter-feedback").disabled = saving;
        $("rewrite-auto-apply").disabled = busy;
        $("select-rewrite-chapters").disabled = numbers.length >= 100 || !matches.some(chapter => !selection().chapters.has(chapter.number));
        $("clear-rewrite-chapters").disabled = !selection().chapters.size;
        $("send-chapter-feedback").textContent = numbers.length ? `按指令重写所选 ${numbers.length} 章` : "按指令重写当前章";
        if (requestedEvidence && current?.loaded && !editorText().disabled) highlightEvidence();
        syncSelection();
      }

      function syncSelection() {
        const context = getContext(), field = editorText();
        const available = !context.manual && current?.hasContent && canRewrite(getChapters().find(ch => ch.number === context.chapter));
        const enabled = available && context.approved && current.selectionBaseHash && !dirtyContent() && !syncRequired && !isBusy() && !saving;
        const hasRange = Number.isInteger(field.selectionStart) && field.selectionEnd > field.selectionStart;
        $("rewrite-text-selection").classList.toggle("hidden", !available);
        $("selection-hint").classList.toggle("hidden", !available);
        $("rewrite-text-selection").disabled = !enabled || !hasRange;
        $("selection-hint").textContent = dirtyContent() || syncRequired ? "保存并同步正文后可改写选段。"
          : !context.approved ? "确认当前规划后可改写选段。"
          : hasRange ? "已选中文字，可生成局部改写候选。" : "选中正文中的文字后可局部改写。";
        if (scopedRewrite) $("submit-selection").disabled = !enabled || scopedRewrite.baseHash !== current?.selectionBaseHash;
      }

      function showEvidence(issue) {
        const source = issue?.source;
        if (!source || source.chapter !== getContext().chapter || !["verified", "current_match"].includes(source.status)) return;
        requestedEvidence = issue;
        jumpToRegion("editor");
        if (current?.loaded && !editorText().disabled) highlightEvidence();
        else if (!loading && !getContext().busy) loadEditor();
        else if (getContext().busy) { requestedEvidence = null; toast("请在本章任务结束后定位原文。", "error"); }
      }

      function highlightEvidence() {
        if (!requestedEvidence) return;
        const issue = requestedEvidence, source = issue.source, field = editorText();
        requestedEvidence = null;
        if (dirtyContent() || current?.selectionBaseHash !== source.content_hash ||
            !Number.isInteger(source.start) || !Number.isInteger(source.end) || source.start < 0 || source.end <= source.start ||
            source.end > field.value.length || field.value.slice(source.start, source.end) !== source.quote) {
          toast("正文已变化，无法在当前稿准确定位这条引文。", "error");
          return;
        }
        locatedEvidence = issue;
        field.focus({ preventScroll: true });
        field.setSelectionRange(source.start, source.end);
        field.scrollIntoView({ block: "center", inline: "nearest", behavior: "instant" });
        scrollToTextOffset(field, source.start);
        syncSelection();
      }

      // A textarea has no DOM range geometry. Measure the start of the quoted
      // line using the actual wrap width and typography, including soft wraps.
      function scrollToTextOffset(field, offset) {
        const style = window.getComputedStyle(field);
        const mirror = document.createElement("div");
        for (const prop of ["fontFamily", "fontSize", "fontWeight", "fontStyle", "lineHeight", "letterSpacing",
          "padding", "whiteSpace", "overflowWrap", "wordBreak", "tabSize", "textIndent", "direction", "textAlign"]) {
          mirror.style[prop] = style[prop];
        }
        Object.assign(mirror.style, { position: "fixed", visibility: "hidden", pointerEvents: "none",
          top: "0", left: "0", width: field.clientWidth + "px", boxSizing: "border-box" });
        mirror.setAttribute("aria-hidden", "true");
        mirror.append(document.createTextNode(field.value.slice(0, offset)));
        const marker = document.createElement("span");
        marker.textContent = String.fromCodePoint(field.value.codePointAt(offset) ?? 0x200b);
        mirror.append(marker);
        document.body.append(mirror);
        const top = marker.getBoundingClientRect().top - mirror.getBoundingClientRect().top;
        mirror.remove();
        field.scrollTop = Math.max(0, top - field.clientHeight / 3);
      }

      function openSelection() {
        syncSelection();
        if ($("rewrite-text-selection").disabled) return;
        const field = editorText(), start = field.selectionStart, end = field.selectionEnd;
        const quote = field.value.slice(start, end);
        if (!quote.trim()) { toast("请选择包含正文的片段。", "error"); return; }
        scopedRewrite = { chapter: getContext().chapter, baseHash: current.selectionBaseHash, start, end };
        $("selection-caption").textContent = `第 ${scopedRewrite.chapter} 章 · 已选 ${Array.from(quote).length} 字`;
        $("selection-quote").textContent = quote;
        const source = locatedEvidence?.source;
        $("selection-instruction").value = source?.content_hash === scopedRewrite.baseHash && source.start === start && source.end === end
          ? locatedEvidence.suggestion || locatedEvidence.description || "" : "";
        $("selection-status").textContent = "选区外的文字将逐字保留。生成后可与正式版对照。";
        $("selection-dialog").showModal();
        $("selection-instruction").focus();
        syncSelection();
      }

      async function submitSelection(event) {
        event.preventDefault();
        const selection = scopedRewrite, context = { ...getContext() }, token = generation;
        syncSelection();
        if (!selection || $("submit-selection").disabled) return;
        const instruction = $("selection-instruction").value.trim();
        if (!instruction) { $("selection-status").textContent = "请填写修改要求。"; $("selection-instruction").focus(); return; }
        setBusy("chapterRewrite", true);
        $("submit-selection").disabled = true;
        $("selection-status").textContent = "正在提交选段改写……";
        try {
          await api("/api/chapter-rewrites", { method: "POST", body: { directory: context.directory, chapters: [selection.chapter], instruction, selection, autoApply: false } });
          if (!valid(context, token)) return;
          if ($("selection-dialog").open) $("selection-dialog").close();
          $("chapter-feedback-status").textContent = "选段改写已提交，完成后可在正文版本中对照候选。";
          toast("已提交选段改写");
          await refresh();
        } catch (error) {
          if (valid(context, token)) {
            $("selection-status").textContent = "选段改写失败：" + error.message;
            if (!$("selection-dialog").open) toast($("selection-status").textContent, "error");
          }
        } finally { setBusy("chapterRewrite", false); if (valid(context, token)) syncDisabled(); }
      }

      function renderVersions() {
        const list = $("chapter-version-list");
        list.replaceChildren();
        if (!getContext().chapter) list.append(el("p", "empty-state", "选择已有正文的章节查看版本。"));
        else if (!versions.length) list.append(el("p", "empty-state", loadingVersions ? "正在读取版本……" : "本章暂无正文版本。完成生成后可在此查看与选择。"));
        for (const version of versions) {
          const active = selectedVersion === version.id;
          const item = button(`版本 ${version.number}${version.active ? " · 当前正式版" : version.kind === "selection" ? " · 选段改写" : ""}`, `chapter-version-button${active ? " selected" : ""}`, () => selectVersion(version.id));
          item.setAttribute("aria-pressed", active ? "true" : "false");
          item.title = [version.title, version.instruction, version.createdAt ? new Date(version.createdAt).toLocaleString() : ""].filter(Boolean).join(" · ");
          list.append(item);
        }
        const viewed = versions.find((version) => version.id === selectedVersion);
        $("chapter-version-status").textContent = viewed
          ? `正在查看版本 ${viewed.number}${viewed.active ? "，这是当前正式版。" : "，尚未覆盖正式版。"}${viewed.instruction ? ` 重写指令：${viewed.instruction}` : ""}`
          : "新重写内容默认保留为候选版本，选择后可阅读并采用。";
        syncDisabled();
      }

      function renderReading() {
        const version = versions.find((item) => item.id === selectedVersion);
        if (!version) return false;
        const context = getContext();
        $("reader-meta").textContent = `第 ${context.chapter} 章 · 版本 ${version.number}${version.active ? " · 当前正式版" : " · 候选版，尚未覆盖"} · ${(version.content || "").replace(/\s/g, "").length} 字`;
        const savedTitle = getChapters().find((chapter) => chapter.number === context.chapter)?.title || current?.base.title;
        $("reader-title").textContent = (version.active ? savedTitle || version.title : version.title || savedTitle) || `第 ${context.chapter} 章`;
        $("reader-content").textContent = version.content || "正文为空。";
        $("reader-content").classList.toggle("empty-state", !version.content);
        $("reader-notes-wrap").classList.add("hidden");
        return true;
      }

      function selectVersion(id) {
        const changed = selectedVersion !== id;
        if (changed) comparison.close();
        selectedVersion = id;
        setEditorMode(false);
        renderVersions();
        renderReading();
        if (changed) $("chapter-reader-scroll").scrollTop = 0;
      }

      function revealControl(area, target) {
        const top = target.getBoundingClientRect?.().top, areaTop = area.getBoundingClientRect?.().top;
        const toolbarBottom = $("chapter-workspace-toolbar").getBoundingClientRect?.().bottom || 0;
        const headerBottom = document.querySelector?.(".topbar")?.getBoundingClientRect?.().bottom || 0;
        if (Number.isFinite(top) && Number.isFinite(areaTop)) area.scrollTop += top - Math.max(areaTop, toolbarBottom, headerBottom) - 8;
        target.focus?.({ preventScroll: true });
      }

      function setEditorMode(edit, focus = false) {
        if (!edit) leaveFocus(false);
        editorMode = Boolean(edit);
        window.ainovelMobile?.showChapterRegion(editorMode ? "editor" : "reader");
        $("chapter-reader").classList.toggle("hidden", editorMode);
        $("chapter-editor").classList.toggle("hidden", !editorMode);
        for (const [id, selected] of [["chapter-read-tab", !editorMode], ["chapter-edit-tab", editorMode]]) {
          $(id).classList.toggle("selected", selected);
          $(id).setAttribute("aria-pressed", String(selected));
        }
        if (focus) {
          if (editorMode && !(current?.hasContent || current?.manual)) $("chapter-plan-editor").open = true;
          const target = $(editorMode ? ((current?.hasContent || current?.manual) ? "edit-chapter-content" : "edit-chapter-title") : "chapter-reader-scroll");
          if (editorMode) revealControl($("chapter-editor-fields"), target);
          else target.focus?.({ preventScroll: true });
        }
      }

      function editorPosition() {
        const field = editorText();
        return { start: field.selectionStart, end: field.selectionEnd, direction: field.selectionDirection,
          top: field.scrollTop, left: field.scrollLeft };
      }

      function restoreEditorPosition(position, focus) {
        const field = editorText();
        if (focus && !field.disabled) field.focus({ preventScroll: true });
        field.setSelectionRange?.(position.start, position.end, position.direction);
        field.scrollTop = position.top;
        field.scrollLeft = position.left;
      }

      function enterFocus() {
        const dialog = $("chapter-focus-dialog");
        if (focusSession || $("chapter-focus-toggle").disabled || $("view-chapters").classList.contains("hidden") ||
            document.querySelector("dialog[open], .mobile-menu-open")) return;
        setEditorMode(true);
        const position = editorPosition();
        focusSession = { position, fieldsTop: $("chapter-editor-fields").scrollTop, workspaceTop: $("chapter-workspace").scrollTop };
        dialog.setAttribute("role", "dialog");
        dialog.setAttribute("aria-label", "专注写作");
        $("chapter-manuscript-label").textContent = current.value.title || `第 ${getContext().chapter} 章`;
        $("chapter-focus-toggle").textContent = "退出专注";
        $("chapter-focus-toggle").title = "退出专注写作（Esc 或 F8）";
        dialog.showModal();
        restoreEditorPosition(position, true);
        focusSession.expandedTop = editorText().scrollTop;
      }

      function leaveFocus(refocus = true) {
        if (!focusSession) return;
        const session = focusSession, position = editorPosition(), dialog = $("chapter-focus-dialog");
        focusSession = null;
        if (!refocus) {
          for (const child of document.querySelectorAll("dialog[data-chapter-focus-child][open]")) child.close();
        }
        if (position.top === session.expandedTop && position.start === session.position.start && position.end === session.position.end) {
          position.top = session.position.top;
        }
        if (dialog.open) dialog.close();
        dialog.setAttribute("role", "presentation");
        dialog.removeAttribute("aria-label");
        $("chapter-manuscript-label").textContent = "当前正式版正文";
        $("chapter-focus-toggle").textContent = "专注写作";
        $("chapter-focus-toggle").title = "专注写作（F8）";
        restoreEditorPosition(position, refocus);
        $("chapter-editor-fields").scrollTop = session.fieldsTop;
        $("chapter-workspace").scrollTop = session.workspaceTop;
        syncDisabled();
      }

      function jumpToRegion(region) {
        window.ainovelMobile?.showChapterRegion(region);
        if (region === "reader" || region === "editor") setEditorMode(region === "editor");
        const target = $({ directory: "chapter-directory", reader: "chapter-reader", editor: "chapter-editor", feedback: "chapter-actions" }[region]);
        if (!target) return;
        target.scrollIntoView?.({ block: region === "editor" ? "end" : "start", inline: "nearest", behavior: "instant" });
        // Keep the workbench toolbar below the app's sticky navigation. Scrolling
        // an inner input through every ancestor would pull that toolbar behind it.
        $("chapter-workspace").scrollIntoView?.({ block: "start", inline: "nearest", behavior: "instant" });
        if (region === "feedback") {
          target.scrollTop = 0;
          revealControl(target, $("chapter-feedback"));
        }
        else if (region === "directory") revealControl($("chapter-directory-tools"), $("chapter-search"));
        else setEditorMode(region === "editor", true);
      }

      async function loadVersions({ force = false } = {}) {
        const context = { ...getContext() }, token = generation;
        if (!context.directory || !context.chapter || loadingVersions || (!force && Date.now() - lastVersionsAt < 3000)) return;
        if (!context.manual && !canRewrite(getChapters().find((chapter) => chapter.number === context.chapter))) {
          comparison.close();
          original = null;
          versions = [];
          selectedVersion = currentHash = "";
          syncRequired = Boolean(projectSync.get(context.directory));
          lastVersionsAt = Date.now();
          renderVersions();
          return;
        }
        loadingVersions = true;
        if (!versions.length) renderVersions();
        try {
          const result = await api(`/api/chapters/${context.chapter}/versions?${new URLSearchParams({ directory: context.directory })}`);
          if (!valid(context, token)) return;
          if (result.directory !== context.directory || Number(result.chapter) !== context.chapter) throw new Error("返回的章节不匹配，请刷新重试。");
          versions = Array.isArray(result.versions) ? result.versions : [];
          const changedContent = currentHash && currentHash !== result.currentContentHash;
          original = versions.find(version => version.active) || (typeof result.currentContent === "string" ? { content: result.currentContent } : null);
          if (changedContent || !original || !versions.some(version => version.id === selectedVersion && !version.active)) comparison.invalidate();
          currentHash = result.currentContentHash || "";
          if (result.syncRequired) projectSync.set(context.directory, true);
          syncRequired = Boolean(projectSync.get(context.directory));
          if (!versions.some((version) => version.id === selectedVersion)) selectedVersion = versions.find((version) => version.active)?.id || "";
          lastVersionsAt = Date.now();
          renderVersions();
          renderReading();
          if (changedContent) { editorNeedsRefresh = true; loadEditor({ force: true }); }
        } catch (error) {
          if (valid(context, token)) $("chapter-version-status").textContent = `版本读取失败：${error.message}`;
        } finally {
          if (valid(context, token)) { loadingVersions = false; syncDisabled(); }
        }
      }

      async function loadEditor({ force = false, retryBackup = false } = {}) {
        const context = { ...getContext() }, token = generation, editCount = current?.editCount;
        if (!context.directory || !context.chapter || context.busy || loading || saving || (backupReadFailed && !retryBackup) ||
            (current?.loaded && !force)) return;
        loading = true;
        if (!current?.loaded) message("正在读取可编辑内容……");
        try {
          const result = await api(`/api/chapters/${context.chapter}/edit?${new URLSearchParams({ directory: context.directory })}`);
          if (!valid(context, token) || saving || current?.editCount !== editCount) return;
          if (result.directory !== context.directory || Number(result.chapter) !== context.chapter) throw new Error("返回的章节不匹配，请刷新重试。");
          // Keep the latest edits in memory even if the official manuscript
          // changes during this session. Restore them against the new revision
          // only after the author explicitly selects the recovery entry.
          const liveBackup = current?.loaded && backupRecord(current);
          if (liveBackup && result.revision === current.revision) { editorNeedsRefresh = false; return; }
          let backup = liveBackup, backupReadError = false;
          if (!backup && persistentDrafts) {
            try { backup = await readBackup(context); }
            catch (_) { backupReadError = true; }
          }
          if (!valid(context, token) || saving || current?.editCount !== editCount) return;
          const value = editorValues(result);
          backupReadFailed = backupReadError;
          if (backupReadFailed) {
            if (!current?.loaded) {
              current = { loaded: false, value };
              fillEditor();
            }
            message(`无法读取${draftLabel}。请重试读取，找回草稿后可继续编辑。`);
            return;
          }
          current = { loaded: true, directory: context.directory, chapter: context.chapter, value: structuredClone(value), base: structuredClone(value), revision: result.revision, selectionBaseHash: result.selectionBaseHash, hasContent: Boolean(result.hasContent), manual: Boolean(result.manual), hasPlan: result.hasPlan !== false };
          if (backup) {
            if (backup.revision === result.revision) {
              current.value = { ...current.value, ...structuredClone(backup.value) };
              current.recovery = validBackup(backup.recovery) ? backup.recovery : null;
            } else current.recovery = backup;
          }
          drafts.set(key, current);
          if (liveBackup) {
            backupDraft();
            flushBackups();
          }
          editorNeedsRefresh = false;
          fillEditor();
          message(current.recovery ? `发现旧${draftLabel}，作品版本已更新，请决定是否载入核对。` : backup && draftDirty(current)
            ? `已恢复上次未保存的${draftLabel}，核对后点击保存。正式内容尚未改变。`
            : current.manual ? "手动创作：可以修改标题、撰写或清空正文。正文每次保存都会保留历史版本。" : "编辑规划后需重新审查并确认，后续生成将使用保存的规划。正文保存会留存原版并采用新版本。");
        } catch (error) {
          if (valid(context, token)) { requestedEvidence = null; editorNeedsRefresh = true; message(`编辑内容读取失败：${error.message}`); }
        } finally {
          if (valid(context, token)) { loading = false; syncDisabled(); }
        }
      }

      function sync() {
        const context = getContext(), nextKey = contextKey(context);
        if (key !== nextKey || activeEpoch !== context.epoch) {
          leaveFocus(false);
          key = nextKey;
          activeEpoch = context.epoch;
          backupReadFailed = false;
          generation++;
          requestedEvidence = locatedEvidence = scopedRewrite = null;
          if ($("selection-dialog").open) $("selection-dialog").close();
          comparison.close();
          original = null;
          loading = loadingVersions = saving = false;
          versions = [];
          selectedVersion = currentHash = "";
          syncRequired = Boolean(projectSync.get(context.directory));
          observedSource = "";
          observedBusy = Boolean(context.busy);
          editorNeedsRefresh = true;
          lastVersionsAt = 0;
          current = drafts.get(key) || null;
          fillEditor();
          $("chapter-reader-scroll").scrollTop = 0;
          $("chapter-editor-fields").scrollTop = 0;
          $("edit-chapter-content").scrollTop = 0;
          $("chapter-feedback").value = selection().instruction;
          $("rewrite-auto-apply").checked = selection().autoApply;
          $("chapter-editor-title").textContent = context.chapter ? `编辑第 ${context.chapter} 章的规划与正文` : "编辑章节规划与正文";
          message(current?.loaded ? (dirtyPlan() || dirtyContent() ? "本章有未保存修改，已保留在此工作台。" : "可编辑当前正式版与章节规划。") : "选择章节后可编辑规划、标题与正文。");
          renderVersions();
        }
        const chapter = getChapters().find((item) => item.number === context.chapter);
        const source = JSON.stringify([chapter?.title, chapter?.volumeTitle, chapter?.coreEvent, chapter?.hook, chapter?.scenes, chapter?.setups, chapter?.payoffs, chapter?.words, canRewrite(chapter), context.approved, context.fingerprint]);
        if (source !== observedSource || observedBusy && !context.busy) { editorNeedsRefresh = true; lastVersionsAt = 0; }
        observedSource = source;
        observedBusy = Boolean(context.busy);
        if (context.directory && context.chapter) {
          if (context.busy && !current?.loaded) message("本项目正在运行，任务结束或暂停后可编辑已保存的内容。");
          loadEditor({ force: editorNeedsRefresh });
          loadVersions();
        }
        syncDisabled();
      }

      function chapterRow(chapter, item) {
        if (getContext().manual) return item;
        const row = el("div", "chapter-select-row");
        const label = el("label", "chapter-rewrite-check");
        const checkbox = el("input");
        checkbox.type = "checkbox";
        checkbox.checked = selection().chapters.has(chapter.number);
        checkbox.disabled = !canRewrite(chapter);
        checkbox.setAttribute("aria-label", `勾选第 ${chapter.number} 章批量重写`);
        checkbox.addEventListener("change", () => {
          if (checkbox.checked && selection().chapters.size >= 100) { checkbox.checked = false; toast("每次最多重写 100 章，请先取消其他勾选。", "error"); return; }
          if (checkbox.checked) selection().chapters.add(chapter.number);
          else selection().chapters.delete(chapter.number);
          syncDisabled();
        });
        label.append(checkbox);
        row.append(label, item);
        return row;
      }

      async function saveEdits(savePlan) {
        const context = { ...getContext() }, token = generation;
        if (isBusy() || saving || backupReadFailed || !current?.loaded || (savePlan ? !dirtyPlan() : !(current.hasContent || current.manual) || !dirtyContent())) return;
        const draft = current;
        const submitted = structuredClone(draft.value);
        let checkConflict = false;
        saving = true;
        setBusy("chapterEdit", true);
        message(savePlan ? "正在保存章节规划……" : "正在保存正文为新版本并采用……");
        syncDisabled();
        try {
          const result = await api(`/api/chapters/${context.chapter}/edit`, { method: "POST", body: {
            directory: context.directory, expectedRevision: draft.revision, savePlan, saveContent: !savePlan,
            ...submitted,
          } });
          if (result.directory !== context.directory || Number(result.chapter) !== context.chapter) throw new Error("保存返回的章节不匹配，请刷新后核对。");
          const saved = editorValues(result);
          // A user can read another chapter while this request is pending.
          // Acknowledge the captured draft even if its form is no longer shown,
          // so returning to it does not reuse an already-consumed revision.
          draft.revision = result.revision;
          draft.selectionBaseHash = result.selectionBaseHash;
          draft.hasContent = Boolean(result.hasContent);
          draft.manual = Boolean(result.manual);
          draft.hasPlan = result.hasPlan !== false;
          draft.base = structuredClone(saved);
          for (const field of savePlan ? ["title", "volumeTitle", "coreEvent", "hook", ...listFields] : ["content"]) {
            if (JSON.stringify(draft.value[field]) === JSON.stringify(submitted[field])) draft.value[field] = saved[field];
          }
          backupDraft(contextKey(context), draft);
          flushBackups();
          if (!result.manual && (result.syncRequired || !savePlan)) projectSync.set(context.directory, true);
          if (!valid(context, token)) return;
          fillEditor();
          syncRequired = Boolean(projectSync.get(context.directory));
          message(result.manual ? (savePlan ? "章节标题已保存。" : "正文已保存，原版保留在版本列表中。") : savePlan ? "规划已保存。请到规划审核重新审查并确认，再继续生成。" : "正文已保存并采用，原版保留在版本列表中。请同步修订后继续生成。");
          await refresh();
          if (valid(context, token)) {
            selectedVersion = "";
            await loadVersions({ force: true });
            toast(savePlan ? "章节规划已保存" : "正文新版本已保存并采用");
          }
        } catch (error) {
          checkConflict = error.status === 409;
          if (valid(context, token)) message(`保存失败：${error.message}；未保存修改已保留。`);
        } finally {
          setBusy("chapterEdit", false);
          if (valid(context, token)) { saving = false; syncDisabled(); }
        }
        if (checkConflict && valid(context, token)) await loadEditor({ force: true });
      }

      async function rewrite() {
        const context = { ...getContext() }, token = generation;
        if (isBusy() || !context.approved) return;
        const numbers = selectedNumbers();
        if (!numbers.length && canRewrite(getChapters().find((chapter) => chapter.number === context.chapter))) numbers.push(context.chapter);
        const instruction = $("chapter-feedback").value.trim();
        if (!numbers.length) { toast("请勾选已完成章节，或打开要重写的已完成章节。", "error"); return; }
        if (numbers.length > 100) { toast("每次最多重写 100 章，请减少勾选后再提交。", "error"); return; }
        if (!instruction) { toast("请填写明确的重写指令。", "error"); $("chapter-feedback").focus(); return; }
        const autoApply = Boolean($("rewrite-auto-apply").checked);
        setBusy("chapterRewrite", true);
        $("chapter-feedback-status").textContent = "正在启动重写任务……";
        try {
          await api("/api/chapter-rewrites", { method: "POST", body: { directory: context.directory, chapters: numbers, instruction, autoApply } });
          if (!valid(context, token)) return;
          $("chapter-feedback-status").textContent = `已提交 ${numbers.length} 章重写${autoApply ? "，完成后自动采用新版本；原版仍保留。" : "，新稿将作为候选版本，原稿保持当前正式版。"}`;
          await refresh();
        } catch (error) {
          if (valid(context, token)) $("chapter-feedback-status").textContent = `重写启动失败：${error.message}`;
        } finally { setBusy("chapterRewrite", false); if (valid(context, token)) syncDisabled(); }
      }

      async function applyVersion() {
        const context = { ...getContext() }, token = generation;
        const version = versions.find((item) => item.id === selectedVersion);
        if (isBusy() || !version || version.active || !currentHash) return;
        setBusy("chapterVersion", true);
        $("chapter-version-status").textContent = `正在采用版本 ${version.number}，原版会保留……`;
        try {
          await api(`/api/chapters/${context.chapter}/versions/${encodeURIComponent(version.id)}/apply`, { method: "POST", body: { directory: context.directory, expectedContentHash: currentHash } });
          if (!valid(context, token)) return;
          $("chapter-version-status").textContent = context.manual ? `正在恢复版本 ${version.number} 的正文，完成后自动刷新。` : `版本 ${version.number} 已提交采用，完成后需同步修订再继续生成。`;
          await refresh();
        } catch (error) {
          if (valid(context, token)) $("chapter-version-status").textContent = `版本采用失败：${error.message}`;
        } finally { setBusy("chapterVersion", false); if (valid(context, token)) syncDisabled(); }
      }

      function onResult(result) {
        if (!result?.action) return;
        if (result.directory && result.directory !== getContext().directory) return;
        if (key !== contextKey(getContext()) || activeEpoch !== getContext().epoch) { sync(); return; }
        if (result.syncRequired) projectSync.set(getContext().directory, true);
        if (result.action === "sync" && !result.error) projectSync.delete(getContext().directory);
        syncRequired = Boolean(projectSync.get(getContext().directory));
        syncDisabled();
        if (result.error && ["chapter-rewrites", "apply-chapter-version"].includes(result.action)) {
          const id = result.action === "chapter-rewrites" ? "chapter-feedback-status" : "chapter-version-status";
          $(id).textContent = `任务未完成：${result.error}；已保存的版本可在列表中查看。`;
        } else if (result.action === "chapter-rewrites") $("chapter-feedback-status").textContent = "重写任务已完成，可逐章切换版本查看或采用。";
        lastVersionsAt = 0;
        loadVersions({ force: true });
        loadEditor({ force: true });
      }

      function bindEvents() {
        $("chapter-focus-toggle").addEventListener("click", () => focusSession ? leaveFocus() : enterFocus());
        $("chapter-focus-dialog").addEventListener("cancel", event => { event.preventDefault(); leaveFocus(); });
        $("chapter-focus-dialog").addEventListener("close", () => { if (!$("chapter-focus-dialog").open) leaveFocus(); });
        document.addEventListener("keydown", event => {
          if (event.key !== "F8" || event.defaultPrevented || event.repeat || event.isComposing || event.keyCode === 229 ||
              event.altKey || event.ctrlKey || event.metaKey || event.shiftKey || $("view-chapters").classList.contains("hidden") ||
              document.querySelector("dialog[open]:not(#chapter-focus-dialog), .mobile-menu-open") || $("chapter-focus-toggle").disabled) return;
          event.preventDefault();
          if (focusSession) leaveFocus(); else enterFocus();
        });
        $("rewrite-text-selection").addEventListener("click", openSelection);
        for (const event of ["select", "selectionchange", "keyup", "pointerup"]) editorText().addEventListener(event, syncSelection);
        $("selection-form").addEventListener("submit", submitSelection);
        for (const id of ["cancel-selection", "close-selection"]) $(id).addEventListener("click", () => $("selection-dialog").close());
        $("selection-dialog").addEventListener("close", () => {
          if ($("selection-dialog").open) return;
          scopedRewrite = null;
          $("selection-quote").textContent = $("selection-instruction").value = "";
        });
        $("chapter-read-tab").addEventListener("click", () => setEditorMode(false));
        $("chapter-edit-tab").addEventListener("click", () => setEditorMode(true));
        for (const region of ["directory", "reader", "editor", "feedback"]) $("chapter-jump-" + region).addEventListener("click", () => jumpToRegion(region));
        for (const [field, id] of Object.entries(fields)) $(id).addEventListener("input", () => {
          if (!current?.loaded || saving || backupReadFailed) return;
          current.value[field] = listFields.includes(field) ? $(id).value.split("\n").map((line) => line.trim()).filter(Boolean) : $(id).value;
          backupDraft();
          message(persistentDrafts ? "正在本机暂存草稿……" : "有未保存修改，切换章节或项目时会在此工作台保留草稿。");
          syncDisabled();
        });
        $("save-chapter-plan").addEventListener("click", () => saveEdits(true));
        $("save-chapter-content").addEventListener("click", () => saveEdits(false));
        $("reset-chapter-edits").addEventListener("click", async () => {
          if (!current?.loaded || saving) return;
          current.value = structuredClone(current.base);
          backupDraft();
          flushBackups();
          fillEditor();
          message(pendingBackups.has(key) ? "编辑器已还原，本机旧草稿尚未清除，请重试。" : "已恢复为最近读取或保存的内容。");
          syncDisabled();
          await loadEditor({ force: true });
        });
        $("reload-chapter-versions").addEventListener("click", () => loadVersions({ force: true }));
        $("compare-chapter-version").addEventListener("click", () => {
          const version = versions.find(item => item.id === selectedVersion && !item.active);
          if (original && version) comparison.open(getContext().chapter, original, version, exactOriginalHash(), getContext().directory);
        });
        $("apply-chapter-version").addEventListener("click", applyVersion);
        $("sync-chapter-revisions").addEventListener("click", syncRevisions);
        $("select-rewrite-chapters").addEventListener("click", () => {
          const chosen = new Set(selectedNumbers());
          for (const chapter of getFilteredChapters().filter(canRewrite)) {
            if (chosen.size >= 100) break;
            chosen.add(chapter.number);
          }
          selection().chapters = chosen;
          repaint();
        });
        $("clear-rewrite-chapters").addEventListener("click", () => { selection().chapters.clear(); repaint(); });
        $("chapter-feedback").addEventListener("input", () => { selection().instruction = $("chapter-feedback").value; });
        $("rewrite-auto-apply").addEventListener("change", () => { selection().autoApply = Boolean($("rewrite-auto-apply").checked); });
        $("restore-local-chapter-draft").addEventListener("click", () => resolveBackup(true));
        $("discard-local-chapter-draft").addEventListener("click", () => resolveBackup(false));
        $("retry-chapter-draft-backup").addEventListener("click", flushBackups);
        $("retry-read-chapter-draft").addEventListener("click", () => loadEditor({ force: true, retryBackup: true }));
        if (persistentDrafts) {
          window.addEventListener("pagehide", flushBackups);
          window.addEventListener("beforeunload", event => {
            if (!flushBackups() && desktopDrafts) {
              event.preventDefault();
              event.returnValue = false;
            }
          });
          document.addEventListener("visibilitychange", () => { if (document.hidden) flushBackups(); });
        }
      }

      return { sync, syncDisabled, chapterRow, renderReading, rewrite, onResult, bindEvents, loadEditor, loadVersions, saveEdits, applyVersion, selectVersion, setEditorMode, jumpToRegion, showEvidence, leaveFocus };
    },
  };
})();
