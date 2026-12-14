function setupLEAPS({ $, apiRequest, escapeHTML, money, chartMonthTicks, chartDateLabels }) {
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
  const quoteFields = [
    ["expiration", "到期日", "date", "", true], ["strike", "行权价", "number", "", true],
    ["multiplier", "乘数", "number", 100, true], ["bid", "买一 Bid"], ["ask", "卖一 Ask"],
    ["manual", "手动价"], ["iv", "IV（%）"], ["delta", "Delta"], ["vega", "Vega"], ["theta", "Theta"]
  ];
  const pageSize = 15;
  const signalStorageKey = "huikan.leaps.selectedSignal";
  let report;
  let applied = { mode: "latest" };
  let busy = false;
  let chartEnd = "";
  let page = 0;
  let filter = "";
  let selectedSignal = "";
  try {
    selectedSignal = localStorage.getItem(signalStorageKey) || "";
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
      if (key) localStorage.setItem(signalStorageKey, key);
      else localStorage.removeItem(signalStorageKey);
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
      ...applied, settings, mode: el("mode").value, localOnly: el("local-only").checked,
      from: el("from").value, to: el("to").value
    };
  }

  function renderOverview() {
    const { current, settings, latestSession } = report;
    const source = el("market-source");
    if (current) {
      const notes = [current.date + "（美东收盘）", report.currentSource];
      if (current.date !== latestSession) notes.push("最近应有交易日为 " + latestSession + "，当前行情有缺口");
      else if (report.RecentStale && report.currentSource !== "本地 CSV") notes.push("使用缓存行情");
      if (current.vix == null) notes.push("同日 VIX 缺失");
      else if (report.vixStale) notes.push("VIX 来源含缓存");
      source.textContent = notes.join(" · ");
    } else {
      source.textContent = `尚无已确认收盘行情。最近应有交易日为 ${latestSession}（美东），可导入 CSV。`;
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
    const width = Math.max(300, Math.floor(plot.clientWidth)), height = width < 520 ? 192 : 240;
    const low = Math.min(...prices), high = Math.max(...prices);
    const margin = Math.max((high - low) * .08, high * .002);
    const x = (i) => 48 + i / Math.max(1, days.length - 1) * (width - 64);
    const y = (value) => 12 + (high + margin - value) / (high - low + 2 * margin) * (height - 43);
    const path = (key) => days.map((day, i) => day[key] == null ? "" :
      `${days[i - 1]?.[key] == null ? "M" : "L"}${x(i).toFixed(1)} ${y(day[key]).toFixed(1)}`).join(" ");
    const ticks = chartMonthTicks(days.map((day) => day.date));
    const vertical = ticks.filter((tick) => tick.priority >= 2).map((tick) =>
      `<line class="chart-date-tick" x1="${x(tick.index)}" x2="${x(tick.index)}" y1="12" y2="${height - 29}"/>`).join("");
    const horizontal = [low, (low + high) / 2, high].filter((v, i) => low !== high || i === 1).map((value) =>
      `<line class="chart-date-tick" x1="48" x2="${width - 16}" y1="${y(value)}" y2="${y(value)}"/>
       <text class="chart-label" x="43" y="${y(value) + 3}" text-anchor="end">${number(value)}</text>`).join("");
    const key = el("chart-group").value;
    const points = days.map((day, i) => day.close == null || !day.signals?.includes(key) ? "" :
      `<circle class="leaps-chart-point" data-date="${day.date}" role="button" tabindex="0" aria-label="${day.date}，收盘 ${number(day.close)}"
        cx="${x(i)}" cy="${y(day.close)}" r="4"><title>${day.date} · ${dollars(day.close)}</title></circle>`).join("");
    const only = days.length === 1 && days[0].close != null ? `<circle cx="${x(0)}" cy="${y(days[0].close)}" r="3" fill="var(--green)"/>` : "";
    plot.innerHTML = `<svg viewBox="0 0 ${width} ${height}" aria-label="SPY 收盘价、长期均线和已选信号">
      ${vertical}${horizontal}<path class="leaps-price-line" d="${path("close")}"/><path class="leaps-ma-line" d="${path("trend")}"/>
      ${only}${points}${chartDateLabels(ticks, x, width, height - 10)}</svg>`;
    el("price-detail").textContent = `${days[0].date} 至 ${days.at(-1).date}（美东） · 点击信号圆点查看收盘价与均线 · 圆点保留每日实际信号`;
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
    el("scope").textContent = `信号区间 ${from} 至 ${to}${eligible} · 独立条件跳过后续 ${settings.cooldown} 个交易日`;
    const missing = data.sessions - data.closeCount;
    const warnings = [];
    if (mode === "reference") warnings.push("文档参考区间使用本地 SPY 日线，三个窗口共用具备完整 252 日行情的样本");
    else if (data.lastClose) warnings.push(`行情截至 ${data.lastClose} · 只计入已走完 ${h} 个交易日的样本`);
    if (data.sessions) warnings.push(`${data.from} 至 ${data.to} · SPY ${data.closeCount}/${data.sessions} 日 · VIX ${data.vixCount}/${data.sessions} 日`);
    if (missing) warnings.push(`缺 ${missing} 个交易日的 SPY 收盘价，跨缺口的窗口不入样`);
    el("open-import").hidden = missing === 0 && data.closeCount > 0;
    if (report.publicVix) warnings.push("VIX 缺项可由 Cboe 补齐");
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
    if (key !== "all") {
      el("chart-group").value = key;
      renderPrice();
    }
    filter = targetFilter;
    page = 0;
    renderHistory();
    el("history-group").focus({ preventScroll: true });
    el("history-group").closest(".leaps-distribution").scrollIntoView({ block: "start" });
  }

  function clearSignalForGroup(key) {
    const signal = report.conditions.find((condition) => condition.key === selectedSignal);
    if (signal && signalGroup(signal) !== key) selectSignal("");
  }

  function addQuote() {
    const list = el("quotes");
    if (list.children.length >= 20) return;
    const fields = quoteFields.map(([key, label, type = "number", value = "", required]) =>
      `<label>${label}<input class="period-select" name="${key}" type="${type}" value="${value}"
        ${type === "number" ? 'step="' + (key === "multiplier" ? "1" : "any") + '"' : ""}${required ? " required" : ""}></label>`).join("");
    list.insertAdjacentHTML("beforeend", `<fieldset class="leaps-quote"><legend>Call 合约</legend>${fields}
      <button class="button-secondary" type="button" data-remove>移除</button></fieldset>`);
    syncQuoteButtons();
  }

  function syncQuoteButtons() {
    const rows = el("quotes").children;
    el("add-quote").disabled = rows.length >= 20;
    Array.from(rows).forEach((row) => { row.querySelector("[data-remove]").disabled = rows.length === 1; });
  }

  function optionRequest() {
    const quotes = Array.from(el("quotes").children, (row) => Object.fromEntries(quoteFields.map(([key]) => {
      const input = row.querySelector(`[name="${key}"]`);
      return [key, input.type === "date" ? input.value : inputNumber(input)];
    })));
    return {
      ...applied, quotes, coverageGroup: el("coverage-group").value, options: {
        spot: inputNumber(el("spot")), asOf: new Date(el("asof").value + "+08:00").toISOString(),
        mode: el("option-mode").value, expirySpot: inputNumber(el("expiry-spot"))
      }
    };
  }

  function renderOptions() {
    if (!applied.quotes?.length || !report.options?.length) return;
    const group = report.groups.find((group) => group.key === report.coverageGroup);
    const coverage = group.stats.find((item) => item.days === 252);
    const mode = { ask: "卖一价", mid: "买卖中间价", manual: "手动成交价" }[applied.options.mode];
    const asOf = new Intl.DateTimeFormat("zh-CN", { timeZone: "Asia/Shanghai", dateStyle: "medium", timeStyle: "short" })
      .format(new Date(applied.options.asOf));
    const thresholds = coverage.coverage.map((row) => `涨幅 > ${percent(row.threshold)} · ${frequency(row.count, coverage.count)}${coverage.count ? `（${row.count}/${coverage.count}）` : ""}`);
    el("option-status").textContent = `${asOf}（北京时间） · SPY ${dollars(applied.options.spot)} · 按${mode}估算 · ${groupLabel(group)} · ${coverage.count} 个一年期标的样本`;
    const byExpiry = new Map();
    applied.quotes.forEach((quote, i) => {
      if (!byExpiry.has(quote.expiration)) byExpiry.set(quote.expiration, []);
      const result = report.options[i];
      const cells = [
        dollars(quote.strike), number(result.days), number(quote.multiplier),
        dollars(quote.bid), dollars(quote.ask), dollars(quote.manual), dollars(result.spread), dollars(result.price), quote.iv == null ? "—" : number(quote.iv) + "%",
        number(quote.delta), number(quote.vega), number(quote.theta), dollars(result.intrinsic), dollars(result.extrinsic),
        dollars(result.breakeven), percent(result.required), dollars(result.expiryPnL),
        result.required == null ? "—" : frequency(result.overlap, result.count) + (result.count ? `（${result.overlap}/${result.count}）` : ""),
        escapeHTML(result.warning || "—")
      ];
      byExpiry.get(quote.expiration).push("<tr>" + cells.map((value) => "<td>" + value + "</td>").join("") + "</tr>");
    });
    const columns = ["行权价", "剩余自然日", "乘数", "买一", "卖一", "手动价", "价差", "采用报价", "IV", "Delta", "Vega", "Theta",
      "内在价值", "时间价值", "回本价", "所需涨幅", "每张到期损益", "一年期标的覆盖率", "报价提示"];
    el("option-results").className = "leaps-option-results";
    el("option-results").innerHTML = `<p class="panel-subtitle">${thresholds.join(" · ")}</p>` + [...byExpiry.keys()].sort().map((date) =>
      `<h3 class="panel-title">到期日 ${escapeHTML(date)}（美东）</h3><div class="table-scroll leaps-table">${dataTable(columns, byExpiry.get(date), "同到期日合约")}</div>`
    ).join("");
  }

  async function load(request = applied, feedback = el("status")) {
    if (busy) return;
    busy = true;
    feedback.textContent = "正在读取行情并计算…";
    try {
      const initial = !report;
      report = await apiRequest("/api/leaps/research", { method: "POST", body: JSON.stringify(request) });
      applied = request;
      if (initial) {
        configureInputs(report.settings);
        el("to").value = report.latestSession;
      }
      renderPicker("history-group", report.groups, "drawdownAbove");
      renderPicker("chart-group", report.groups.filter((group) => group.key !== "all"), "drawdownAbove");
      const signal = report.conditions.find((condition) => condition.key === selectedSignal);
      if (signal) {
        const key = signalGroup(signal);
        if (initial || el("history-group").value !== key) {
          el("history-group").value = el("chart-group").value = key;
          page = 0;
          filter = "";
        }
      }
      renderPicker("coverage-group", report.groups, report.coverageGroup);
      el("from").max = report.latestSession;
      el("to").max = report.latestSession;
      if (!chartEnd && report.current) el("chart-end").value = report.current.date;
      feedback.textContent = "";
      renderOverview();
      renderHistory();
      renderOptions();
    } catch (error) {
      feedback.textContent = error.message;
    } finally {
      busy = false;
    }
  }

  el("refresh").addEventListener("click", () => load());
  el("open-import").addEventListener("click", () => {
    el("import-settings").open = true;
    el("csv").focus();
  });
  el("mode").addEventListener("change", () => { el("custom-range").hidden = el("mode").value !== "custom"; });
  el("settings-form").addEventListener("submit", (event) => {
    event.preventDefault();
    page = 0;
    load(configuration(), el("import-status"));
  });
  el("reset").addEventListener("click", () => {
    if (!report) return;
    configureInputs(report.defaults);
    el("mode").value = "reference";
    el("custom-range").hidden = true;
    page = 0;
    load(configuration(), el("import-status"));
  });
  el("import-form").addEventListener("submit", async (event) => {
    event.preventDefault();
    if (busy) return;
    const status = el("import-status");
    busy = true;
    status.textContent = "正在导入行情…";
    try {
      const result = await apiRequest("/api/leaps/import", {
        method: "POST", body: el("csv").files[0], headers: { "Content-Type": "text/csv", "X-LEAPS-Import": "1" }
      });
      el("csv").value = "";
      busy = false;
      await load();
      status.textContent = `已写入 ${result.rows} 日行情。`;
    } catch (error) {
      status.textContent = error.message;
    } finally {
      busy = false;
    }
  });
  el("chart-end").addEventListener("change", () => { chartEnd = el("chart-end").value; renderPrice(); });
  el("chart-range").addEventListener("change", renderPrice);
  el("chart-group").addEventListener("change", renderPrice);
  const showPoint = (target) => {
    const date = target.dataset.date;
    const point = date && report.series.find((day) => day.date === date);
    if (point) el("price-detail").textContent =
      `${date}（美东） · 收盘 ${dollars(point.close)} · MA${report.settings.trendWindow} ${dollars(point.trend)} · 条件满足`;
  };
  el("price-plot").addEventListener("click", (event) => showPoint(event.target));
  el("price-plot").addEventListener("keydown", (event) => {
    if (event.key !== "Enter" && event.key !== " ") return;
    event.preventDefault();
    showPoint(event.target);
  });
  for (const name of ["signals", "compare"]) {
    el(name).addEventListener("click", (event) => {
      const target = event.target.closest("[data-group]");
      if (target) showGroup(target.dataset.group, target.dataset.filter, target.dataset.signal);
    });
  }
  el("history-group").addEventListener("change", () => {
    clearSignalForGroup(el("history-group").value);
    page = 0;
    filter = "";
    renderHistory();
  });
  el("horizon").addEventListener("change", () => { page = 0; filter = ""; renderHistory(); });
  el("samples").addEventListener("click", (event) => {
    const date = event.target.closest("[data-date]")?.dataset.date;
    if (!date) return;
    chartEnd = date;
    renderPrice();
    el("chart-end").focus({ preventScroll: true });
    el("market-title").scrollIntoView({ block: "start" });
  });
  el("sample-prev").addEventListener("click", () => { page--; renderSamples(); });
  el("sample-next").addEventListener("click", () => { page++; renderSamples(); });
  el("add-quote").addEventListener("click", addQuote);
  el("quotes").addEventListener("click", (event) => {
    if (!event.target.closest("[data-remove]")) return;
    event.target.closest("fieldset").remove();
    syncQuoteButtons();
  });
  el("option-form").addEventListener("submit", (event) => {
    event.preventDefault();
    load(optionRequest(), el("option-status"));
  });
  addQuote();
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
  return () => { if (!report) load(); else renderPrice(); };
}
