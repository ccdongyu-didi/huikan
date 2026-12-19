function setupRiskWorkspace({ chartMonthTicks, chartDateLabels, $, apiRequest, escapeHTML, accountDrawdowns, drawdownDays, openImport, openDrawdown, openPMCC }) {
  const el = (name) => $("#risk-" + name);
  const exDateKey = "huikan.risk.spyExDate";
  const percent = new Intl.NumberFormat("zh-CN", { style: "percent", maximumFractionDigits: 2, signDisplay: "exceptZero" });
  const money = (currency) => new Intl.NumberFormat("zh-CN", { style: "currency", currency, maximumFractionDigits: 2 });
  const key = ({ id, currency }) => JSON.stringify([id, currency]);
  const focusSection = (name) => {
    const title = el(name + "-title");
    title.scrollIntoView({ block: "start" });
    title.focus({ preventScroll: true });
  };
  let report, requestVersion = 0;
  let exDate = "";
  try { exDate = localStorage.getItem(exDateKey) || ""; } catch {}
  el("ex-date").value = exDate;

  function renderDrawdown() {
    const { account, adjusted = [] } = report;
    const points = adjusted || [];
    const last = points.at(-1);
    const date = last?.date;
    const { byDate, episodes } = accountDrawdowns(points);
    const current = byDate.get(date);
    const amount = money(account?.currency || "USD");
    el("drawdown").textContent = current ? amount.format(current.amount) : "—";
    el("drawdown").classList.toggle("negative", current?.amount > 0);
    const maximum = episodes.reduce((max, item) => Math.max(max, item.depth), 0);
    const note = current ? [
      `已核对至 ${date}`, `区间最大 ${amount.format(maximum)}`,
      current.amount > 0 ? `距峰值 ${drawdownDays(current.peak, date)} 天` : "位于区间高点",
      date < account.navDate ? "后续出入金待核对" : ""
    ].filter(Boolean).join(" · ") : "等待已核对出入金的净值";
    el("drawdown-note").textContent = note;
    el("open-drawdown").hidden = !current;
  }

  function renderAlerts() {
    const { alerts, snapshotDate, targetDate, stress, exDate } = report;
    const first = alerts[0];
    el("priority").textContent = first?.strategy || (snapshotDate === targetDate ? "暂无待办" : "待同步持仓");
    el("priority-note").textContent = first
      ? [first.contract, first.reasons[0], alerts.length > 1 ? `另有 ${alerts.length - 1} 项` : ""].filter(Boolean).join(" · ")
      : snapshotDate === targetDate ? "依据已归档 PMCC 持仓" : "待核对最新交易日的快照";
    el("open-alerts").hidden = !first;
    const notes = ["到期提醒为 7 个自然日 · 实值检查覆盖 SPY 短 Call"];
    if (snapshotDate !== targetDate) notes.push("持仓快照缺失或滞后，待办按本地归档推算");
    if (!stress.spot) notes.push("同日 SPY 价格暂不可用，实值未核对");
    if (!exDate) notes.push("未填写 SPY 除息日");
    if (!first) notes.push("暂无已识别待办");
    el("alerts-status").textContent = notes.join(" · ");
    el("alerts").innerHTML = alerts.map((item) => `<li>
      <div><strong>${escapeHTML(item.strategy)}</strong>${item.contract ? `<span>${escapeHTML(item.contract)}</span>` : ""}</div>
      <span>${escapeHTML(item.reasons.join(" · "))}</span>
      <button class="leaps-link" type="button" data-strategy="${item.strategyId}" data-holding="${escapeHTML(item.holdingId || "")}">查看持仓</button>
    </li>`).join("");
  }

  const budget = setupRiskBudget({ el, apiRequest, escapeHTML });
  const stress = setupAccountStress({ budget, chartMonthTicks, chartDateLabels, el, apiRequest, escapeHTML, percent, openImport });

  function render() {
    const account = report.account;
    el("account").replaceChildren(...report.accounts.map((item) =>
      new Option(`账户 · ${item.id.slice(-4)} · ${item.currency}`, key(item))));
    if (account) el("account").value = key(account);
    el("account").disabled = report.accounts.length < 2;
    el("ex-date").min = report.targetDate;
    el("ex-date").value = report.exDate;
    el("dates").textContent = [
      `目标 ${report.targetDate}（美东）`, account?.navDate ? `净值 ${account.navDate}` : "净值待同步",
      report.snapshotDate ? `持仓快照 ${report.snapshotDate}` : "持仓快照待同步"
    ].join(" · ");
    el("status").textContent = account ? "" : "暂无可用账户，请先导入或同步 IBKR 数据。";
    for (const name of ["summary", "alerts-panel", "stress-panel"]) el(name).hidden = !account;
    if (!account) return;
    renderDrawdown();
    renderAlerts();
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
    if (exDate) params.set("exDate", exDate);
    for (const name of ["summary", "alerts-panel", "stress-panel"]) el(name).hidden = true;
    el("dates").textContent = "";
    el("status").textContent = "正在读取净值、持仓与压力测算…";
    el("refresh").disabled = true;
    try {
      const next = await apiRequest("/api/risk?" + params);
      if (version !== requestVersion) return;
      report = next;
      exDate = report.exDate;
      try {
        if (exDate) localStorage.setItem(exDateKey, exDate);
        else localStorage.removeItem(exDateKey);
      } catch {}
      render();
    } catch (error) {
      if (version === requestVersion) {
        if (report) {
          exDate = report.exDate;
          render();
        }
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
  el("open-alerts").addEventListener("click", () => focusSection("alerts"));
  el("open-stress").addEventListener("click", () => focusSection("stress"));
  el("ex-form").addEventListener("submit", (event) => {
    event.preventDefault();
    exDate = el("ex-date").value;
    load();
  });
  el("alerts").addEventListener("click", (event) => {
    const target = event.target.closest("[data-strategy]");
    if (target) openPMCC(Number(target.dataset.strategy), target.dataset.holding);
  });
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
  const curve = el("curve");
  const groups = el("contributions");
  const amount = () => el("unit").value === "amount";
  const sortBy = new Map();
  let account, data, selected, version = 0, controller;
  let heat = false, locked, curveSpot, curveRadius = .1;
  const grid = el("grid");
  let actual, plan, projection, frame, held = false;
  const editor = el("editor"), hold = el("hold"), tip = el("tip");
  const currentView = () => held ? "actual" : plan?.view;
  const number = n => Number.isFinite(n) ? Number(n.toFixed(2)).toLocaleString("en-US") : "—";
  const deltaText = n => (n>0 ? "+" : "") + number(n);
  const pointsText = n => deltaText(n*100) + " 个百分点";
  const count = c => plan.targets.get(c.id) ?? Math.abs(c.quantity);

  function closePlan(note = "") {
    cancelAnimationFrame(frame);
    plan = projection = undefined;
    budget.compare();
    held = false;
    data = actual;
    el("size").textContent = "模拟调仓";
    el("size-note").textContent = note;
    for (const id of ["plan","views","compare","legend","tip"]) el(id).hidden = true;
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
    if (n === Math.abs(c.quantity)) plan.targets.delete(c.id);
    else plan.targets.set(c.id,n);
    cancelAnimationFrame(frame);
    frame = requestAnimationFrame(updatePlan);
  }
  editor.oninput = editor.onclick = edit;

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
    el("compare").innerHTML = p.invalid ? "" : table(rows);
  }

  function summarize() {
    projection = sizePositions(actual,plan.targets);
    budget.compare(plan);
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
    el("legend").hidden = heat;
    el("views").hidden = !heat;
  }

  function updatePlan() {
    if (!actual) return;
    tip.hidden = true;
    el("expiry-note").textContent = "";
    if (plan) summarize();
    if (heat) renderHeat();
    else draw();
  }
  el("size").onclick = () => {
    if (plan) closePlan();
    else {
      plan = {key:sizingKey(account,actual),targets:new Map(),view:"simulated"};
      el("size").textContent = "退出模拟";
      el("size-note").textContent = "";
      editor.hidden = false;
      el("fold").setAttribute("aria-expanded","true");
      el("fold").textContent = "收起编辑";
      renderEditor();
    }
    updatePlan();
  };
  el("fold").onclick = () => {
    editor.hidden = !editor.hidden;
    el("fold").setAttribute("aria-expanded",String(!editor.hidden));
    el("fold").textContent = editor.hidden ? "展开编辑" : "收起编辑";
  };
  el("restore").onclick = () => {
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
    if (held===on || !plan || !heat || !actual || plan.view==="actual") return;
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

  function viewMode(next) {
    heat = next;
    el("heat").hidden = el("heat-note").hidden = !heat;
    el("range").hidden = curve.hidden = el("curve-note").hidden = heat;
    el("heat-tab").setAttribute("aria-pressed", String(heat));
    el("line-tab").setAttribute("aria-pressed", String(!heat));
    for (const [name,[col]] of sortBy) if (!heat && col === 8) sortBy.delete(name);
    groups.replaceChildren();
  }
  function reloadView() {
    load(account, heat ? Number(el("span").value) / 100 : curveRadius, heat ? "range" : el("unit").value);
  }
  el("heat-tab").onclick = () => { if (!heat || !data) { viewMode(true); reloadView(); } };
  el("line-tab").onclick = () => { if (heat || !data) { viewMode(false); reloadView(); } };
  for (const id of ["span","days","path"]) el(id).onchange = reloadView;
  el("display").onchange = () => { if (data?.columns) renderHeat(); };
  let width, left, right, x, y;

  function reset() {
    version++;
    controller?.abort();
    actual = undefined;
    closePlan();
    el("size").disabled = true;
    viewMode(false);
    locked = curveSpot = undefined;
    curveRadius = .1;
    for (const id of ["span","days","path","display"]) {
      const select = el(id);
      select.selectedIndex = [...select.options].findIndex(o => o.defaultSelected);
      if (select.selectedIndex < 0) select.selectedIndex = 0;
    }
    sortBy.clear();
    groups.replaceChildren();
    el("unit").value = "range";
    el("exclusions").open = false;
  }

  function metrics(node, entries) {
    node.innerHTML = entries.map(([label, value, color = ""]) =>
      `<div><span>${label}</span><strong class="${color}">${value}</strong></div>`).join("");
  }

  function baseline() {
    const { target, date, source, spot, nav, covered, contracts, unknown, message } = data;
    const status = [date && `估值 ${date}（美东）`, date !== target && `目标日 ${target} 待同步`,
      source, message, date && !(nav > 0) && "缺少同日正美元净值，净值影响待核对"];
    el("stress-status").textContent = status.filter(Boolean).join(" · ");
    const coverage = `${covered}/${contracts.length}`;
    const rate = contracts.length && !unknown.length ? ` · ${(100 * covered / contracts.length).toFixed(1)}%` : "";
    metrics(el("stress-base"), [
      ["SPY 基准价", usd(spot)], ["已覆盖期权净市值", covered ? usd(data.base) : "—"],
      ["同日账户净值", usd(nav)], [unknown.length ? "已识别 SPY · 范围待核对" : "合约覆盖", contracts.length ? coverage + rate : "—"]
    ]);
    const excluded = contracts.filter(c => c.reason);
    const reasons = [...unknown, ...excluded.map(c => c.id + " · " + c.reason)];
    el("exclusions").hidden = !reasons.length;
    el("coverage").textContent = `待核对 · ${unknown.length} 个标的未识别，${excluded.length} 个 SPY 合约未计入`;
    el("reasons").innerHTML = reasons.map(reason => `<li>${escapeHTML(reason)}</li>`).join("");
    el("history").hidden = !unknown.length && !excluded.some(c => c.reason.includes("历史成交"));
    el("simulation").hidden = !covered;
    if (!covered) {
      el("shock-label").textContent = "SPY 期权 · 估值变化";
      el("shock-note").textContent = message;
    }
  }

  async function load(scope, radius = .1, unit = "range") {
    const request = ++version;
    controller?.abort();
    controller = new AbortController();
    account = scope;
    const params = new URLSearchParams({account: scope.id, currency: scope.currency, [unit]: radius});
    if (heat) {
      params.set("view","heatmap");
      params.set("days",el("days").value);
      params.set("path",el("path").value);
      const path = el("path").value === "linear" ? "在指定天数内线性到达目标价" : "立即到达目标价并保持不变";
      el("assumption").textContent = "每格独立测算，SPY " + path + "。按自然日计，固定各合约隐含波动率。";
    }
    const changingView = heat || !!data?.columns;
    el("size").disabled = true;
    held = false;
    tip.hidden = true;
    cancelAnimationFrame(frame);
    if (changingView) {
      actual = projection = undefined;
      el("plan").hidden = el("compare").hidden = el("views").hidden = el("legend").hidden = true;
    }
    const scroll = [grid.scrollLeft,grid.scrollTop];
    if (changingView || !data) {
      data = undefined;
      el("balance").hidden = true;
      grid.replaceChildren();
      el("expiry-note").replaceChildren();
      el("cell-label").textContent = "";
      el("values").replaceChildren();
      groups.replaceChildren();
      curve.replaceChildren();
    }
    el("stress-status").textContent = "正在核对持仓与同日收盘价…";
    if (!data) {
      el("shock-label").textContent = "SPY 期权 · 估值变化";
      el("shock").textContent = "—";
      el("shock-note").textContent = "正在测算…";
      el("stress-base").replaceChildren();
      el("simulation").hidden = !changingView;
      el("exclusions").hidden = true;
    }
    try {
      const result = await apiRequest("/api/risk/stress?" + params, {signal: controller.signal});
      if (version !== request) return;
      actual = data = result;
      if (plan && plan.key !== sizingKey(account,actual)) closePlan("估值基准已变化，已退出模拟。");
      el("size").disabled = !actual.covered;
      if (plan && actual.covered) {
        renderEditor();
        el("size-error").textContent = "";
        summarize();
      }
      baseline();
      if (!data.covered) {
        groups.replaceChildren();
        el("values").replaceChildren();
        curve.replaceChildren();
        el("shock").textContent = "—";
        return;
      }
      if (heat) {
        const available = data.nav > 0;
        el("display").options[1].disabled = !available;
        if (!available) el("display").value = "usd";
        renderHeat();
        grid.scrollTo(...scroll);
        return;
      }
      const previous = curveSpot;
      selected = 5;
      if (previous != null) {
        selected = data.points.reduce((best, p, i) =>
          Math.abs(p.spot - previous) < Math.abs(data.points[best].spot - previous) ? i : best, 0);
      }
      controls();
      draw();
    } catch (error) {
      if (version !== request) return;
      el("stress-status").textContent = error.message + (data ? " · 仍显示上次结果" : "");
      if (data?.covered) el("size").disabled = false;
      if (!data) {
        el("shock-note").textContent = error.message;
        if (plan) closePlan("估值加载失败，请重新选择情景。");
      }
      else if (!heat && data.covered) controls();
    }
  }

  function controls() {
    const span = data.points.at(-1).spot - data.spot;
    curveRadius = amount() ? span : span/data.spot;
    el("suffix").textContent = amount() ? "$" : "%";
    el("radius").value = Number((amount() ? span : span / data.spot * 100).toFixed(6));
    el("presets").innerHTML = [5, 10, 20].map(n =>
      `<button type="button" class="button-secondary" data-radius="${n}" aria-pressed="${Math.abs(span / data.spot * 100 - n) < 1e-6}">±${n}%</button>`).join("");
  }

  function move(point) {
    const delta = point.spot - data.spot;
    return amount() ? signed(delta) : percent.format(delta / data.spot);
  }

  function draw() {
    if (heat || !data?.covered || !curve.clientWidth) return;
    width = curve.clientWidth;
    left = width < 500 ? 49 : 74;
    right = width - (width < 500 ? 36 : 48);
    const last = data.points.length - 1;
    const limit = Math.max(projection?.peak || .01, ...data.points.map(p => Math.abs(p.change)));
    x = i => left + i / last * (right - left);
    y = n => 126 - n / limit * 104;
    const line = data.points.map((p, i) => `${x(i)},${y(p.change)}`).join(" ");
    const ticks = width < 500 ? [0,10,20] : [0,5,10,15,20];
    curve.innerHTML = `<svg viewBox="0 0 ${width} 270" aria-hidden="true">
      <defs><linearGradient id="stress-colors" gradientUnits="userSpaceOnUse" x1="0" x2="0" y1="0" y2="252">
        <stop offset="50%" stop-color="var(--green)"/><stop offset="50%" stop-color="var(--red)"/>
      </linearGradient></defs>
      ${[-1,-.5,0,.5,1].map(k => `<line x1="${left}" x2="${right}" y1="${y(k*limit)}" y2="${y(k*limit)}" stroke="${k ? "var(--line)" : "#84938a"}"/>
        <text text-anchor="end" x="${left-7}" y="${y(k*limit)+4}">${compact.format(k*limit)}</text>`).join("")}
      <line x1="${x(10)}" x2="${x(10)}" y1="15" y2="235" stroke="#84938a" stroke-dasharray="4 4"/>
      <polygon points="${left},126 ${line} ${right},126" fill="url(#stress-colors)" opacity=".10"/>
      <polyline points="${line}" stroke="url(#stress-colors)" fill="none" stroke-width="2.5"/>
      ${ticks.map(i => `<text text-anchor="middle" x="${x(i)}" y="254">${i === 10 ? "基准 "+usd(data.spot) : move(data.points[i])}</text>`).join("")}
      ${projection ? `<polyline points="${projection.simulated.points.map((p,i)=>x(i)+","+y(p.change)).join(" ")}" fill="none" stroke="#365ca5" stroke-width="2.5" stroke-dasharray="6 4"/>` : ""}
      <g id="risk-pointer"><line y1="12" y2="235" stroke="currentColor" opacity=".5"/><circle r="5" stroke="white" stroke-width="2"/></g>
    </svg>`;
    show(selected);
  }

  function show(i) {
    if (heat || !data?.covered) return;
    const point = data.points[i];
    const pointer = el("pointer");
    pointer.setAttribute("transform", `translate(${x(i)},0)`);
    const dot = pointer.querySelector("circle");
    dot.setAttribute("cy", y(point.change));
    dot.setAttribute("fill", point.change < 0 ? "var(--red)" : "var(--green)");
    const change = signed(point.change);
    const share = data.nav > 0 ? percent.format(point.change / data.nav) : "—";
    const partial = data.unknown.length || data.covered < data.contracts.length;
    curve.setAttribute("aria-valuenow", i);
    curve.setAttribute("aria-valuetext", `SPY ${move(point)}，估值变化 ${change}`);
    metrics(el("values"), [
      ["SPY 目标价 · " + move(point), usd(point.spot)],
      [partial ? "已覆盖持仓的估值变化" : "组合估值变化", change, tone(point.change)],
      ["占账户净值", share], ["情景净市值", usd(point.total)]
    ]);
    if (i === selected) {
      curveSpot = point.spot;
      el("shock-label").textContent = `SPY ${move(point)} · 期权估值变化`;
      el("shock").textContent = change;
      el("shock").className = tone(point.change);
      el("shock-note").textContent = `${data.date} · 已覆盖 ${data.covered} 个合约${partial ? "（部分）" : ""} · 占净值 ${share}`;
    }
    compare(i);
    contributions(i);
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
        const title = col.date + " · SPY " + usd(price) + " (" + move + ") · " + (p.invalid || signed(p.change));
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
    if (tableNode) tableNode.tHead.rows[0].innerHTML = `<th scope="col">SPY · 涨跌幅</th>${header}`;
    else grid.innerHTML = `<table aria-label="SPY 情景盈亏"><thead><tr><th scope="col">SPY · 涨跌幅</th>${header}</tr></thead><tbody>${rows}</tbody></table>`;
    const day = columns.findIndex(c => c.days === locked?.days);
    const row = points.slice(0,21).findIndex(p => Math.abs(p.spot - locked?.spot) < 1e-7);
    el("balance").hidden = view==="impact";
    if (view!=="impact") markBalance();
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
    el("cell-label").textContent = `${col.date} · ${col.days ? "+"+col.days+" 天" : "当前"} · SPY ${usd(p.spot)}（${move}）`;
    const prefix = projection ? ({actual:"实际",simulated:"模拟",impact:"调仓影响"})[currentView()] + " · " : "";
    el("shock-label").textContent = `${prefix}SPY ${move} · +${col.days} 天`;
    el("shock").textContent = p.invalid ? "—" : signed(p.change);
    el("shock").className = p.invalid ? "" : tone(p.change);
    el("shock-note").textContent = p.invalid || `${col.date} · ${partial ? "部分覆盖" : "期权盈亏"} · 占净值 ${share}`;
    compare(k);
    if (p.invalid) {
      el("values").textContent = p.invalid;
      groups.replaceChildren();
      return;
    }
    const entries = [
      [partial ? "已覆盖持仓的估值变化" : "组合估值变化",signed(p.change),tone(p.change)],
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

  function contributions(i) {
    const source = !heat && projection ? projection.simulated : data;
    const totals = source.points[i].groups;
    el("contributions").previousElementSibling.textContent = "风险贡献" + (plan ? " · "+(!heat?"模拟持仓":({actual:"实际持仓",simulated:"模拟持仓",impact:"调仓影响"})[currentView()]) : "");
    const max = Math.max(.01, ...Object.values(totals).map(Math.abs));
    const headings = ["到期日", "行权价", "类型", "方向", "张数", "日终价", "情景价", "盈亏变化"];
    if (heat) headings.push("到期标的价");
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
          const row = [c.expiry, c.strike, type, direction, heat && currentView()==="impact" ? Math.abs(orig.quantity)+" → "+Math.abs(c.quantity) : Math.abs(c.quantity), c.mark, c.prices[i], c.changes[i]];
          if (heat) {
            const expiry = data.columns.find(col => col.date === c.expiry);
            const settled = expiry && expiry.days <= column.days;
            row.push(settled ? expirySpot(data.points[i].spot, expiry.days, column.days) : null);
          }
          return row;
        });
      const [col, order] = sortBy.get(name) || [7, 1];
      rows.sort((a,b) => order * (typeof a[col] === "string" ? a[col].localeCompare(b[col]) : a[col]-b[col]));
      section.querySelectorAll("button").forEach((button, index) => {
        button.textContent = headings[index] + (index !== col ? "" : order > 0 ? " ↑" : " ↓");
      });
      section.querySelector("tbody").innerHTML = rows.map(row =>
        `<tr><td>SPY</td>${row.map((v,j) => `<td class="${j === 7 ? tone(v) : ""}">${j === 7 ? signed(v) : j === 1 || j >= 5 ? (j === 6 && row[8] != null ? "结算 " : "") + usd(v) : escapeHTML(String(v))}</td>`).join("")}</tr>`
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
  function indexAt(event) {
    const offset = event.clientX - curve.getBoundingClientRect().left;
    return Math.min(20, Math.max(0, Math.round((offset-left) * 20 / (right-left))));
  }
  curve.addEventListener("pointermove", event => {
    if (event.pointerType === "mouse") show(indexAt(event));
  });
  curve.addEventListener("pointerleave", () => { if (data?.covered) show(selected); });
  curve.addEventListener("click", event => {
    selected = indexAt(event);
    show(selected);
  });
  curve.addEventListener("keydown", event => {
    if (!["ArrowLeft","ArrowRight","Home","End"].includes(event.key)) return;
    event.preventDefault();
    if (event.key === "Home") selected = 0;
    else if (event.key === "End") selected = 20;
    else selected = Math.max(0, Math.min(20, selected + (event.key === "ArrowLeft" ? -1 : 1)));
    show(selected);
  });
  el("unit").addEventListener("change", () => { controls(); draw(); });
  el("range").addEventListener("submit", event => {
    event.preventDefault();
    load(account, Number(el("radius").value) / (amount() ? 1 : 100), el("unit").value);
  });
  el("presets").addEventListener("click", event => {
    if (event.target.dataset.radius) load(account, Number(event.target.dataset.radius)/100);
  });
  el("history").addEventListener("click", () => openImport("trades", account));
  new ResizeObserver(() => { if (curve.clientWidth !== width) draw(); }).observe(curve);
  return { load, reset };
}
