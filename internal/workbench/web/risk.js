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

  function renderStress() {
    const { stress, targetDate, snapshotDate } = report;
    const usd = money("USD");
    const modeled = stress.rows.filter(({change}) => Number.isFinite(change));
    el("shock").textContent = Number.isFinite(stress.change) ? usd.format(stress.change) : "—";
    el("shock").classList.toggle("negative", stress.change < 0);
    el("shock").classList.toggle("positive", stress.change > 0);
    el("shock-note").textContent = modeled.length
      ? [`${modeled.length} 个 SPY PMCC 策略`, Number.isFinite(stress.navShare) ? `占同日账户净值 ${percent.format(stress.navShare)}` : "账户净值比例待核对"].join(" · ")
      : "暂无可测算的 SPY PMCC 持仓";
    el("stress-status").textContent = stress.spot
      ? `${targetDate} 美东 · SPY ${usd.format(stress.spot)} → ${usd.format(stress.spot * (1 + stress.shock))} · ${stress.source}`
      : "等待同日 SPY 收盘价及可核对持仓";
    el("coverage").textContent = [
      stress.contracts != null ? `已完整纳入 ${stress.covered}/${stress.contracts} 个快照内的美元期权合约` :
        `基准日持仓快照待核对${snapshotDate ? "，最新快照 " + snapshotDate : ""}`,
      "测算覆盖已配对归档且报价齐全的 SPY PMCC，其他头寸与资产留待补齐"
    ].join(" · ");
    el("stress-rows").innerHTML = stress.rows.map((row, index) => `<li>
      <div><strong>${escapeHTML(row.name)}</strong><span>${escapeHTML(row.asset || "")}</span></div>
      ${Number.isFinite(row.change) ? `<div><strong class="${row.change < 0 ? "negative" : row.change > 0 ? "positive" : ""}">${usd.format(row.change)}</strong>
        ${index === 0 && row.change < 0 ? '<span>已测策略中下行影响最大</span>' : ""}</div>` : `<span>${escapeHTML(row.reason)}</span>`}
      <button class="leaps-link" type="button" data-strategy="${row.id}">查看策略</button></li>`).join("");
  }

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
    renderStress();
  }

  async function load() {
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
  el("import").addEventListener("click", openImport);
  el("open-drawdown").addEventListener("click", () => openDrawdown(report?.account));
  el("open-alerts").addEventListener("click", () => focusSection("alerts"));
  el("open-stress").addEventListener("click", () => focusSection("stress"));
  el("ex-form").addEventListener("submit", (event) => {
    event.preventDefault();
    exDate = el("ex-date").value;
    load();
  });
  for (const name of ["alerts", "stress-rows"]) {
    el(name).addEventListener("click", (event) => {
      const target = event.target.closest("[data-strategy]");
      if (target) openPMCC(Number(target.dataset.strategy), target.dataset.holding);
    });
  }
  return load;
}
