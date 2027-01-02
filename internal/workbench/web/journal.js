// Only fixed application icons can provide SVG markup.
const rewindIcon = (() => {
  const paths = {
    search: "M10.5 3a7.5 7.5 0 1 0 0 15 7.5 7.5 0 1 0 0-15M16 16l5 5",
    prev: "M15 5l-7 7 7 7",
    next: "M9 5l7 7-7 7",
    up: "M5 15l7-7 7 7",
    down: "M5 9l7 7 7-7",
    arrow: "M3.5 12h17M14 5.5l6.5 6.5-6.5 6.5",
    back: "M20 12H3.5M10 5.5 3.5 12l6.5 6.5",
    edit: "M14.5 5.5l4 4M4 20l4.8-1L21 6.9a1.5 1.5 0 0 0 0-2.1L19.2 3a1.5 1.5 0 0 0-2.1 0L5 15.2 4 20z",
    check: "M5 12l4 4L19 6",
    plus: "M5 12h14M12 5v14",
    cross: "M6 6l12 12M6 18 18 6",
    rewind: "M3 4v6h6m-6 0a9 9 0 1 1 1 7",
    eye: "M2 12Q12-3 22 12 12 27 2 12ZM9 12a3 3 0 1 0 6 0 3 3 0 0 0-6 0",
    hide: "M3 3l18 18M6 7q-2 1-4 5Q9 23 16 18M10 4.5Q16 3 22 12l-3 4M9 10a3 3 0 0 0 4 5",
    calendar: "M5 5h14a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7a2 2 0 0 1 2-2ZM3 10h18M8 3v4m8-4v4",
    pause: "M8 5v14m8-14v14",
    play: "M7 4.8 19 12 7 19.2z",
    spark: "M3 18l5-9 4 5 5-8 4 5",
    list: "M8 6h13m-13 6h13m-13 6h13M3.5 6h.3m-.3 6h.3m-.3 6h.3",
    tune: "M3 7h8m5 0h5M3 17h3m5 0h10M16 7a2.5 2.5 0 1 1-5 0 2.5 2.5 0 0 1 5 0ZM11 17a2.5 2.5 0 1 1-5 0 2.5 2.5 0 0 1 5 0Z",
  };
  return (name) =>
    `<svg class="ico i-${name}" viewBox="0 0 24 24" aria-hidden="true"><path d="${paths[name]}"/></svg>`;
})();

function journalDrafts({ saveJournalNote, reviewTradeKey, showToast, onChange, onError }) {
  // Keep drafts in this tab only. Serialize requests per closing, including when
  // the writer moves to another trade while the first request is in flight.
  const pending = new Map();
  let stopped = false;
  function edit(trade, value, composing) {
    if (stopped) return;
    const key = reviewTradeKey(trade);
    let draft = pending.get(key);
    if (!draft) {
      draft = { trade };
      pending.set(key, draft);
    }
    clearTimeout(draft.timer);
    Object.assign(draft, { value, composing, error: "" });
    if (!composing) draft.timer = setTimeout(() => flush(key), 650);
    onChange(key);
  }
  async function flush(key, retry = false) {
    const draft = pending.get(key);
    if (!draft || stopped) return true;
    clearTimeout(draft.timer);
    if (draft.saving) return draft.saving;
    if (draft.error && !retry) return false;
    draft.error = "";
    draft.saving = (async () => {
      try {
        while (!stopped && !draft.composing) {
          const text = draft.value.trim();
          if (Array.from(text).length > 300) throw Error("笔记最多 300 个字");
          await saveJournalNote(draft.trade, text);
          if (draft.value.trim() === text) {
            pending.delete(key);
            return true;
          }
        }
        return false;
      } catch (e) {
        if (!stopped) {
          draft.error = e.message;
          onError(key, draft.trade);
        }
        return false;
      }
    })();
    onChange(key);
    const ok = await draft.saving;
    draft.saving = null;
    if (!stopped) onChange(key, ok);
    return ok;
  }
  function flushAll() {
    return Promise.all(Array.from(pending.keys(), (key) => flush(key))).then((results) => results.every(Boolean));
  }
  // A workspace switch changes the server session. Finish the old write first.
  document.addEventListener(
    "click",
    async (event) => {
      const button = event.target.closest("[data-logout],#switch-space");
      if (!button || !pending.size || stopped) return;
      event.preventDefault();
      event.stopImmediatePropagation();
      button.disabled = true;
      const ok = await flushAll();
      button.disabled = false;
      if (stopped) return;
      if (ok && !pending.size) button.click();
      else showToast("有未保存的笔记，请回到日志重试。");
    },
    true,
  );
  document.addEventListener("visibilitychange", () => {
    if (document.hidden) flushAll();
  });
  window.addEventListener("beforeunload", (event) => {
    if (stopped || !pending.size) return;
    event.preventDefault();
    event.returnValue = true;
  });
  function stop() {
    stopped = true;
    for (const draft of pending.values()) clearTimeout(draft.timer);
    pending.clear();
  }
  window.addEventListener("huikan-session-ended", stop);
  window.addEventListener("pagehide", stop);
  function discard(key) {
    const draft = pending.get(key);
    if (!draft?.error || draft.saving) return false;
    clearTimeout(draft.timer);
    pending.delete(key);
    return true;
  }
  return {
    edit, flush, discard,
    get: (key) => pending.get(key),
    failed: () => Array.from(pending.keys()).find((key) => pending.get(key).error),
  };
}

