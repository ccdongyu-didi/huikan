function createJournalReplay({
  $,
  trade,
  apiRequest,
  esc,
  md,
  money,
  localDateString,
  spySymbolPattern,
  onReveal,
}) {
  const root = $("#log-replay"),
    follow = $("#log-follow"),
    icon = rewindIcon;
  const controller = new AbortController();
  const { signal } = controller;
  const symbol = trade.asset.toUpperCase();
  const lots = trade.lots || [trade];
  const openings = [...new Set(lots.map((l) => l.openDate).filter(Boolean))].sort();
  const first = openings[0],
    last = trade.date;
  const shift = (date, num) => new Date(Date.parse(date) + num * 86400000).toISOString().slice(0, 10);
  const max = (a, b) => (a > b ? a : b),
    min = (a, b) => (a < b ? a : b);
  let selectedDate, loading = false, shown = false,
    series,
    observer,
    timer;
  root.innerHTML = `<div class="graphIntro row">
    <div class="marketname flex"><span>${esc(symbol)} 收盘价</span><span class="tinysep"></span><span id="stockInfo" class="num"></span></div>
    <button class="action play" id="play" hidden></button>
  </div>
  <div class="movie" id="movie">
    <div id="scenery" role="slider" aria-label="标的日收盘价，用方向键查看" tabindex="0" aria-valuemin="1" hidden></div>
    <button class="event" id="open-pin" hidden></button>
    <button class="event" id="close-pin" hidden></button>
    <div class="quote-status" role="status">正在读取日线…</div>
    <button class="resultSwitch" id="result"></button>
  </div>
  <div class="quote-meta"></div>`;
  const el = $("#scenery"),
    play = $("#play"),
    op = $("#open-pin"),
    cl = $("#close-pin"),
    result = $("#result");
  const status = root.querySelector(".quote-status"),
    meta = root.querySelector(".quote-meta");
  const readout = $("#stockInfo");
  function stop() {
    clearInterval(timer);
    timer = undefined;
  }
  function destroy() {
    stop();
    observer?.disconnect();
    controller.abort();
  }
  window.addEventListener("pagehide", destroy, { once: true, signal });
  function updateResult() {
    result.innerHTML = icon(shown ? "hide" : "eye") + (shown ? "收起结果" : "看结果");
    result.setAttribute("aria-pressed", String(shown));
    result.classList.toggle("shown", shown);
    result.style.left = shown ? "" : "80%";
    follow.replaceChildren();
    if (!shown || !series) return;
    const { points, close } = series;
    const final = points.at(-1);
    if (close >= points.length - 1 || !points[close].value || !final.value) return;
    const n = points.length - close - 1,
      delta = final.value / points[close].value - 1;
    const motion =
      Math.abs(delta) < 0.00005 ? "持平" : `${delta > 0 ? "涨" : "跌"} ${(100 * Math.abs(delta)).toFixed(2)}%`;
    follow.innerHTML = `<div class="afterword row"><span>平仓后 ${n} 个交易日，${esc(symbol)} ${motion}，收于 ${money(final.value)}。</span>
      <time>${esc(final.date)}</time>${symbol === "SPY" ? `<button data-log="signal" class="action">查看交易信号 ${icon("arrow")}</button>` : ""}</div>`;
  }
  result.onclick = () => {
    shown = !shown;
    onReveal(shown);
    updateResult();
    draw();
  };
  updateResult();
  function unavailable(message, retry = false, retryAt) {
    if (series) {
      meta.textContent = message;
      retryButton(meta, retryAt);
      return;
    }
    status.textContent = message;
    if (retry) retryButton(status, retryAt);
  }
  function retryButton(target, retryAt) {
    if (loading || target.querySelector("button")) return;
    const button = document.createElement("button");
    button.className = "hot";
    button.textContent = "重试行情";
    marketRetry(button, retryAt);
    button.onclick = () => { button.remove(); load(); };
    target.append(button);
  }
  async function load() {
    if (!spySymbolPattern.test(symbol) || !Number.isFinite(Date.parse(last))) {
      return unavailable("该记录不支持日线回放");
    }
    status.textContent = "正在读取日线…";
    // The existing market endpoint accepts at most a 366-day custom interval.
    const earliest = shift(last, -366),
      start = first && first <= last ? first : shift(last, -15);
    const from = max(shift(start, -14), earliest);
    const to = min(min(localDateString(), shift(last, 15)), shift(from, 366));
    const params = new URLSearchParams({ symbol, from, to, sessions: "1" });
    let history;
    loading = true;
    try {
      history = await apiRequest("/api/market/candles?" + params, { signal });
    } catch (e) {
      loading = false;
      if (!signal.aborted) unavailable(e.message, true, e.retryAt);
      return;
    }
    loading = false;
    if (signal.aborted) return;
    const prices = new Map();
    for (const bar of history?.candles || []) {
      if (bar.date >= from && bar.date <= to && bar.close > 0 && Number.isFinite(bar.close))
        prices.set(bar.date, bar.close);
    }
    // Omitted daily bars remain gaps. Never substitute a neighbouring quote for a fill date.
    const dates = [...new Set([...(history?.sessions || []), ...prices.keys(), ...openings, last])]
      .filter((day) => day >= from && day <= to && /^\d{4}-\d\d-\d\d$/.test(day))
      .sort();
    const exit = dates.indexOf(last);
    if (exit < 0 || !dates.slice(0, exit + 1).some((date) => prices.has(date))) {
      return unavailable("暂无平仓前日线，仍可查看交易结果。", true, marketRetryAt(history.coverage));
    }
    const entry = dates.indexOf(first),
      period = entry === -1 ? 10 : exit - entry;
    const before = entry === -1 ? 0 : Math.max(0, entry - Math.max(7, Math.round(period * 0.74)));
    const after = exit + Math.max(4, Math.round(period * 0.87));
    const points = dates.slice(before, after + 1).map((date) => ({ date, value: prices.get(date) }));
    const close = exit - before;
    series = { points, close, open: entry === -1 ? -1 : entry - before, history };
    el.hidden = false;
    status.hidden = true;
    updateResult();
    draw();
    if (!observer && window.ResizeObserver) {
      observer = new ResizeObserver(draw);
      observer.observe(el);
    }
  }
  function draw() {
    stop();
    if (!series || signal.aborted) return;
    const w = el.clientWidth,
      h = el.clientHeight;
    if (w < 50 || h < 90) return;
    const { open, close, points, history } = series;
    const cap = shown ? points.length - 1 : close;
    const pts = points.slice(0, cap + 1);
    const values = pts.map((p) => p.value).filter(Number.isFinite);
    const low = Math.min(...values),
      high = Math.max(...values);
    const issues = [];
    if (history.stale) issues.push("行情为缓存数据");
    if (!first) issues.push("缺开仓日，仅标记平仓");
    else if (open < 0) issues.push("仅展示平仓前 366 天，开仓超出范围");
    else if (openings.length > 1) issues.push(`分 ${openings.length} 日开仓，标记首次开仓`);
    if (first && lots.some((t) => !t.openDate)) issues.push("部分开仓日期缺失");
    if (pts.length > values.length) issues.push(`${pts.length - values.length} 日缺行情，未连线`);
    if (shown && cap === close) issues.push("暂无区间内的平仓后日线");
    meta.textContent = issues.join(" · ");
    const gaps = history.coverage?.gaps || [];
    if (gaps.length || history.stale || pts.length > values.length)
      retryButton(meta, marketRetryAt(history.coverage));
    const pad = 4,
      top = 44,
      zone = Math.max(w < 520 ? 92 : 120, w * 0.21);
    const cut = shown
      ? w - pad
      : Math.min(w - zone, Math.max(w * 0.58, ((w - 2 * pad) * close) / (points.length - 1 || 1) + pad));
    const clamp = (v, a, b) => Math.max(a, Math.min(v, b));
    const x = (i) => (cap ? pad + (i * (cut - pad)) / cap : cut / 2);
    const ticks = chartMonthTicks(pts.map((p) => p.date));
    const { labels, extra } = chartDateRows(ticks, x, w, h - 5);
    const edge = h - 26 - extra,
      bottom = edge - 7;
    const y = (value) =>
      high === low ? (top + bottom) / 2 : top + ((high - value) * (bottom - top)) / (high - low);
    const ex = x(close);
    const marks = [...new Set([open, close])].filter((i) => i >= 0);
    const rule = (i) => `<path d="M${x(i)} 32V${edge}" class="dash"/>`;
    const pin = (i) =>
      pts[i].value
        ? `<circle class="pinhalo" cx="${x(i)}" cy="${y(pts[i].value)}" r="10"/><circle class="pin" cx="${x(i)}" cy="${y(pts[i].value)}" r="5"/>`
        : "";
    const tickMarks = Array.from(
      { length: Math.round((shown ? w : ex) / 9) },
      (_, i) => `<path d="M${i * 9 + 3} ${edge}v-${i % 5 === 0 ? 7 : 3}" stroke="#c8cdd2" stroke-width=".9"/>`,
    ).join("");
    function trace(start, end, region) {
      let paths = "",
        d = "",
        a,
        b;
      const push = () => {
        if (!d) return;
        const area = `${d} L${x(b)} ${edge} H${x(a)} Z`,
          active = region === "active";
        paths += `<path d="${area}" fill="url(#${active ? "log-blush" : "log-pale"})"/>`;
        if (active) paths += `<path d="${area}" fill="url(#log-fine)"/>`;
        paths += `<path d="${d}" class="line ${region}"/>`;
        d = "";
      };
      for (let i = start; i <= end; i++) {
        const p = pts[i];
        if (!p?.value) {
          push();
          continue;
        }
        if (!d) a = i;
        b = i;
        d += (d ? " L" : "M") + x(i) + " " + y(p.value);
      }
      push();
      return paths;
    }
    el.innerHTML = `<svg aria-hidden="true" viewBox="0 0 ${w} ${h}" width="${w}" height="${h}">
      <defs>
        <linearGradient id="log-blush" x1="0" y1="0" x2="0" y2="1"><stop stop-color="#ff7946" stop-opacity=".32"/><stop offset="1" stop-color="#ffac7e" stop-opacity=".025"/></linearGradient>
        <linearGradient id="log-pale" x1="0" y1="0" x2="0" y2="1"><stop stop-color="#98a4b4" stop-opacity=".16"/><stop offset="1" stop-color="#98a4b4" stop-opacity=".01"/></linearGradient>
        <pattern id="log-fine" width="4" height="4" patternUnits="userSpaceOnUse" patternTransform="rotate(24)"><path d="M0 0v4" stroke="#f56223" stroke-opacity=".16" stroke-width="1.1"/></pattern>
        <pattern id="log-fog" width="8" height="8" patternUnits="userSpaceOnUse"><circle cx="3" cy="3" r=".87" fill="#d6d9de"/></pattern>
        <clipPath id="log-elapsed"><rect id="log-wipe" x="0" y="0" width="${w + 10}" height="${h}"/></clipPath>
      </defs>
      ${shown ? "" : `<rect x="${ex + 3}" y="35" width="${w - ex - 4}" height="${edge - 36}" fill="url(#log-fog)"/>`}
      ${tickMarks}
      <g clip-path="url(#log-elapsed)">
        ${trace(0, open < 0 ? close : open, "normal")}${open < 0 ? "" : trace(open, close, "active")}${shown ? trace(close, cap, "after") : ""}
        ${marks.map(rule).join("")}${marks.map(pin).join("")}
      </g>
      ${labels}
      <g id="log-seek"><line class="seekLine" y1="35" y2="${edge}"/><circle class="dotmove" r="4.7"/></g>
    </svg>`;
    const both = open === close;
    op.hidden = open < 0 || both;
    cl.hidden = false;
    for (const [btn, k, side] of [
      [op, open, openings.length > 1 ? "首开" : "开仓"],
      [cl, close, both ? "当日开平仓" : "平仓"],
    ]) {
      if (btn.hidden) continue;
      btn.textContent = side + " " + md(pts[k].date) + (pts[k].value ? "" : " · 缺行情");
      btn.style.left = clamp(x(k), btn.offsetWidth / 2, w - btn.offsetWidth / 2) + "px";
      btn.setAttribute("aria-label", side + "日 " + pts[k].date + "，查看标的收盘");
    }
    if (
      !op.hidden &&
      parseFloat(cl.style.left) - parseFloat(op.style.left) < (op.offsetWidth + cl.offsetWidth) / 2 + 12
    ) {
      const middle = clamp((x(open) + ex) / 2, op.offsetWidth + 5, w - cl.offsetWidth - 5);
      op.style.left = middle - op.offsetWidth / 2 - 5 + "px";
      cl.style.left = middle + cl.offsetWidth / 2 + 5 + "px";
    }
    result.style.left = shown ? "" : ex + (w - ex) / 2 + "px";
    const wipe = $("#log-wipe"),
      mark = $("#log-seek");
    let index = close,
      paused = false;
    function show(i, scrub = false) {
      index = clamp(i, 0, cap);
      const p = pts[index],
        cx = x(index);
      selectedDate = p.date;
      const gap = history.coverage?.gaps?.find(g => g.date === p.date);
      const origin = p.value ? marketDaySource(history, p.date) : "";
      const text = p.value ? [money(p.value), origin].filter(Boolean).join(" · ") :
        "缺行情" + (gap ? " · " + marketGapText(gap) : "");
      readout.title = origin;
      el.setAttribute("aria-valuemax", cap + 1);
      el.setAttribute("aria-valuenow", index + 1);
      el.setAttribute("aria-valuetext", p.date + " " + text);
      readout.textContent = md(p.date) + "　" + text;
      if (timer) wipe.setAttribute("width", index === cap ? w + 10 : cx + 1);
      mark.style.display = p.value && (scrub || !marks.includes(index)) ? "" : "none";
      if (p.value) {
        mark.children[0].setAttribute("x1", cx);
        mark.children[0].setAttribute("x2", cx);
        mark.children[1].setAttribute("cx", cx);
        mark.children[1].setAttribute("cy", y(p.value));
      }
      op.setAttribute("aria-pressed", String(index === open));
      cl.setAttribute("aria-pressed", String(index === close));
    }
    function pause(freeze = false) {
      stop();
      paused = freeze;
      play.innerHTML = icon("play") + (freeze ? "继续" : "回放");
      if (!freeze) wipe.setAttribute("width", w + 10);
    }
    const move = (e) => {
      if (timer || paused) return;
      const px = e.clientX - el.getBoundingClientRect().left;
      if (!shown && px > ex + 4) return;
      show(Math.round(((px - pad) / (cut - pad)) * cap), true);
    };
    el.onpointerdown = move;
    el.onpointermove = (e) => {
      if (e.pointerType === "mouse" || e.buttons === 1) move(e);
    };
    el.onpointerleave = (e) => {
      if (!timer && !paused && e.pointerType === "mouse") show(close);
    };
    el.onkeydown = (e) => {
      if (e.metaKey || e.ctrlKey || e.altKey || e.shiftKey) return;
      const k = { ArrowLeft: index - 1, ArrowRight: index + 1, Home: 0, End: cap }[e.key];
      if (Number.isInteger(k)) {
        e.preventDefault();
        pause();
        show(k, true);
      }
    };
    op.onclick = () => {
      pause();
      show(open);
    };
    cl.onclick = () => {
      pause();
      show(close);
    };
    play.hidden = cap === 0;
    play.onclick = () => {
      if (timer) {
        pause(true);
        return;
      }
      const start = paused ? index : open >= 0 && open < cap ? open : 0;
      paused = false;
      play.innerHTML = icon("pause") + "暂停";
      timer = setInterval(
        () => {
          show(index + 1, true);
          if (index === cap) pause();
        },
        clamp(3800 / (cap - start || 1), 45, 800),
      );
      show(start, true);
    };
    pause();
    const selected = pts.findIndex(p => p.date === selectedDate);
    show(selected < 0 ? close : selected);
  }
  load();
  return { destroy };
}
