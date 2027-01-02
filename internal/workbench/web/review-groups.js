// The submitted plan contains the complete destination of every original
// member. Amounts, copies of notes and inferred account names never go on PUT.
function planReviewChange(day, { kind, refs = [], into, suggestion, pending = [], conflict }) {
  const byRef = new Map(day.items.map(i => [i.ref, i]));
  const expected = g => ({ id: g.id, reviewVersion: g.reviewVersion });
  const scope = { date: day.date, membershipVersion: day.membershipVersion };
  if (day.account) scope.account = day.account;
  if (conflict) {
    const { group, action } = conflict;
    return {
      ...scope, sourceGroups: [expected(group)],
      conflictResolution: { action, members: group.members, pendingIds: pending },
    };
  }
  const chosen = new Set(refs);
  const sources = day.groups.filter(g => g.id === into || g.members.some(r => chosen.has(r)));
  const body = {
    ...scope, sourceGroups: sources.map(expected), groups: [], keepSingle: [],
    restoreSuggestions: [], resolvePending: [...pending],
  };
  if (suggestion) body.suggestionId = suggestion;
  const target = into && sources.find(g => g.id === into);
  if (into && !target) throw Error("目标组已变化，请重新选择。");
  if (target) target.members.forEach(ref => chosen.add(ref));
  if (kind === "group" && chosen.size < 2) throw Error("请至少选择两笔平仓。");
  if (chosen.size !== refs.length && !target) throw Error("同一笔平仓只能选择一次。");
  const account = byRef.get(refs[0])?.account;
  for (const ref of chosen) {
    const i = byRef.get(ref);
    if (!i || i.date !== day.date || i.blocked) throw Error(i?.reason || "平仓信息已变化，请重新核对。");
    if (kind === "group" && i.account !== account) throw Error("仅能合并相同账户的交易。手工记录须单独成组。");
    if (kind === "restore" && !i.keepSingle) throw Error("只能对已保持单笔的交易恢复建议。");
  }
  if (kind === "group") body.groups.push({ ...(into && !target.automatic ? { id: into } : {}), members: [...chosen] });
  if (kind === "keep") body.keepSingle = [...chosen];
  if (kind === "restore") body.restoreSuggestions = [...chosen];
  for (const g of sources) {
    if (g.id === into) continue;
    const rest = g.members.filter(r => !chosen.has(r));
    if (rest.length > 1) body.groups.push({ id: g.id, members: rest });
    else body.keepSingle.push(...rest);
  }
  const touched = new Set([...chosen, ...sources.flatMap(g => g.members)]);
  for (const p of day.pending) {
    if (!touched.has(p.candidateRef) || !["detached", "pending"].includes(p.phase)) continue;
    if (!p.actions.includes("resolve")) throw Error("请先处理该笔平仓的日期冲突。");
    if (!body.resolvePending.includes(p.pendingId)) body.resolvePending.push(p.pendingId);
  }
  return body;
}

// In-memory only. Each queued write keeps its original day, workspace and
// member/review versions. Readback cannot silently upgrade a failed draft.
function reviewGroupDrafts({ request, changed, toast, live }) {
  const drafts = new Map();
  const key = id => "group:" + id;
  const find = id => drafts.get(key(id));
  function edit(day, group, patch, composing = false) {
    if (!live()) return;
    const id = group.id;
    let d = find(id);
    if (!d) {
      d = {
        id, date: day.date, membershipVersion: day.membershipVersion, reviewVersion: group.reviewVersion,
        group, changes: {}, originalMembers: group.members.slice(),
      };
      drafts.set(key(id), d);
    }
    if (d.stale) return;
    Object.assign(d.changes, patch);
    d.composing = composing;
    clearTimeout(d.timer);
    if (!composing && !d.error) d.timer = setTimeout(() => flush(id), 650);
    changed(d);
  }
  async function flush(id, retry = false) {
    const d = find(id);
    if (!d) return true;
    clearTimeout(d.timer);
    if (!live() || d.composing || d.stale || (d.error && !retry)) return false;
    if (d.saving) return d.saving;
    d.error = "";
    const save = async () => {
      try {
        while (live() && !d.composing && find(id) === d) {
          const sent = { ...d.changes };
          if (Array.from(sent.name?.trim() || "").length > 60) throw Error("组名最多 60 个字");
          if (Array.from(sent.note?.trim() || "").length > 300) throw Error("笔记最多 300 个字");
          const { date, membershipVersion, reviewVersion } = d;
          const updated = await request("/api/review-groups", {
            method: "PATCH", body: JSON.stringify({ date, id, membershipVersion, reviewVersion, ...sent }),
          });
          if (!live() || find(id) !== d) return false;
          if (updated?.id !== id || updated.date !== date) throw Error("保存结果不明，请重新核对。");
          d.group = updated;
          d.reviewVersion = updated.reviewVersion;
          for (const [field, value] of Object.entries(sent)) {
            if (d.changes[field] === value) delete d.changes[field];
          }
          if (!Object.keys(d.changes).length) drafts.delete(key(id));
          changed(d, updated, reviewVersion);
          if (!find(id)) return true;
        }
      } catch (error) {
        if (live() && find(id) === d) {
          d.stale = error.status === 409 || error.status === 404;
          d.error = error.message;
          toast("组评未保存，草稿已留在本页。");
        }
      }
      return false;
    };
    d.saving = save();
    changed(d);
    const ok = await d.saving;
    d.saving = null;
    if (live()) changed(d);
    return ok;
  }
  function discard(id) {
    const d = find(id);
    if (!d || d.saving) return;
    clearTimeout(d.timer);
    drafts.delete(key(id));
  }
  function stop() {
    for (const d of drafts.values()) clearTimeout(d.timer);
    drafts.clear();
  }
  const all = async () => {
    for (const d of [...drafts.values()]) if (!await flush(d.id)) return false;
    return !drafts.size;
  };
  document.addEventListener("click", async event => {
    const button = event.target.closest("[data-logout],#switch-space");
    if (!button || !drafts.size || !live()) return;
    event.preventDefault();
    event.stopImmediatePropagation();
    button.disabled = true;
    const ok = await all();
    button.disabled = false;
    if (ok && live()) button.click();
    else if (live()) toast("有未保存的组评，请在按组复盘中重试或放弃。");
  }, true);
  window.addEventListener("beforeunload", event => {
    if (live() && drafts.size) {
      event.preventDefault();
      event.returnValue = true;
    }
  });
  document.addEventListener("visibilitychange", () => { if (document.hidden) all(); });
  return { edit, flush, find, discard, stop, all, pending: () => [...drafts.values()] };
}

