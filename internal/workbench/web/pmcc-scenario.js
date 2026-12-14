function setupPMCCScenario({ $, apiRequest, money, accountSeriesPath }) {
  const section = $("#pmcc-scenario");
  const el = (name) => $("#pmcc-scenario-" + name);
  const percentage = new Intl.NumberFormat("zh-CN", {
    style: "percent", maximumFractionDigits: 2, signDisplay: "exceptZero"
  });
  const axisDollars = new Intl.NumberFormat("en-US", {
    style: "currency", currency: "USD", notation: "compact", maximumFractionDigits: 2
  });
  const pct = (ratio) => percentage.format(ratio);
  const tone = (value) => value > 0 ? "positive" : value < 0 ? "negative" : "";
  const displayedMoney = (value) => money(Math.abs(value) < .005 ? 0 : value);
  const signedMoney = (value) => (value >= .005 ? "+" : "") + displayedMoney(value);
  const metrics = {
    change: { label: "相对当前盈亏变化", unit: "美元" },
    total: { label: "情景组合总盈亏", unit: "美元" },
    delta: { label: "净 Delta", greek: "Delta", unit: "美元／标的涨 $1" },
    theta: { label: "净 Theta", greek: "Theta", unit: "美元／自然日" }
  };
  const pointValue = (point, metric) => metrics[metric].greek ? point.greeks.net[metric] : point[metric];
  let strategyID, snapshotDate, availability, fingerprint, report;
  let requestVersion = 0;
  let busy = false;
  let leftMetric = el("view").value;
  let appliedRange, chartGeometry;
  let previewIndex = null;
  let tooltipPinned = false;
  const presets = Array.from(el("presets").querySelectorAll("[data-range]"));

  function renderChart() {
    const plot = el("plot");
    if (!report || !plot.clientWidth) return;
    const points = report.points;
    const index = Number(el("point").value);
    const primary = el("view").value, secondary = el("compare").value;
    const dollarAxis = el("axis").value === "amount";
    const width = Math.max(280, Math.floor(plot.clientWidth));
    const gutter = width < 460 ? 53 : 67;
    const rightEdge = width - (secondary ? gutter : 14);
    const top = 12, bottom = 202, height = 233;
    const x = (i) => gutter + i * (rightEdge - gutter) / (points.length - 1);
    const series = (secondary ? [primary, secondary] : [primary]).map((metric) => {
      const values = points.map((point) => pointValue(point, metric));
      return { values, high: Math.max(0, ...values), low: Math.min(0, ...values) };
    });
    // Share the zero line and cursor. Scale each metric against its own range.
    const ratio = series.reduce((sum, {high, low}) => sum + (high === low ? .5 : high / (high - low)), 0) / series.length;
    const above = Math.max(.12, Math.min(.88, ratio));
    const plotHeight = bottom - top;
    const zero = top + above * plotHeight;
    const yTicks = [top + 4, zero, bottom - 4].filter((tick) => tick === zero || Math.abs(tick - zero) > 23);
    const pointY = [];
    const curves = series.map(({values, high, low}, i) => {
      const extent = (Math.max(high / above, -low / (1 - above)) || 1) * 1.10;
      const y = (value) => zero - value / extent * plotHeight;
      pointY.push((pointIndex) => y(values[pointIndex]));
      const side = i === 0 ? "left" : "right";
      const edge = i === 0 ? gutter : rightEdge;
      const labelX = i === 0 ? edge - 6 : edge + 6;
      const labels = yTicks.map((tick) => {
        const value = (zero - tick) / plotHeight * extent;
        return `<text x="${labelX}" y="${tick + 4}" text-anchor="${i === 0 ? "end" : "start"}"
          class="chart-label pmcc-scenario-axis-label ${side}">${axisDollars.format(value)}</text>`;
      }).join("");
      return `<g class="pmcc-scenario-series ${side}">
        <line x1="${edge}" x2="${edge}" y1="${top}" y2="${bottom}" class="pmcc-scenario-y-axis"/>
        ${labels}
        <path d="${accountSeriesPath(values.map((value) => ({ value })), { key: "value" }, x, y)}" class="pmcc-scenario-line"/>
        <circle cx="${x(index)}" cy="${y(values[index])}" r="4" class="pmcc-scenario-dot"/>
      </g>`;
    }).join("");
    const center = (points.length - 1) / 2;
    const marks = width < 500 ? [0, center, points.length - 1] : [0, center / 2, center, center * 1.5, points.length - 1];
    const xTicks = marks.map((i) => {
      const label = dollarAxis ? signedMoney(points[i].priceChange) : pct(points[i].move);
      const align = i === 0 ? "start" : i === points.length - 1 ? "end" : "middle";
      return `<text x="${x(i)}" y="${height - 11}" text-anchor="${align}" class="chart-label">${label}</text>`;
    }).join("");
    const grid = yTicks.filter((tick) => tick !== zero).map((tick) =>
      `<line x1="${gutter}" x2="${rightEdge}" y1="${tick}" y2="${tick}" class="chart-gridline"/>`).join("");
    const title = dollarAxis ? "标的涨跌额" : "标的涨跌幅";
    const extra = secondary ? "与" + metrics[secondary].label : "";
    plot.innerHTML = `<svg viewBox="0 0 ${width} ${height}" role="img" aria-label="${title}对应的${metrics[primary].label}${extra}曲线">
      ${grid}
      <line x1="${gutter}" x2="${rightEdge}" y1="${zero}" y2="${zero}" class="pmcc-scenario-zero"/>
      <line x1="${x(center)}" x2="${x(center)}" y1="${top}" y2="${bottom}" class="chart-date-tick"/>
      <line x1="${x(index)}" x2="${x(index)}" y1="${top}" y2="${bottom}" class="pmcc-scenario-guide"/>
      ${curves}${xTicks}</svg>`;
    chartGeometry = {
      width, height, gutter, rightEdge, top, bottom, x, pointY,
      svg: plot.firstElementChild,
      guide: plot.querySelector(".pmcc-scenario-guide"),
      dots: plot.querySelectorAll(".pmcc-scenario-dot")
    };
    updateChartCursor();
  }

  function updateChartCursor() {
    if (!chartGeometry) return;
    const { x, pointY, guide, dots, width } = chartGeometry;
    const index = previewIndex ?? Number(el("point").value);
    const cursorX = x(index);
    guide.setAttribute("x1", cursorX);
    guide.setAttribute("x2", cursorX);
    dots.forEach((dot, i) => {
      dot.setAttribute("cx", cursorX);
      dot.setAttribute("cy", pointY[i](index));
    });
    const tooltip = el("tooltip");
    tooltip.hidden = previewIndex === null && !tooltipPinned;
    if (tooltip.hidden) return;
    const point = report.points[index];
    el("tooltip-spot").textContent = money(point.spot);
    el("tooltip-move").textContent = pct(point.move) + " · " + signedMoney(point.priceChange);
    el("tooltip-metrics").innerHTML = [el("view").value, el("compare").value].filter(Boolean).map((metric) => {
      const { label, unit } = metrics[metric];
      return `<div><dt>${label}<small>${unit}</small></dt><dd>${signedMoney(pointValue(point, metric))}</dd></div>`;
    }).join("");
    const chartWidth = el("plot").clientWidth;
    const left = cursorX * chartWidth / width;
    const max = chartWidth - tooltip.offsetWidth - 8;
    const alongside = left < chartWidth / 2 ? left + 12 : left - tooltip.offsetWidth - 12;
    tooltip.style.left = Math.max(8, Math.min(max, alongside)) + "px";
  }

  function chartPoint(event) {
    if (!chartGeometry || !report) return null;
    const { svg, width, height, gutter, rightEdge, top, bottom } = chartGeometry;
    const rect = svg.getBoundingClientRect();
    if (!rect.width || !rect.height) return null;
    const x = (event.clientX - rect.left) * width / rect.width;
    const y = (event.clientY - rect.top) * height / rect.height;
    if (y < top - 6 || y > bottom + 8 || x < gutter - 8 || x > rightEdge + 8) return null;
    const fraction = Math.max(0, Math.min(1, (x - gutter) / (rightEdge - gutter)));
    return Math.round(fraction * (report.points.length - 1));
  }

  function previewPoint(index) {
    if (previewIndex === index) return;
    previewIndex = index;
    updateChartCursor();
  }

  function selectPoint(index) {
    el("point").value = index;
    previewIndex = null;
    tooltipPinned = true;
    renderSelection(false);
  }

  function renderSelection(redrawChart = true) {
    if (!report) return;
    const points = report.points;
    const index = Number(el("point").value);
    const row = points[index];
    const amount = signedMoney(row.priceChange);
    el("point").setAttribute("aria-valuetext", pct(row.move) + "，" + amount + "，标的价 " + money(row.spot));
    el("current-spot").textContent = money(row.spot);
    el("current-spot").title = pct(row.move) + " · " + amount;
    el("current-spot-change").textContent = pct(row.move) + " · " + amount;
    for (const metric of ["change", "total", "delta", "theta"]) {
      const output = el("current-" + metric);
      const value = pointValue(row, metric);
      output.textContent = displayedMoney(value);
      output.className = tone(value);
    }
    const metric = el("view").value;
    const secondary = el("compare").value;
    const dollarAxis = el("axis").value === "amount";
    const greek = metrics[metric].greek;
    const leftLabel = metrics[metric];
    el("left-label").textContent = `左轴 · ${leftLabel.label}（${leftLabel.unit}）`;
    const rightLabel = el("right-label");
    rightLabel.hidden = !secondary;
    rightLabel.textContent = secondary ? `右轴 · ${metrics[secondary].label}（${metrics[secondary].unit}）` : "";
    el("result").dataset.dualAxis = String(Boolean(secondary));

    const headers = greek
      ? ["涨跌幅", "涨跌额", "标的价", "长腿 " + greek, "短腿 " + greek, "净 " + greek]
      : ["涨跌幅", "涨跌额", "标的价", "长腿变动", "短腿变动", "净变动", "组合总盈亏"];
    const secondaryInTable = secondary && (greek || metrics[secondary].greek);
    if (secondaryInTable) headers.push(metrics[secondary].label);
    el("columns").innerHTML = headers.map((label) => `<th scope="col">${label}</th>`).join("");
    el("rows").innerHTML = points.map((point, i) => {
      if (i !== index && i % 5 !== 0) return "";
      const columns = greek
        ? [point.spot, point.greeks.long[metric], point.greeks.short[metric], point.greeks.net[metric]]
        : [point.spot, point.longDelta, point.shortDelta, point.change, point.total];
      if (secondaryInTable) columns.push(pointValue(point, secondary));
      const move = pct(point.move);
      const dollars = signedMoney(point.priceChange);
      const pick = `<button type="button" data-point="${i}" class="pmcc-scenario-pick"${i === index ? ' aria-current="true"' : ""}>${dollarAxis ? dollars : move}</button>`;
      return `<tr${i === index ? ' class="active"' : ""}><td>${dollarAxis ? move : pick}</td>
        <td>${dollarAxis ? pick : dollars}</td>${columns.map((value, j) => `<td${j > 0 ? ' class="' + tone(value) + '"' : ""}>${displayedMoney(value)}</td>`).join("")}</tr>`;
    }).join("");
    if (redrawChart) renderChart();
    else updateChartCursor();
  }

  function renderPresets() {
    for (const button of presets) {
      button.disabled = busy || !availability;
      const selected = appliedRange?.unit === button.dataset.unit && appliedRange.value === Number(button.dataset.range);
      button.setAttribute("aria-pressed", String(selected));
    }
  }

  async function refresh() {
    if (!availability || busy) return;
    const form = el("form");
    if (!form.checkValidity()) {
      el("settings").open = el("options").open = true;
      form.reportValidity();
      return;
    }
    const version = ++requestVersion;
    busy = el("run").disabled = true;
    renderPresets();
    el("status").textContent = "正在按同日标的价格和 IBKR 估值计算…";
    const spot = el("spot").value;
    const unit = el("range-unit").value;
    const value = Number(el(unit === "amount" ? "amount" : "range").value);
    const range = unit === "amount" ? { amount: value } : { range: value / 100 };
    try {
      const data = await apiRequest("/api/pmcc/scenario", {
        method: "POST", headers: { "X-PMCC": "1" },
        body: JSON.stringify({
          strategyId: strategyID, snapshotDate, spot: spot === "" ? undefined : Number(spot),
          ...range, rate: Number(el("rate").value) / 100,
          dividendYield: Number(el("yield").value) / 100, style: el("style").value
        })
      });
      if (version !== requestVersion) return;
      report = data;
      if (appliedRange?.unit !== unit) el("axis").value = unit;
      appliedRange = { unit, value };
      previewIndex = null;
      tooltipPinned = false;
      el("point").max = data.points.length - 1;
      el("point").value = (data.points.length - 1) / 2;
      const style = data.style === "american" ? "美式" : "欧式";
      const terms = `年化利率 ${(data.rate * 100).toFixed(2)}% · 股息率 ${(data.dividendYield * 100).toFixed(2)}%`;
      el("reference").textContent = `${data.asset} ${money(data.basePrice)} · ${data.date}（美东） · ${data.source} · ${style} · ${terms}`;
      el("status").textContent = "";
      el("result").hidden = false;
      renderSelection();
    } catch (error) {
      if (version !== requestVersion) return;
      el("status").textContent = report ? "更新失败 · " + error.message : error.message;
      if (error.message.includes("手填") || error.message.includes("定价范围")) {
        el("settings").open = el("options").open = true;
      }
    } finally {
      if (version === requestVersion) {
        busy = el("run").disabled = false;
        renderPresets();
      }
    }
  }

  section.addEventListener("toggle", () => {
    if (section.open && !report) refresh();
  });
  el("form").addEventListener("submit", (event) => { event.preventDefault(); refresh(); });
  function renderRangeInput() {
    const dollars = el("range-unit").value === "amount";
    el("percent-field").hidden = el("range").disabled = dollars;
    el("amount-field").hidden = el("amount").disabled = !dollars;
  }
  el("range-unit").addEventListener("change", renderRangeInput);
  renderRangeInput();
  el("presets").addEventListener("click", (event) => {
    const button = event.target.closest("[data-range]");
    if (!button || button.disabled) return;
    const { unit, range } = button.dataset;
    el("range-unit").value = unit;
    el(unit === "amount" ? "amount" : "range").value = range;
    renderRangeInput();
    refresh();
  });
  el("axis").addEventListener("change", renderSelection);
  function updateAxisOptions() {
    const next = el("view").value;
    const secondary = el("compare");
    for (const option of secondary.options) option.disabled = option.value === next;
    if (secondary.value === next) secondary.value = leftMetric !== next ? leftMetric : "";
    leftMetric = next;
    renderSelection();
  }
  el("view").addEventListener("change", updateAxisOptions);
  updateAxisOptions();
  el("compare").addEventListener("change", renderSelection);
  el("point").addEventListener("input", (event) => selectPoint(event.currentTarget.value));
  el("plot").addEventListener("pointermove", (event) => {
    if (event.pointerType !== "touch") previewPoint(chartPoint(event));
  });
  el("plot").addEventListener("pointerleave", () => previewPoint(null));
  el("plot").addEventListener("click", (event) => {
    const point = chartPoint(event);
    if (point !== null) selectPoint(point);
  });
  section.addEventListener("keydown", (event) => {
    if (event.key !== "Escape" || !tooltipPinned) return;
    tooltipPinned = false;
    previewIndex = null;
    updateChartCursor();
  });
  el("rows").addEventListener("click", (event) => {
    const button = event.target.closest("[data-point]");
    if (!button) return;
    selectPoint(button.dataset.point);
    el("rows").querySelector('[aria-current="true"]')?.focus();
  });

  if (typeof ResizeObserver === "function") {
    let width = 0;
    new ResizeObserver(([entry]) => {
      if (entry.contentRect.width === width) return;
      width = entry.contentRect.width;
      if (width > 0 && !el("result").hidden) renderChart();
    }).observe(el("plot"));
  }

  return (id, date, data) => {
    section.hidden = !id;
    const signature = JSON.stringify([id, date, data?.snapshotDate, data?.total, data?.holdings]);
    if (fingerprint === signature) return;
    if (strategyID !== id || snapshotDate !== date) el("spot").value = "";
    fingerprint = signature;
    strategyID = id;
    snapshotDate = date;
    availability = data?.holdings?.length > 0 && Number.isFinite(data.total) && data.snapshotDate === date;
    requestVersion++;
    busy = false;
    report = appliedRange = chartGeometry = undefined;
    previewIndex = null;
    tooltipPinned = false;
    el("result").hidden = true;
    el("run").disabled = !availability;
    renderPresets();
    el("status").textContent = availability ? ""
      : data?.holdings?.length ? "请先同步并核对同日持仓和期权日终报价。" : "该策略暂无可测算的期权持仓。";
    if (availability && section.open) refresh();
  };
}
