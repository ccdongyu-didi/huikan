function setupLEAPS({ $, apiRequest, escapeHTML, money, chartMonthTicks, chartDateRows, openRisk }) {
  const guest = document.documentElement.dataset.guest === "true";
  const el = (name) => $("#leaps-" + name);
  const number = (value) => value == null ? "—" : Number(value).toLocaleString("zh-CN", { maximumFractionDigits: 2 });
  const percent = (value) => value == null ? "—" : number(value * 100) + "%";
  const dollars = (value) => value == null ? "—" : money(value);
  const frequency = (n, total) => total ? percent(n / total) : "暂无样本";
  const inputNumber = (input) => input.value === "" ? null : Number(input.value);
  const comparison = ["all", "drawdownAbove", "drawdownBelow"];
  const settingsFields = [
    ["highWindow", "高点窗口"], ["trendWindow", "趋势均线窗口"], ["rsiWindow", "RSI 窗口"],
    ["fastRSIWindow", "短期 RSI 窗口"], ["biasWindow", "乖离均线窗口"], ["cooldown", "跳过去重日数"],
    ["drawdown", "主回撤（%）", true], ["deepDrawdown", "深回撤（%）", true],
    ["rsiThreshold", "RSI 门槛"], ["fastRSIThreshold", "短期 RSI 门槛"],
    ["vixThreshold", "VIX 门槛"], ["highVIXThreshold", "VIX 极高门槛"],
    ["dailyDecline", "单日下跌（%）", true], ["deepDailyDecline", "单日深跌（%）", true],
    ["biasDecline", "负乖离（%）", true], ["adverse", "期间再跌（%）", true], ["deepAdverse", "期间深跌（%）", true],
    ["coverage0", "一年涨幅门槛 1（%）", true], ["coverage1", "一年涨幅门槛 2（%）", true], ["coverage2", "一年涨幅门槛 3（%）", true]
  ];
  const study = setupSignalPaths({el, escapeHTML, groupLabel, conditionValue, percent, dollars, renderPrice, openRisk});
  const pageSize = 15;
  const signalStorageKey = "huikan.leaps.selectedSignal" + (document.documentElement.dataset.member === "true" ? "." + document.documentElement.dataset.workspace : "");
  let report;
  let applied = { mode: "twoYears" };
  let chartEnd = "";
  let page = 0;
  let filter = "";
  let selectedSignal = "";
  try {
    if (!guest) selectedSignal = localStorage.getItem(signalStorageKey) || "";
  } catch {
    // The current page still remembers the selection if storage is unavailable.
  }

  function signalGroup(signal) {
    if (signal.key !== "above") return signal.key;
    return signal.met === false ? "drawdownBelow" : "drawdownAbove";
  }

  function selectSignal(key) {
    if (selectedSignal === key) return;
    selectedSignal = key;
    try {
      if (!guest) {
        if (key) localStorage.setItem(signalStorageKey, key);
        else localStorage.removeItem(signalStorageKey);
      }
    } catch {
      // Keep the in-memory selection.
    }
    for (const button of el("signals").querySelectorAll("[data-signal]")) {
      button.setAttribute("aria-pressed", String(button.dataset.signal === key));
    }
  }

  function groupLabel(group) {
    const settings = report.settings;
    if (group.key === "drawdownAbove" || group.key === "drawdownBelow") {
      const trend = group.key === "drawdownAbove" ? "高于" : "低于或等于";
      return "回撤 ≥ " + percent(settings.drawdown) + " 且" + trend + " MA" + settings.trendWindow;
    }
    const rule = report.conditions.find((condition) => condition.key === group.key);
    if (!rule) return group.label;
    const fmt = conditionValue(rule.key);
    return rule.label + " " + rule.operator + " " + fmt(rule.threshold);
  }

  function conditionValue(key) {
    return ["drawdown", "drawdownDeep", "decline", "declineDeep", "bias"].includes(key) ? percent
      : key === "above" ? dollars : number;
  }

  function configureInputs(settings) {
    const values = { ...settings };
    settings.coverage.forEach((value, index) => { values["coverage" + index] = value; });
    el("config").innerHTML = settingsFields.map(([key, label, ratio], index) => {
      const value = ratio ? Number((values[key] * 100).toPrecision(14)) : values[key];
      return `<label>${label}<input class="period-select" name="${key}" value="${value}" type="number" step="${index < 6 ? "1" : "any"}" required></label>`;
    }).join("");
  }

  function configuration() {
    const settings = { coverage: [] };
    for (const [key, , ratio] of settingsFields) {
      const value = inputNumber(el("config").querySelector(`[name="${key}"]`));
      if (key.startsWith("coverage")) settings.coverage.push(value / 100);
      else settings[key] = ratio ? value / 100 : value;
    }
    return {
      ...applied, settings, mode: el("mode").value,
      from: el("from").value, to: el("to").value
    };
  }

  function renderOverview() {
    const { current, settings, publicHistory } = report;
    const latestSession = publicHistory?.target || report.latestSession;
    const source = el("market-source");
    if (current) {
      const notes = [current.date + "（美东收盘）", report.currentSource];
      if (current.date !== latestSession) notes.push("截至 " + latestSession + " 的收盘行情尚未补齐");
      if (report.recentStale) notes.push("SPY 含过期回用行情");
      if (current.vix == null) notes.push("同日 VIX 缺失");
      else if (report.vixStale) notes.push("VIX 来源含缓存");
      source.textContent = notes.join(" · ");
    } else {
      source.textContent = `尚无已确认的 SPY 收盘价，目标交易日为 ${latestSession}（美东）。`;
    }
    for (const [name, coverage] of [["SPY", report.spyCoverage], ["VIX", report.vixCoverage]]) {
      if (!coverage) continue;
      source.append(" · " + name + " " + (coverage.through ? "至 " + coverage.through : "未取得"));
      const gaps = coverage.gaps || [];
      if (!gaps.length) continue;
      const detail = document.createElement("details");
      const summary = document.createElement("summary");
      summary.textContent = name + " 缺 " + gaps.length + " 段 · " + gaps[0].from + " 起";
      detail.append(summary);
      for (const g of gaps) {
        const line = document.createElement("div");
        line.textContent = g.from + (g.from === g.to ? "" : " 至 " + g.to) + " · " + marketGapText(g);
        detail.append(line);
      }
      source.append(detail);
    }
    el("ma-legend").textContent = "MA" + settings.trendWindow;
    const metrics = [
      ["SPY 收盘价", dollars(current?.close)], [settings.highWindow + " 日最高收盘", dollars(current?.high)],
      ["距滚动高点回撤", percent(current?.drawdown), true], ["MA" + settings.trendWindow, dollars(current?.trend), true],
      ["RSI(" + settings.rsiWindow + ")", number(current?.rsi)], ["RSI(" + settings.fastRSIWindow + ")", number(current?.fastRSI)],
      ["VIX 收盘值", number(current?.vix)], ["单日涨跌", percent(current?.dailyReturn)]
    ];
    el("metrics").innerHTML = metrics.map(([label, value, focus]) =>
      `<div${focus ? ' class="leaps-focus"' : ""}><span>${label}</span><strong>${value}</strong></div>`
    ).join("");
    el("signals").innerHTML = report.conditions.map((signal) => {
      const fmt = conditionValue(signal.key);
      const state = signal.met == null ? "数据不足" : signal.met ? "满足" : "未满足";
      const previous = signal.key === "rsiRecovery" ? `前值 ${fmt(signal.previous)} · ` : "";
      const key = signalGroup(signal);
      const label = signal.key === "above" ? "高于 MA" + settings.trendWindow : signal.label;
      return `<button class="leaps-signal" type="button" data-signal="${signal.key}" data-group="${key}" data-met="${signal.met}"
        aria-pressed="${signal.key === selectedSignal}">
        <span class="leaps-signal-name"><span>${escapeHTML(label)}</span><span class="leaps-signal-state">${state}</span></span>
        <small>${previous}当前 ${fmt(signal.actual)} · ${signal.operator} ${fmt(signal.threshold)}</small>
        <span class="leaps-signal-selection" aria-hidden="true">已选</span></button>`;
    }).join("");
    renderPrice();
  }

  function renderPrice() {
    const plot = el("price-plot");
    if (!report || !plot.clientWidth) return;
    const { series } = report;
    const end = chartEnd || report.current?.date || "";
    const endIndex = series.findIndex((day) => day.date > end);
    const limit = endIndex < 0 ? series.length : endIndex;
    const days = series.slice(Math.max(0, limit - Number(el("chart-range").value)), limit);
    el("chart-end").value = end;
    el("chart-end").min = series[0]?.date || "";
    el("chart-end").max = report.current?.date || "";
    const prices = days.flatMap((day) => [day.close, day.trend].filter(Number.isFinite));
    if (!prices.length) {
      plot.innerHTML = '<p class="panel-subtitle">所选区间暂无价格。</p>';
      el("price-detail").textContent = "";
      return;
    }
    const width = Math.max(240, Math.floor(plot.clientWidth)), height = width < 520 ? 192 : 240;
    const low = Math.min(...prices), high = Math.max(...prices);
    const margin = Math.max((high - low) * .08, high * .002);
    const x = (i) => 48 + i / Math.max(1, days.length - 1) * (width - 64);
    const ticks = chartMonthTicks(days.map((day) => day.date));
    const {labels, extra} = chartDateRows(ticks, x, width, height - 10);
    const y = (value) => 12 + (high + margin - value) / (high - low + 2 * margin) * (height - 43 - extra);
    const path = (key) => days.map((day, i) => day[key] == null ? "" :
      `${days[i - 1]?.[key] == null ? "M" : "L"}${x(i).toFixed(1)} ${y(day[key]).toFixed(1)}`).join(" ");
    const vertical = ticks.filter((tick) => tick.priority >= 2).map((tick) =>
      `<line class="chart-date-tick" x1="${x(tick.index)}" x2="${x(tick.index)}" y1="12" y2="${height - 29 - extra}"/>`).join("");
    const horizontal = [low, (low + high) / 2, high].filter((v, i) => low !== high || i === 1).map((value) =>
      `<line class="chart-date-tick" x1="48" x2="${width - 16}" y1="${y(value)}" y2="${y(value)}"/>
       <text class="chart-label" x="43" y="${y(value) + 3}" text-anchor="end">${number(value)}</text>`).join("");
    const key = el("history-group").value;
    el("met-legend").hidden = key === "all";
    const points = days.map((day, i) => day.close == null || !day.signals?.includes(key) ? "" :
      `<circle class="leaps-chart-point" data-date="${day.date}"
        cx="${x(i)}" cy="${y(day.close)}" r="${Math.max(2, Math.min(3.7, width / days.length * .58))}"><title>${day.date} · ${dollars(day.close)}</title></circle>`).join("");
    const only = days.length === 1 && days[0].close != null ? `<circle cx="${x(0)}" cy="${y(days[0].close)}" r="3" fill="var(--green)"/>` : "";
    plot.innerHTML = `<svg viewBox="0 0 ${width} ${height}" role="slider" tabindex="0" aria-valuemin="1" aria-valuemax="${days.length}" aria-label="SPY 收盘价与均线，使用方向键切换日期">
      ${vertical}${horizontal}<path class="leaps-price-line" d="${path("close")}"/><path class="leaps-ma-line" d="${path("trend")}"/>
      ${only}${points}${labels}
      <line class="seekLine" y1="12" y2="${height - 29 - extra}"/>
      <circle class="dotmove" r="4.2"/>
    </svg>`;
    const svg = plot.querySelector("svg");
    const marker = svg.querySelector(".dotmove"), line = svg.querySelector(".seekLine");
    let cursor = days.length - 1;
    function inspect(index) {
      cursor = Math.min(days.length - 1, Math.max(0, index));
      const day = days[cursor];
      const px = x(cursor);
      marker.style.display = Number.isFinite(day.close) ? "" : "none";
      marker.setAttribute("cx", px);
      marker.setAttribute("cy", Number.isFinite(day.close) ? y(day.close) : 0);
      line.setAttribute("x1", px);
      line.setAttribute("x2", px);
      const met = key !== "all" && day.signals?.includes(key);
      const text = day.date + "（美东） · 收盘 " + dollars(day.close) + " · MA" +
        report.settings.trendWindow + " " + dollars(day.trend) + (met ? " · 条件满足" : "") +
        (day.source ? " · SPY " + day.source + (day.stale ? "（过期回用）" : "") : "") +
        (day.vixSource ? " · VIX " + day.vixSource + (day.vixStale ? "（过期回用）" : "") : "");
      svg.setAttribute("aria-valuenow", cursor + 1);
      svg.setAttribute("aria-valuetext", text);
      el("price-detail").textContent = text;
    }
    function move(event) {
      const rect = svg.getBoundingClientRect();
      const pointerX = (event.clientX - rect.left) * width / rect.width;
      inspect(Math.round((pointerX - 48) / (width - 64) * (days.length - 1)));
    }
    svg.onpointerdown = svg.onpointermove = move;
    svg.onkeydown = event => {
      if (event.ctrlKey || event.metaKey || event.altKey) return;
      const i = {ArrowLeft:cursor-1, ArrowRight:cursor+1, Home:0, End:days.length-1}[event.key];
      if (!Number.isInteger(i)) return;
      event.preventDefault();
      inspect(i);
    };
    inspect(cursor);
  }

  function renderPicker(name, groups, fallback) {
    const select = el(name);
    const previous = select.value;
    select.innerHTML = groups.map((group) => `<option value="${group.key}">${escapeHTML(groupLabel(group))}</option>`).join("");
    select.value = groups.some((group) => group.key === previous) ? previous : fallback;
  }

  function rateButton(group, field, count, total) {
    return total ? `<button type="button" class="leaps-link" data-group="${group}" data-filter="${field}"
      aria-label="${frequency(count, total)}，${count} / ${total}，查看样本">${frequency(count, total)}</button>` : "暂无样本";
  }

  function renderHistory() {
    if (!report) return;
    const { from, to, mode, data, settings } = report;
    const h = Number(el("horizon").value);
    const actual = report.groups[0].samples.filter(({outcomes}) => outcomes.some(({days}) => days === h));
    const eligible = actual.length ? ` · 实际合格信号日 ${actual[0].date} 至 ${actual.at(-1).date}` : "";
    el("scope").textContent = `${mode === "twoYears" ? "近 2 年" : "信号区间"} ${from} 至 ${to}${eligible} · 独立条件跳过后续 ${settings.cooldown} 个交易日`;
    const missing = data.sessions - data.closeCount;
    const warnings = [];
    if (report.builtinThrough) warnings.push(`内置 SPY 与 VIX 日线补缺至 ${report.builtinThrough}`);
    if (mode === "reference") warnings.push("参考区间采用公开日线，三个窗口均要求入场后有完整 252 个交易日");
    else if (data.lastClose) warnings.push(`行情截至 ${data.lastClose} · 只计入已走完 ${h} 个交易日的样本`);
    if (data.sessions && mode !== "reference" && (missing || data.sessions !== data.vixCount || report.builtinThrough)) warnings.push(`${data.from} 至 ${data.to} · SPY ${data.closeCount}/${data.sessions} 日 · VIX ${data.vixCount}/${data.sessions} 日`);
    if (missing) warnings.push(`缺 ${missing} 个交易日的 SPY 收盘价，跨缺口的窗口不入样`);
    const missingLatest = (mode === "latest" || mode === "twoYears") && data.lastClose < report.latestSession;
    if (missingLatest) warnings.push(`尚缺截至 ${report.latestSession} 的最新收盘行情`);
    const history = report.publicHistory;
    const sync = el("sync");
    sync.hidden = !history;
    if (history) {
      const { from, target, sessions, spyCount, vixCount, warning, pending } = history;
      const complete = spyCount === sessions && vixCount === sessions;
      const state = report.recentStale || report.vixStale ? "含过期行情，将自动重试" : complete ? "已更新" : "缺失日期将自动重试";
      const status = warning || (pending ? "正在自动补齐" : state);
      sync.textContent = `公开行情 ${from} 至 ${target} · SPY ${spyCount}/${sessions} 日 · VIX ${vixCount}/${sessions} 日 · ${status}`;
    }
    el("data").textContent = warnings.join(" · ");
    const coverage = h === 252 ? settings.coverage : [];
    const head = ["条件", "样本数", "上涨频率", "收益均值", "收益中位数", "再跌 ≥ " + percent(settings.adverse),
      "再跌 ≥ " + percent(settings.deepAdverse), ...coverage.map((threshold) => "涨幅 > " + percent(threshold))];
    const selected = el("history-group").value;
    const rows = [...new Set([...comparison, selected])].filter(Boolean).map((key) => {
      const group = report.groups.find((group) => group.key === key);
      const stats = group.stats.find((item) => item.days === h);
      return `<tr><td><button type="button" class="leaps-link" data-group="${key}">${escapeHTML(groupLabel(group))}</button></td>
        <td>${stats.count}</td><td>${rateButton(key, "wins", stats.wins, stats.count)}</td><td>${percent(stats.mean)}</td><td>${percent(stats.median)}</td>
        <td class="leaps-risk">${rateButton(key, "adverse", stats.adverse, stats.count)}</td>
        <td class="leaps-risk">${rateButton(key, "deepAdverse", stats.deepAdverse, stats.count)}</td>
        ${(stats.coverage || []).map((value, index) => `<td>${rateButton(key, "coverage" + index, value.count, stats.count)}</td>`).join("")}</tr>`;
    });
    el("compare").innerHTML = dataTable(head, rows, "历史比较");
    study.update(report, selected, h);
    renderSamples();
  }

  function dataTable(columns, rows, label) {
    return `<table aria-label="${label}"><thead><tr>${columns.map((column) => `<th scope="col">${column}</th>`).join("")}</tr></thead>
      <tbody>${rows.join("")}</tbody></table>`;
  }

  function drawDistribution(outcomes) {
    const plot = el("distribution-plot");
    if (!outcomes.length) {
      plot.innerHTML = '<p class="panel-subtitle">暂无样本</p>';
      return;
    }
    const values = outcomes.map((row) => row.return);
    const step = Math.max(.01, Math.ceil(Math.max(...values.map(Math.abs)) * 20) / 100);
    const bins = Array(10).fill(0);
    for (const value of values) bins[Math.max(0, Math.min(9, 5 + Math.floor(value / step)))]++;
    const top = Math.max(...bins);
    const width = Math.max(300, Math.floor(plot.clientWidth)), height = 154;
    const size = (width - 34) / bins.length;
    const bars = bins.map((n, i) => {
      const h = n / top * 93;
      const bin = `${percent((i - 5) * step)} 至 ${percent((i - 4) * step)}`;
      return `<rect x="${17 + i * size + 2}" y="${113 - h}" width="${size - 4}" height="${h}" rx="2" fill="var(--${i < 5 ? "red" : "green"})">
        <title>${bin} · ${n} 笔</title></rect>${n ? `<text class="chart-label" text-anchor="middle" x="${17 + (i + .5) * size}" y="${108 - h}">${n}</text>` : ""}`;
    }).join("");
    const labels = [0, 5, 10].map((i) => `<text class="chart-label" text-anchor="${i === 0 ? "start" : i === 10 ? "end" : "middle"}"
      x="${17 + i * size}" y="137">${percent((i - 5) * step)}</text>`).join("");
    plot.innerHTML = `<svg viewBox="0 0 ${width} ${height}" role="img" aria-label="历史区间收益分布，纵轴为样本数">
      <line class="chart-date-tick" x1="${width / 2}" x2="${width / 2}" y1="11" y2="118"/>${bars}${labels}</svg>`;
  }

  function renderSamples() {
    const horizon = Number(el("horizon").value);
    const group = report.groups.find((item) => item.key === el("history-group").value);
    const stats = group.stats.find((item) => item.days === horizon);
    const rows = group.samples.flatMap((sample) => {
      const outcome = sample.outcomes.find((item) => item.days === horizon);
      return outcome ? [{ ...sample, ...outcome, signalDate: sample.date }] : [];
    });
    drawDistribution(rows);
    const thresholds = { adverse: -report.settings.adverse, deepAdverse: -report.settings.deepAdverse };
    const coverageIndex = filter.startsWith("coverage") ? Number(filter.at(-1)) : -1;
    const threshold = report.settings.coverage[coverageIndex];
    // Match the server's floating-point boundary handling for filtered details.
    const equals = (a, b) => Math.abs(a - b) <= 8 * Number.EPSILON * Math.max(1, Math.abs(a), Math.abs(b));
    const visible = rows.filter((row) => {
      if (filter === "wins") return row.return > 0 && !equals(row.return, 0);
      if (filter in thresholds) return row.mae < thresholds[filter] || equals(row.mae, thresholds[filter]);
      if (coverageIndex >= 0) return row.return > threshold && !equals(row.return, threshold);
      return true;
    }).reverse();
    const n = coverageIndex >= 0 ? stats.coverage[coverageIndex].count : stats[filter];
    const description = filter === "wins" ? "期末上涨" : filter in thresholds ? "期间再跌 ≥ " + percent(-thresholds[filter])
      : coverageIndex >= 0 ? "涨幅 > " + percent(threshold) : "全部样本";
    const summary = rows.length ? `${description} · ${filter ? n : rows.length} / ${rows.length} 笔 · ${horizon} 个交易日` : "暂无样本";
    el("sample-summary").textContent = `${groupLabel(group)} · ${summary}`;
    const pages = Math.max(1, Math.ceil(visible.length / pageSize));
    page = Math.min(page, pages - 1);
    const tableRows = visible.slice(page * pageSize, (page + 1) * pageSize).map((row) => `<tr>
      <td><button type="button" class="leaps-link" data-date="${row.signalDate}">${row.signalDate}</button></td><td>${row.entryDate}</td>
      <td>${dollars(row.entryPrice)}</td><td>${row.date}</td><td>${percent(row.return)}</td>
      <td class="${row.mae < 0 ? "negative" : ""}">${percent(row.mae)}</td><td>${dollars(row.lowest)}</td></tr>`);
    el("samples").innerHTML = tableRows.length ? dataTable(
      ["信号日", "入场日", "入场收盘价", "观察日", "收益", "最大不利变动", "期间最低收盘"], tableRows, "历史信号样本") : "";
    el("pagination").hidden = pages === 1;
    el("page").textContent = `第 ${page + 1} / ${pages} 页`;
    el("sample-prev").disabled = page === 0;
    el("sample-next").disabled = page + 1 >= pages;
  }

  function showGroup(key, targetFilter = "", signal) {
    if (!report || !report.groups.some((group) => group.key === key)) return;
    if (signal && signal === selectedSignal) {
      selectSignal("");
      return;
    }
    if (signal) selectSignal(signal);
    else clearSignalForGroup(key);
    el("history-group").value = key;
    filter = targetFilter;
    page = 0;
    renderHistory();
    if (signal) study.show("paths", true);
    else el("sample-summary").closest(".leaps-distribution").scrollIntoView({ block: "start" });
  }

  function clearSignalForGroup(key) {
    const signal = report.conditions.find((condition) => condition.key === selectedSignal);
    if (signal && signalGroup(signal) !== key) selectSignal("");
  }

  function displayReport(next, initial) {
    report = next;
    if (initial || next.mode !== applied.mode) chartEnd = "";
    if (initial) {
      configureInputs(report.settings);
      el("to").value = report.latestSession;
    }
    renderPicker("history-group", report.groups, "drawdown");
    const signal = report.conditions.find((condition) => condition.key === selectedSignal);
    if (signal) {
      const key = signalGroup(signal);
      if (initial || el("history-group").value !== key) {
        el("history-group").value = key;
        page = 0;
        filter = "";
      }
    }
    el("from").max = report.latestSession;
    el("to").max = report.latestSession;
    if (!chartEnd && report.current) el("chart-end").value = report.current.date;
    renderOverview();
    renderHistory();
  }

  let controller, timer;
  let refreshAt = 0;
  let ended = false;
  function schedule(seconds) {
    clearTimeout(timer);
    if (guest || ended) return;
    refreshAt = Date.now() + seconds * 1000;
    timer = setTimeout(() => {
      if (!el("view").hidden && !document.hidden) load(applied, el("status"), true);
    }, seconds * 1000);
  }

  async function load(request = applied, feedback = el("status"), background = false) {
    if (ended) return;
    clearTimeout(timer);
    controller?.abort();
    controller = new AbortController();
    const { signal } = controller;
    const initial = !report;
    const research = body => apiRequest("/api/leaps/research", guest ? { signal } :
      { signal, method: "POST", body: JSON.stringify(body) });
    el("status").textContent = "";
    el("settings-status").textContent = "";
    if (!background) feedback.textContent = "正在读取行情并计算…";
    try {
      const next = await research(initial ? { ...request, offline: true } : request);
      if (signal.aborted) return;
      displayReport(next, initial);
      applied = request;
      feedback.textContent = "";
      // Show saved rows immediately. If the startup sync is still running,
      // wait for its result without disabling the study controls.
      if (initial && !guest && document.documentElement.dataset.demo !== "true" && next.publicHistory?.pending) {
        const updated = await research(request);
        if (signal.aborted) return;
        displayReport(updated, false);
      }
      schedule(report.publicHistory?.refreshSeconds || 60);
    } catch (error) {
      if (signal.aborted) return;
      feedback.textContent = background || (initial && report) ? "行情刷新失败，保留已加载的历史数据，稍后自动重试。" : error.message;
      schedule(60);
    }
  }

  el("refresh").addEventListener("click", () => load());
  el("mode").addEventListener("change", () => { el("custom-range").hidden = el("mode").value !== "custom"; });
  el("settings-form").addEventListener("submit", (event) => {
    event.preventDefault();
    page = 0;
    load(configuration(), el("settings-status"));
  });
  el("reset").addEventListener("click", () => {
    if (!report) return;
    configureInputs(report.defaults);
    el("mode").value = "reference";
    el("custom-range").hidden = true;
    page = 0;
    load(configuration(), el("settings-status"));
  });
  el("chart-end").addEventListener("change", () => { chartEnd = el("chart-end").value; renderPrice(); });
  el("chart-range").addEventListener("change", renderPrice);
  for (const name of ["signals", "compare"]) {
    el(name).addEventListener("click", (event) => {
      const target = event.target.closest("[data-group]");
      if (target) showGroup(target.dataset.group, target.dataset.filter, target.dataset.signal);
    });
  }
  el("history-group").addEventListener("change", () => {
    const key = el("history-group").value;
    clearSignalForGroup(key);
    page = 0;
    filter = "";
    renderHistory();
  });
  el("horizon").addEventListener("change", () => { page = 0; filter = ""; renderHistory(); });
  el("samples").addEventListener("click", (event) => {
    const date = event.target.closest("[data-date]")?.dataset.date;
    if (!date) return;
    chartEnd = date;
    study.show("recent", true);
    el("chart-end").focus({ preventScroll: true });
  });
  el("sample-prev").addEventListener("click", () => { page--; renderSamples(); });
  el("sample-next").addEventListener("click", () => { page++; renderSamples(); });
  if (typeof ResizeObserver === "function") {
    let previousWidth = 0;
    new ResizeObserver(([entry]) => {
      const width = entry.contentRect.width;
      if (width === previousWidth) return;
      previousWidth = width;
      if (report && width > 0) {
        renderPrice();
        renderSamples();
      }
    }).observe(el("price-plot").parentElement);
  }
  function open() {
    if (ended || el("view").hidden) return;
    if (report) study.redraw();
    if (!report || (!guest && Date.now() >= refreshAt)) load(applied, el("status"), !!report);
    else schedule((refreshAt - Date.now()) / 1000);
  }
  open.close = () => {
    clearTimeout(timer);
    controller?.abort();
  };
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden && !el("view").hidden && Date.now() >= refreshAt && !guest) open();
  });
  window.addEventListener("huikan-session-ended", () => { ended = true; open.close(); });
  return open;
}
