function positionMatches(row, filter) {
  return (row.symbol || row.id).toUpperCase().includes(filter.search.trim().toUpperCase()) &&
    (!filter.side || Math.sign(row.quantity) === Number(filter.side)) &&
    (!filter.right || row.putCall === filter.right) &&
    (!filter.days || (Number.isInteger(row.dte) && row.dte >= 0 && row.dte <= Number(filter.days))) &&
    (!filter.result || (filter.result === "win" ? row.pnl > 0 : row.pnl < 0)) &&
    (!filter.check || row.issue);
}

function positionSummary(rows) {
  function amount(key) {
    const known = rows.filter(r => Number.isFinite(r[key]));
    return {count: known.length, value: known.length ? known.reduce((sum,r) => sum+r[key],0) : null};
  }
  return {count: rows.length, net: amount("net"), pnl: amount("pnl"),
    soon: rows.filter(r => Number.isInteger(r.dte) && r.dte >= 0 && r.dte <= 7).length};
}

function createPositionPanel(api, escape, sync) {
  const el = id => document.getElementById(id);
  const panel = el("position-panel"), tabs = el("position-tabs");
  const open = el("position-open"), closed = el("position-closed");
  const usd = v => Number.isFinite(v) ? v.toLocaleString("en-US",{style:"currency",currency:"USD"}) : "—";
  const unit = v => Number.isFinite(v) ? v.toLocaleString("en-US",{maximumFractionDigits:6}) : "—";
  const tone = v => v > 0 ? "positive" : v < 0 ? "negative" : "";
  const collapsed = new Set();
  let account = "", report, page = 1, version = 0, preferred = false, inTrades = false;
  let preferenceKey, manual = false, forceClosed = false;
  const pageSize = 20;

  panel.innerHTML = `
    <div class="pos-tools"><strong>美元期权 · 日终持仓</strong>
      <select id="pos-account" class="filter-select" aria-label="持仓账户"></select>
      <button class="button-secondary" id="pos-refresh">刷新</button>
      <button class="button-secondary" id="pos-sync">数据同步</button>
    </div>
    <div id="pos-status" role="status"></div>
    <form id="pos-filter" class="pos-tools" hidden>
      <input type="search" name="search" class="search-input" placeholder="标的或未知合约编号" aria-label="搜索持仓">
      <select name="side" class="filter-select" aria-label="持仓方向"><option value="">全部方向</option><option value="1">买入</option><option value="-1">卖出</option></select>
      <select name="right" class="filter-select" aria-label="期权类型"><option value="">全部类型</option><option value="C">Call</option><option value="P">Put</option></select>
      <select name="days" class="filter-select" aria-label="到期范围"><option value="">全部到期日</option><option value="7">7 天内</option><option value="30">30 天内</option></select>
      <select name="result" class="filter-select" aria-label="浮盈亏"><option value="">全部盈亏</option><option value="win">盈利</option><option value="loss">亏损</option></select>
      <label><input name="check" type="checkbox"> 待核对</label>
      <select name="order" class="filter-select" aria-label="持仓排序"><option value="dte">到期日升序</option><option value="pnl">浮盈亏降序</option></select>
      <button type="reset" class="button-secondary">清除筛选</button>
    </form>
    <div id="pos-body"></div>`;
  const form = el("pos-filter"), body = el("pos-body"), picker = el("pos-account");
  const coverage = (x,n) => `${usd(x.value)} <small>覆盖 ${x.count}/${n}</small>`;
  function row(r) {
    const d = r.dte, urgent = d >= 0 && d <= 3, soon = d > 3 && d <= 7;
    const right = r.putCall === "P" ? "Put" : r.putCall === "C" ? "Call" : "—";
    return `<tr><td><b>${escape(r.symbol || "—")} ${unit(r.strike)} ${right}</b><small>#${escape(r.id)}</small></td>
      <td>${r.quantity > 0 ? "买入" : "卖出"} ${Math.abs(r.quantity)} 张<small>乘数 ${r.multiplier}</small></td>
      <td>${escape(r.expiry || "—")}<small><span class="${urgent?"pos-urgent":soon?"pos-soon":""}">${d == null ? "—" : d+" 天"} ${urgent?"紧急":soon?"临近到期":""}</span></small></td>
      <td>${unit(r.cost)}</td><td>${unit(r.mark)}</td><td>${usd(r.net)}</td>
      <td class="${tone(r.pnl)}">${usd(r.pnl)}<small>${escape(r.source || "待补")}</small></td>
      <td>${escape(r.issue || "—")}</td></tr>`;
  }

  function render() {
    if (!report) return;
    const f = Object.fromEntries(new FormData(form));
    const rows = report.rows.filter(r => positionMatches(r,f));
    if (!rows.length) {
      body.textContent = report.rows.length ? "无匹配持仓，请清除筛选。" : "";
      return;
    }
    const groups = new Map();
    for (const r of rows) {
      const key = r.symbol || "#"+r.id;
      if (!groups.has(key)) groups.set(key,[]);
      groups.get(key).push(r);
    }
    const score = r => (f.order === "pnl" ? -r.pnl : r.dte) ?? Infinity;
    const rank = r => Number.isFinite(score(r)) ? score(r) : Infinity;
    for (const list of groups.values()) list.sort((a,b) => rank(a)-rank(b) || a.id.localeCompare(b.id));
    const ordered = [...groups].sort(([a,x],[b,y]) => rank(x[0])-rank(y[0]) || a.localeCompare(b));
    const total = positionSummary(rows), pages = Math.ceil(ordered.length/pageSize);
    page = Math.min(page,pages);
    const slice = ordered.slice((page-1)*pageSize,page*pageSize);
    const lines = slice.map(([key,list]) => {
      const t = positionSummary(list), hide = collapsed.has(key);
      return `<tr class="pos-group"><td colspan="3"><button data-group="${escape(key)}" aria-expanded="${!hide}">${hide?"▸":"▾"} ${escape(key)} · ${t.count} 个合约</button></td>
        <td colspan="2">7 天内到期 ${t.soon}</td><td>${coverage(t.net,t.count)}</td><td class="${tone(t.pnl.value)}">${coverage(t.pnl,t.count)}</td><td></td></tr>`+
        (hide ? "" : list.map(row).join(""));
    }).join("");
    body.innerHTML = `<div class="pos-summary">
      <div>持仓合约<b>${total.count}</b></div><div>净市值<b>${coverage(total.net,total.count)}</b></div>
      <div>未实现盈亏<b class="${tone(total.pnl.value)}">${coverage(total.pnl,total.count)}</b></div>
      <div>7 天内到期<b>${total.soon}</b></div></div>
      <div class="table-scroll" tabindex="0" aria-label="持仓明细"><table><thead><tr>
      ${["合约","剩余仓位","到期日 / DTE","单位成本","日终价","净市值","未实现盈亏","核对提示"].map(h=>"<th>"+h+"</th>").join("")}
      </tr></thead><tbody>${lines}</tbody></table></div>
      <div class="pos-tools"><button class="button-secondary" data-page="-1" ${page===1?"disabled":""}>上一页</button>
      第 ${page} / ${pages} 页 · 共 ${ordered.length} 个标的
      <button class="button-secondary" data-page="1" ${page===pages?"disabled":""}>下一页</button></div>`;
  }

  async function load() {
    const token = ++version;
    report = null;
    body.replaceChildren();
    form.hidden = true;
    const status = el("pos-status");
    status.textContent = "正在读取日终持仓…";
    try {
      const data = await api("/api/positions?account="+encodeURIComponent(account));
      if (token !== version) return;
      account = data.account;
      picker.replaceChildren(...data.accounts.map(a => new Option(a,a)));
      picker.value = account;
      picker.hidden = !data.accounts.length;
      const target = "目标交易日 "+data.target;
      if (!data.date) {
        status.textContent = target+(data.configured ? " · 尚未同步日终持仓" : " · 请配置 IBKR 日终持仓或上传报表");
        return;
      }
      status.textContent = target+" · 数据截至 "+data.date+" 美东收盘"+
        (data.date<data.target ? " · 快照滞后，请同步持仓" : "")+
        (!data.rows.length ? " · 该日无美元期权持仓" : "");
      report = data;
      form.hidden = !data.rows.length;
      render();
    } catch (e) {
      if (token===version) status.textContent = e.message+"，请刷新重试";
    }
  }
  function select(active) {
    panel.hidden = !active;
    el("closed-panel").hidden = active;
    open.setAttribute("aria-pressed",String(active));
    closed.setAttribute("aria-pressed",String(!active));
    if (active) load();
    else version++;
  }
  function remember(value) {
    preferred = value;
    manual = true;
    forceClosed = false;
    if (preferenceKey) try { localStorage.setItem(preferenceKey,String(value)); } catch {}
    select(value);
  }
  api("/api/me").then(me => {
    if (!me.id) return;
    preferenceKey = "huikan.positions."+me.id+(me.demo ? ".demo" : "");
    if (manual) localStorage.setItem(preferenceKey,String(preferred));
    else preferred = localStorage.getItem(preferenceKey)==="true";
    if (inTrades && !forceClosed && !manual) select(preferred);
  }).catch(()=>{});
  open.onclick = () => remember(true);
  closed.onclick = () => remember(false);
  picker.onchange = () => { account = picker.value; page = 1; collapsed.clear(); load(); };
  if (document.documentElement.dataset.member === "true") el("pos-sync").textContent = "上传持仓";
  el("pos-sync").onclick = () => {
    sync(account);
    // Older import pages have no position source selector.
    if (document.querySelector('#ibkr-sync-kind option[value="positions"]') || el("pos-legacy")) return;
    const action = document.createElement("button");
    action.id = "pos-legacy";
    action.className = "button-secondary";
    action.textContent = "同步日终持仓";
    action.onclick = async () => {
      action.disabled = true;
      try {
        const result = await api("/api/pmcc/positions/sync", {
          method:"POST", headers:{"X-IBKR-Import":"1"}, body:"{}"
        });
        action.textContent = "持仓已同步至 " + (result.date || "最近报表日");
      } catch (e) { action.textContent = e.message+" · 重试"; }
      finally { action.disabled = false; }
    };
    el("ibkr-import-back").after(action);
  };
  el("pos-refresh").onclick = load;
  form.onsubmit = e => e.preventDefault();
  form.oninput = () => { page = 1; render(); };
  form.onreset = () => { page = 1; queueMicrotask(render); };
  body.onclick = e => {
    const b = e.target.closest("button");
    if (!b) return;
    const key = b.dataset.group;
    if (key) {
      if (collapsed.has(key)) collapsed.delete(key);
      else collapsed.add(key);
    } else page += Number(b.dataset.page);
    render();
  };
  return {
    enter(view) {
      if (view !== "import") el("pos-legacy")?.remove();
      inTrades = view === "trades";
      tabs.hidden = !inTrades;
      if (!inTrades) forceClosed = false;
      select(inTrades && preferred && !forceClosed);
    },
    locateClosed() { forceClosed = true; select(false); }
  };
}

if (typeof module !== "undefined") module.exports = {positionMatches,positionSummary};
