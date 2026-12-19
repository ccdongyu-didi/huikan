function setupRiskWorkspace({ $, apiRequest, escapeHTML, accountDrawdowns, drawdownDays, openImport, openDrawdown, openPMCC }) {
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

  const stress = setupAccountStress({ el, apiRequest, escapeHTML, percent, openImport });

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
    stress.load(account);
  }

  async function load() {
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
  return load;
}

// Bind the account snapshot to a single scenario grid. Preview and selection stay local.
function setupAccountStress({ el, apiRequest, escapeHTML, percent, openImport }) {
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
  let width, left, right, x, y;

  function reset() {
    version++;
    controller?.abort();
    data = undefined;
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
    const previous = data?.points?.[selected]?.spot;
    el("stress-status").textContent = "正在核对持仓与同日收盘价…";
    if (!data) {
      el("shock-label").textContent = "SPY 期权 · 估值变化";
      el("shock").textContent = "—";
      el("shock-note").textContent = "正在测算…";
      el("stress-base").replaceChildren();
      el("simulation").hidden = el("exclusions").hidden = true;
    }
    try {
      const result = await apiRequest("/api/risk/stress?" + params, {signal: controller.signal});
      if (version !== request) return;
      data = result;
      baseline();
      if (!data.covered) {
        el("shock").textContent = "—";
        return;
      }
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
      if (!data) el("shock-note").textContent = error.message;
      else if (data.covered) controls();
    }
  }

  function controls() {
    const span = data.points.at(-1).spot - data.spot;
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
    if (!data?.covered || !curve.clientWidth) return;
    width = curve.clientWidth;
    left = width < 500 ? 49 : 74;
    right = width - (width < 500 ? 36 : 48);
    const last = data.points.length - 1;
    const limit = Math.max(.01, ...data.points.map(p => Math.abs(p.change)));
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
      <g id="risk-pointer"><line y1="12" y2="235" stroke="currentColor" opacity=".5"/><circle r="5" stroke="white" stroke-width="2"/></g>
    </svg>`;
    show(selected);
  }

  function show(i) {
    if (!data?.covered) return;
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
      el("shock-label").textContent = `SPY ${move(point)} · 期权估值变化`;
      el("shock").textContent = change;
      el("shock").className = tone(point.change);
      el("shock-note").textContent = `${data.date} · 已覆盖 ${data.covered} 个合约${partial ? "（部分）" : ""} · 占净值 ${share}`;
    }
    contributions(i);
  }

  function contributions(i) {
    const totals = data.points[i].groups;
    const max = Math.max(.01, ...Object.values(totals).map(Math.abs));
    const headings = ["到期日", "行权价", "类型", "方向", "张数", "日终价", "情景价", "盈亏变化"];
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
      const rows = data.contracts.filter(c => c.changes && (c.quantity > 0) === (direction === "Long") && c.right === type[0])
        .map(c => [c.expiry, c.strike, type, direction, Math.abs(c.quantity), c.mark, c.prices[i], c.changes[i]]);
      const [col, order] = sortBy.get(name) || [7, 1];
      rows.sort((a,b) => order * (typeof a[col] === "number" ? a[col]-b[col] : a[col].localeCompare(b[col])));
      section.querySelectorAll("button").forEach((button, index) => {
        button.textContent = headings[index] + (index !== col ? "" : order > 0 ? " ↑" : " ↓");
      });
      section.querySelector("tbody").innerHTML = rows.map(row =>
        `<tr><td>SPY</td>${row.map((v,j) => `<td class="${j === 7 ? tone(v) : ""}">${j === 7 ? signed(v) : j === 1 || j >= 5 ? usd(v) : escapeHTML(String(v))}</td>`).join("")}</tr>`
      ).join("") || '<tr><td colspan="9">该方向暂无已覆盖合约</td></tr>';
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
