function chartMonthTicks(dates) {
  let previousMonth = "", previousYear = "";
  return dates.flatMap((date, index) => {
    const monthKey = date.slice(0, 7);
    if (monthKey === previousMonth) return [];
    const [year, month] = monthKey.split("-");
    const newYear = year !== previousYear;
    previousMonth = monthKey;
    previousYear = year;
    const priority = newYear ? 3 : [1, 4, 7, 10].includes(Number(month)) ? 2 : 1;
    return [{ index, priority, label: (newYear ? year + "年" : "") + Number(month) + "月" }];
  });
}

function chartDateLabels(ticks, x, width, y, scale = 1, deferredTicks) {
  const visible = [];
  const labelWidth = (label) => Array.from(label).reduce((sum, char) => sum + (/^[0-9-]$/.test(char) ? 7 : 12), 8);
  // At an edge the first label is clamped inward. Reserve room for January
  // before placing quarterly and other month labels.
  const years = ticks.filter(t => t.priority === 3);
  const separation = 8 / Math.max(.35, scale);
  const yearWidth = Math.min(74, ...years.slice(1).map((tick, i) => {
    const left = x(years[i].index), right = x(tick.index);
    return Math.floor(Math.min(right-left-separation,
      (right-separation)/1.5, (width-left-separation)/1.5));
  }));
  for (const tick of [...ticks].sort((a, b) => b.priority - a.priority || a.index - b.index)) {
    const natural = labelWidth(tick.label);
    const compact = tick.priority === 3 && yearWidth >= 40 && yearWidth < natural;
    const half = (compact ? yearWidth : natural) / 2;
    const position = Math.min(width - half, Math.max(half, x(tick.index)));
    if (visible.some((label) => Math.abs(label.position - position) < label.half + half + separation)) {
      if (tick.priority >= 2) deferredTicks?.push(tick);
      continue;
    }
    visible.push({ ...tick, position, half, compact });
  }
  return visible.sort((a, b) => a.index - b.index).map(({ label, position, priority, compact, half }) =>
    `<text x="${position}" y="${y}" text-anchor="middle" ${compact ? `textLength="${2*half}" lengthAdjust="spacingAndGlyphs"` : ""} class="chart-label chart-date-month${priority >= 2 ? " is-key-month" : ""}">${label}</text>`
  ).join("");
}

// An interval can start just before a quarter or a new year. Give coincident
// priority labels a second line, leaving their underlying data points aligned.
function chartDateRows(ticks, x, width, baseline) {
  const deferred = [];
  const labels = chartDateLabels(ticks, x, width, baseline, 1, deferred);
  if (!deferred.length) return { labels, extra: 0 };
  return {
    labels: chartDateLabels(ticks, x, width, baseline - 18) + chartDateLabels(deferred, x, width, baseline),
    extra: 18
  };
}

function accountSeriesPath(points, metric, x, y) {
  let path = "", connected = false, lastX;
  function breakLine() {
    if (connected && metric.area) path += `L ${lastX} ${y(0)} Z `;
    connected = false;
  }
  points.forEach((point, index) => {
    if (metric.byBaseline && point.baseline !== points[index - 1]?.baseline) breakLine();
    const value = point[metric.key];
    if (!Number.isFinite(value)) return breakLine();
    const X = x(index), Y = y(value);
    if (!connected) path += metric.area ? `M ${X} ${y(0)} V ${Y} ` : `M ${X} ${Y} `;
    else path += metric.stepped ? `H ${X} V ${Y} ` : `L ${X} ${Y} `;
    lastX = X;
    connected = true;
  });
  breakLine();
  return path;
}

if (typeof module !== "undefined") module.exports = { accountSeriesPath };

// Old responses carry a single source. Only call this for an actual bar.
function marketDaySource(history, date) {
  const origin = history.coverage?.byDate?.[date];
  const name = origin?.source ?? history.source ?? "";
  return name + ((origin?.stale ?? history.stale) ? "（过期回用）" : "");
}

function marketGapText(gap) {
  return ({
    incomplete_ohlc: "四价不全", rate_limited: "请求受限", timeout: "请求超时",
    wrong_symbol: "标的不符", invalid_response: "响应无效", upstream_error: "来源故障",
  })[gap?.reason] || "未取得行情";
}

function marketRetryAt(coverage) {
  // Older servers only supplied per-gap retry times.
  return coverage?.retryAt || coverage?.gaps?.map(g => g.retryAt).filter(Boolean).sort()[0];
}

function marketRetry(button, retryAt) {
  clearTimeout(button.retryTimer);
  const wait = Date.parse(retryAt) - Date.now();
  button.disabled = wait > 0;
  button.dataset.label ||= button.textContent;
  button.textContent = wait > 0 ? new Date(retryAt).toLocaleTimeString() + " 后可重试" : button.dataset.label;
  if (wait > 0) button.retryTimer = setTimeout(() => marketRetry(button, retryAt), Math.min(wait, 2147483647));
}
