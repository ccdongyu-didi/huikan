(() => {
  const box = document.getElementById("usage");
  const $ = id => document.getElementById(id);
  const sources = {login:"登录页",register:"注册页",direct:"直接 / 其他"};
  const devices = {mobile:"移动端",desktop:"电脑",other:"其他"};
  const depths = {deep:"深度体验",browse:"一般浏览",quick:"快速离开"};
  const features = {journal:"交易日志",overview:"复盘总览",trades:"交易记录",positions:"当前持仓",spy:"买卖点",chain:"交易链路",
    risk:"风险工作台",size:"模拟调仓",calendar:"复盘日历",leaps:"交易信号"};
  const pages = ["journal","overview","trades","spy","risk","calendar","leaps"];
  const labels = {...features,period:"切换收益周期",positions:"查看当前持仓",closed:"查看已平仓",filter:"筛选交易",month:"切换日历月份",day:"选择交易日",
    symbol:"切换买卖点标的",range:"调整买卖点范围",params:"调整风险参数",chain:"展开交易链路",size:"打开模拟调仓",
    adjust:"调整模拟持仓",closeSize:"退出模拟",reset:"恢复模拟持仓",scenario:"选择压力情景",signal:"调整信号条件",login:"点击登录工作台"};
  const cn = ms=>new Date(ms+28800000).toISOString().slice(0,19).replace("T"," ");
  const duration = ms=>`${Math.floor(ms/60000)} 分 ${String(Math.floor(ms/1000)%60).padStart(2,"0")} 秒`;
  const numbers = new Intl.NumberFormat("zh-CN");
  const count = n => numbers.format(n);
  const percent = (n, d) => d ? (n * 100 / d).toFixed(1) + "%" : "—";
  const options = { source: sources, device: devices, depth: depths, feature: { ...features, login: "点击登录" } };
  const narrow = matchMedia("(max-width: 820px)");
  const reset = $("u-reset");
  const visitorFilter = $("u-visitor");
  let selectedVisitor;
  const fields = Object.keys(options);
  const dialog = $("u-detail");
  const plot = $("u-trend");
  let days = 7, offset = 0, version = 0, request = 0, report;
  let side = "features", mobile = "daily", point = 0;

  fields.forEach((id, i) => {
    const title = ["来源", "设备", "深度", "功能"][i];
    const label = document.createElement("label");
    label.className = "select";
    label.innerHTML = `<select id="u-${id}" aria-label="${title}"><option value="">全部${title}</option>${
      Object.entries(options[id]).map(([key, value]) => `<option value="${key}">${value}</option>`).join("")
    }</select><span></span>`;
    visitorFilter.before(label);
    $("u-" + id).onchange = () => load();
  });

  function filters() {
    const q = new URLSearchParams();
    for (const id of fields) {
      const select = $("u-" + id);
      select.nextElementSibling.textContent = select.selectedOptions[0].textContent;
      select.parentElement.classList.toggle("selected", !!select.value);
      if (select.value) q.set(id, select.value);
    }
    reset.hidden = !q.toString();
    visitorFilter.hidden = !selectedVisitor;
    if (selectedVisitor) {
      q.set("visitor", selectedVisitor.key);
      visitorFilter.textContent = "游客 #" + selectedVisitor.label + " ×";
      visitorFilter.setAttribute("aria-label", "取消筛选游客 #" + selectedVisitor.label);
    }
    return q;
  }

  function depth(v) {
    return `<span class="state ${v.depth}">${depths[v.depth]}</span>`;
  }

  $("u-close").onclick = () => dialog.close();
  dialog.onclose = () => { request++; };
  async function detail(key) {
    const token = ++request;
    $("u-visit-title").textContent = "访问 #" + key.slice(0, 8).toUpperCase();
    const body = $("u-events");
    body.textContent = "正在读取时间线…";
    dialog.showModal();
    dialog.scrollTop = 0;
    try {
      const v = await authAPI("/api/admin/usage/visits/" + encodeURIComponent(key));
      if (token !== request) return;
      body.innerHTML = `<p class="visit-info">${cn(v.start).slice(0, 10)} · 北京时间 · ${sources[v.source]} · ${devices[v.device]}</p>
        <div class="summary">${depth(v)}<span>活跃 ${duration(v.active)}</span><span>${v.pages} 页 / ${v.actions} 次操作</span></div>
        ${v.gap ? '<p class="warning">事件序号有缺口，部分记录可能未送达。</p>' : ""}
        <h3>操作时间线</h3>
        <ol>${v.events.map(e => {
          const page = pages.includes(e.code);
          return `<li class="${page ? "is-page" : ""}"><time>${cn(e.at).slice(11)}</time>
            <span>${page ? "进入" : ""}${labels[e.code] || "其他操作"}</span></li>`;
        }).join("")}</ol>
        <p class="muted">按操作顺序排列，最后一条为最近收到的操作。</p>`;
    } catch (e) {
      if (token === request) body.textContent = e.message;
    }
  }

  // The compact view shares the same three panels and keeps the list in reach.
  function insights() {
    const active = narrow.matches ? mobile : side;
    for (const button of box.querySelectorAll("[data-insight]")) {
      const daily = button.dataset.insight === "daily";
      button.hidden = daily && !narrow.matches;
      button.setAttribute("aria-pressed", active === button.dataset.insight);
      $(button.getAttribute("aria-controls")).hidden = !(daily && !narrow.matches) && active !== button.dataset.insight;
    }
    trend();
  }
  narrow.addEventListener("change", insights);
  box.querySelector(".insight-tabs").onclick = e => {
    const choice = e.target.closest("[data-insight]")?.dataset.insight;
    if (!choice) return;
    if (narrow.matches) mobile = choice;
    else side = choice;
    insights();
  };

  function highlight(index) {
    if (!report?.daily.length) return;
    const n = report.daily.length;
    point = Math.max(0, Math.min(n - 1, index));
    const d = report.daily[point];
    const label = `${d.date.slice(5).replace("-", "/")} · ${d.count ? count(d.count) + " 次" : "暂无记录"}`;
    $("u-point").textContent = label;
    plot.querySelector(".current")?.classList.remove("current");
    plot.querySelectorAll("g")[point]?.classList.add("current");
    plot.setAttribute("aria-valuenow", point + 1);
    plot.setAttribute("aria-valuetext", d.date + "，" + (d.count ? count(d.count) + " 次" : "暂无记录"));
  }

  function trend() {
    const w = plot.clientWidth, h = plot.clientHeight;
    if (!report || !w || !h || $("u-results").hidden || !report.daily.length) return;
    const points = report.daily;
    const step = w / points.length, bar = Math.min(44, step * .56);
    const max = Math.max(1, ...points.map(d => d.count));
    const x = i => (i + .5) * step;
    const ticks = chartMonthTicks(points.map(d => d.date));
    const months = chartDateRows(ticks, x, w, h - 4);
    const baseline = h - 43 - months.extra;
    const height = baseline - 25;
    const peak = points.findIndex(d => d.count === max);
    const guides = [0, .5, 1].map(f => baseline - f * height);
    plot.setAttribute("aria-valuemax", points.length);
    plot.innerHTML = `<svg viewBox="0 0 ${w} ${h}" aria-hidden="true">
      ${guides.map(y => `<path class="grid-line" d="M0 ${y}H${w}"/>`).join("")}
      ${points.map((d, i) => {
        const size = height * d.count / max;
        const label = count(d.count);
        const half = label.length * 4 + 1;
        const tx = Math.max(half, Math.min(w - half, x(i)));
        const tick = i % Math.ceil(24 / step) === 0 && x(i) >= 7 && x(i) <= w - 7;
        return `<g>
          <rect x="${x(i) - bar / 2}" y="${baseline - size}" width="${bar}" height="${size}" rx="${Math.min(4, bar / 3)}"/>
          ${d.count && (step > 2 * half + 6 || i === peak) ? `<text class="bar-label" x="${tx}" y="${baseline - size - 8}">${label}</text>` : ""}
          ${tick ? `<text x="${x(i)}" y="${baseline + 18}">${d.date.slice(-2)}</text>` : ""}
        </g>`;
      }).join("")}
      ${months.labels}</svg>`;
    highlight(point);
  }

  plot.setAttribute("role", "slider");
  plot.setAttribute("aria-label", "每日访问次数，按左右方向键查看");
  plot.setAttribute("aria-valuemin", 1);
  plot.tabIndex = 0;
  function inspect(e) {
    if (!report) return;
    const bounds = plot.getBoundingClientRect();
    highlight(Math.floor((e.clientX - bounds.left) / bounds.width * report.daily.length));
  }
  plot.onpointerdown = inspect;
  plot.onpointermove = inspect;
  plot.onpointerleave = e => {
    if (e.pointerType === "mouse" && document.activeElement !== plot && report) highlight(report.daily.length - 1);
  };
  plot.onkeydown = e => {
    if (!report) return;
    const positions = {
      Home: 0, End: report.daily.length - 1, ArrowLeft: point - 1, ArrowDown: point - 1,
      ArrowRight: point + 1, ArrowUp: point + 1,
    };
    if (!(e.key in positions)) return;
    e.preventDefault();
    highlight(positions[e.key]);
  };
  new ResizeObserver(trend).observe(plot);

  function bars(rows, total) {
    return rows.map(([name, n]) => `<div class="u-bar">
      <span>${name}</span><div><i style="width:${total ? 100 * n / total : 0}%"></i></div>
      <b>${count(n)}</b><span>${percent(n, total)}</span>
    </div>`).join("");
  }

  function visitorCell(v) {
    if (!v.visitorKey) return '<span class="visitor muted">未识别</span>';
    const name = "游客 #" + (selectedVisitor?.label || v.visitorLabel.toUpperCase());
    const summary = `<b>${name}</b><small>${count(v.visitorVisits)} 次访问 · ${count(v.visitorDays)} 天</small>`;
    return selectedVisitor ? `<span class="visitor">${summary}</span>` :
      `<button class="visitor" data-visitor="${v.visitorKey}" title="只看${name}的访问">${summary}</button>`;
  }

  function visits(r) {
    $("u-count").textContent = `共 ${count(r.total)} 次`;
    $("visits-header").hidden = !r.total;
    $("u-table").innerHTML = !r.total ? `<p class="empty u-empty">${reset.hidden
      && !selectedVisitor ? "这个时段还没有游客访问记录。" : "没有符合筛选条件的访问记录。"}</p>` :
      `<div class="visit-row u-head"><span>游客编号 / 使用情况</span>
        <div class="u-visit"><span>访问编号 / 来源</span><span>进入 / 最近操作</span><span>活跃时长</span>
        <span>浏览 / 操作</span><span>体验深度</span><span>最近使用</span></div></div>` +
      r.visits.map(v => `<div class="visit-row">${visitorCell(v)}
        <button class="u-visit" data-key="${v.key}" aria-haspopup="dialog">
        <span class="visit-id"><b>#${v.key.slice(0, 8).toUpperCase()}</b><small>${sources[v.source]} · ${devices[v.device]}</small></span>
        <span class="timestamps">${cn(v.start).slice(5)}<small>最近 ${cn(v.last).slice(11)}</small></span>
        <span class="active-time">${duration(v.active)}</span>
        <span class="steps">${v.pages} 页 / ${v.actions} 次</span>
        <span class="visit-depth">${depth(v)}${v.gap ? '<small class="warning">记录不全</small>' : ""}</span>
        <span class="latest">${labels[v.latest] || "其他操作"}</span>
      </button></div>`).join("");
    $("u-footer").hidden = $("u-page").hidden = r.total <= 20;
    $("u-back").disabled = $("u-prev").disabled = offset === 0;
    $("u-forward").disabled = $("u-next").disabled = offset + 20 >= r.total;
    $("u-footer").querySelector("span").textContent = $("u-page-num").textContent =
      `${1 + offset / 20} / ${Math.ceil(r.total / 20)}`;
  }

  function render(r) {
    report = r;
    point = r.daily.length - 1;
    $("u-results").hidden = false;
    $("u-foot-time").textContent = $("u-time").textContent = "北京时间 " + cn(Date.now()).slice(11, 16) + " 更新";
    const active = r.total ? duration(r.active / r.total).replace(/分|秒/g, unit => `<small>${unit}</small>`) : "—";
    const metrics = [["访问次数", count(r.total)], ["深度体验率", percent(r.deep, r.total)],
      ["平均活跃时长", active], ["登录点击率", percent(r.login, r.total)]];
    $("u-metrics").innerHTML = metrics.map(([name, value]) => `<div><dt>${name}</dt><dd>${value}</dd></div>`).join("");
    if (r.total) {
      const summary = document.createElement("dd");
      summary.className = "visitor-total";
      summary.textContent = r.visitorCount
        ? `${count(r.visitorCount)} 位游客（按浏览器估算）` : `${count(r.total)} 次访问全部未识别`;
      if (r.visitorCount && r.unidentifiedVisits) {
        const missing = document.createElement("span");
        missing.textContent = `另有 ${count(r.unidentifiedVisits)} 次未识别`;
        summary.append(missing);
      }
      $("u-metrics").firstElementChild.append(summary);
    }
    visits(r);
    box.querySelector(".insights").hidden = !r.total;
    if (!r.total) return;
    $("u-features").innerHTML = bars(Object.entries(features).map(([k, name]) => [name, r.features[k] || 0])
      .sort((a, b) => b[1] - a[1]), r.total);
    $("u-paths").innerHTML = [
      ["交易复盘", r.review, ["交易记录", "买卖点", "展开链路"]],
      ["风险管理", r.risk, ["风险工作台", "打开模拟", "调整持仓"]],
    ].map(([name, counts, steps]) =>
      `<div><h3>${name}</h3>${bars(steps.map((title, i) => [title, counts[i]]), r.total)}</div>`).join("");
    insights();
  }

  async function load(start = 0, fromFooter = false) {
    const token = ++version;
    const q = new URLSearchParams({ days, offset: start });
    for (const [k, v] of filters()) q.set(k, v);
    $("u-results").setAttribute("aria-busy", "true");
    $("u-status").textContent = "正在读取访问记录…";
    try {
      const data = await authAPI("/api/admin/usage/visits?" + q);
      if (token !== version) return;
      if (start && start >= data.total) return load();
      offset = start;
      $("u-status").textContent = "";
      render(data);
      if (fromFooter && !box.hidden) {
        const title = $("visits-title");
        title.tabIndex = -1;
        title.focus({preventScroll: true});
        title.scrollIntoView({block: "start"});
      }
    } catch (e) {
      if (token !== version) return;
      $("u-results").hidden = true;
      $("u-status").textContent = e.message;
      $("u-foot-time").textContent = $("u-time").textContent = "";
    } finally {
      if (token === version) $("u-results").setAttribute("aria-busy", "false");
    }
  }
  $("u-table").onclick = e => {
    const button = e.target.closest("[data-visitor]");
    if (button) {
      const v = report.visits.find(item => item.visitorKey === button.dataset.visitor);
      selectedVisitor = {key: v.visitorKey, label: v.visitorLabel.toUpperCase(), offset};
      load();
      visitorFilter.focus();
      return;
    }
    const visit = e.target.closest("[data-key]");
    if (visit) detail(visit.dataset.key);
  };
  visitorFilter.onclick = async () => {
    const previous = selectedVisitor;
    selectedVisitor = undefined;
    await load(previous.offset);
    $("u-table").querySelector(`[data-visitor="${previous.key}"]`)?.focus();
  };
  const ranges = box.querySelectorAll("[data-days]");
  for (const button of ranges) {
    button.onclick = () => {
      days = Number(button.dataset.days);
      for (const b of ranges) b.setAttribute("aria-pressed", b === button);
      load();
    };
  }
  reset.onclick = () => {
    selectedVisitor = undefined;
    for (const id of fields) $("u-" + id).value = "";
    load();
  };
  $("u-prev").onclick = () => load(offset - 20);
  $("u-next").onclick = () => load(offset + 20);
  $("u-back").onclick = () => load(offset - 20, true);
  $("u-forward").onclick = () => load(offset + 20, true);
  $("u-refresh").onclick = () => load();
  load();
})();
