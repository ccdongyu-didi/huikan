function navPeriodStart(asOf, period) {
  if (period === "all") return "";
  if (period === "ytd") return asOf.slice(0, 4) + "-01-01";
  const months = { "1m": 1, "3m": 3, "6m": 6, "1y": 12 }[period];
  const end = new Date(asOf + "T00:00:00Z");
  const start = new Date(Date.UTC(end.getUTCFullYear(), end.getUTCMonth() - months, 1));
  const lastDay = new Date(Date.UTC(start.getUTCFullYear(), start.getUTCMonth() + 1, 0)).getUTCDate();
  start.setUTCDate(Math.min(end.getUTCDate(), lastDay));
  return start.toISOString().slice(0, 10);
}

function navBucket(date, granularity) {
  if (granularity === "month") return date.slice(0, 7);
  if (granularity === "day") return date;
  const monday = new Date(date + "T00:00:00Z");
  monday.setUTCDate(monday.getUTCDate() - (monday.getUTCDay() + 6) % 7);
  return monday.toISOString().slice(0, 10);
}

function accountDrawdowns(points) {
  const byDate = new Map();
  const episodes = [];
  let peak, active;
  for (const point of points) {
    if (!Number.isFinite(point.profit) || (peak && point.baseline !== peak.baseline)) {
      if (active) active.interrupted = true;
      peak = active = undefined;
      if (!Number.isFinite(point.profit)) continue;
    }
    if (!peak || point.profit >= peak.profit - 1e-7) {
      if (active) {
        active.recovered = point.date;
        active.end = point.date;
        active = undefined;
      }
      peak = point;
      byDate.set(point.date, { amount: 0, peak: point.date });
      continue;
    }
    const amount = peak.profit - point.profit;
    if (!active) {
      active = { peak: peak.date, trough: point.date, end: point.date, depth: amount };
      episodes.push(active);
    } else {
      active.end = point.date;
      if (amount > active.depth) {
        active.depth = amount;
        active.trough = point.date;
      }
    }
    byDate.set(point.date, { amount, peak: peak.date });
  }
  return { byDate, episodes };
}

// The NAV endpoint supplies one sorted series per account and base currency.
// Match the reconciled facts by report date, before clipping or sampling.
function navHistory(nav, adjusted = [], status = "ready") {
  if (!nav.length) return { rows: [], status: "empty" };
  const byDate = new Map(nav.map(row => [row.date, row]));
  if (status === "ready") {
    for (const row of adjusted) {
      const snapshot = byDate.get(row.date);
      if (!snapshot || snapshot.account !== row.account || snapshot.currency !== row.currency ||
          snapshot.nav !== row.nav || !row.baseline || !Number.isFinite(row.profit) || !Number.isFinite(row.principal)) {
        // A refresh can commit between the two reads. Don't mix revisions.
        status = "conflict";
        break;
      }
      byDate.set(row.date, row);
    }
    if (!adjusted.length) status = "unverified";
  }
  const rows = status === "ready" ? [...byDate.values()] : nav;
  const first = rows.findIndex(row => [row.nav, row.principal, row.profit].some(value => Number.isFinite(value) && value !== 0));
  if (first < 0) return { rows: [], status: "zero" };
  const latest = rows.findLastIndex(row => Number.isFinite(row.profit));
  // Compute peaks before clipping to a range. A NAV-only tail isn't part of
  // the reconciled history and cannot close the last drawdown episode.
  const { byDate: drawdowns, episodes } = accountDrawdowns(rows.slice(0, latest + 1));
  return { rows: rows.slice(first), latest: rows[latest], drawdowns, episodes, status };
}

