const budgetCents = value => Math.sign(value) * Math.round(Math.abs(value) * 100);

// Currency comparisons use integer cents. Round only the portfolio sum.
function budgetResults(report, targets) {
  const { nav, floor, stress, target, date } = report;
  const cents = budgetCents;
  const current = Number.isFinite(nav) && date === target;
  const room = current && floor != null ? cents(nav) - floor : null;
  const issues = [];
  const rows = [];
  if (!current || nav <= 0) issues.push("需要目标日正美元净值");
  if (stress) {
    if (!stress.spot && !stress.message) issues.push("缺少同日 SPY 收盘价");
    if (stress.date !== target) issues.push("持仓快照未同步");
    if (stress.nav !== nav) issues.push("净值未对齐，请刷新");
    if (stress.message) issues.push(stress.message);
    if (stress.unknown.length) issues.push(stress.unknown.length + " 个标的未识别");
    if (stress.covered !== stress.contracts.length || !stress.covered) {
      issues.push(...new Set(stress.contracts.map(c => c.reason).filter(Boolean)));
      if (!issues.length) issues.push("合约覆盖不足");
    }
    const complete = !issues.length;
    for (const [i, col] of (stress.columns || []).entries()) {
      const point = stress.points[i];
      let change = point?.change;
      if (targets && complete && !point?.invalid) {
        change = stress.contracts.reduce((sum, c) => {
          const size = targets.get(c.id);
          return sum + (size == null ? c.changes[i] : c.changes[i] * (size / Math.abs(c.quantity)));
        }, 0);
      }
      const valid = !point?.invalid && Number.isSafeInteger(cents(change));
      if (!valid) issues.push(col.days + " 天无法估值");
      const pnl = valid && stress.covered ? cents(change) : null;
      const value = complete && pnl != null ? cents(nav) + pnl : null;
      rows.push({ ...col, name: col.days ? col.days + " 天" : "即时", pnl, value,
        left: value == null || floor == null ? null : value - floor });
    }
  }
  if (floor != null && rows.length !== 3 && !issues.length) issues.push("缺少固定情景");
  const worst = !issues.length && rows.length === 3 && floor != null ? Math.min(...rows.map(r => r.left)) : null;
  const periods = rows.filter(r => worst != null && r.left === worst).map(r => r.name).join("、");
  return { room, rows, issues, worst, periods };
}

