function setupSignalPaths({
  el,
  escapeHTML: esc,
  groupLabel,
  conditionValue,
  percent,
  dollars,
  renderPrice,
  openRisk,
}) {
  const icon = rewindIcon,
    plot = el("path-plot"),
    picker = el("signal-day");
  const pageSize = 36;
  let mode = "paths",
    windowSize = 63,
    selected = "",
    groupKey = "",
    records = [],
    series = [],
    index,
    paths = [];
  const pct = (value) =>
    value == null
      ? "—"
      : `${value < -0.00005 ? "−" : value >= 0.00005 ? "+" : ""}${(100 * Math.abs(value)).toFixed(2)}%`;
  const tone = (value) => (value > 0 ? "good" : value < 0 ? "loss" : "");
  function condition(report, key) {
    const { conditions, current, settings } = report;
    const rule = conditions.find((c) => c.key === key);
    if (key === "all") return { text: "全部具备完整观察窗口的交易日。" };
    if (key === "drawdownAbove" || key === "drawdownBelow") {
      const drop = conditions.find((c) => c.key === "drawdown"),
        above = conditions.find((c) => c.key === "above");
      const met =
        drop?.met == null || above?.met == null ? null : drop.met && above.met === (key === "drawdownAbove");
      return {
        met,
        text: `距高点回撤 ${percent(drop?.actual)}，MA${settings.trendWindow} 为 ${dollars(current?.trend)}。`,
      };
    }
    if (!rule) return { met: null, text: "该条件暂无读数。" };
    const fmt = conditionValue(key);
    const text = key.startsWith("drawdown")
      ? `${settings.highWindow} 日高点 ${dollars(current?.high)}，回撤 ${percent(rule.actual)}。`
      : key === "rsiRecovery"
        ? `RSI(${settings.rsiWindow}) 从 ${fmt(rule.previous)} 到 ${fmt(rule.actual)}。`
        : `${rule.label} · 当前 ${fmt(rule.actual)}，条件 ${rule.operator} ${fmt(rule.threshold)}。`;
    return { met: rule.met, text };
  }
  function update(report, key, h) {
    const { current, settings, latestSession, mode: range } = report;
    const group = report.groups.find((g) => g.key === key);
    if (!group) return;
    if (groupKey !== key) selected = "";
    groupKey = key;
    windowSize = h;
    series = report.series;
    index = new Map(series.map((day, i) => [day.date, i]));
    records = group.samples
      .flatMap((sample) => {
        const end = sample.outcomes.find((o) => o.days === h);
        return end ? [{ ...sample, end }] : [];
      })
      .reverse();
    const stats = group.stats.find((s) => s.days === h);
    el("study").hidden = false;
    el("close").textContent = dollars(current?.close);
    el("change").textContent = pct(current?.dailyReturn);
    el("change").className = "num " + tone(current?.dailyReturn);
    const lag = current?.date !== (report.publicHistory?.target || latestSession);
    el("asof").textContent = current
      ? `${current.date} · 美东收盘${lag ? " · 行情滞后" : report.recentStale ? " · 缓存" : ""}`
      : "暂无已确认收盘";
    el("asof").title = el("market-source").textContent;
    const label = key === "drawdown" ? `回撤 ≥ ${percent(settings.drawdown)}` : groupLabel(group);
    el("rule").innerHTML = esc(label) + " " + icon("down");
    const { met, text } = condition(report, key);
    el("met").className = "live" + (met === true ? " good" : "");
    el("met").innerHTML = key === "all" ? "" : `<i></i>${met == null ? "数据不足" : met ? "已满足" : "未满足"}`;
    el("fact").textContent = text;
    for (const b of el("windows").children)
      b.setAttribute("aria-pressed", String(Number(b.dataset.window) === h));
    const rangeText = range === "twoYears" ? "近两年" : `${report.from} 至 ${report.to}`;
    const wins = stats.count === stats.wins
      ? `<strong>${stats.count}</strong> 次样本期末${stats.count > 1 ? "均" : ""}上涨`
      : `<strong>${stats.count}</strong> 次里有 <strong>${stats.wins}</strong> 次期末上涨`;
    el("brief").innerHTML = stats.count
      ? `${wins}，<br class="tinybr"><strong>${stats.adverse}</strong> 次途中再跌至少 ${percent(settings.adverse)}。`
      : "这个条件暂无完整样本。";
    el("caption").textContent =
      `${rangeText} · 观察 ${h} 个交易日 · ` +
      (stats.count ? `期末收益中位数 ${pct(stats.median)}` : "可缩短观察窗口或更换条件。");
    const cooldown = key === "all" ? "逐日取样，观察期可能重叠。" : `入样后跳过 ${settings.cooldown} 个交易日。`;
    el("method").textContent = `以信号次日收盘为起点。${cooldown}只统计完整窗口，两类结果可以重合。`;
    if (!records.some((s) => s.date === selected)) selected = records[0]?.date || "";
    picker.replaceChildren(...records.map((s) => new Option(s.date, s.date)));
    show(mode);
  }
  // Compare only complete windows and check their endpoint and low against the
  // backtest. Never replace absent trading sessions with interpolated returns.
  function align(sample) {
    const start = index.get(sample.entryDate),
      end = index.get(sample.end.date);
    if (
      start === undefined ||
      end - start !== windowSize ||
      series[start].close !== sample.entryPrice ||
      !(sample.entryPrice > 0)
    )
      return null;
    const days = series.slice(start, end + 1);
    if (days.some((d) => !Number.isFinite(d.close) || d.close <= 0)) return null;
    const values = days.map((day) => day.close / sample.entryPrice - 1);
    if (
      Math.abs(values.at(-1) - sample.end.return) > 1e-8 ||
      Math.abs(Math.min(...values) - sample.end.mae) > 1e-8
    )
      return null;
    return { sample, days, values };
  }
  function show(next, scroll = false) {
    mode = next;
    for (const b of el("study").querySelectorAll("[data-plot]"))
      b.setAttribute("aria-pressed", String(b.dataset.plot === next));
    el("recent").hidden = next !== "recent";
    el("paths").hidden = next !== "paths";
    el("pick").hidden = next !== "paths" || !records.length;
    el("ledger").hidden = !records.length;
    select(selected);
    if (scroll) el("story").scrollIntoView({ block: "start", behavior: "instant" });
  }
  function select(date) {
    selected = date;
    picker.value = date;
    el("picked").innerHTML = esc(date) + " " + icon("down");
    const at = records.findIndex((s) => s.date === date);
    const offset = at < 0 ? 0 : Math.floor(at / pageSize) * pageSize;
    const batch = records.slice(offset, offset + pageSize);
    paths = batch.map(align).filter(Boolean);
    const missing = batch.length - paths.length;
    const sample = records[at];
    const result = el("endpoints");
    result.hidden = !sample;
    result.innerHTML = sample
      ? `<div class="row"><span class="hot flex"><i></i>${esc(date)} 信号</span><span title="${esc(sample.entryDate)}">次日收盘 ${dollars(sample.entryPrice)}</span></div>
     <div class="row"><span>途中最低 <b class="num ${tone(sample.end.mae)}">${pct(sample.end.mae)}</b></span><span>期末 <b class="num ${tone(sample.end.return)}">${pct(sample.end.return)}</b></span></div>`
      : "";
    const expanded = !el("case-list").hidden;
    const portion = records.length > pageSize ? ` · 第 ${offset + 1}–${offset + batch.length} 条路径` : "";
    el("list-toggle").innerHTML =
      `<span>${records.length} 次历史样本${portion}</span>${icon(expanded ? "up" : "down")}`;
    if (missing && records.length > pageSize) el("list-toggle").firstElementChild.textContent += " · " + missing + " 条缺行情";
    if (expanded) list(batch, offset);
    redraw();
  }
  function list(batch, offset) {
    const rows = batch
      .map(
        (
          sample,
        ) => `<button class="case" data-sample="${esc(sample.date)}" aria-pressed="${sample.date === selected}">
     <span class="caseDate"><i></i>${esc(sample.date)}</span><span class="entryday">${esc(sample.entryDate)}</span><span class="until">${esc(sample.end.date)}</span>
     <span class="num ${tone(sample.end.mae)}">${pct(sample.end.mae)}</span><span class="num ${tone(sample.end.return)}">${pct(sample.end.return)}</span></button>`,
      )
      .join("");
    el("case-list").innerHTML =
      `<div class="case titres"><span>信号日</span><span class="entryday">入场日</span><span class="until">观察日</span><span>途中最低</span><span>期末收益</span></div>` +
      rows +
      (records.length > pageSize
        ? `<div class="row"><button class="action" data-offset="${offset - pageSize}" ${!offset ? "disabled" : ""}>上一组</button>
      <button class="action" data-offset="${offset + pageSize}" ${offset + pageSize >= records.length ? "disabled" : ""}>下一组</button></div>`
        : "");
  }
  function redraw() {
    if (mode === "recent") return renderPrice();
    const path = paths.find((p) => p.sample.date === selected);
    plot.hidden = !path;
    const read = el("readout");
    if (!path) {
      read.innerHTML =
        (records.length ? "该样本缺少可核对的逐日行情，仅展示统计。" : "没有完成观察期的信号。") +
        '<button class="hot" data-plot="recent">查看最近行情</button>';
      plot.replaceChildren();
      return;
    }
    const w = plot.clientWidth,
      h = plot.clientHeight;
    if (w < 110 || h < 90) return;
    const values = paths.flatMap((p) => p.values);
    const min = Math.min(...values),
      max = Math.max(...values);
    const step =
      [0.01, 0.02, 0.025, 0.05, 0.1, 0.15, 0.2, 0.25, 0.5, 1, 2, 5, 10].find(
        (s) => (max - min) / s <= (w < 540 ? 5 : 6),
      ) || Math.ceil((max - min) / 6);
    const low = Math.min(-1, Math.floor((min + 0.00000001) / step));
    const high = Math.max(1, Math.ceil((max - 0.00000001) / step));
    const top = 12,
      edge = h - 27,
      left = 42,
      right = w - 12;
    const x = (i) => left + (i / windowSize) * (right - left),
      y = (v) => top + ((edge - top) * (high - v / step)) / (high - low);
    const axes =
      windowSize === 20 ? [0, 5, 10, 15, 20] : windowSize === 63 ? [0, 21, 42, 63] : [0, 63, 126, 189, 252];
    const labels = axes
      .map(
        (i) =>
          `<text class="chart-label" x="${x(i)}" y="${h - 5}" text-anchor="${!i ? "start" : i === windowSize ? "end" : "middle"}">${!i ? "入场" : `${i} 日`}</text>`,
      )
      .join("");
    let grid = "";
    for (let i = low; i <= high; i++) {
      const v = i * step;
      grid += `<path d="M${left} ${y(v)}H${right}" stroke="${!i ? "#a1a6ae" : "#e6e8ec"}" stroke-dasharray="${!i ? "0" : "3 3"}"/><text class="chart-label" x="${left - 7}" y="${y(v) + 4}" text-anchor="end">${percent(v)}</text>`;
    }
    const trace = (p) =>
      p.values.map((v, i) => (i ? "L" : "M") + x(i).toFixed(2) + " " + y(v).toFixed(2)).join("");
    const lines = paths
      .filter((p) => p !== path)
      .map((p) => `<path d="${trace(p)}"/>`)
      .join("");
    const bottom = path.values.indexOf(Math.min(...path.values));
    const dot = (i) =>
      `<circle cx="${x(i)}" cy="${y(path.values[i])}" r="4.2" fill="var(--accent)" stroke="white" stroke-width="1.5"/>`;
    plot.innerHTML = `<svg aria-hidden="true" viewBox="0 0 ${w} ${h}">
     ${grid}${labels}
     <g fill="none" stroke-linejoin="round" stroke-linecap="round">
       <g stroke="#acb8c6" stroke-width="1.4" stroke-opacity="${paths.length > 14 ? 0.34 : 0.7}">${lines}</g>
       <path d="${trace(path)}" stroke="var(--accent)" stroke-width="2.55" data-highlight="${esc(selected)}"/>
     </g>
     ${bottom ? dot(bottom) : ""}${dot(windowSize)}
     <line class="seekLine" y1="${top}" y2="${edge}"/><circle class="dotmove" r="4.5"/>
   </svg>`;
    let cursor = windowSize;
    const mark = plot.querySelector(".dotmove"),
      line = plot.querySelector(".seekLine");
    function inspect(i) {
      cursor = Math.max(0, Math.min(i, windowSize));
      const date = path.days[cursor].date,
        value = path.values[cursor];
      const detail = (cursor ? `第 ${cursor} 个交易日` : "入场日") + "　" + pct(value);
      read.innerHTML =
        `<span>${esc(date)}</span><span>${detail}</span>` +
        (paths.length < Math.min(records.length, pageSize) && records.length <= pageSize
          ? `<span>部分路径行情不全</span>`
          : "");
      plot.setAttribute("aria-valuemax", windowSize);
      plot.setAttribute("aria-valuenow", cursor);
      plot.setAttribute("aria-valuetext", date + " " + detail);
      line.setAttribute("x1", x(cursor));
      line.setAttribute("x2", x(cursor));
      mark.setAttribute("cx", x(cursor));
      mark.setAttribute("cy", y(value));
      mark.style.display = line.style.display = cursor === windowSize ? "none" : "";
    }
    inspect(windowSize);
    const move = (e) =>
      inspect(Math.round(((e.clientX - plot.getBoundingClientRect().left - left) / (right - left)) * windowSize));
    plot.onpointermove = move;
    plot.onpointerleave = (e) => {
      if (e.pointerType === "mouse") inspect(windowSize);
    };
    plot.onpointerdown = (e) => {
      move(e);
      if (cursor < 2) return;
      const py = e.clientY - plot.getBoundingClientRect().top;
      const nearest = paths
        .map((p) => ({ distance: Math.abs(y(p.values[cursor]) - py), date: p.sample.date }))
        .sort((a, b) => a.distance - b.distance)[0];
      if (nearest.distance <= 14 && nearest.date !== selected) {
        select(nearest.date);
        plot.onpointermove(e);
      }
    };
    plot.onkeydown = (e) => {
      const i = { ArrowLeft: cursor - 1, ArrowRight: cursor + 1, Home: 0, End: windowSize }[e.key];
      if (!Number.isInteger(i) || e.metaKey || e.ctrlKey || e.altKey) return;
      e.preventDefault();
      inspect(i);
    };
  }
  el("study").addEventListener("click", (event) => {
    const button = event.target.closest("button");
    if (!button || button.disabled) return;
    const { plot: tab, sample, window: days, offset } = button.dataset;
    if (tab) show(tab);
    else if (days) {
      el("horizon").value = days;
      el("horizon").dispatchEvent(new Event("change", { bubbles: true }));
    } else if (button === el("list-toggle")) {
      el("case-list").hidden = !el("case-list").hidden;
      button.setAttribute("aria-expanded", String(!el("case-list").hidden));
      select(selected);
    } else if (sample || offset) {
      selected = sample || records[Number(offset)]?.date;
      show("paths");
      el("case-list").querySelector("[aria-pressed=true]")?.focus({ preventScroll: true });
      if (plot.getBoundingClientRect().bottom < 110) el("paths").scrollIntoView({ block: "center" });
    }
  });
  picker.onchange = () => select(picker.value);
  el("go-risk").insertAdjacentHTML("beforeend", icon("arrow"));
  el("go-risk").onclick = openRisk;
  el("back-to-paths").onclick = () => show("paths", true);
  if (window.ResizeObserver)
    new ResizeObserver(() => {
      if (mode === "paths" && !plot.hidden && plot.clientWidth) redraw();
    }).observe(plot);
  return { update, show, redraw };
}