function setupJournal({
  statistics,
  $,
  apiRequest,
  escapeHTML: esc,
  hasOptionDetails,
  holdingDays,
  calcPnl,
  money,
  localDateString,
  reviewTradeKey: keyOf,
  saveJournalNote,
  saveRating,
  ratingOptions,
  savingRatings,
  ratingDraft,
  openTagEditor,
  demo,
  openModal,
  navigateView,
  showToast,
  spySymbolPattern,
  getState,
  transactionRows,
  showChart,
  groups,
}) {
  const root = $("#log-view"),
    archive = $("#calendar-view"),
    icon = rewindIcon;
  const autoNotes = new Set(["IBKR 导入", "IBKR 已实现盈亏 · 缺开仓明细", "IBKR 已实现盈亏 · 行权或指派"]);
  const lots = (trade) => trade.lots || [trade];
  const noteOf = (trade) =>
    trade.reviewNote ??
    (trade.ibkrCloseId
      ? [
          ...new Set(
            lots(trade)
              .map((l) => l.note)
              .filter((t) => t && !autoNotes.has(t)),
          ),
        ].join("\n")
      : trade.note || "");
  const contract = (t) => t.group?.automatic ? "自动分组 · " + t.lots.length + " 个批次" : t.group ? t.members.length + " 次平仓" :
    hasOptionDetails(t) ? `${t.strike} ${t.optionType === "put" ? "Put" : "Call"}` : "旧版记录";
  const pnlText = (value) =>
    value == null ? "—" : (value >= 0.005 ? "+" : "") + money(Math.abs(value) < 0.005 ? 0 : value);
  const tone = (value) => (value >= 0.005 ? "good" : value <= -0.005 ? "loss" : "");
  const dayLabel = (date) => `${Number(date.slice(5, 7))} 月 ${Number(date.slice(-2))} 日`;
  const md = (date) => date.slice(5).replace("-", "/");
  let page = "",
    rows = [],
    key = "",
    showMember = false, parent,
    current,
    onlyUnrated = false,
    revealed = false;
  let replay, statusTimer, focusSearch = false;
  const draftKey = t => t && JSON.stringify([keyOf(t), t.tradeTarget || ""]);
  const drafts = journalDrafts({
    saveJournalNote,
    reviewTradeKey: draftKey,
    showToast,
    onChange: paintSaveStatus,
    onError: (id, trade) => {
      if (id !== draftKey(current) || page !== "journal") showToast(`${trade.asset} 笔记未保存，请在日志中重试。`);
    },
  });
  const calendar = createReviewCalendar({
    statistics,
    archive,
    rows: () => rows,
    esc,
    note: (trade) => drafts.get(draftKey(trade))?.value ?? noteOf(trade),
    keyOf,
    contract,
    pnlText,
    tone,
    dayLabel,
    md,
    calcPnl,
    localDateString,
    demo,
    groups,
    open: (tradeKey) => {
      select(tradeKey);
      navigateView("journal");
    },
  });

  function readRows() {
    rows = transactionRows().sort((a, b) => b.date.localeCompare(a.date));
    const find = ref => rows.find(t => keyOf(t) === ref || t.group?.members.includes(ref));
    const row = find(key) || (current?.group && find(current.group.members[0])) || rows[0];
    parent = showMember && row?.group?.members.includes(key) ? row : null;
    if (parent) rows = [parent.members.find(m => keyOf(m) === key)];
    current = parent ? rows[0] : row;
    key = current ? keyOf(current) : "";
  }
  function select(next, single = false) {
    showMember = single;
    key = next;
    onlyUnrated = false;
  }
  function enter(next) {
    if (page === "journal") drafts.flush(draftKey(current));
    replay?.destroy();
    replay = undefined;
    page = next;
    if (page !== "journal") showMember = false;
    if (page !== "calendar") focusSearch = false;
    if (page !== "journal") root.replaceChildren();
    if (page !== "calendar") archive.replaceChildren();
    refresh();
  }
  function refresh() {
    if (page !== "journal" && page !== "calendar") return;
    const target = page === "journal" ? root : archive;
    const { loaded, error } = getState();
    if (!loaded || error) {
      target.innerHTML = `<p class="journal-state" role="status">${esc(error || "正在读取交易记录…")}</p>`;
      return;
    }
    readRows();
    if (page === "calendar") {
      calendar.render();
      if (focusSearch) {
        const field = $("#journal-query");
        field.focus({ preventScroll: true });
        // On phones the month grid precedes the input and the keyboard covers
        // the bottom of the screen. Scroll after the page switch has finished.
        if (window.matchMedia("(max-width: 680px)").matches)
          requestAnimationFrame(() => {
            if (field === document.activeElement) field.scrollIntoView({ block: "start" });
          });
      }
      focusSearch = false;
    } else display();
  }
  function refreshReview() {
    if (page !== "journal" && page !== "calendar") return;
    readRows();
    if (page === "calendar") calendar.render();
    else if (current && $("#journal-rating")) paintReview();
  }
  function search() {
    focusSearch = true;
    calendar.search();
    navigateView("calendar");
  }
  function paintSaveStatus(id, saved = false) {
    if (page !== "journal" || !$("#note-status")) return;
    const failed = drafts.failed();
    const recover = $("#journal-recover");
    recover.hidden = !failed || failed === draftKey(current);
    if (id !== draftKey(current)) return;
    const status = $("#note-status"),
      draft = drafts.get(id);
    clearTimeout(statusTimer);
    status.textContent = draft?.error
      ? `未保存 · ${draft.error}`
      : draft?.saving
        ? "正在保存…"
        : saved
          ? "已保存"
          : "";
    status.classList.toggle("loss", !!draft?.error);
    $("#retry-note").hidden = $("#discard-note").hidden = !draft?.error;
    if (saved)
      statusTimer = setTimeout(() => {
        status.textContent = "";
      }, 1800);
  }
  function fitNote() {
    const field = $("#words");
    if (!field) return;
    const length = Array.from(field.value).length;
    field.classList.toggle("prose", length > 48 || field.value.split("\n").length > 3);
    field.style.height = "0";
    field.style.height = field.scrollHeight + "px";
    $("#cnt").textContent = length + " / 300";
    $("#cnt").classList.toggle("loss", length > 300);
  }
  if (window.ResizeObserver) new ResizeObserver(fitNote).observe(root);
  function bindNote(t) {
    const field = $("#words"),
      id = draftKey(t);
    field.value = drafts.get(id)?.value ?? noteOf(t);
    fitNote();
    if (demo) return;
    field.onfocus = () => {
      $("#cnt").hidden = false;
    };
    field.onblur = () => {
      $("#cnt").hidden = true;
      drafts.flush(id);
    };
    field.oninput = (e) => {
      fitNote();
      drafts.edit(t, field.value, e.isComposing);
    };
    field.oncompositionend = () => drafts.edit(t, field.value, false);
    field.onkeydown = (e) => {
      if (e.key === "Enter" && (e.ctrlKey || e.metaKey)) field.blur();
    };
    paintSaveStatus(id);
  }
  function sequence() {
    return onlyUnrated ? rows.filter((t) => !t.rating || keyOf(t) === key) : rows;
  }
  function paintReview() {
    const t = current,
      id = keyOf(t),
      busy = savingRatings.has(id);
    const focused = document.activeElement?.dataset.grade;
    $("#journal-rating").innerHTML =
      `<span>执行评级</span>` +
      ratingOptions
        .slice(1)
        .map(([r, title]) => {
          const selected = r === (ratingDraft(t)?.rating ?? t.rating);
          return `<button data-grade="${r}" aria-pressed="${selected}" title="${demo ? "示例只读" : selected ? "取消评级" : title}" ${busy || demo ? "disabled" : ""}><b>${r}</b><span>${title.split(" · ")[1]}</span></button>`;
        })
        .join("");
    if (ratingDraft(t)) {
      const warning = document.createElement("button");
      warning.dataset.log = "retry-rating";
      warning.className = "hot";
      warning.textContent = "评级未保存 · 重试";
      warning.disabled = busy;
      $("#journal-rating").append(warning);
    }
    if (focused && !busy) root.querySelector(`[data-grade="${focused}"]`)?.focus({ preventScroll: true });
    const tags = (t.tags || [])
      .map(
        (tag) =>
          `<button data-log="tags" title="${tag.kind === "repeat" ? "值得重复" : "需要改进"}" ${demo ? "disabled" : ""}><span>#</span>${esc(tag.name)}</button>`,
      )
      .join("");
    $("#journal-tags").innerHTML =
      tags +
      (demo
        ? ""
        : `<button data-log="tags" class="addtag" aria-label="编辑复盘标签">${icon("plus")}${tags ? "" : "标签"}</button>`);
    const list = sequence(),
      index = list.indexOf(t),
      pending = rows.filter((t) => !t.rating).length;
    const end = index === list.length - 1;
    $("#journal-turn").innerHTML = `
      <div class="turnleft flex">
        <button class="action" data-log="calendar" aria-label="按日查看交易">${icon("calendar")}第 ${index + 1} / ${list.length} 笔</button>
        <button class="action pending" data-log="pending" aria-pressed="${onlyUnrated}" ${!onlyUnrated && !pending ? "disabled" : ""}>
          ${onlyUnrated ? "取消筛选" : pending ? `未评 ${pending} 笔` : "已全部评级"}
        </button>
      </div>
      <div class="turnright flex">
        <button class="icononly" data-log="prev" aria-label="上一笔" ${index < 1 ? "disabled" : ""}>${icon("back")}</button>
        <button class="darkBtn" data-log="${end ? "calendar" : "next"}">${end ? "回到日历" : onlyUnrated ? "下一笔未评" : "下一笔"}${icon("arrow")}</button>
      </div>`;
  }
  function paintOutcome() {
    const t = current,
      days = holdingDays(t),
      pnl = calcPnl(t);
    const held =
      days !== null ? `持有 ${days} 天` : t.lots && t.lots.every((l) => l.openDate) ? "分批开仓" : "缺开仓日";
    $("#outcome").innerHTML = revealed
      ? pnl === null
        ? t.group && t.knownNetPnL != null ? `已知小计 ${pnlText(t.knownNetPnL)} · 另有 ${t.missingCount} 次未知` : "期权资料不全 · 盈亏未知"
        : `已实现净盈亏 <b class="num ${tone(pnl)}">${pnlText(pnl)}</b>`
      : `${held}<span class="tinysep"></span>盈亏已隐藏`;
    $("#log-fills").innerHTML = details(t);
  }
  function details(t) {
    if (t.group?.automatic) return details(t.members[0]);
    if (t.group) return t.members.map(m => `
      <details class="unit-detail"><summary>${esc(m.asset)} ${esc(contract(m))} · ${m.side === "long" ? "买入" : "卖出"} ${m.quantity} 张
        ${revealed ? " · " + pnlText(calcPnl(m)) : ""}</summary>
        ${details(m)}
      </details>`).join("");
    const valid = hasOptionDetails(t);
    const line = (date, label, count, value) =>
      `<div class="row fillrow"><time>${esc(date || "—")}</time><span>${label}</span><span>${count.toLocaleString("zh-CN")} 张</span><b class="num">${value}</b></div>`;
    const opens = lots(t)
      .map((l) => {
        const price = valid && !Number.isFinite(l.ibkrRealized) && l.entry > 0 ? money(l.entry) : "—";
        const original = l.ibkrCloseId && l.note ? `<div class="fees">${esc(l.note)}</div>` : "";
        return line(l.openDate, l.side === "long" ? "买入开仓" : "卖出开仓", l.quantity, price) + original;
      })
      .join("");
    const fee = t.feesUSD;
    const broker = lots(t).some((l) => Number.isFinite(l.ibkrRealized));
    return `<div class="row"><b>${esc(t.asset)} ${esc(contract(t))}</b><span>${valid ? `到期 ${esc(t.expiration)} · USD` : "期权资料不全"}</span></div>
      ${opens}${line(t.date, t.side === "long" ? "卖出平仓" : "买入平仓", t.quantity, !valid ? "—" : revealed ? money(t.exit) : "已隐藏")}
      <div class="row"><span class="fees">${valid ? `每张乘数 ${t.multiplier} · 单位权利金 · ${fee < 0 ? "净返佣" : "手续费"} ${fee == null ? "—" : money(Math.abs(fee))}` : "币种未知，未计入统计"}${broker ? " · 盈亏按券商已实现值" : ""}</span>
        ${spySymbolPattern.test(t.asset.toUpperCase()) ? `<button class="action" data-log="chart" data-symbol="${esc(t.asset)}">买卖点 ${icon("arrow")}</button>` : ""}
      </div>`;
  }
  function display() {
    replay?.destroy();
    replay = undefined;
    revealed = false;
    const t = current;
    if (!t) {
      root.innerHTML = `<div class="journal-state">
        ${icon("rewind")}<h1>还没有平仓记录</h1>
        ${
          demo
            ? "<p>示例空间暂无交易。</p>"
            : `<p>记下第一笔交易，回看从开仓到平仓的每一步。</p>
          <div class="flex"><button data-log="create" class="darkBtn">${icon("plus")}记录交易</button><button data-log="import" class="action">导入 IBKR 报表 ${icon("arrow")}</button></div>
          ${groups ? '<button data-log="groups" class="action">按组查看历史</button>' : ''}`
        }
      </div>`;
      return;
    }
    const date = new Date(t.date + "T00:00:00");
    const day = Number.isNaN(+date) ? "" : date.toLocaleDateString("zh-CN", { weekday: "short" });
    const pastYear = t.date.slice(0, 4) !== localDateString().slice(0, 4);
    root.innerHTML = `<article class="entry">
      ${groups ? groups.switcher(t.date) : ""}
      ${parent ? `<button class="action" data-log="parent">${icon("back")} 返回整组 · ${esc(parent.title)}</button>` : ""}
      ${t.group ? `<div class="unit-heading"><span class="rg-symbol">组</span><h1>${esc(t.title)}</h1></div>` : ""}
      <div class="entryhead row">
        <div class="identity flex"><${t.group ? "b" : "h1"} class="num">${esc(t.asset)}</${t.group ? "b" : "h1"}><span class="contract num">${esc(contract(t))}</span><span class="tinysep"></span><span class="trDir">${!t.side ? "多空组合" : t.side === "long" ? "买入" : "卖出"} ${t.quantity.toLocaleString("zh-CN")} 张</span></div>
        <button class="action whendate" data-log="date" aria-label="查看 ${esc(t.date)} 的平仓记录">${icon("calendar")}<span>${pastYear ? esc(t.date.slice(0, 4)) + " 年 " : ""}${dayLabel(t.date)} <span class="weekday">${day}</span></span>${icon("down")}</button>
      </div>
      <div class="noteblock">
        <textarea id="words" rows="2" aria-label="复盘笔记" aria-describedby="cnt note-status" placeholder="${demo ? "暂无复盘笔记" : "这笔交易，最值得记住的是什么？"}" spellcheck="false" ${demo ? "readonly" : ""}></textarea>
        ${demo ? "" : `<button class="editword icononly" data-log="write" aria-label="编辑复盘笔记" title="编辑复盘笔记">${icon("edit")}</button>`}
        <small id="cnt" hidden></small>
      </div>
      <div class="note-feedback">
        <span id="note-status" role="status"></span>
        <button id="retry-note" class="hot" data-log="retry" hidden>重试</button>
        <button id="discard-note" data-log="discard" hidden>放弃修改</button>
        <button id="journal-recover" class="hot" data-log="recover" hidden>查看未保存的笔记</button>
      </div>
      <div class="judgement">
        <div class="grades" id="journal-rating" role="group" aria-label="执行评级"></div>
        <div class="tagline" id="journal-tags"></div>
      </div>
      ${t.group ? `<div class="unit-charts">
        ${t.assets.length > 1 ? `<label>图表 <select id="journal-symbol">${t.assets.map(a => `<option>${esc(a)}</option>`).join("")}</select></label><span>按标的看图，整组复盘</span>` : ""}
        <button type="button" class="action" data-log="chart">整组买卖点 ${icon("arrow")}</button>
      </div>` : ""}
      <div id="log-replay"></div>
      <div class="row filmfoot">
        <button class="action" data-log="details" aria-expanded="false" aria-controls="log-fills">${icon("list")}成交明细${icon("down")}</button>
        <span id="outcome" aria-live="polite"></span>
      </div>
      <div class="fills" id="log-fills" hidden></div>
      <div id="log-follow"></div>
      <div class="turn row" id="journal-turn"></div>
    </article>`;
    bindNote(t);
    paintReview();
    paintOutcome();
    const symbol = $("#journal-symbol");
    if (symbol) symbol.onchange = () => {
      replay?.destroy();
      revealed = false;
      paintOutcome();
      playSymbol(t, symbol.value);
    };
    playSymbol(t, symbol?.value);
  }
  function playSymbol(t, asset) {
    replay = createJournalReplay({
      $,
      trade: asset ? { ...t, asset, lots:t.lots.filter(l => l.asset === asset) } : t,
      apiRequest,
      esc,
      md,
      money,
      localDateString,
      spySymbolPattern,
      onReveal: (value) => {
        revealed = value;
        paintOutcome();
      },
    });
  }
  root.addEventListener("click", async (event) => {
    const btn = event.target.closest("button");
    if (!btn || btn.disabled) return;
    const action = btn.dataset.log;
    if (action === "groups" && groups) {
      const previous = key;
      if (!await drafts.flush(draftKey(current)) || previous !== key || page !== "journal") return;
      return groups.open(current?.date || groups.today(), { focus: key });
    }
    if (action === "create") return openModal();
    if (action === "import") return navigateView("import", "journal");
    if (!current) return;
    if (btn.dataset.grade && !demo)
      return saveRating(current, btn.dataset.grade === (ratingDraft(current)?.rating ?? current.rating) ? "" : btn.dataset.grade);
    switch (action) {
      case "write":
        $("#words").focus();
        break;
      case "retry-rating":
        if (ratingDraft(current)) saveRating(current, ratingDraft(current).rating);
        break;
      case "retry":
        drafts.flush(draftKey(current), true);
        break;
      case "discard":
        if (window.confirm("放弃未保存的修改，恢复上次保存的笔记？") && drafts.discard(draftKey(current))) {
          readRows();
          bindNote(current);
        }
        break;
      case "recover":
        drafts.flush(draftKey(current));
        recoverDraft();
        break;
      case "tags":
        if (!demo) openTagEditor(current);
        break;
      case "parent":
        drafts.flush(draftKey(current));
        select(keyOf(parent));
        refresh();
        break;
      case "chart":
        showChart(key, btn.dataset.symbol || $("#journal-symbol")?.value);
        break;
      case "signal":
        navigateView("leaps");
        break;
      case "calendar":
      case "date":
        calendar.select(current.date, action === "date");
        navigateView("calendar");
        break;
      case "details": {
        const el = $("#log-fills");
        el.hidden = !el.hidden;
        btn.setAttribute("aria-expanded", String(!el.hidden));
        btn.innerHTML = icon("list") + "成交明细" + icon(el.hidden ? "down" : "up");
        break;
      }
      case "prev":
      case "next":
      case "pending": {
        const list = sequence();
        const next =
          action === "pending"
            ? onlyUnrated
              ? current
              : rows.find((t) => !t.rating)
            : list[list.indexOf(current) + (action === "prev" ? -1 : 1)];
        if (!next) return;
        if (action === "pending") onlyUnrated = !onlyUnrated;
        if (next === current) {
          paintReview();
          return;
        }
        drafts.flush(draftKey(current));
        current = next;
        key = keyOf(next);
        display();
        root.scrollIntoView({ block: "start", behavior: "instant" });
        break;
      }
    }
  });
  window.addEventListener("huikan-session-ended", () => {
    page = "";
    rows = [];
    current = undefined;
    replay?.destroy();
    root.replaceChildren();
    archive.replaceChildren();
  });
  function recoverDraft() {
    const id = drafts.failed();
    const matched = rows.find(t => draftKey(t) === id);
    if (matched) {
      select(keyOf(matched));
      refresh();
      return;
    }
    const original = drafts.get(id);
    if (!original) return;
    const dialog = document.createElement("dialog");
    dialog.className = "stale-note";
    dialog.innerHTML = `<h2>原交易已变化</h2><p>以下笔记只在当前页面保留，可手动复制。</p>
      <textarea aria-label="未保存的原笔记" readonly></textarea>
      <form method="dialog"><button value="discard">放弃修改</button><button value="close">关闭</button></form>`;
    dialog.querySelector("textarea").value = original.value;
    root.append(dialog);
    dialog.onclose = () => {
      if (dialog.returnValue === "discard" && confirm("放弃这份未保存的笔记？")) drafts.discard(id);
      dialog.remove();
      paintSaveStatus(draftKey(current));
    };
    dialog.showModal();
  }
  async function beforeTradeChange(trade) {
    const id = draftKey(rows.find(t => keyOf(t) === keyOf(trade)) || trade);
    if (await drafts.flush(id)) return true;
    showToast("这笔交易的复盘笔记尚未保存，请打开日志重试或放弃修改。");
    return false;
  }
  return { enter, refresh, refreshReview, search, select, beforeTradeChange };
}