function setupReviewGroups({
  $, request, esc, money, keyOf, icon, today, toast, ratingOptions, tagKinds,
  navigate, getView, getDate, filteredTrades, getTrades, chartable, review, chart, units, reloadBook, openLog,
}) {
  const root = $("#review-groups"), dialog = $("#review-preview");
  const scope = document.documentElement.dataset.workspace;
  const picks = new Map();
  const selected = new Set();
  const live = () => !stopped && document.documentElement.dataset.workspace === scope;
  const current = () => live() && getView() === "groups";
  let stopped = false, visit = 0, loading, day, date, origin, focus = "", backRef = "";
  let items = new Map(), list = [], onlyUnrated = false, revealed = false, mixedAccounts = false;
  let preview, writing = false, preparing = false;
  const pending = p => ["pending", "detached"].includes(p.phase);
  const groupKey = g => "group:" + g.id;
  const byID = id => day?.groups.find(g => g.id === id);
  const account = i => i.account ? "账户 " + i.account : (i.ref?.startsWith("close:") ? "账户不明" : "手工 · 未绑定账户");
  function title(g) {
    return reviewGroupTitle(g, g.members.map(ref => items.get(ref)?.asset));
  }
  const contract = i => `${i.asset} ${i.strike && i.optionType ? i.strike + (i.optionType === "put" ? " Put" : " Call") : "旧版记录"}`;
  const closingAction = i => i.side === "long" ? "卖出平仓" : "买入平仓";
  const direction = i => `${closingAction(i)} ${i.quantity} 张`;
  const quote = v => !Number.isFinite(v) ? "—" : (v >= 0.005 ? "+" : "") + money(Math.abs(v) < 0.005 ? 0 : v);
  const amount = v => `<b class="rg-cash num ${v >= .005 ? "good" : v <= -.005 ? "loss" : ""}">${quote(v)}</b>`;
  const button = (action, label, value = "", cls = "rg-link", extra = "") =>
    `<button type="button" data-rg="${action}" data-value="${esc(value)}" class="${cls}" ${extra}>${label}</button>`;
  const hint = text => `<span class="rg-muted">${esc(text)}</span>`;
  const accessible = text => `aria-label="${esc(text)}"`;
  const section = kind => root.querySelector("[data-part='" + kind + "']");
  const active = () => list.find(v => v.key === focus);
  const sorted = refs => {
    const set = new Set(refs);
    return day.items.filter(i => set.has(i.ref));
  };
  function displayNote(i) {
    const auto = ["IBKR 导入", "IBKR 已实现盈亏 · 缺开仓明细", "IBKR 已实现盈亏 · 行权或指派"];
    return i.note ?? [...new Set(i.lots.map(l => l.note).filter(n => n && !auto.includes(n)))].join("\n");
  }
  function statusText(item) {
    if (item.status === "open") return "未清仓 · 核实至 " + item.asOf;
    if (item.status === "closed") return "已清仓 · " + item.asOf;
    return "";
  }
  const tagText = tags => (tags || []).map(t => `<span class="rg-tag" title="${esc(tagKinds[t.kind]?.label || "")}"># ${esc(t.name)}</span>`).join("");
  function marks(m) {
    return `<div class="rg-marks"><span>${m.rating ? "评级 " + esc(m.rating) : "未评"}</span>${tagText(m.tags)}</div>
      <p class="rg-prose">${esc(m.note || "暂无笔记")}</p>`;
  }
  function switcher() {
    return `<div class="rg-switch" role="group" aria-label="复盘视角">
      <button type="button" aria-pressed="true">交易日志</button><button type="button" data-log="groups" aria-pressed="false">整理分组</button>
    </div>`;
  }
  function checkbox(t) {
    const ref = keyOf(t);
    return `<input type="checkbox" data-pick-closing="${esc(ref)}" class="rg-check" ${picks.has(ref) ? "checked" : ""}
      ${accessible("选择 " + t.date + " " + t.asset + " 整笔平仓")}>`;
  }
  function showPicks() {
    const n = picks.size;
    const count = new Set([...picks.keys()].map(k => units.byMember.get(k) || k)).size;
    $("#closed-selection").textContent = n ? `已选 ${count} 笔交易 · ${n} 次平仓 · 美东 ${picks.values().next().value.date}` : "勾选同一美东平仓日的交易，可跨页选择";
    $("#group-closed").textContent = n ? `整理分组（${count}）` : "整理分组";
    $("#clear-closed-selection").hidden = !n;
    for (const box of document.querySelectorAll("[data-pick-closing]")) box.checked = picks.has(box.dataset.pickClosing);
    for (const box of document.querySelectorAll("[data-pick-group]")) {
      const g = units.byID.get(box.dataset.pickGroup);
      if (!g) continue;
      box.checked = g.members.every(k => picks.has(k));
      box.indeterminate = !box.checked && g.members.some(k => picks.has(k));
    }
  }
  $("#trade-rows").addEventListener("change", e => {
    if (e.target.dataset.pickGroup) {
      const g = units.byID.get(e.target.dataset.pickGroup);
      if (!g) return;
      if (picks.size && g.date !== picks.values().next().value.date) toast("请选择同一美东平仓日的交易。");
      else {
        const rows = new Map(getTrades().map(t => [keyOf(t),t]));
        for (const k of g.members) {
          const t = rows.get(k);
          if (!e.target.checked) picks.delete(k);
          else if (t) picks.set(k, {date:g.date, id:t.id, target:t.tradeTarget});
        }
      }
      showPicks();
      return;
    }
    const ref = e.target.dataset.pickClosing;
    if (!ref) return;
    const t = getTrades().find(t => keyOf(t) === ref);
    if (!e.target.checked) picks.delete(ref);
    else if (t && (!picks.size || t.date === picks.values().next().value.date)) {
      picks.set(ref, { date: t.date, id: t.id, target: t.tradeTarget });
    } else toast("请选择同一美东平仓日的交易。");
    showPicks();
  });
  $("#clear-closed-selection").onclick = () => { picks.clear(); showPicks(); };
  $("#group-closed").onclick = () => {
    const filtered = filteredTrades();
    const refs = [...picks.keys()];
    const date = picks.values().next().value?.date || filtered[0]?.date || getTrades()[0]?.date || today();
    open(date, { visible: filtered.flatMap(t => t.group?.members || [keyOf(t)]), focus: refs[0], selection: refs });
  };
  function open(value, options = {}) {
    const table = $("#trade-scroll");
    origin = {
      view: getView(), top: window.scrollY, tableTop: table.scrollTop, tableLeft: table.scrollLeft,
      date: value, visible: options.visible && new Set(options.visible), selection: options.selection,
    };
    if (origin.visible) {
      for (const g of units.byID.values()) if (origin.visible.has(groupKey(g))) {
        for (const ref of g.members) origin.visible.add(ref);
      }
    }
    selected.clear();
    focus = options.focus || "";
    backRef = "";
    onlyUnrated = false;
    navigate("groups", origin.view, { date: value });
  }
  function back() {
    const dest = origin?.view || "journal";
    backRef = "";
    if (dest === "journal" && active()) openLog(active().key);
    else navigate(dest);
    requestAnimationFrame(() => {
      if (getView() !== dest) return;
      if (dest === "trades") {
        $("#trade-scroll").scrollTo(origin.tableLeft, origin.tableTop);
        $("#group-closed").focus({ preventScroll: true });
      } else {
        $(dest === "calendar" ? '[data-cal="groups"]' : '[data-log="groups"]')?.focus({ preventScroll: true });
      }
      window.scrollTo({ top: origin?.top || 0, behavior: "instant" });
    });
  }
  function enter(view) {
    visit++;
    loading?.abort();
    if (dialog.open) dialog.close();
    root.hidden = view !== "groups";
    $("#review-return").hidden = !backRef || !["journal", "spy"].includes(view);
    if (root.hidden) {
      if (day) drafts.all();
      root.replaceChildren();
      return;
    }
    const next = getDate() || getTrades()[0]?.date || today();
    if (date && next !== date && !origin?.selection) selected.clear();
    date = next;
    if (backRef) { focus = backRef; backRef = ""; }
    load();
  }
  $("#back-to-groups").onclick = () => navigate("groups", origin?.view, { date });
  async function openMember(ref, asChart) {
    const item = items.get(ref);
    if (!item) return;
    const rows = getTrades().filter(t => keyOf(t) === ref);
    if (rows.length !== item.lots.length || !rows.every(t => t.date === date && item.lots.some(l => l.id === t.id && l.tradeTarget === t.tradeTarget))) {
      toast("原交易已变化，请刷新页面后再打开单笔。");
      return;
    }
    backRef = focus || ref;
    $("#back-to-groups").innerHTML = icon("back") + "返回按组复盘 · " + esc(date);
    if (!asChart) return review(ref);
    const message = await chart(ref);
    if (getView() === "spy" || current()) toast(message);
  }
  const drafts = reviewGroupDrafts({ request, live, toast, changed: draftChanged });
  function end() {
    stopped = true;
    visit++;
    loading?.abort();
    drafts.stop();
    picks.clear();
    selected.clear();
    items.clear();
    list = [];
    parked.length = 0;
    day = preview = origin = null;
    root.replaceChildren();
    if (dialog.open) dialog.close();
    dialog.replaceChildren();
  }
  window.addEventListener("huikan-session-ended", end);
  window.addEventListener("pagehide", end);

  async function load(message = "") {
    const turn = ++visit;
    loading?.abort();
    loading = new AbortController();
    revealed = false;
    root.innerHTML = `<p role="status" class="journal-state">正在核对美东 ${esc(date)} 的平仓…</p>`;
    try {
      await units.wait(date);
      if (visit !== turn || !current()) return;
      const result = await request("/api/review-groups?date=" + encodeURIComponent(date), { signal: loading.signal });
      if (visit !== turn || !current()) return;
      if (!result || result.date !== date) throw Error("日期已变化，请重新选择。");
      if (!units.acceptDay(result, getTrades())) {
        await reloadBook();
        if (!current() || visit !== turn) return;
        if (!units.acceptDay(result, getTrades())) throw Error("交易已变化，请重新读取当日分组。");
      }
      day = result;
      items = new Map(day.items.map(i => [i.ref, i]));
      mixedAccounts = new Set(day.items.map(account)).size > 1;
      for (const d of drafts.pending()) {
        if (d.date !== date || d.saving) continue;
        if (day.membershipVersion !== d.membershipVersion || byID(d.id)?.reviewVersion !== d.reviewVersion) {
          d.stale = true;
          d.error = "原组成员或组评已变化，请核对新版本。";
        }
      }
      if (origin?.selection && origin.date === date) {
        selected.clear();
        const valid = origin.selection.every(ref => {
          const p = picks.get(ref);
          return p && items.get(ref)?.lots.some(l => l.id === p.id && l.tradeTarget === p.target);
        });
        if (valid) origin.selection.forEach(ref => { if (canPick(items.get(ref))) selected.add(ref); });
        if (!valid || selected.size !== origin.selection.length) {
          selected.clear();
          message = "选择中有已变化或待核对的交易。请核对完整列表后重新选择。";
        }
        origin.selection = null;
      }
      for (const ref of selected) if (!canPick(items.get(ref))) selected.delete(ref);
      for (const g of [...day.groups, ...day.suspended]) {
        if (g.members.includes(focus)) focus = groupKey(g);
      }
      render();
      if (message) toast(message);
    } catch (error) {
      if (visit !== turn || !current()) return;
      root.innerHTML = `<div class="journal-state" role="alert"><p>${esc(error.message)}</p>
        ${button("reload", "重新读取", "", "darkBtn")} ${button("back", "返回")}</div>`;
    }
  }
  function canPick(i) {
    return !!i && !i.blocked && (!i.groupId || !!byID(i.groupId));
  }
  function report(message) {
    const node = section("feedback");
    if (node) { node.textContent = message; node.hidden = !message; }
    if (message) toast(message);
  }

  function rebuildList() {
    const groups = new Map(day.groups.map(g => [g.id, g]));
    list = [];
    for (const item of day.items) {
      const g = groups.get(item.groupId);
      if (item.groupId && !g) continue;
      if (g) groups.delete(g.id);
      const entry = g || item;
      if (onlyUnrated && entry.rating) continue;
      list.push({ key: g ? groupKey(g) : item.ref, g, refs: g?.members || [item.ref], entry });
    }
    if (!active() && !day.suspended.some(g => groupKey(g) === focus)) focus = list[0]?.key || "";
  }
  function render() {
    if (!current()) return;
    rebuildList();
    const total = day.transactionCount;
    const unrated = day.groups.filter(g => !g.rating).length + day.singles.filter(ref => !items.get(ref)?.rating).length;
    const outstanding = day.pending.filter(p => pending(p) && !(p.kind === "conflict" && p.phase === "pending"));
    const history = day.pending.filter(p => !pending(p));
    const tasks = day.suspended.length + outstanding.length;
    const sourceLabel = { calendar: "返回日历", trades: "返回已平仓", journal: "返回日志" }[origin?.view] || "返回日志";
    root.innerHTML = `
      <header class="rg-head">
        <div class="rg-spread">
          <div class="rg-inline">${button("back", icon("back") + sourceLabel, "", "rg-back")}
            <div class="rg-switch" role="group" aria-label="复盘视角">
              ${button("single", "交易日志", "", "", 'aria-pressed="false"')}
              <button type="button" aria-pressed="true">整理分组</button>
            </div>
          </div>
          <label class="rg-date">美东平仓日 <input type="date" aria-label="美东平仓日" value="${esc(date)}"></label>
        </div>
        <div class="rg-spread rg-heading">
          <h1>分组复盘</h1>
          <div class="rg-count"><b>${total}</b> 笔交易<span>·</span><b>${day.items.length}</b> 次平仓
          ${tasks ? button("pending", `待核对 ${tasks}`, "", "rg-badge") : ""}</div>
        </div>
      </header>
      <div data-part="feedback" class="rg-notice" role="status" hidden></div>
      <div data-part="drafts"></div>
      ${tasks ? `<section class="rg-issues" aria-label="待核对" tabindex="-1">
        <h2>待核对 <small>${tasks}</small></h2>
        ${day.suspended.map(suspended).join("")}${outstanding.map(notice).join("")}
      </section>` : ""}
      ${day.suggestions.map(proposal).join("")}
      <div class="rg-board">
        <section class="rg-index" aria-label="当日复盘项">
          <div class="rg-spread rg-filters"><div class="tabList" role="group" aria-label="按组筛选">
            ${button("all", `全部 <b>${total}</b>`, "", "", `aria-pressed="${!onlyUnrated}"`)}
            ${button("unrated", `未评 <b>${unrated}</b>`, "", "", `aria-pressed="${onlyUnrated}"`)}
          </div>${button("reload", icon("rewind"), "", "rg-link", 'aria-label="重新核对当日平仓" title="重新核对"')}</div>
          <div class="rg-entries" data-part="entries">${list.map(row).join("") || `<p class="rg-empty">${onlyUnrated ? "当日没有未评的复盘项" : day.items.length ? "请先处理上方待核对的组" : "当日没有平仓记录"}</p>`}</div>
          <p class="rg-guide">勾选平仓可手动合并、拆分或保持单笔。</p>
        </section>
        <article data-part="detail" class="rg-detail" tabindex="-1"></article>
      </div>
      ${history.length + day.history.length ? `<details class="rg-history"><summary>复盘历史与变更说明 · ${history.length + day.history.length}</summary>
        ${day.history.map(g => `<section><h3>${esc(title(g))} · 已解散</h3>${hint(account(g) + " · 只读") }${marks(g)}</section>`).join("")}
        ${history.map(notice).join("")}</details>` : ""}
      <div class="rg-selection" data-part="selection" hidden></div>`;
    showDrafts();
    showDetail();
    syncSelection();
  }
  function outside(i) {
    return origin?.date === date && origin.visible && !origin.visible.has(i.ref)
      ? '<small class="rg-badge">原筛选外</small>' : "";
  }
  function picker(refs, label) {
    const enabled = refs.every(r => canPick(items.get(r)));
    return `<input type="checkbox" class="rg-check" data-picker="${esc(JSON.stringify(refs))}"
      ${accessible("选择" + label)} ${enabled ? "" : "disabled"}>`;
  }
  function row({ key, g, entry, refs }) {
    const name = g ? title(g) : contract(entry);
    const text = g?.automatic ? `自动分组 · ${g.lotIds.length} 个批次 · ${account(entry)}` : g ? `${entry.members.length} 笔 · ${account(entry)}`
      : `${entry.time?.slice(0, 5) || "时间缺失"} · ${direction(entry)}${mixedAccounts ? " · " + account(entry) : ""}`;
    return `<div class="rg-row" data-active="${focus === key}">
      ${picker(refs, name)}
      ${button("select", `<span class="rg-row-label"><b>${g ? '<small class="rg-symbol">组</small>' : ""}${esc(name)}</b>
        <span>${esc(text)}${entry.keepSingle ? " · 保持单笔" : ""}</span></span>
        <span class="rg-rating">${entry.rating || "未评"}</span>`, key, "rg-row-btn", `aria-pressed="${focus === key}"`)}
    </div>`;
  }
  function proposal(s, index) {
    const rows = sorted(s.members);
    const first = rows[0];
    const stamp = i => `${i.time || "时间缺失"} / ${i.quantity} 张`;
    const times = rows.length <= 5 ? rows.map(stamp) :
      [stamp(first), stamp(rows[1]), `中间 ${rows.length - 3} 笔`, stamp(rows.at(-1))];
    return `<section class="rg-proposal" aria-label="分组建议">
      <div class="rg-proposal-main"><div class="rg-spark">${icon("list")}</div>
        <div><h2>建议合并 ${s.members.length} 笔 · ${esc(contract(first))}</h2>
        <p>${esc(account(first))} · 到期 ${esc(first.expiration)} · ${closingAction(first)}</p>
        <p>${esc(s.reason)} · ${esc(statusText(s))}</p>
        <p>${esc(times.join("　"))}</p></div>
      </div>
      <div class="rg-inline">
        ${button("keep-suggestion", "保持单笔", index)}
        ${button("adapt", "调整", index)}
        ${button("accept", "预览合并" + icon("arrow"), index, "darkBtn")}
      </div>
    </section>`;
  }
  function summary(i, includeAccount = false) {
    if (!i) return hint("原平仓已变化");
    return `<div class="rg-contract"><b>${esc(contract(i))}</b> ${outside(i)}
      <small>${includeAccount ? esc(account(i)) + " · " : ""}${esc(i.time || "时间缺失")} · ${esc(direction(i))} · <span>${i.expiration ? "到期 " + esc(i.expiration) : "到期日缺失"}</span></small>
    </div>`;
  }
  function evidence(i) {
    const source = {
      broker_verified: "券商交易日", manual: "手工 · 未绑定账户", unmapped: "券商账户不明",
      report_fallback: "按报表时间", ledger_only: "仅有账本日期", conflict: "账本与归档或批次冲突",
      backfill_active: "成交回填中",
    }[i.dateSource];
    return `<p class="rg-evidence">${esc(source || "待核对")}${i.reason && !i.reason.startsWith(source) ? " · " + esc(i.reason) : ""}
      ${i.dateSource === "conflict" && i.archiveDate ? " · 账本 " + esc(i.date) + " / 归档 " + esc(i.archiveDate) : ""}</p>`;
  }
  function member(i, g) {
    const original = displayNote(i);
    return `<section class="rg-member">
      <div class="rg-inline">
        ${picker([i.ref], contract(i) + " " + (i.time || ""))}
        ${summary(i)}
        ${revealed ? amount(i.netPnLUSD) : ""}
      </div>
      ${evidence(i)}
      <details>
        <summary>原复盘与配对批次 · ${i.lots.length}</summary>
        ${marks({ ...i, note: original })}
        ${i.lots.map((lot, n) => `<div class="rg-lot">批次 ${n + 1} · ${esc(lot.openedAt?.replace("T", " ") || lot.openDate || "开仓时间缺失")} · ${lot.quantity} 张${lot.note && lot.note !== original ? " · " + esc(lot.note) : ""}</div>`).join("")}
      </details>
      <div class="rg-inline rg-actions">
        ${button("review", "单笔回放", i.ref)}
        ${chartable(i) ? button("chart", "买卖点 ↗", i.ref) : hint("缺少行情依据")}
        ${g?.automatic ? i.keepSingle ? button("restore", "恢复建议", i.ref) : button("keep", "停止合并建议", i.ref) : g ? button("detach", "移出组", i.ref) : !i.blocked ? i.keepSingle ? button("restore", "恢复建议", i.ref) : button("keep", "保持单笔", i.ref) : ""}
      </div>
    </section>`;
  }

  function showDetail(moveFocus = false) {
    const el = section("detail");
    if (!el) return;
    const v = active();
    const paused = day.suspended.find(g => groupKey(g) === focus);
    if (!v) {
      el.innerHTML = paused ? `<h2>该组已暂停</h2><p>请在待核对中查看原组评、冲突日期和可用操作。</p>${button("pending", "查看待核对")}` :
        `<div class="rg-blank">${icon("calendar")}<h2>${onlyUnrated ? "没有未评项" : "请选择其他美东平仓日"}</h2>
          ${onlyUnrated ? button("all", "查看全部") : hint("历史复盘和变更说明保留在原平仓日。")}</div>`;
      return;
    }
    const { g, entry, refs, key } = v;
    const pos = list.indexOf(v);
    const d = g && drafts.find(g.id);
    const fields = { ...entry, ...(!d?.stale && d?.changes) };
    el.innerHTML = `<div class="rg-spread rg-item-head">
      <span>${g?.automatic ? "自动分组 · 同次平仓" : g ? "组评" : "单笔"} · ${esc(account(entry))}</span>
      <div class="rg-inline">
        ${button("prev", icon("prev"), "", "rg-link", 'aria-label="上一项" ' + (!pos ? "disabled" : ""))}
        <span class="num">${pos + 1} / ${list.length}</span>
        ${button("next", "下一项" + icon("next"), "", "rg-link", pos + 1 === list.length ? "disabled" : "")}
      </div></div>
      ${g ? editor(g, fields, d) : `<h2>${esc(contract(entry))}</h2>
        <div class="rg-single">${marks({ ...entry, note: displayNote(entry) })}
          ${button("review", icon("edit") + "写单笔复盘", entry.ref)}</div>`}
      <div class="rg-spread rg-subhead"><h3>${g?.automatic ? "配对批次 · " + g.lotIds.length : g ? "组内平仓 · " + refs.length : "成交明细"}</h3>
        <div class="rg-inline">
          ${g ? button("group-chart", "买卖点 ↗", g.id) + (g.automatic ? "" : button("dissolve", "解散组", g.id)) : ""}
          ${button("reveal", icon(revealed ? "hide" : "eye") + (revealed ? "隐藏结果" : "看结果"), key, "rg-result-toggle", `aria-pressed="${revealed}"`)}
        </div>
      </div>
      ${revealed && g ? `<div class="rg-sum"><div class="rg-spread"><span>整组净盈亏 · 美元</span>${amount(g.netPnLUSD)}</div>
        ${g.missingCount ? `<p>${g.missingCount} 笔金额未知 · 已知小计 ${quote(g.knownNetPnLUSD)}</p>` : ""}</div>` : ""}
      ${g?.automatic ? hint("这几个批次来自同一次平仓，共用一份复盘。勾选后可和其他平仓合并。") : g ? hint("勾选成员可拆分或移入其他组。组评与单笔复盘分别保存。") : ""}
      ${sorted(refs).map(i => member(i, g)).join("")}`;
    syncSelection();
    if (moveFocus) {
      el.focus({ preventScroll: true });
      if (matchMedia("(max-width: 760px)").matches || el.getBoundingClientRect().top < 0) el.scrollIntoView({ block: "start" });
    }
  }
  function editor(g, fields, d) {
    return `<fieldset class="rg-editor" data-edit-group="${esc(g.id)}" ${d?.stale ? "disabled" : ""}>
      <input type="text" class="rg-name" aria-label="组名" data-field="name" value="${esc(fields.name)}" placeholder="${esc(title({ ...g, name: "" }))} · 添加组名">
      <textarea aria-label="组复盘笔记" data-field="note" rows="3" placeholder="这几次退出是否按计划执行？" spellcheck="false">${esc(fields.note)}</textarea>
      <div class="rg-spread"><span data-save-status role="status">${esc(saveText(d))}</span>
        <span data-note-length>${Array.from(fields.note).length} / 300</span></div>
      <div class="grades rg-grades" role="group" aria-label="组执行评级"><span>执行评级</span>
        ${ratingOptions.slice(1).map(([v, label]) => button("rate", `<b>${v}</b><span>${esc(label.split(" · ")[1])}</span>`, v, "", `aria-pressed="${fields.rating === v}" title="${esc(label)}"`)).join("")}
      </div>
      <div class="rg-inline rg-tags" data-part="tags">${editTags(fields.tags)}</div>
      <form class="rg-tag-form">
        <select aria-label="组标签类别" name="kind"><option value="repeat">值得重复</option><option value="improve">需要改进</option></select>
        <input type="text" name="tag" aria-label="组标签名称" placeholder="输入标签" autocomplete="off">
        <button type="submit" class="rg-link">${icon("plus")}添加标签</button>
      </form>
    </fieldset>`;
  }
  function editTags(tags) {
    return (tags || []).map((tag, n) => button("remove-tag", `${esc(tag.name)} ${icon("cross")}`, n, "rg-tag", accessible("移除" + tagKinds[tag.kind].label + "标签 " + tag.name))).join("");
  }
  function saveText(d) {
    if (!d) return "组评自动保存";
    return d.error ? "未保存 · " + d.error : d.saving ? "正在保存…" : "待保存";
  }
  function draftChanged(d, updated, prior) {
    if (updated && live()) void reloadBook(false);
    if (!current() || day?.date !== d.date || d.membershipVersion !== day.membershipVersion) return;
    const g = byID(d.id);
    if (!g || !section("detail")) return;
    if (updated && g.reviewVersion === prior) {
      Object.assign(g, updated);
      if (section("entries")) section("entries").innerHTML = list.map(row).join("");
      syncSelection();
      if (d.changes.rating === undefined && updated.rating !== undefined) updateCounts();
    }
    if (focus === groupKey(g) && section("detail")) {
      const editor = section("detail").querySelector("fieldset");
      if (editor) {
        editor.querySelector("[data-save-status]").textContent = drafts.find(d.id) ? saveText(d) : "已保存";
        editor.disabled = !!d.stale;
        if (updated && d.changes.tags === undefined) section("tags").innerHTML = editTags(updated.tags);
      }
    }
    showDrafts();
  }
  function updateCounts() {
    const count = root.querySelector('[data-rg="unrated"] b');
    if (count) count.textContent = day.groups.filter(g => !g.rating).length + day.singles.filter(ref => !items.get(ref)?.rating).length;
    if (onlyUnrated && active()?.g?.rating && !drafts.find(active().g.id)) {
      const next = list[list.indexOf(active()) + 1];
      focus = next?.key || "";
      revealed = false;
      render();
    }
  }
  function showDrafts() {
    const slot = section("drafts");
    if (!slot) return;
    slot.innerHTML = drafts.pending().filter(d => d.error).map(d => {
      const older = d.date !== date;
      const content = { ...d.group, ...d.changes };
      const g = byID(d.id);
      return `<div class="rg-notice" role="alert">
        <h3>${esc(d.date)} · ${esc(content.name || "组评")} 未保存</h3>
        <p>${esc(d.error)}</p>
        <details><summary>本页草稿 · 原组 ${d.originalMembers.length} 笔</summary>${marks(content)}
          ${d.stale && g ? `<h3>当前已保存 · ${esc(title(g))}</h3>${marks(g)}` : ""}</details>
        <div class="rg-inline">
          ${older ? button("open-draft", "返回该日", d.id)
            : !d.stale ? button("retry", "重试保存", d.id)
            : !d.checked ? button("reload", "重新读取并核对", d.id)
            : g ? button("use-draft", "将草稿用于当前组", d.id) : ""}
          ${button("park", "仅在本页保留", d.id)}
          ${button("discard", "放弃草稿", d.id)}
        </div></div>`;
    }).join("") + parked.map((m, n) => `<details class="rg-notice"><summary>已保留草稿 · ${esc(m.date)} · ${esc(m.name || "未命名")}</summary>
      ${marks(m)}${hint("只在本页保留，刷新或切换空间后清除。") }${button("remove-parked", "移除", n)}</details>`).join("");
  }
  const parked = [];
  function issuesFor(g) {
    return day.pending.filter(p => p.kind === "conflict" && p.phase === "pending" && p.groupId === g.id);
  }
  function conflictDates(p) {
    const i = items.get(p.candidateRef);
    return `账本 ${p.ledgerDate} · 归档 ${i?.archiveDate || "当前证据不足"}`;
  }
  function suspended(g) {
    const issues = issuesFor(g);
    const ok = issues.length > 0 && issues.every(p => p.actions.includes("confirm"));
    return `<section class="rg-paused">
      <h3>${esc(title(g))} · 已暂停</h3>
      <p>${esc(account(g))} · 归档与账本曾有冲突。核对前暂停组评及整组金额。</p>
      <details><summary>查看原组评</summary>${marks(g)}</details>
      ${sorted(g.members).map(i => {
        const p = issues.find(p => p.candidateRef === i.ref);
        return `<div class="rg-issue-row">${summary(i)}
          ${p ? `<div><strong>${esc(conflictDates(p))}</strong>
            ${p.actions.includes("confirm") ? hint("证据已恢复") : hint(p.reason)}
            ${button("remove-conflict", "预览移出", p.pendingId)}</div>` : hint("保留在原组")}</div>`;
      }).join("")}
      ${ok ? button("confirm-conflict", "核对并保留原组", g.id, "darkBtn") : ""}
    </section>`;
  }
  function notice(p) {
    const item = items.get(p.candidateRef);
    return `<section class="rg-notice-entry">
      <h3>${esc(p.reason)}${p.phase === "resolved" ? " · 已处理" : ""}</h3>
      <p>${esc(p.originalDate)} · ${esc(account({ account: p.account, ref: p.originalRef }))}${p.keptSingle ? " · 原决定为保持单笔" : ""}</p>
      ${p.kind === "conflict" && item ? `<p>${esc(conflictDates(p))} · 已移出</p>` : ""}
      ${p.previous ? marks(p.previous) : ""}
      ${p.originalRef ? `<details><summary>原平仓引用</summary><code>${esc(p.originalRef)}</code></details>` : ""}
      ${item && pending(p) ? `<div class="rg-inline">${summary(item)}${button("locate", "查看当前平仓", item.ref)}</div>` : ""}
      ${pending(p) && p.ledgerDate && p.ledgerDate !== date ? button("date", "转到 " + esc(p.ledgerDate) + " 核对", p.ledgerDate) :
        p.actions.includes("resolve") ? button("resolve", "确认留存并解除提示", p.pendingId) : ""}
    </section>`;
  }

  function syncSelection() {
    for (const b of root.querySelectorAll("[data-picker]")) {
      const refs = JSON.parse(b.dataset.picker);
      b.checked = refs.every(r => selected.has(r));
      b.indeterminate = !b.checked && refs.some(r => selected.has(r));
    }
    const bar = section("selection");
    if (!bar) return;
    bar.hidden = !selected.size;
    const refs = [...selected];
    const rows = refs.map(r => items.get(r));
    const targets = day.groups.filter(g => rows.every(i => i.account === g.account) && rows.some(i => i.groupId !== g.id));
    const split = rows.length > 1 && rows[0].groupId && rows.every(i => i.groupId === rows[0].groupId);
    const allKept = rows.every(i => i.keepSingle);
    bar.innerHTML = !refs.length ? "" : `<div class="rg-inline">
        <b>已选 ${refs.length} 笔</b>${button("clear", "清空")}</div>
      <div class="rg-inline">
        ${allKept ? button("restore-all", "恢复建议") : button("keep-all", "保持单笔")}
        ${targets.length ? `<select aria-label="选择目标组"><option value="">新建组</option>
          ${targets.map(g => `<option value="${esc(g.id)}">移入 · ${esc(title(g))}</option>`).join("")}</select>` : ""}
        ${button("combine", split ? "预览拆分" : "预览分组", "", "darkBtn", refs.length < 2 && !targets.length ? "disabled" : "")}
      </div>`;
    const dest = bar.querySelector("select");
    if (dest) {
      if (refs.length === 1) dest.value = targets[0].id;
      dest.onchange = () => {
        bar.querySelector('[data-rg="combine"]').disabled = !dest.value && refs.length < 2;
      };
    }
  }
  function selectItem(key, scroll = true) {
    focus = key;
    revealed = false;
    section("entries").innerHTML = list.map(row).join("");
    showDetail(scroll);
  }
  async function prepare(options) {
    if (!current() || preparing || writing || dialog.open) return;
    preparing = true;
    const turn = visit;
    try {
      const plan = planReviewChange(day, options);
      const ids = plan.sourceGroups.map(g => g.id);
      for (const id of ids) {
        if (!await drafts.flush(id)) throw Error("请先处理未保存的组评，再调整成员。");
        if (turn !== visit || !current()) return;
      }
      if (ids.some(id => drafts.find(id))) throw Error("预览前有新的草稿，请再次核对。");
      preview = planReviewChange(day, options);
      showPreview();
    } catch (e) {
      if (current() && turn === visit) {
        report(e.message);
        section("drafts")?.querySelector("div")?.scrollIntoView({ block: "center" });
      }
    } finally { preparing = false; }
  }
  function showPreview() {
    const p = preview, c = p.conflictResolution;
    const originals = p.sourceGroups.map(o => byID(o.id) || day.suspended.find(g => g.id === o.id));
    const pendingIDs = c ? c.pendingIds : p.resolvePending;
    const affected = day.pending.filter(p => pendingIDs.includes(p.pendingId));
    const removed = c?.action === "detach" ? affected.map(m => m.candidateRef) : [];
    const remaining = c ? c.members.filter(r => !removed.includes(r)) : [];
    const targets = c ? remaining.length > 1 ? [{ id: originals[0].id, members: remaining }] : [] : p.groups;
    const kept = c ? remaining.length > 1 ? removed : c.members : p.keepSingle;
    const paused = c && c.action === "detach" && issuesFor(originals[0]).length > affected.length;
    const listMembers = refs => sorted(refs).map(i => `<li>${summary(i, mixedAccounts)}${evidence(i)}</li>`).join("");
    const heading = c ? c.action === "detach" ? "移出冲突成员" : "核对并保留原组"
      : p.suggestionId ? "确认分组建议" : p.restoreSuggestions.length ? "恢复建议"
      : targets.length ? "核对分组调整" : kept.length ? "保持单笔" : "解除提示";
    dialog.innerHTML = `<header class="rg-spread"><h2 id="review-preview-title">${heading}</h2>
        ${button("cancel", icon("cross"), "", "rg-link", 'aria-label="关闭预览"')}</header>
      <div class="rg-preview-body">
        <p>${esc(date)} · 美东平仓日</p>
        ${originals.map(g => `<section><h3>原组 · ${esc(title(g))} · ${esc(account(g))}</h3>
          ${marks(g)}<ul>${listMembers(g.members)}</ul>
          <strong>${g.automatic ? "保留同次平仓的复盘和批次归属" : targets.some(t => t.id === g.id) ? paused ? "原组评保留，仍有冲突，继续暂停" : "保留原组评" : "原组评转入只读历史"}</strong></section>`).join("")}
        ${targets.map(t => `<section><h3>${t.id ? "沿用 · " + esc(title(originals.find(g => g.id === t.id))) : "新组 · 空白组评"} · ${t.members.length} 笔</h3>
          ${hint(account(items.get(t.members[0])))}<ul>${listMembers(t.members)}</ul></section>`).join("")}
        ${kept.length ? `<section><h3>保持单笔 · ${kept.length} 笔</h3><p>保留原复盘，停止跨平仓合并建议。同一次平仓的多个批次仍自动成组。</p>
          <ul>${listMembers(kept)}</ul></section>` : ""}
        ${p.restoreSuggestions?.length ? `<section><h3>重新参与建议</h3><ul>${listMembers(p.restoreSuggestions)}</ul></section>` : ""}
        ${affected.map(m => `<section><h3>${esc(m.reason)}</h3>${c ? hint(conflictDates(m)) : hint("原内容留在复盘历史，不写入当前交易。")}
          ${m.previous ? marks(m.previous) : ""}</section>`).join("")}
        <p class="rg-guide">仅更改复盘归属，原交易和单笔复盘不变。</p>
        <p data-preview-error role="alert" hidden></p>
      </div>
      <footer class="rg-inline">${button("cancel", "取消", "", "rg-back")}
        ${button("commit", "确认" + (c ? c.action === "detach" ? "移出" : "保留" : targets.length ? "分组" : "调整"), "", "darkBtn")}</footer>`;
    dialog.showModal();
    dialog.querySelector(".rg-preview-body").scrollTop = 0;
  }
  async function commit() {
    if (writing || !preview || !current()) return;
    writing = true;
    const plan = preview, turn = visit;
    const buttons = [...dialog.querySelectorAll("button")];
    buttons.forEach(b => b.disabled = true);
    try {
      if (preview.sourceGroups.some(g => drafts.find(g.id))) throw Error("组评有新的修改，请重新预览。");
      await request("/api/review-groups", { method: "PUT", body: JSON.stringify(plan) });
      if (!current() || turn !== visit) {
        if (live()) await reloadBook();
        return;
      }
      dialog.close();
      selected.clear();
      picks.clear();
      showPicks();
      onlyUnrated = false;
      focus = plan.conflictResolution ? "group:" + plan.sourceGroups[0].id : plan.groups?.[0]?.members[0] || plan.keepSingle?.[0] || focus;
      await load("已更新分组。确认的组在全站算一笔交易。");
    } catch (e) {
      if (!current() || turn !== visit) return;
      preview = null;
      const msg = dialog.querySelector("[data-preview-error]");
      msg.hidden = false;
      msg.textContent = e.message + " 请重新读取后核对，未自动重试。";
      buttons.forEach(b => b.disabled = false);
      const again = dialog.querySelector('[data-rg="commit"]');
      again.dataset.rg = "reload";
      again.textContent = "重新读取";
      msg.scrollIntoView({ block: "nearest" });
    } finally { writing = false; }
  }
  dialog.addEventListener("cancel", e => { if (writing) e.preventDefault(); });
  dialog.addEventListener("close", () => { preview = null; });
  dialog.addEventListener("click", e => {
    const b = e.target.closest("button");
    if (!b || writing) return;
    if (b.dataset.rg === "commit") commit();
    else {
      dialog.close();
      if (b.dataset.rg === "reload") { selected.clear(); load(); }
    }
  });

  function textEdit(el, composing) {
    const g = active()?.g;
    const key = el.dataset.field;
    if (!g || !["note","name"].includes(key)) return;
    drafts.edit(day, g, { [key]: el.value }, composing);
    if (key === "note") root.querySelector("[data-note-length]").textContent = Array.from(el.value).length + " / 300";
  }
  root.addEventListener("input", e => textEdit(e.target, e.isComposing));
  root.addEventListener("compositionend", e => textEdit(e.target, false));
  root.addEventListener("change", e => {
    const el = e.target;
    if (el.type === "date") {
      if (el.value && el.validity.valid && el.value !== date) changeDate(el.value);
    } else if (el.dataset.picker) {
      for (const ref of JSON.parse(el.dataset.picker)) {
        if (el.checked) selected.add(ref);
        else selected.delete(ref);
      }
      syncSelection();
    }
  });
  const tagsOf = g => drafts.find(g.id)?.changes.tags || g.tags || [];
  function saveTags(g, tags) {
    drafts.edit(day, g, { tags });
    section("tags").innerHTML = editTags(tags);
    drafts.flush(g.id);
  }
  root.addEventListener("submit", e => {
    e.preventDefault();
    const form = e.target, g = active()?.g;
    if (!g || !form.matches(".rg-tag-form")) return;
    const name = form.elements.tag.value.trim().replace(/\s+/g, " "), kind = form.elements.kind.value;
    if (!name || Array.from(name).length > 32) return report("请输入 1 到 32 个字的标签。");
    const tags = tagsOf(g);
    if (!tags.some(t => t.kind === kind && t.name.toLowerCase() === name.toLowerCase())) saveTags(g, [...tags, { kind, name }]);
    form.elements.tag.value = "";
    form.elements.tag.focus();
  });
  function changeDate(value) {
    selected.clear();
    focus = "";
    onlyUnrated = false;
    drafts.all();
    navigate("groups", origin?.view, { date: value });
  }
  root.addEventListener("click", async e => {
    const b = e.target.closest("[data-rg]");
    if (!b || b.disabled || !current()) return;
    const { rg: action, value } = b.dataset;
    const g = active()?.g;
    const d = drafts.find(value);
    switch (action) {
      case "back":
      case "single":
      case "group-chart": {
        const turn = visit;
        if (g && !await drafts.flush(g.id)) return;
        if (!current() || turn !== visit || g !== active()?.g) return;
        if (action === "back") return back();
        if (action === "single") return openLog(active()?.key || "");
        if (g) {
          backRef = groupKey(g);
          $("#back-to-groups").innerHTML = icon("back") + "返回分组复盘 · " + esc(date);
          const msg = await chart(backRef);
          if (msg && current()) toast(msg);
        }
        return;
      }
      case "reload":
        if (d) d.checked = true;
        selected.clear();
        await drafts.all();
        if (current()) return load();
        return;
      case "all": case "unrated":
        onlyUnrated = action === "unrated";
        revealed = false;
        render();
        root.querySelector('[data-rg="' + action + '"]')?.focus({ preventScroll: true });
        return;
      case "select": return selectItem(value);
      case "prev": case "next": {
        const next = list[list.indexOf(active()) + (action === "prev" ? -1 : 1)];
        if (next) selectItem(next.key);
        return;
      }
      case "pending": return root.querySelector(".rg-issues")?.focus();
      case "date": return changeDate(value);
      case "locate":
        onlyUnrated = false;
        focus = items.get(value)?.groupId ? "group:" + items.get(value).groupId : value;
        revealed = false;
        render();
        section("detail").focus();
        return;
      case "review": case "chart": return openMember(value, action === "chart");
      case "reveal":
        revealed = !revealed;
        showDetail();
        section("detail").querySelector('[data-rg="reveal"]').focus({ preventScroll: true });
        return;
      case "rate":
        if (g) {
          const rating = b.getAttribute("aria-pressed") === "true" ? "" : value;
          root.querySelectorAll('[data-rg="rate"]').forEach(btn => btn.setAttribute("aria-pressed", String(btn.dataset.value === rating)));
          drafts.edit(day, g, { rating });
          drafts.flush(g.id);
        }
        return;
      case "remove-tag":
        if (g) saveTags(g, tagsOf(g).filter((_, n) => n !== Number(value)));
        return;
      case "retry": return drafts.flush(value, true);
      case "open-draft":
        if (d) { focus = "group:" + value; navigate("groups", origin?.view, { date: d.date }); }
        return;
      case "use-draft": {
        const target = byID(value);
        if (!d?.checked || !target || !confirm("已核对当前成员和版本？仅把草稿中修改的字段保存到当前组。")) return;
        drafts.discard(value);
        focus = groupKey(target);
        drafts.edit(day, target, d.changes);
        render();
        return drafts.flush(value);
      }
      case "park": case "discard":
        if (!d || d.saving) return;
        if (action === "park") {
          if (!confirm("草稿只在本页保留，不会写入调整后的组。刷新或退出后会清除。")) return;
          parked.push({ ...d.group, ...d.changes });
        } else if (!confirm("放弃未保存的组评草稿？")) return;
        drafts.discard(value);
        if (d.stale) return load();
        render();
        return;
      case "remove-parked":
        if (confirm("移除这份保留的草稿？")) { parked.splice(Number(value), 1); showDrafts(); }
        return;
      case "adapt": case "accept": case "keep-suggestion": {
        const s = day.suggestions[Number(value)];
        if (action === "adapt") {
          selected.clear();
          s.members.forEach(r => selected.add(r));
          onlyUnrated = false;
          focus = s.members[0];
          revealed = false;
          render();
          section("entries").scrollIntoView({ block: "nearest" });
          return;
        }
        return prepare({ kind: action === "accept" ? "group" : "keep", refs: s.members, suggestion: action === "accept" ? s.suggestionId : "" });
      }
      case "clear": selected.clear(); syncSelection(); return;
      case "combine": return prepare({ kind: "group", refs: [...selected], into: section("selection").querySelector("select")?.value });
      case "keep-all": return prepare({ kind: "keep", refs: [...selected] });
      case "restore-all": return prepare({ kind: "restore", refs: [...selected] });
      case "dissolve": return prepare({ kind: "keep", refs: g.members });
      case "keep": case "detach": return prepare({ kind: "keep", refs: [value] });
      case "restore": return prepare({ kind: "restore", refs: [value] });
      case "resolve": return prepare({ kind: "resolve", pending: [value] });
      case "confirm-conflict": {
        const group = day.suspended.find(g => g.id === value);
        return prepare({ conflict: { group, action: "confirm" }, pending: issuesFor(group).map(p => p.pendingId) });
      }
      case "remove-conflict": {
        const issue = day.pending.find(p => p.pendingId === value);
        const group = day.suspended.find(g => g.id === issue.groupId);
        return prepare({ conflict: { group, action: "detach" }, pending: [value] });
      }
    }
  });
  async function edit(t, patch) {
    if (!await drafts.flush(t.group.id)) throw Error("组评尚未保存，请先到整理分组处理草稿。");
    return units.edit(t, patch);
  }
  return { enter, open, checkbox, switcher, today, edit, showPicks };
}
