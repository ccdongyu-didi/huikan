function setupRiskWorkspace({ chartMonthTicks, chartDateLabels, $, apiRequest, escapeHTML, openImport, openDrawdown }) {
  const el = (name) => $("#risk-" + name);
  const percent = new Intl.NumberFormat("zh-CN", { style: "percent", maximumFractionDigits: 2, signDisplay: "exceptZero" });
  const money = (currency) => new Intl.NumberFormat("zh-CN", { style: "currency", currency, maximumFractionDigits: 2 });
  const key = ({ id, currency }) => JSON.stringify([id, currency]);
  let report, requestVersion = 0;

  function renderDrawdown() {
    const { account, adjusted } = report;
    const points = adjusted || [];
    const date = points.at(-1)?.date;
    const current = Number.isFinite(report.drawdown);
    const amount = money(account.currency);
    el("drawdown").textContent = current
      ? `金额回撤 ${amount.format(report.drawdown)} · 截至 ${date}（美东）${date < account.navDate ? " · 后续出入金待核对" : ""}`
      : "金额回撤待核对";
    el("open-drawdown").hidden = !current;
  }

  const budget = setupRiskBudget({ el, apiRequest, escapeHTML, onChange: () => stress.refreshBudget() });
  const stress = setupAccountStress({ budget, chartMonthTicks, chartDateLabels, el, apiRequest, escapeHTML, percent, openImport });

  function renderSyncGaps(account) {
    const list = el("sync-gaps");
    const names = {nav: "账户净值", cash: "资金流水核对", positions: "持仓及估值"};
    const gaps = report.dataGaps || [];
    list.hidden = !gaps.length;
    list.replaceChildren(...gaps.map(({kind, target, through}) => {
      const row = document.createElement("li");
      const text = document.createElement("span");
      text.textContent = [names[kind], `目标 ${target}`, through ? `实际至 ${through}` : "待补齐"].join(" · ");
      const action = document.createElement("button");
      action.className = "leaps-link";
      action.type = "button";
      action.textContent = `查看${names[kind]}`;
      action.addEventListener("click", () => openImport(kind, account));
      row.append(text, action);
      return row;
    }));
  }

  function render() {
    const account = report.account;
    el("account").replaceChildren(...report.accounts.map((item) =>
      new Option(`${item.id.slice(-4)} · ${item.currency}`, key(item))));
    if (account) el("account").value = key(account);
    el("account").disabled = report.accounts.length < 2;
    el("dates").textContent = report.targetDate && report.targetDate === account?.navDate && report.snapshotDate === report.targetDate
      ? `目标日、净值与持仓均为 ${report.targetDate}（美东）` : [
      `目标 ${report.targetDate}（美东）`, account?.navDate ? `净值 ${account.navDate}` : "净值待同步",
      report.snapshotDate ? `持仓快照 ${report.snapshotDate}` : "持仓快照待同步"
    ].join(" · ");
    el("status").textContent = account ? "" : "暂无可用账户，请先导入或同步 IBKR 数据。";
    el("stress-panel").hidden = !account;
    renderSyncGaps(account);
    if (!account) return;
    renderDrawdown();
    budget.load(account);
    stress.load(account);
  }

  async function load() {
    budget.load();
    stress.reset();
    const version = ++requestVersion;
    const params = new URLSearchParams();
    const current = el("account").value;
    if (current) {
      const [account, currency] = JSON.parse(current);
      params.set("account", account);
      params.set("currency", currency);
    }
    el("stress-panel").hidden = true;
    el("sync-gaps").hidden = true;
    el("dates").textContent = "";
    el("status").textContent = "正在读取净值、持仓与压力测算…";
    el("refresh").disabled = true;
    try {
      const next = await apiRequest("/api/risk?" + params);
      if (version !== requestVersion) return;
      report = next;
      render();
    } catch (error) {
      if (version === requestVersion) {
        if (report && current === key(report.account || {})) render();
        el("status").textContent = error.message;
      }
    } finally {
      if (version === requestVersion) el("refresh").disabled = false;
    }
  }

  el("account").addEventListener("change", load);
  el("refresh").addEventListener("click", load);
  el("import").addEventListener("click", () => openImport(undefined, report?.account));
  el("open-drawdown").addEventListener("click", () => openDrawdown(report?.account));
  load.close = () => { requestVersion++; budget.load(); stress.reset(); };
  return load;
}