function createReviewCalendar({
  statistics,
  archive,
  rows,
  esc,
  note,
  keyOf,
  contract,
  pnlText,
  tone,
  dayLabel,
  md,
  calcPnl,
  localDateString,
  demo,
  groups,
  open,
}) {
  const icon = rewindIcon;
  let month = "",
    date = "",
    filter = "all",
    query = "",
    showProfit = false,
    acrossMonths = false,
    limit = 40;
  const target = (id) => archive.querySelector("#" + id);
  // The grid may have only 40 px per day. Keep the exact USD amount in the
  // accessible description, the selected-day total and the transaction list.
  const shortAmount = new Intl.NumberFormat("en-US", {
    notation: "compact",
    maximumSignificantDigits: 3,
    signDisplay: "exceptZero",
  });
  const gridAmount = (value) =>
    value == null ? "—" : shortAmount.format(Math.sign(value) * Math.round(Math.abs(value) * 100) / 100);
  const filters = [
    ["all", "全部"],
    ["pending", "未评"],
    ["A", "A"],
    ["B", "B"],
    ["C", "C"],
  ];
  function chooseMonth(value) {
    month = value;
    date = "";
    acrossMonths = false;
    limit = 40;
  }
  function select(value, oneDay) {
    chooseMonth(value.slice(0, 7));
    date = oneDay ? value : "";
    query = "";
    filter = "all";
  }
  function search() {
    date = "";
    query = "";
    filter = "all";
    acrossMonths = true;
    limit = 40;
  }
  function render() {
    if (!month) month = rows()[0]?.date.slice(0, 7) || localDateString().slice(0, 7);
    archive.innerHTML = `<div class="archive">
      <div class="row monthline">
        <div class="flex calendar-tools">
          <h1 id="calendar-month" aria-live="polite"></h1>
          <button class="icononly" data-cal="prev" id="calendar-prev" aria-label="上个月">${icon("prev")}</button>
          <button class="icononly" data-cal="next" id="calendar-next" aria-label="下个月">${icon("next")}</button>
          <button class="action" data-cal="today" id="calendar-today">本月</button>
        </div>
        <button data-cal="profit" class="action"></button>
      </div>
      <div class="archgrid">
        <div class="monthview">
          <div class="calendarGrid" id="calendar-grid"></div>
          <div class="keynotes"><span><i class="di pending"></i>有待评交易</span><span><i class="di done"></i>已全部评级</span></div>
          <div class="month-total" id="calendar-total" aria-live="polite" hidden></div>
        </div>
        <div class="jIndex">
          <div class="qwrap flex">${icon("search")}<input type="search" id="journal-query" aria-label="搜索标的、笔记或标签" placeholder="${groups ? "搜索组名、标的、笔记或标签" : "搜索标的、笔记或标签"}" autocomplete="off" maxlength="100">
          <button data-cal="scope" class="action"></button></div>
          <div id="matches" aria-live="polite"></div>
        </div>
      </div>
    </div>`;
    const field = target("journal-query");
    field.value = query;
    field.oninput = () => {
      query = field.value;
      limit = 40;
      update();
    };
    update();
  }
  function total(period, label) {
    const summary = statistics(period);
    const amount = summary?.knownNetPnLUSD ?? null;
    const missing = summary?.missingTradeCount || 0;
    return `${label}${missing ? "（已知小计）" : ""} <strong class="${tone(amount)}">${pnlText(amount)}</strong>${missing ? ` · ${missing} 笔资料不全` : ""}`;
  }
  function update() {
    const [year, m] = month.split("-").map(Number);
    const today = localDateString();
    target("calendar-month").innerHTML = `${m} 月<small>${year}</small>`;
    target("calendar-next").disabled = month >= today.slice(0, 7);
    target("calendar-prev").disabled = month <= "0001-01";
    const toggle = archive.querySelector('[data-cal="profit"]');
    toggle.setAttribute("aria-pressed", String(showProfit));
    toggle.innerHTML = icon(showProfit ? "hide" : "eye") + (showProfit ? "隐藏" : "显示") + "盈亏";
    const scope = archive.querySelector('[data-cal="scope"]');
    scope.textContent = acrossMonths ? "全部月份" : date ? md(date) : "当月";
    scope.title = acrossMonths ? "仅看当月" : "搜索全部月份";
    scope.setAttribute("aria-pressed", String(acrossMonths));
    scope.setAttribute("aria-label", scope.title);
    const data = rows(),
      byDate = new Map();
    const monthly = data.filter((t) => t.date.startsWith(month + "-"));
    for (const t of monthly) {
      if (!byDate.has(t.date)) byDate.set(t.date, []);
      byDate.get(t.date).push(t);
    }
    const terms = query.trim().toLocaleLowerCase().split(/\s+/);
    const matchesText = (t) => {
      if (!terms[0]) return true;
      const text = [
        t.title,
        ...(t.members || []).map(m => [m.asset,contract(m),m.expiration].join(" ")),
        t.asset,
        contract(t),
        t.date,
        t.expiration,
        note(t),
        ...(t.tags || []).map((l) => "#" + l.name),
      ]
        .join(" ")
        .toLocaleLowerCase();
      return terms.every((term) => text.includes(term));
    };
    const matchesGrade = (t) => filter === "all" || (filter === "pending" ? !t.rating : filter === t.rating);
    const start = (new Date(month + "-01T00:00:00").getDay() + 6) % 7;
    const days = new Date(Date.UTC(year, m, 0)).getUTCDate();
    let cells =
      [..."一二三四五六日"].map((w) => `<div class="head">${w}</div>`).join("") + "<span></span>".repeat(start);
    for (let d = 1; d <= days; d++) {
      const when = month + "-" + String(d).padStart(2, "0");
      const items = byDate.get(when) || [];
      const todayAttr = when === today ? 'aria-current="date"' : "";
      if (!items.length) {
        cells += `<span class="digit void" ${todayAttr}><span>${d}</span></span>`;
        continue;
      }
      const summary = statistics(when), pending = summary.unratedCount, value = summary.knownNetPnLUSD;
      const muted = items.some((t) => matchesGrade(t) && matchesText(t)) ? "" : " mutedday";
      const desc =
        `${dayLabel(when)}，${items.length} 笔，${pending} 笔未评` +
        (showProfit ? `，${summary.missingTradeCount ? "已知小计" : "净盈亏"} ${pnlText(value)}` : "");
      cells += `<button class="calendar-day has-trades digit${muted}" data-day="${when}" ${todayAttr} aria-label="${desc}" title="${desc}" aria-pressed="${when === date}">
        <span>${d}</span><i class="di ${pending ? "pending" : "done"}"></i>
        ${showProfit ? `<small class="num ${tone(value)}">${gridAmount(value)}</small>` : ""}</button>`;
    }
    const grid = target("calendar-grid");
    grid.classList.toggle("with-profit", showProfit);
    grid.innerHTML = cells;
    const totals = target("calendar-total");
    totals.hidden = !showProfit;
    totals.innerHTML = showProfit
      ? `${total(month, "当月净盈亏")}${date ? "<br>" + total(date, md(date)) : ""}<p>按平仓日统计 · 美元 · 含当日全部交易<br>日历显示约数，点日期查看完整金额</p>`
      : "";
    const records = (date ? byDate.get(date) || [] : acrossMonths ? data : monthly).filter(matchesText);
    const list = records.filter(matchesGrade);
    const controls = filters
      .map(
        ([id, label]) =>
          `<button data-filter="${id}" aria-pressed="${id === filter}">${label}${id === "pending" ? `<b>${records.filter((t) => !t.rating).length}</b>` : ""}</button>`,
      )
      .join("");
    target("matches").innerHTML =
      (groups && date ? `<div class="rg-calendar"><span>${esc(date)} · 美东 · ${byDate.get(date)?.length || 0} 笔</span><button data-cal="groups">整理分组 ${icon("arrow")}</button></div>` : "") +
      `<div class="archFilter row">
      <div class="tabList" role="group" aria-label="按执行评级筛选">${controls}</div>
      ${date ? `<button class="action" data-cal="clear" aria-label="清除所选日期">${dayLabel(date)}${icon("cross")}</button>` : `<small class="small">${list.length} 笔</small>`}
    </div>` +
      (list.length
        ? list
            .slice(0, limit)
            .map((t) => {
              const value = calcPnl(t),
                text = note(t);
              return `<button class="daymatch" data-open="${esc(keyOf(t))}">
        <time datetime="${esc(t.date)}">${acrossMonths ? esc(t.date) : esc(md(t.date))}</time>
        <span class="desc">
          ${t.group ? `<span class="unit-name"><span class="rg-symbol">组</span> ${esc(t.title)}</span>` : ""}
          <span class="personal${text ? "" : " subtle"}">${text ? esc(text) : demo ? "暂无复盘笔记" : "写下这笔交易的想法…"}</span>
          <span class="symbol"><b>${esc(t.asset)} ${esc(contract(t))}</b>${t.tags?.length ? `<span># ${t.tags.map((tag) => esc(tag.name)).join("　# ")}</span>` : ""}</span>
        </span>
        ${showProfit ? `<strong class="num ${tone(value)}">${pnlText(value)}</strong>` : ""}
        <span class="ratekey ${t.rating ? "" : "pending"}">${esc(t.rating || "未评")}</span></button>`;
            })
            .join("")
        : `<div class="zero">没有匹配的平仓记录<br><button data-cal="reset">显示全部记录</button></div>`) +
      (list.length > limit
        ? `<button class="action" data-cal="more">再看 ${Math.min(40, list.length - limit)} 笔 ${icon("down")}</button>`
        : "");
  }
  archive.addEventListener("click", (event) => {
    const btn = event.target.closest("button");
    if (!btn || btn.disabled) return;
    const { day, cal, filter: grade, open: tradeKey } = btn.dataset;
    if (tradeKey) return open(tradeKey);
    if (cal === "groups" && date && groups) return groups.open(date, { visible: [...archive.querySelectorAll("[data-open]")].map(el => el.dataset.open) });
    if (cal !== "more") limit = 40;
    if (day) {
      date = day === date ? "" : day;
      acrossMonths = false;
    } else if (grade) filter = grade;
    else if (cal === "prev" || cal === "next") {
      const d = new Date(month + "-01T00:00:00Z");
      d.setUTCMonth(d.getUTCMonth() + (cal === "prev" ? -1 : 1));
      chooseMonth(d.toISOString().slice(0, 7));
    } else if (cal === "today") chooseMonth(localDateString().slice(0, 7));
    else if (cal === "scope") {
      acrossMonths = !acrossMonths;
      date = "";
    } else if (cal === "profit") showProfit = !showProfit;
    else if (cal === "more") limit += 40;
    else if (cal === "clear") date = "";
    else if (cal === "reset") {
      search();
      target("journal-query").value = "";
    } else return;
    update();
    if (day || grade)
      archive
        .querySelector(day ? `[data-day="${day}"]` : `[data-filter="${grade}"]`)
        ?.focus({ preventScroll: true });
  });
  return { render, search, select };
}