// Each bucket may contain multiple coverage segments. Never compare extrema
// across a funding baseline, or draw through the edges of a gap.
function navDisplayPoints(daily, granularity) {
  if (granularity === "day") return daily;
  const keep = new Set([daily[0]]);
  let bucket, high, low, deepest;
  function finish(last) {
    keep.add(last);
    if (high) keep.add(high);
    if (low) keep.add(low);
    if (deepest) keep.add(deepest);
    high = low = deepest = undefined;
  }
  for (let i = 0; i < daily.length; i++) {
    const row = daily[i], previous = daily[i - 1];
    const key = navBucket(row.date, granularity);
    const boundary = previous && previous.baseline !== row.baseline;
    if (previous && (boundary || key !== bucket)) finish(previous);
    bucket = key;
    if (previous && (boundary || row.deposits !== previous.deposits || row.withdrawals !== previous.withdrawals)) {
      keep.add(row);
    }
    if (Number.isFinite(row.profit)) {
      if (!high || row.profit > high.profit) high = row;
      if (!low || row.profit < low.profit) low = row;
      if (row.drawdown > (deepest?.drawdown ?? 0)) deepest = row;
    }
  }
  finish(daily.at(-1));
  return daily.filter(row => keep.has(row));
}

function navRange(history, period, drillDate) {
  const { rows } = history;
  if (!rows.length) return;
  const cutoff = navPeriodStart(rows.at(-1).date, period);
  const unit = period === "all" ? "month" : ["ytd", "1y"].includes(period) ? "week" : "day";
  const bucket = drillDate && navBucket(drillDate, unit);
  const first = rows.findIndex(row => row.date >= cutoff && (!bucket || navBucket(row.date, unit) === bucket));
  if (first < 0) return navRange(history, period);

  // Keep the first day's gain or loss when a preceding statement exists.
  const opening = rows[Math.max(0, first - 1)];
  const daily = [];
  let comparable = Number.isFinite(opening.profit);
  for (let i = first; i < rows.length; i++) {
    const row = rows[i];
    if (bucket && navBucket(row.date, unit) !== bucket) break;
    comparable = comparable && Number.isFinite(row.profit) && row.baseline === opening.baseline;
    const change = comparable ? row.profit - opening.profit : undefined;
    // Match the tolerance for equal peaks. Binary rounding of a transfer
    // must not turn a flat account into a full-height gain or loss.
    const periodProfit = Math.abs(change) < 1e-7 ? 0 : change;
    const drawdown = history.drawdowns.get(row.date);
    daily.push({ ...row, periodProfit, drawdown: drawdown?.amount, peak: drawdown?.peak });
  }
  const confirmed = daily.filter(row => Number.isFinite(row.drawdown));
  const maxDrawdown = confirmed.reduce((max, row) => Math.max(max, row.drawdown), 0);
  const granularity = bucket ? "day" : unit;
  return {
    daily, opening, granularity, from: daily[0], to: daily.at(-1),
    points: navDisplayPoints(daily, granularity), extremes: navExtremes(daily),
    baseline: confirmed[0]?.baseline === confirmed.at(-1)?.baseline ? confirmed[0]?.baseline : undefined,
    current: history.drawdowns.get(history.latest?.date)?.amount,
    maximum: confirmed.length ? maxDrawdown : undefined,
    confirmedFrom: confirmed[0]?.date, confirmedTo: confirmed.at(-1)?.date,
    partial: confirmed.length !== daily.length
  };
}

function createNAVSelection() {
  return {
    period: "6m", view: "profit", date: "", parent: null,
    reset(period = this.period) {
      this.period = period;
      this.parent = null;
      this.date = "";
    },
    drill() {
      this.parent = { date: this.date, view: this.view };
    },
    back() {
      if (!this.parent) return;
      this.date = this.parent.date;
      this.view = this.parent.view;
      this.parent = null;
    },
    range(history) {
      const range = navRange(history, this.period, this.parent?.date);
      if (!range) return;
      if (this.parent && range.granularity !== "day") this.back();
      if (!range.points.some(row => row.date === this.date)) this.date = range.to.date;
      return range;
    }
  };
}