function setupRiskBudget({ el, apiRequest, escapeHTML, onChange }) {
  const panel = el("budget"), form = el("budget-form"), input = el("floor");
  const dollars = new Intl.NumberFormat("en-US", { style: "currency", currency: "USD" });
  const usd = n => n == null ? "—" : dollars.format(n / 100);
  const tone = n => n == null ? "" : n <= 0 ? "negative" : "positive";
  const summary = ({worst, periods}) => {
    if (worst == null) return "数据不足";
    if (worst < 0) return periods + "未通过 · 缺口 " + usd(-worst);
    if (!worst) return periods + "触线，无缓冲";
    return "三种情景均通过 · " + periods + "余量最小 " + usd(worst);
  };
  let scope, report, simulation, version = 0;
  function render() {
    if (!report) return;
    const { target, date, warning, nav, floor, fallback } = report;
    const stress = fallback || report.stress;
    const basis = fallback ? {target:fallback.date, date:fallback.date, nav:fallback.nav, stress, floor} : report;
    const { rows, worst, periods, issues } = budgetResults(basis);
    const room = Number.isFinite(nav) && floor != null ? budgetCents(nav) - floor : null;
    const asOf = el("budget-asof");
    panel.classList.toggle("no-floor", floor == null);
    el("budget-scenario").hidden = floor == null;
    asOf.hidden = floor == null;
    el("budget-method").hidden = false;
    asOf.classList.toggle("negative", !!fallback);
    asOf.textContent = fallback
      ? "数据滞后 · 历史情景 " + fallback.date + "（美东） · 目标 " + target
      : "目标交易日 " + target + "（美东）";
    const matched = !fallback && simulation && stress && stress.date === target && simulation.key === sizingKey(scope, stress);
    const simulated = matched ? budgetResults(report, simulation.targets) : null;
    const alert = el("budget-warning");
    alert.classList.toggle("negative", !!warning?.alert);
    alert.textContent = warning
      ? (warning.alert ? "回撤预警 · " : "") + "区间回撤 " + (warning.loss * 100).toFixed(2) + "% · 峰值 " + warning.peak
      : "回撤待核对 · 请检查连续净值与资金流水";
    el("budget-interval").textContent = warning ? warning.start + " 至 " + warning.date : "";
    el("budget-edit").textContent = floor == null ? "设置最低净值" : "修改底线";
    el("budget-clear").hidden = floor == null;
    const status = el("budget-result");
    status.className = tone(room != null && room <= 0 ? room : worst);
    status.textContent = floor == null ? "设置最低净值后，查看 SPY 下跌 10% 后的余量" :
      room === 0 ? "已触及底线" : room < 0 ? "已跌破底线 · 缺口 " + usd(-room) : (fallback ? "历史情景 · " : "") + summary({worst,periods});
    el("budget-nav").textContent = nav == null ? "—" : dollars.format(nav);
    el("budget-floor").textContent = floor == null ? "未设置" : usd(floor);
    el("budget-room").className = tone(room);
    el("budget-room").textContent = usd(room);
    const notes = [], problems = [];
    if (fallback) {
      notes.push("情景基准净值 " + dollars.format(fallback.nav));
      problems.push("目标日待核对 · " + budgetResults(report).issues.join("，"));
    }
    el("budget-nav-date").textContent = date || "日期缺失";
    if (stress) notes.push(stress.date !== basis.target ? "持仓 " + (stress.date || "日期缺失") : "", "合约覆盖 " + stress.covered + "/" + stress.contracts.length,
      stress.spot ? dollars.format(stress.spot) + " → " + dollars.format(stress.spot * .9) : "");
    if (room != null && room <= 0 && worst != null) notes.push((fallback ? "历史情景 · " : "压力情景 · ") + summary({worst, periods}));
    if (floor != null && issues.length) problems.push(issues.join("，"));
    if (simulation && !matched && floor != null) problems.push(fallback ? "历史情景不与当前模拟对比" : "模拟基准不一致，请刷新风险");
    el("budget-issues").textContent = problems.join(" · ");
    el("budget-meta").textContent = notes.filter(Boolean).join(" · ");
    el("budget-table").hidden = !rows.length;
    el("budget-compare").textContent = simulated ? "模拟持仓 · " + summary(simulated) : "";
    const cell = (label, text, cls = "") => '<span class="' + cls + '" data-label="' + label + '">' + escapeHTML(text) + '</span>';
    const partial = stress && (stress.unknown.length || stress.covered !== stress.contracts.length);
    const labels = ["期限 / 终点日", partial ? "已覆盖盈亏" : "期权盈亏", "情景净值", "实际余量"];
    if (simulated) labels.push("模拟余量", "余量变化");
    el("budget-table").classList.toggle("comparing", !!simulated);
    el("budget-table").innerHTML = '<div class="budget-head">' + labels.map(l => cell("",l)).join("") + '</div>' +
      rows.map((r,i) => {
        const next = simulated?.rows[i]?.left;
        const delta = next == null || r.left == null ? null : next - r.left;
        const critical = worst != null && r.left === worst;
        return '<div class="budget-row' + (critical ? ' critical' : '') + '">' +
          '<span class="budget-period">' + escapeHTML(r.name) + '<small>' + escapeHTML(r.date || "—") + '</small></span>' + cell(labels[1], usd(r.pnl)) +
          cell(labels[2], usd(r.value)) + cell(labels[3], usd(r.left), tone(r.left)) +
          (simulated ? cell(labels[4], usd(next), tone(next)) + cell(labels[5], usd(delta)) : "") + '</div>';
      }).join("");
  }

  const path = () => "/api/risk/budget?" + new URLSearchParams({account:scope.id,currency:scope.currency});
  async function load(account) {
    const request = ++version;
    scope = account;
    report = undefined;
    if (account) onChange();
    panel.hidden = !account;
    form.hidden = true;
    el("budget-warning").textContent = "";
    el("budget-interval").textContent = "";
    el("budget-method").hidden = true;
    el("budget-content").hidden = true;
    el("budget-edit").hidden = true;
    if (!account) { simulation = undefined; return; }
    if (account.currency !== "USD") {
      el("budget-message").textContent = "风险预算仅支持美元账户";
      return;
    }
    el("budget-message").textContent = "正在核对风险预算…";
    try {
      const result = await apiRequest(path());
      if (request !== version) return;
      report = result;
      render();
      onChange();
      el("budget-message").textContent = "";
      el("budget-content").hidden = el("budget-edit").hidden = false;
    } catch (error) {
      if (request === version) el("budget-message").textContent = error.message;
    }
  }
  el("budget-edit").onclick = () => {
    el("budget-message").textContent = "";
    form.hidden = !form.hidden;
    input.value = report.floor == null ? "" : (report.floor / 100).toFixed(2);
    if (!form.hidden) input.focus();
  };
  form.onsubmit = async event => {
    event.preventDefault();
    const request = version;
    const clear = event.submitter === el("budget-clear");
    const body = clear ? {clear:true} : {floor:input.value.trim()};
    const buttons = form.querySelectorAll("button");
    buttons.forEach(b => b.disabled = true);
    try {
      await apiRequest(path(), {method:"POST",body:JSON.stringify(body)});
      if (request === version) await load(scope);
    } catch (error) {
      if (request === version) el("budget-message").textContent = error.message;
    } finally { buttons.forEach(b => b.disabled = false); }
  };
  return {load, get report() { return report; }, compare(plan) { simulation = plan; render(); }};
}

// Validate against the original snapshot, even while a simulated book is visible.
function heatBudget(report, scope, actual) {
  if (scope.currency !== "USD") return {reason:"预算余量仅适用于美元账户"};
  if (!report || report.account !== scope.id) return {reason:"等待同账户预算数据"};
  if (report.floor == null) return {reason:"设置最低净值后可查看预算余量"};
  if (actual.unknown.length || !actual.covered || actual.covered !== actual.contracts.length)
    return {reason:"合约覆盖不全，无法核对预算"};
  if (!(actual.nav > 0) || report.nav !== actual.nav || report.date !== actual.date ||
      report.target !== actual.target || actual.date !== actual.target)
    return {reason:"需要目标日同一份持仓和正美元净值"};
  if ((!actual.symbol || actual.symbol === "SPY") && (!report.stress || sizingKey(scope,report.stress) !== sizingKey(scope,actual)))
    return {reason:"估值基准不一致，请刷新风险"};
  return {floor: report.floor, room: budgetCents(actual.nav) - report.floor};
}

function budgetColumn(points, room) {
  const samples = points.map(p => {
    const change = room + budgetCents(p.change);
    return {spot:p.spot, change, invalid:p.invalid || !Number.isSafeInteger(change)};
  });
  const bands = sizingBands(samples);
  const incomplete = samples.some(p => p.invalid);
  const note = incomplete ? "部分格子不可估值" : bands.length ? "" :
    samples[0].change > 0 ? "采样点均有余量" : "采样点均已超限";
  return {bands, note};
}

if (typeof module !== "undefined") module.exports = {setupRiskBudget, budgetResults, heatBudget, budgetColumn};