// Bind the account snapshot to a single scenario grid. Preview and selection stay local.
function setupAccountStress({ budget, chartMonthTicks, chartDateLabels, el, apiRequest, escapeHTML, percent, openImport }) {
  const dollars = new Intl.NumberFormat("en-US", { style: "currency", currency: "USD" });
  const compact = new Intl.NumberFormat("en-US", { notation: "compact", maximumFractionDigits: 1 });
  const usd = (n) => Number.isFinite(n) ? dollars.format(n) : "—";
  const signed = (n) => (n > 0 ? "+" : "") + usd(n);
  const tone = (n) => n < 0 ? "negative" : n > 0 ? "positive" : "";
  const groups = el("contributions");
  const sortBy = new Map();
  let account, data, selected, version = 0, controller;
  let locked, limit;
  const grid = el("grid"), simulation = el("simulation");
  let actual, plan, projection, frame, held = false;
  const editor = el("editor"), hold = el("hold"), tip = el("tip");
  const currentView = () => held ? "actual" : plan?.view;
  const number = n => Number.isFinite(n) ? Number(n.toFixed(2)).toLocaleString("en-US") : "—";
  const deltaText = n => (n>0 ? "+" : "") + number(n);
  const pointsText = n => deltaText(n*100) + " 个百分点";
  const count = c => plan.targets.get(c.id) ?? Math.abs(c.quantity);

  function refreshHalf() {
    const half = el("half");
    const report = budget.report;
    const canCompare = actual?.symbol === "SPY" && report && !report.fallback &&
      !heatBudget(report, account, actual).reason && budgetResults(report).worst != null && halfPositionTargets(actual);
    half.hidden = !canCompare || (!!plan && !plan.half);
    half.setAttribute("aria-checked", String(!!plan?.half));
  }

  function closePlan(note = "") {
    cancelAnimationFrame(frame);
    plan = projection = undefined;
    budget.compare();
    refreshHalf();
    held = false;
    data = actual;
    el("size").textContent = "模拟调仓";
    el("size-note").textContent = note;
    for (const id of ["plan","views","compare","tip"]) el(id).hidden = true;
    editor.replaceChildren();
    el("size-error").textContent = "";
  }

  function renderEditor() {
    editor.innerHTML = actual.contracts.map((c,i) => {
      const label = c.expiry + " · " + c.strike + c.right + " · " + (c.quantity>0?"Long":"Short");
      if (!c.changes) return `<small>${escapeHTML(c.id+" · "+c.reason)}</small>`;
      return `<div class="size-leg" data-leg="${i}">
        <div><b>${escapeHTML(label)}</b><small>日终 ${usd(c.mark)} · 实际 ${Math.abs(c.quantity)} 张</small></div>
        <div class="size-step">目标 <button data-act="minus" aria-label="减仓">−</button>
        <input type="text" inputmode="numeric" aria-label="${escapeHTML(label)} 目标张数" value="${count(c)}">
        <button data-act="plus" aria-label="加仓">+</button></div>
        <output></output><div><button class="leaps-link" data-act="zero">平仓</button>
        <button class="leaps-link" data-act="reset">恢复</button></div>
      </div>`;
    }).join("");
  }

  function edit(event) {
    const row = event.target.closest("[data-leg]");
    if (!row || !actual || !plan) return;
    const c = actual.contracts[row.dataset.leg], input = row.querySelector("input");
    if (event.type === "click") {
      const action = event.target.dataset.act;
      if (!action) return;
      input.value = {minus:Math.max(0,count(c)-1),plus:count(c)+1,zero:0,reset:Math.abs(c.quantity)}[action];
    }
    const n = Number(input.value);
    const valid = /^\d+$/.test(input.value) && Number.isSafeInteger(n);
    input.setAttribute("aria-invalid",String(!valid));
    el("size-error").textContent = editor.querySelector('[aria-invalid=true]') ? "请输入非负安全整数张数，暂保留上次有效结果。" : "";
    if (!valid) return;
    if (event.type === "click" && n !== count(c)) window.guestUsage?.action(n === Math.abs(c.quantity) ? "reset" : "adjust");
    if (n !== count(c)) plan.half = false;
    if (n === Math.abs(c.quantity)) plan.targets.delete(c.id);
    else plan.targets.set(c.id,n);
    cancelAnimationFrame(frame);
    frame = requestAnimationFrame(updatePlan);
  }
  editor.oninput = editor.onclick = edit;
  // Count a typed edit once, after it is committed, without sending quantities.
  if (window.guestUsage) editor.addEventListener("change", event => {
    const input = event.target, row = input.closest("[data-leg]");
    if (row && plan && input.getAttribute("aria-invalid") === "false") {
      const leg = actual.contracts[row.dataset.leg];
      window.guestUsage.action(plan.targets.has(leg.id) ? "adjust" : "reset");
    }
  });

  function table(rows) {
    const cell = (v,fmt) => Number.isFinite(v) ? fmt(v) : "—";
    return `<table class="size-table"><thead><tr><th>指标</th><th>实际持仓</th><th>模拟持仓</th><th>调仓影响</th></tr></thead>
      <tbody>${rows.map(([label,[a,b],fmt,diff=fmt]) =>
        `<tr><th>${label}</th><td>${cell(a,fmt)}</td><td>${cell(b,fmt)}</td><td>${cell(b-a,diff)}</td></tr>`).join("")}</tbody></table>`;
  }

  function compare(i) {
    if (!projection) return;
    const p = actual.points[i], n = actual.nav;
    const pair = [p.change,projection.simulated.points[i].change];
    const rows = [["预估盈亏",pair,signed]];
    if (n>0) {
      rows.push(["净值影响",pair.map(v=>v/n),percent.format,pointsText]);
      if (!actual.unknown.length && actual.covered===actual.contracts.length)
        rows.push(["情景账户净值",pair.map(v=>n+v),usd,signed]);
    }
    if (limit.room != null)
      rows.push(["剩余风险预算", pair.map(v => (limit.room + budgetCents(v)) / 100), usd, signed]);
    el("compare").hidden = !!p.invalid;
    el("compare").innerHTML = p.invalid ? "" : table(rows);
  }

  function summarize() {
    projection = sizePositions(actual,plan.targets);
    budget.compare(actual.symbol === "SPY" ? plan : undefined);
    refreshHalf();
    const {cash,stats} = projection;
    const partial = actual.unknown.length || actual.covered!==actual.contracts.length;
    el("cash").textContent = `模拟中 · 已调整 ${plan.targets.size} 项 · ${cash<0?"净支出":cash>0?"净回笼":"净现金流"} ${usd(Math.abs(cash))}${partial?" · 部分覆盖":""}`;
    el("stats").innerHTML = table([
      ["Delta（股）",stats.delta,number,deltaText],["Theta（美元/日）",stats.theta,signed],
      ["当日 −10%",stats.down,signed],["当日 +10%",stats.up,signed]
    ]);
    editor.querySelectorAll("[data-leg]").forEach(row=>{
      const c=actual.contracts[row.dataset.leg], n=count(c);
      row.querySelector("output").textContent = deltaText(n-Math.abs(c.quantity))+" 张";
      row.querySelector("[data-act=minus]").disabled = !n;
      row.querySelector("[data-act=plus]").disabled = n===Number.MAX_SAFE_INTEGER;
    });
    el("plan").hidden = false;
    el("views").hidden = el("compare").hidden = false;
  }

  function updatePlan() {
    if (!actual) return;
    tip.hidden = true;
    el("expiry-note").textContent = "";
    if (plan) summarize();
    renderHeat();
  }
  function togglePlan(half = false) {
    if (!actual?.covered) return;
    if (half && (el("half").hidden || (plan && !plan.half))) return;
    window.guestUsage?.action(plan ? "closeSize" : "size");
    if (plan) closePlan();
    else {
      const targets = half ? halfPositionTargets(actual) : new Map();
      if (!targets) return;
      plan = {key:sizingKey(account,actual),targets,view:"simulated",half};
      el("size").textContent = "退出模拟";
      el("size-note").textContent = "";
      editor.hidden = false;
      el("fold").setAttribute("aria-expanded","true");
      el("fold").textContent = "收起编辑";
      renderEditor();
    }
    updatePlan();
  }
  el("size").onclick = () => togglePlan();
  el("half").onclick = () => togglePlan(true);
  el("fold").onclick = () => {
    editor.hidden = !editor.hidden;
    el("fold").setAttribute("aria-expanded",String(!editor.hidden));
    el("fold").textContent = editor.hidden ? "展开编辑" : "收起编辑";
  };
  el("restore").onclick = () => {
    if (plan.targets.size) window.guestUsage?.action("reset");
    plan.half = false;
    plan.targets.clear();
    el("size-error").textContent = "";
    renderEditor();
    updatePlan();
  };
  el("views").onclick = e => {
    if (plan && e.target.dataset.book) {
      plan.view=e.target.dataset.book;
      renderHeat();
    }
  };

  function peek(on) {
    if (held===on || !plan || !actual || plan.view==="actual") return;
    held = on;
    renderHeat();
  }
  hold.onpointerdown = e => {
    if (e.button!==0) return;
    hold.setPointerCapture(e.pointerId);
    peek(true);
  };
  hold.onpointerup = hold.onpointercancel = hold.onlostpointercapture = hold.onblur = () => peek(false);
  window.addEventListener("blur",()=>peek(false));
  hold.onkeydown = hold.onkeyup = e => {
    if (e.key===" ") { e.preventDefault(); peek(e.type==="keydown"); }
  };
  function preview(e) {
    const button = e.target.closest("[data-cell]");
    if (!projection || !button || e.pointerType==="touch") return;
    const i=Number(button.dataset.cell), p=actual.points[i], nav=actual.nav;
    if (p.invalid) { tip.hidden=true; return; }
    const diff=projection.impact.points[i].change;
    tip.textContent = [
      actual.columns[Math.floor(i/21)].date+" · "+usd(p.spot)+" ("+percent.format((p.spot-actual.spot)/actual.spot)+")",
      "实际持仓　"+signed(p.change),
      "模拟持仓　"+signed(projection.simulated.points[i].change),
      "调仓影响　"+signed(diff)+(nav>0?" · "+pointsText(diff/nav):"")
    ].join("\n");
    tip.hidden=false;
    const r=button.getBoundingClientRect();
    tip.style.left=Math.max(6,Math.min(innerWidth-tip.offsetWidth-6,r.left))+"px";
    tip.style.top=(r.top>tip.offsetHeight+12?r.top-tip.offsetHeight-8:r.bottom+8)+"px";
  }
  grid.addEventListener("pointerover",preview);
  grid.addEventListener("focusin",preview);
  for (const ev of ["pointerleave","focusout","click","scroll"]) grid.addEventListener(ev,()=>tip.hidden=true);
  window.addEventListener("scroll",()=>tip.hidden=true);

  const symbolSelect = el("symbol");
  symbolSelect.onchange = () => {
    closePlan(plan ? "已切换标的，原模拟方案已清空。" : "");
    locked = undefined;
    sortBy.clear();
    resetBaseline();
    load(account);
  };
  function reloadView() { load(account); }
  for (const id of ["span","days","path"]) el(id).onchange = reloadView;
  el("display").onchange = () => { if (data?.columns) renderHeat(); };

  function resetBaseline(status = "正在核对持仓与同日收盘价…") {
    el("stress-title").textContent = (symbolSelect.value || "期权") + " 压力测试";
    el("stress-status").textContent = status;
    el("stress-base").replaceChildren();
    el("exclusions").open = false;
    el("exclusions").hidden = true;
  }

  function clearHeat() {
    grid.replaceChildren();
    for (const id of ["expiry-note","cell-label","values"]) el(id).replaceChildren();
    groups.replaceChildren();
  }

  function reset() {
    version++;
    el("stress-panel").open = true;
    symbolSelect.replaceChildren();
    symbolSelect.disabled = true;
    controller?.abort();
    simulation.hidden = true;
    simulation.removeAttribute("aria-busy");
    resetBaseline();
    clearHeat();
    actual = undefined;
    closePlan();
    el("size").disabled = true;
    locked = undefined;
    for (const id of ["span","days","path","display"]) {
      const select = el(id);
      select.selectedIndex = [...select.options].findIndex(o => o.defaultSelected);
      if (select.selectedIndex < 0) select.selectedIndex = 0;
    }
    sortBy.clear();
  }

  function metrics(node, entries) {
    node.innerHTML = entries.map(([label, value, color = ""]) =>
      `<div><span>${label}</span><strong class="${color}">${value}</strong></div>`).join("");
  }

  function baseline() {
    const { target, date, source, spot, nav, covered, contracts, unknown, message } = data;
    const status = [date !== target && `目标日 ${target}（美东）不可用`, data.fallbackReason,
      date && (covered && date !== target ? `已回溯至 ${date} 的持仓和收盘价（美东）` : `估值 ${date}（美东）`),
      source, data.quoteStatus?.stale && "过期行情回用", data.quoteStatus?.persistence === "failed" && "本次行情未保存", message, date && !(nav > 0) && "缺少同日正美元净值，净值影响待核对"];
    el("stress-status").textContent = status.filter(Boolean).join(" · ");
    const coverage = `${covered}/${contracts.length}`;
    const rate = contracts.length && !unknown.length ? ` · ${(100 * covered / contracts.length).toFixed(1)}%` : "";
    metrics(el("stress-base"), [
      [data.symbol ? escapeHTML(data.symbol) + " 基准价" : "标的基准价", usd(spot)], ["已覆盖期权净市值", covered ? usd(data.base) : "—"],
      ["同日账户净值", usd(nav)], [unknown.length ? "已识别合约 · 范围待核对" : "合约覆盖", contracts.length ? coverage + rate : "—"]
    ]);
    const excluded = contracts.filter(c => c.reason);
    const reasons = [...unknown, ...excluded.map(c => c.id + " · " + c.reason)];
    el("exclusions").hidden = !reasons.length;
    el("coverage").textContent = `待核对 · ${unknown.length} 个标的未识别，${excluded.length} 个所选标的合约未计入`;
    el("reasons").innerHTML = reasons.map(reason => `<li>${escapeHTML(reason)}</li>`).join("");
    el("history").hidden = !unknown.length && !excluded.some(c => c.reason.includes("历史成交"));
    simulation.hidden = !covered;
    el("positions").hidden = !excluded.some(c => c.reason === "缺少日终报价");
  }

  async function load(scope) {
    const request = ++version;
    controller?.abort();
    controller = new AbortController();
    account = scope;
    const params = new URLSearchParams({
      account: scope.id, currency: scope.currency, view: "heatmap",
      range: Number(el("span").value) / 100, days: el("days").value, path: el("path").value
    });
    if (symbolSelect.value) params.set("symbol", symbolSelect.value);
    const path = el("path").value === "linear" ? "在指定天数内线性到达目标价" : "立即到达目标价并保持不变";
    // Keep the filters and the previous grid's footprint until we can replace it.
    simulation.setAttribute("aria-busy", "true");
    el("assumption").textContent = "正在更新压力情景…";
    el("size").disabled = true;
    el("half").disabled = true;
    held = false;
    tip.hidden = true;
    cancelAnimationFrame(frame);
    actual = data = projection = undefined;
    el("grid-count").textContent = "加载中…";
    try {
      const result = await apiRequest("/api/risk/stress?" + params, {signal: controller.signal});
      if (version !== request) return;
      const scroll = [grid.scrollLeft,grid.scrollTop];
      clearHeat();
      actual = data = result;
      symbolSelect.replaceChildren(...result.symbols.map(symbol => new Option(symbol, symbol)));
      symbolSelect.value = result.symbol;
      symbolSelect.disabled = !result.symbols.length || (result.symbols.length === 1 && !!symbolSelect.value);
      el("assumption").textContent = `每格仅重估 ${result.symbol} 期权，其他资产不变。标的${path}。按自然日计，固定各合约隐含波动率。`;
      if (plan && plan.key !== sizingKey(account,actual)) closePlan("估值基准已变化，已退出模拟。");
      el("size").disabled = !actual.covered;
      if (plan && actual.covered) {
        renderEditor();
        el("size-error").textContent = "";
        summarize();
      }
      baseline();
      el("stress-title").textContent = (data.symbol || "期权") + " 压力测试";
      el("grid-count").textContent = data.covered ? "价格 × 时间 · " + data.points.length + " 种情景" : "查看数据缺口";
      refreshHalf();
      if (!data.covered) return;
      el("display").options[1].disabled = !(data.nav > 0);
      if (!(data.nav > 0)) el("display").value = "usd";
      renderHeat();
      grid.scrollTo(...scroll);
    } catch (error) {
      if (version !== request) return;
      simulation.hidden = true;
      clearHeat();
      resetBaseline(error.message);
      el("grid-count").textContent = "加载失败，查看详情";
      if (plan) closePlan("估值加载失败，请重新选择情景。");
      refreshHalf();
    } finally {
      if (version === request) {
        simulation.removeAttribute("aria-busy");
        el("half").disabled = false;
      }
    }
  }

  function expirySpot(target, days, horizon) {
    return horizon && el("path").value === "linear" ? data.spot + (target - data.spot) * days / horizon : target;
  }

  function renderHeat() {
    tip.hidden=true;
    const view = currentView();
    if (projection) {
      data=projection[view];
      hold.disabled=plan.view==="actual";
      hold.setAttribute("aria-pressed",String(held));
      el("views").querySelectorAll("[data-book]").forEach(b=>b.setAttribute("aria-pressed",String(b.dataset.book===view)));
    }
    const { columns, points, nav, spot } = data;
    const ratio = el("display").value === "nav";
    const peak = projection?.peak || points.reduce((m,p) => p.invalid ? m : Math.max(m, Math.abs(p.change)), .01);
    // Preserve scroll and keyboard focus while quantities and views change.
    const tableNode = grid.querySelector("table");
    grid.querySelectorAll(".heat-mark,.heat-band").forEach(mark=>mark.remove());
    const ticks = chartMonthTicks(columns.map(c => c.date));
    const keyDates = new Set(ticks.filter(t => t.priority >= 2).map(t => t.index));
    const header = columns.map((c,j) => {
      const tick = ticks.find(t => t.index === j);
      const label = tick ? chartDateLabels([{...tick,index:0}], () => 42, 84, 12) : "";
      const target = projection && c.expiring ? projection.simulated.contracts.reduce((sum,leg)=>
        sum+(leg.changes && leg.expiry===c.date?Math.abs(leg.quantity):0),0) : null;
      return `<th scope="col" class="${keyDates.has(j) ? "key-date" : ""}">
        <svg width="84" height="16" aria-hidden="true">${label}</svg>
        ${c.date.slice(5).replace("-","/")} · ${c.days ? "+" + c.days + "天" : "当前"}
        ${c.expiring ? `<button data-expiry="${j}" type="button">到期 ${c.expiring}${target==null?"":"→"+target} 张</button>` : ""}
      </th>`;
    }).join("");
    let rows = "";
    for (let r = 20; r >= 0; r--) {
      const price = points[r].spot;
      const move = percent.format((price-spot)/spot);
      rows += `<tr class="${r===10 ? "heat-zero" : ""}"><th scope="row">${usd(price)} <span>${move}</span></th>`;
      columns.forEach((col,j) => {
        const k = j*21+r, p = points[k];
        const strength = Math.sqrt(Math.abs(p.change)/peak);
        const color = p.change < 0 ? "var(--red)" : "var(--green)";
        const bg = !p.change || p.invalid ? "#f4f6f4" : `color-mix(in srgb, ${color} ${8+strength*84}%, white)`;
        const value = ratio ? percent.format(p.change/nav) : (p.change > 0 ? "+" : "") + compact.format(p.change);
        const title = col.date + " · " + data.symbol + " " + usd(price) + " (" + move + ") · " + (p.invalid || signed(p.change));
        if (tableNode) {
          const button = tableNode.tBodies[0].rows[20-r].cells[j+1].firstElementChild;
          button.textContent = p.invalid ? "—" : value;
          button.title = projection ? "" : title;
          button.setAttribute("aria-label",title);
          button.style.background = bg;
          button.style.color = strength > .69 ? "white" : "var(--ink)";
          return;
        }
        rows += `<td><button type="button" data-cell="${k}" title="${projection?"":escapeHTML(title)}" aria-label="${escapeHTML(title)}"
          style="background:${bg};color:${strength > .69 ? "white" : "var(--ink)"}" aria-pressed="false">${p.invalid ? "—" : value}</button></td>`;
      });
      rows += "</tr>";
    }
    if (tableNode) tableNode.tHead.rows[0].innerHTML = `<th scope="col">${escapeHTML(data.symbol)} · 涨跌幅</th>${header}`;
    else grid.innerHTML = `<table aria-label="${escapeHTML(data.symbol)} 情景盈亏"><thead><tr><th scope="col">${escapeHTML(data.symbol)} · 涨跌幅</th>${header}</tr></thead><tbody>${rows}</tbody></table>`;
    const day = columns.findIndex(c => c.days === locked?.days);
    const row = points.slice(0,21).findIndex(p => Math.abs(p.spot - locked?.spot) < 1e-7);
    el("balance").hidden = view==="impact";
    if (view!=="impact") markBalance();
    limit = heatBudget(budget.report, account, actual);
    pickCell(day >= 0 && row >= 0 ? day*21+row : columns.findIndex(c => c.days === 30)*21+10);
  }

  function pickCell(k) {
    const p = data.points[k], col = data.columns[Math.floor(k / 21)];
    selected = k;
    locked = {days:col.days,spot:p.spot};
    grid.querySelector('[aria-pressed="true"]')?.setAttribute("aria-pressed","false");
    grid.querySelector(`[data-cell="${k}"]`).setAttribute("aria-pressed","true");
    const move = percent.format((p.spot-data.spot)/data.spot);
    const partial = data.unknown.length || data.covered < data.contracts.length;
    const share = data.nav > 0 ? percent.format(p.change/data.nav) : "—";
    el("cell-label").textContent = `${col.date} · ${col.days ? "+"+col.days+" 天" : "当前"} · ${data.symbol} ${usd(p.spot)}（${move}）`;
    compare(k);
    if (p.invalid) {
      el("values").textContent = p.invalid;
      groups.replaceChildren();
      return;
    }
    const entries = [
      [partial ? "已覆盖持仓的估值变化" : "所选标的期权估值变化",signed(p.change),tone(p.change)],
      ["占账户净值",share],["存续期权净市值",usd(p.total-(p.settled || 0))],
      ["模拟到期结算净额",usd(p.settled || 0)]
    ];
    if (projection) {
      el("values").replaceChildren();
      if (currentView()!=="impact") metrics(el("values"),entries.slice(2));
      el("cell-label").textContent += " · " + ({actual:"实际持仓",simulated:"模拟持仓",impact:"调仓影响"})[currentView()];
    } else metrics(el("values"),entries);
    if (!projection && !partial && data.nav > 0) el("cell-label").textContent += " · 情景账户净值 " + usd(data.nav+p.change);
    const info = document.createElement("div");
    info.className = "heat-breaks";
    info.textContent = "当列盈亏平衡 · " + (balanceText(col) || "范围内未检测到交点");
    if (currentView()!=="impact") el("cell-label").append(info);
    if (limit.reason && currentView() !== "impact") {
      const message = document.createElement("div");
      message.className = "heat-breaks";
      message.textContent = limit.reason;
      el("cell-label").append(message);
    }
    if (limit.room != null && currentView() !== "impact") {
      const remaining = limit.room + budgetCents(p.change);
      const start = Math.floor(k/21) * 21;
      const boundary = budgetColumn(data.points.slice(start, start+21), limit.room);
      const line = document.createElement("div");
      const label = remaining < 0 ? "预算缺口 " : remaining === 0 ? "触线 · 剩余 " : "剩余预算 ";
      const amount = document.createElement("strong");
      amount.className = remaining <= 0 ? "negative" : "positive";
      amount.textContent = label + usd(Math.abs(remaining)/100);
      const prices = balanceText({balance:boundary.bands});
      line.append("手动底线 " + usd(limit.floor/100) + " · ", amount,
        " · 当列预算耗尽价（估算） · " + [prices,boundary.note].filter(Boolean).join(" · "));
      el("cell-label").append(line);
    }
    contributions(k);
  }

  grid.addEventListener("click", event => {
    const button = event.target.closest("button");
    if (!button) return;
    if (button.dataset.cell != null) pickCell(Number(button.dataset.cell));
    if (button.dataset.expiry != null) {
      const date = data.columns[button.dataset.expiry].date;
      el("expiry-note").textContent = date + " 到期 · " + actual.contracts.filter(c => c.changes && c.expiry === date)
        .map(c => `${c.quantity > 0 ? "Long" : "Short"} ${c.strike}${c.right} × ${Math.abs(c.quantity)}${plan?" → "+count(c):""}`).join("，");
    }
  });
  grid.addEventListener("pointerover", event => {
    if (event.pointerType !== "mouse") return;
    const td = event.target.closest("td");
    grid.querySelectorAll(".heat-hover").forEach(n => n.classList.remove("heat-hover"));
    if (!td) return;
    for (const row of grid.querySelector("table").rows) row.cells[td.cellIndex].classList.add("heat-hover");
  });
  grid.onpointerleave = () => grid.querySelectorAll(".heat-hover").forEach(n => n.classList.remove("heat-hover"));

  function balanceText(column) {
    const price = n => usd(n) + " (" + percent.format((n-data.spot)/data.spot) + ")";
    return (column.balance || []).map(({low,high}) =>
      low === high ? price(low) : price(low) + " 至 " + price(high)).join("、");
  }

  // Anchor the marks to their own cells, including on narrow, scrolling screens.
  // Separate marks avoid joining unrelated roots across expirations.
  function markBalance() {
    el("balance").hidden = false;
    const rows = grid.querySelector("tbody").rows;
    const first = data.points[0].spot, step = (data.points[20].spot-first)/20;
    data.columns.forEach((col,j) => {
      for (const {low,high} of col.balance || []) {
        const top = 20 - (high-first)/step;
        const bottom = 20 - (low-first)/step;
        for (let r = Math.round(top); r <= Math.round(bottom); r++) {
          const marker = document.createElement("i");
          const band = high !== low;
          marker.className = band ? "heat-band" : "heat-mark";
          marker.style.top = Math.max(0,50+100*(top-r)) + "%";
          if (band) marker.style.bottom = Math.max(0,50-100*(bottom-r)) + "%";
          marker.title = balanceText(col);
          rows[r].cells[j+1].append(marker);
        }
      }
    });
  }

  function refreshBudget() {
    refreshHalf();
    if (!actual?.covered || !grid.querySelector("table")) return;
    limit = heatBudget(budget.report, account, actual);
    pickCell(selected);
  }

  function contributions(i) {
    const source = data;
    const totals = source.points[i].groups;
    el("contributions").previousElementSibling.textContent = "风险贡献" + (plan ? " · "+(({actual:"实际持仓",simulated:"模拟持仓",impact:"调仓影响"})[currentView()]) : "");
    const max = Math.max(.01, ...Object.values(totals).map(Math.abs));
    const headings = ["到期日", "行权价", "类型", "方向", "张数", "日终价", "情景价", "盈亏变化"];
    headings.push("到期标的价");
    const column = data.columns?.[Math.floor(i / 21)];
    for (const name of ["Long Call","Short Call","Long Put","Short Put"]) {
      let section = groups.querySelector(`[data-group="${name}"]`);
      if (!section) {
        section = document.createElement("details");
        section.dataset.group = name;
        section.innerHTML = `<summary><span>${name}</span><span class="stress-track"><i></i></span><strong></strong></summary>
          <div class="table-scroll"><table><thead><tr><th>标的</th>${headings.map((title, col) =>
            `<th><button type="button" class="leaps-link" data-col="${col}">${title}</button></th>`).join("")}</tr></thead><tbody></tbody></table></div>`;
        groups.append(section);
      }
      const value = totals[name];
      const bar = section.querySelector("i");
      const length = 50 * Math.abs(value) / max;
      bar.style.width = length + "%";
      bar.style.left = (value < 0 ? 50 - length : 50) + "%";
      bar.style.background = value < 0 ? "var(--red)" : "var(--green)";
      const total = section.querySelector("strong");
      total.className = tone(value);
      total.textContent = signed(value);
      const [direction, type] = name.split(" ");
      const rows = source.contracts.map((c,index)=>[c,actual.contracts[index]])
        .filter(([c,orig]) => c.changes && (orig.quantity > 0) === (direction === "Long") && c.right === type[0])
        .map(([c,orig]) => {
          const row = [c.expiry, c.strike, type, direction, currentView()==="impact" ? Math.abs(orig.quantity)+" → "+Math.abs(c.quantity) : Math.abs(c.quantity), c.mark, c.prices[i], c.changes[i]];
          const expiry = data.columns.find(col => col.date === c.expiry);
          const settled = expiry && expiry.days <= column.days;
          row.push(settled ? expirySpot(data.points[i].spot, expiry.days, column.days) : null);
          return row;
        });
      const [col, order] = sortBy.get(name) || [7, 1];
      rows.sort((a,b) => order * (typeof a[col] === "string" ? a[col].localeCompare(b[col]) : a[col]-b[col]));
      section.querySelectorAll("button").forEach((button, index) => {
        button.textContent = headings[index] + (index !== col ? "" : order > 0 ? " ↑" : " ↓");
      });
      section.querySelector("tbody").innerHTML = rows.map(row =>
        `<tr><td>${escapeHTML(data.symbol)}</td>${row.map((v,j) => `<td class="${j === 7 ? tone(v) : ""}">${j === 7 ? signed(v) : j === 1 || j >= 5 ? (j === 6 && row[8] != null ? "结算 " : "") + usd(v) : escapeHTML(String(v))}</td>`).join("")}</tr>`
      ).join("") || '<tr><td colspan="10">该方向暂无已覆盖合约</td></tr>';
    }
  }

  groups.addEventListener("click", event => {
    const button = event.target.closest("[data-col]");
    if (!button) return;
    const name = button.closest("details").dataset.group;
    const col = Number(button.dataset.col);
    const [old, order] = sortBy.get(name) || [7,1];
    sortBy.set(name, [col, col === old ? -order : 1]);
    contributions(selected);
  });
  el("positions").addEventListener("click", () => openImport("positions", account));
  el("history").addEventListener("click", () => openImport("trades", account));
  return { load, reset, refreshBudget };
}