if (typeof module !== "undefined") module.exports = { navHistory, navRange, createNAVSelection };

function navExtremes(daily) {
  let low, high, count = 0;
  for (const row of daily) {
    if (!Number.isFinite(row.periodProfit)) continue;
    count++;
    if (!high || row.periodProfit > high.periodProfit) high = row;
    if (!low || row.periodProfit < low.periodProfit) low = row;
  }
  if (!high) return [];
  if (low === high) return [[count === 1 ? "报表日" : "持平", high]];
  return [["最高", high], ["最低", low]];
}

function navAxis(rows, keys, mode) {
  let min = mode === "capital" ? Infinity : 0, max = mode === "capital" ? -Infinity : 0;
  for (const row of rows) {
    for (const key of keys) {
      const value = row[key];
      if (!Number.isFinite(value)) continue;
      min = Math.min(min, value);
      max = Math.max(max, value);
    }
  }
  const pad = (max - min) * .1 || Math.max(Math.abs(max) * .005, 1);
  const ticks = mode === "drawdown" ? [0, max] : mode === "profit"
    ? [0, min, max, min / 2, max / 2] : [min, max, (min + max) / 2];
  const values = [...new Set(ticks)];
  // Keep nearby ticks distinct even when compact currency labels round together.
  const compact = new Intl.NumberFormat("zh-CN", { notation: "compact", maximumFractionDigits: 2 });
  const format = new Set(values.map(compact.format)).size === values.length
    ? compact : new Intl.NumberFormat("zh-CN", { maximumFractionDigits: 4 });
  const labels = values.map(value => ({
    value, label: (mode === "profit" && value > 0 ? "+" : "") + format.format(mode === "drawdown" ? -value || 0 : value)
  }));
  return { min, max, pad, labels };
}

function drawNAVCharts(chart, drawdown, range, profit, selectPoint) {
  const { daily, points } = range;
  const width = chart.clientWidth || 620;
  const mainKeys = profit ? ["periodProfit"] : range.confirmedFrom ? ["nav", "principal"] : ["nav"];
  const mainAxis = navAxis(daily, mainKeys, profit ? "profit" : "capital");
  const ddAxis = navAxis(daily, ["drawdown"], "drawdown");
  const labelWidth = Math.max(...[...mainAxis.labels, ...ddAxis.labels].map(tick => tick.label.length * 7 + 16));
  const left = Math.max(42, labelWidth), right = width - 12;
  const x = i => left + (points.length === 1 ? .5 : i / (points.length - 1)) * (right - left);
  const ticks = chartMonthTicks(points.map(row => row.date));
  if (ticks.length === 1 && points.length > 1) {
    const count = Math.min(points.length - 1, Math.floor((right - left) / 65));
    for (let j = 1; j <= count; j++) {
      const index = Math.round((points.length - 1) * j / count);
      ticks.push({ index, priority: 0, label: Number(points[index].date.slice(8)) + "日" });
    }
  }

  function plot(node, keys, axis, title, isDrawdown) {
    const { min, max, pad, labels } = axis;
    const height = node.clientHeight || (isDrawdown ? 135 : 255);
    const dates = chartDateRows(ticks, x, width, height - 5);
    const top = 14, bottom = height - 25 - dates.extra;
    const y = isDrawdown ? value => top + value / (max || 1) * (bottom - top - 7)
      : value => top + (max + pad - value) / (max - min + 2 * pad) * (bottom - top);
    const used = [];
    const grid = labels.map(({ value, label }) => {
      const py = y(value);
      if (used.some(row => row.label === label || Math.abs(row.py - py) < 18)) return "";
      used.push({ label, py });
      return `<line x1="${left}" x2="${right}" y1="${py}" y2="${py}" class="${value === 0 ? "performance-zero" : "chart-gridline"}"/>
        <text x="${left - 8}" y="${py + 4}" text-anchor="end" class="chart-label">${label}</text>`;
    }).join("");
    const guides = ticks.map(({ index, priority }) =>
      `<line x1="${x(index)}" x2="${x(index)}" y1="${top}" y2="${bottom}" class="chart-date-tick${priority >= 2 ? " is-key-month" : ""}"/>`).join("");
    const color = profit && !isDrawdown
      ? `<defs><linearGradient id="nav-sign" gradientUnits="userSpaceOnUse" x1="0" x2="0" y1="${y(0) - 1}" y2="${y(0) + 1}">
          <stop offset="0" stop-color="var(--green)"/><stop offset=".5" stop-color="var(--quiet)"/>
          <stop offset="1" stop-color="var(--red)"/></linearGradient></defs>` : "";

    const lines = keys.map(key => {
      const metric = { key, stepped: key === "principal", byBaseline: key !== "nav" };
      const area = key === "periodProfit" || isDrawdown
        ? `<path data-series="${key}" class="nav-area" d="${accountSeriesPath(points, { ...metric, area: true }, x, y)}"/>` : "";
      const extremes = key === "periodProfit" ? range.extremes.map(([, row]) => row) : [];
      const dots = points.map((row, i) => {
        if (!Number.isFinite(row[key])) return "";
        const adjacent = other => Number.isFinite(other?.[key]) && (!metric.byBaseline || row.baseline === other.baseline);
        if (!extremes.includes(row) && (adjacent(points[i - 1]) || adjacent(points[i + 1]))) return "";
        const sign = key === "periodProfit" ? (row[key] > 0 ? "positive" : row[key] < 0 ? "negative" : "flat") : "";
        return `<circle class="nav-marker nav-static ${sign}" data-series="${key}" r="4" cx="${x(i)}" cy="${y(row[key])}"/>`;
      }).join("");
      return `${area}<path class="nav-series${isDrawdown ? " drawdown-line" : ""}" data-series="${key}" d="${accountSeriesPath(points, metric, x, y)}"/>${dots}`;
    }).join("");
    const markers = keys.map(key => `<circle class="nav-marker nav-selected" data-series="${key}" r="5"/>`).join("");
    node.innerHTML = `<svg viewBox="0 0 ${width} ${height}" role="img" aria-label="${title}" class="${min === 0 && max === 0 ? "nav-flat" : ""}">
        ${color}${guides}${grid}${lines}<line class="nav-selection-guide" y1="${top}" y2="${bottom}"/>
        ${markers}${dates.labels}</svg>`;
    const guide = node.querySelector(".nav-selection-guide");
    const dots = node.querySelectorAll(".nav-selected");
    node.querySelector("svg").addEventListener("click", event => {
      const pos = event.clientX - node.getBoundingClientRect().left;
      const i = Math.round((pos - left) / (right - left) * (points.length - 1));
      selectPoint(Math.max(0, Math.min(points.length - 1, i)));
    });
    return index => {
      guide.setAttribute("x1", x(index));
      guide.setAttribute("x2", x(index));
      dots.forEach((dot, j) => {
        const value = points[index][keys[j]];
        const available = Number.isFinite(value);
        dot.setAttribute("visibility", available ? "visible" : "hidden");
        if (!available) return;
        dot.setAttribute("cx", x(index));
        dot.setAttribute("cy", y(value));
        if (keys[j] === "periodProfit") {
          dot.classList.toggle("positive", value > 0);
          dot.classList.toggle("negative", value < 0);
          dot.classList.toggle("flat", value === 0);
        }
      });
    };
  }
  const selectMain = plot(chart, mainKeys, mainAxis, profit ? "相对期初的区间盈亏" : "本金与账户净值", false);
  const selectDrawdown = drawdown.hidden ? null : plot(drawdown, ["drawdown"], ddAxis, "从累计盈亏高点计算的金额回撤", true);
  return index => {
    selectMain(index);
    selectDrawdown?.(index);
  };
}
