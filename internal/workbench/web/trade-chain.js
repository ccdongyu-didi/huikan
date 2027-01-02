// A temporary selection over the daily chart. Ledger facts are always server-derived.
function createTradeChain({ $, request, esc, money, signed, keyOf, openKeyOf, pnl, today, trades, closing: readClosing, refresh, source, showGroup, enter, leave, segment, selectDay, expire }) {
  const dialog = $("#chain-dialog");
  const statuses = {closed:"已清仓",open:"持仓中",partial:"部分链路",missing_open:"缺少开仓明细"};
  const reasons = {
    MISSING_ACCOUNT:"缺少账户映射，仅展示本次平仓及其配对批次",
    NO_ARCHIVE:"没有连续的成交归档，仅列出账本记录", GAP:"成交覆盖存在缺口",
    BACKFILL_ACTIVE:"归档尚未就绪", UNKNOWN_BASELINE:"缺少可核实的仓位基准",
    ORDER_UNKNOWN:"日内顺序或反手数量待核对", SNAPSHOT_CONFLICT:"持仓快照与成交不一致",
    LEDGER_MISMATCH:"账本与归档不一致，仅保留可核实的账本关联",
    UNRESOLVED_SETTLEMENT:"结算数量或金额待核对", MISSING_OPEN:"无法确认原开仓数量",
    STALE_SNAPSHOT:"持仓快照滞后，截止日之后的仓位尚未核实"
  };
  const roles = {establish:"开仓",add:"加仓",reduce:"减仓",exit:"清仓"};
  const shift = (date, n) => new Date(Date.parse(date) + n * 86400000).toISOString().slice(0,10);
  const count = n => n == null ? "—" : n + " 张";
  const price = n => n == null ? "—" : money(n);
  const cash = n => n == null ? "—" : signed(n);
  const option = c => [c.asset,c.side === "long" ? "Long" : "Short",c.optionType === "call" ? "Call" : "Put",money(c.strike),"·",c.expiration].join(" ");
  const action = e => e.kind === "settlement" ? "券商结算" :
    (e.action === "buy" ? "买入" : "卖出") + (roles[e.role] || (e.kind === "open" ? "开仓" : "平仓"));
  const quantity = e => e.qty == null
    ? (e.kind === "open" ? "已匹配 " : "账本 ") + count(e.matchedQty)
    : count(e.qty);
  let state, pending, focusReturn;
  function notice(text = "") {
    $("#chain-notice").hidden = !text;
    $("#chain-notice").textContent = text;
  }
  function choose(fills, trigger) {
    cancelRequest();
    focusReturn = trigger;
    fills = ordered(fills);
    const activate = fill => fill.unit ? showGroup(fill.unit) : open(fill);
    if (fills.length === 1) return activate(fills[0]);
    if (!fills.length) return;
    $("#chain-dialog-title").textContent = (fills[0].isOpen ? fills[0].openDate : fills[0].date) +
      (fills.some(f => f.unit) ? " · 选择交易" : " · 选择成交");
    $("#chain-options").replaceChildren(...fills.map((fill,i) => {
      const button = document.createElement("button");
      const time = fill.isOpen && fill.openedAt ? fill.openedAt.split("T")[1] : "";
      const buy = (fill.side === "long") === fill.isOpen;
      const kind = (buy ? "买入" : "卖出") + (fill.isOpen ? "开仓" : "平仓");
      button.innerHTML = '<strong>' + (i+1) + '. ' + esc(option(fill)) + '</strong><span>' +
        esc([time,kind,(fill.isOpen ? "已匹配 " : "") + count(fill.choiceQuantity ?? fill.quantity),price(fill.price)].filter(Boolean).join(" · ")) + '</span>';
      if (fill.unit) button.innerHTML = '<strong>' + (i+1) + '. 组 · ' + esc(fill.unit.title) +
        '</strong><span>' + esc(fill.unit.asset) + ' · ' + fill.unit.members.length + ' 次平仓 · 查看整组买卖点</span>';
      button.onclick = () => { dialog.close(); activate(fill); };
      return button;
    }));
    dialog.showModal();
    $("#chain-options button").focus();
  }
  function cancelRequest() {
    pending?.abort();
    pending = null;
    notice();
  }
  const ordered = rows => [...rows].sort((a,b) => a.id < b.id ? -1 : a.id > b.id ? 1 : 0);
  const exitKey = focus => focus?.group?.group?.automatic ? focus.group.closingRefs[0] : focus?.key;
  function expand() {
    if (source()?.limited || source()?.group?.partial) return notice("请先清除范围限定，再查看完整链路。");
    const closingKey = exitKey(source());
    const row = ordered(trades().filter(t => keyOf(t) === closingKey))[0];
    if (row) choose([{...row,isOpen:false}],$("#chain-expand"));
    else expire();
  }
  $("#chain-expand").onclick = expand;

  // The selected execution may represent several ledger rows. Check all their
  // references and values rather than trusting the representative lot alone.
  function valid(data, fill, rows, original) {
    const {anchor,contract,events,closings} = data;
    if (data.schemaVersion !== 1 || !anchor || anchor.lotId !== fill.id || anchor.event !== (fill.isOpen ? "open" : "close") ||
        !events.some(e => e.key === anchor.eventKey) || !closings.some(c => c.key === keyOf(fill))) return false;
    const byKey = new Map(events.map(e => [e.key,e]));
    const pieces = closings.flatMap(c => c.lots.map(part => ({part,c})));
    const relevant = pieces.filter(({part,c}) => fill.isOpen ? part.openEventKey === anchor.eventKey : c.key === anchor.closingKey);
    const expected = rows.filter(t => fill.isOpen ? openKeyOf(t) === anchor.eventKey : keyOf(t) === keyOf(fill));
    if (expected.length !== relevant.length || !expected.length) return false;
    const links = new Map(relevant.map(pair=>[pair.part.lotId,pair]));
    const matches = t => {
      const link = links.get(t.id);
      if (!link) return false;
      const {part,c} = link;
      const entry = byKey.get(part.openEventKey), exit = byKey.get(c.eventKey);
      return part.lotId === t.id && c.key === keyOf(t) && part.qty === t.quantity &&
        ["asset","side","strike","expiration","optionType","multiplier"].every(k => t[k] === contract[k]) &&
        exit?.date === t.date && exit.price === t.exit &&
        part.openEventKey === openKeyOf(t) &&
        (!part.openEventKey || (entry?.date === t.openDate && entry.price === t.entry)) &&
        (part.netRealizedUSD == null || Math.abs(part.netRealizedUSD-pnl(t)) < .005);
    };
    if (!expected.every(matches)) return false;
    if (original) {
      // The single-closing entry always expands from its own close.
      const key = exitKey(original);
      const closing = closings.find(c => c.key === key);
      if (!closing || readClosing(key)?.netPnL == null || fill.isOpen || anchor.closingKey!==key ||
          Math.abs(closing.netRealizedUSD - readClosing(key)?.netPnL) >= .005) return false;
    }
    return true;
  }
  async function recheck(original) {
    if (!original?.recheck) return;
    const reply=await original.recheck();
    if (reply && reply.Keys?.[0]!==original.key) throw Object.assign(new Error("原卡片已变化"),{status:409});
  }
  async function open(fill) {
    const original = source();
    const token = pending = new AbortController();
    notice("正在核对成交与持仓…");
    try {
      const params = new URLSearchParams({lotId:fill.id,event:fill.isOpen ? "open" : "close"});
      await recheck(original);
      if (pending !== token) return;
      const data = await request("/api/trade-chain?"+params,{signal:token.signal});
      if (token !== pending) return;
      if (!valid(data,fill,trades(),original)) return expire();
      const first = data.events[0].date, last = data.evidence.asOf || data.events.at(-1).date;
      const days = (Date.parse(last)-Date.parse(first))/86400000;
      const pad = Math.max(0,Math.min(14,Math.floor((366-days)/2)));
      const ranges = [];
      const end = last > today() ? last : [shift(last,pad),today()].sort()[0];
      for (let from=shift(first,-pad);from<=last;) {
        const to = [end,shift(from,366)].sort()[0];
        ranges.push({from,to});
        from=shift(to,1);
      }
      const index = data.events.findIndex(e => e.key === data.anchor.eventKey);
      window.guestUsage?.action("chain");
      state = {data,original,fill,ranges,index,page:-1,byDay:new Map(),keys:new Set()};
      data.events.forEach((event,i) => {
        if (!state.byDay.has(event.date)) state.byDay.set(event.date,[]);
        state.byDay.get(event.date).push({event,i});
        state.keys.add(event.key);
      });
      notice();
      enter();
      render();
      jump(index,"enter");
      $("#chain-title").focus({preventScroll:true});
      $("#chain-top").scrollIntoView({block:"nearest"});
      pending=null;
    } catch (error) {
      if (pending !== token) return;
      pending=null;
      if (state) reset(true);
      if ([401,403,404,409,422].includes(error.status)) expire();
      else notice(error.message+" · 可重新选择成交重试");
    }
  }
  function render() {
    const {data, original} = state;
    const {summary:s, evidence:v, contract:c} = data;
    const full = s.scope === "cycle";
    $("#chain-state").textContent = (full ? "完整 · " : "")+statuses[data.status];
    $("#chain-state").classList.toggle("limited",!full);
    $("#chain-title").textContent = option(c);
    const metric = (label,value,style="") => '<div><span>'+label+'</span><strong class="'+style+'">'+esc(value)+'</strong></div>';
    const metrics = [metric(full && s.knownClosings===s.closingCount ? "已实现净盈亏" : s.scope==="record" ? "仅本笔净盈亏" : "已核实小计",cash(s.netRealizedUSD),s.netRealizedUSD>0?"positive":s.netRealizedUSD<0?"negative":"")];
    if (original) metrics.push(metric("原单笔平仓",cash(data.closings.find(x=>x.key===exitKey(original)).netRealizedUSD)));
    metrics.push(metric("持有时间",s.days==null?"—":s.days+" 天"),metric("累计开仓 / 平仓",full?s.openedQty+" / "+s.closedQty+" 张":"—"),
      metric("最大 / 剩余持仓",full?s.peakQty+" / "+s.remainingQty+" 张":"—"),metric("操作次数",s.eventCount+" 次"));
    $("#chain-metrics").innerHTML = metrics.join("");
    $("#chain-evidence").textContent = [
      data.account || "未关联账户", full ? s.startDate+" 至 "+s.endDate : "已知成交 "+data.events[0].date+" 至 "+data.events.at(-1).date,
      v.targetDate && "目标日 "+v.targetDate,v.asOf && "截至 "+v.asOf,
      v.coverageFrom && "成交覆盖 "+v.coverageFrom+" 至 "+v.coverageTo,
      v.snapshotDate && (v.basis==="reverse_checked"?"后置快照反向核验 ":"前置空仓快照 ")+v.snapshotDate,
      full && "开仓 / 平仓均价 "+price(s.avgEntry)+" / "+price(s.avgExit),
      "已核实金额 "+s.knownClosings+"/"+s.closingCount+" 笔平仓"
    ].filter(Boolean).join(" · ");
    $("#chain-warning").hidden = !v.reasons.length;
    $("#chain-warning").textContent = v.reasons.map(code=>reasons[code]||code).join(" · ");
    $("#chain-count").textContent = s.eventCount+" 次操作 · 编号与图上对应";
    const closes = new Map(data.closings.map(x=>[x.eventKey,x]));
    const numbers = new Map(data.events.map((e,i)=>[e.key,i+1]));
    $("#chain-events").replaceChildren(...data.events.map((e,i)=>{
      const row=document.createElement("li");
      const c=closes.get(e.key);
      const detail = [quantity(e),
        e.executionQty!=null && "反手共 "+count(e.executionQty),
        e.qty!=null && e.kind==="open" && e.qty!==e.matchedQty && "已匹配 "+count(e.matchedQty),
        "权利金 "+price(e.price),"持仓 "+count(e.qtyAfter),"剩余均价 "+price(e.avgCostAfter)].filter(Boolean);
      const button=document.createElement("button");
      button.dataset.chainRow=i;
      button.innerHTML = '<b class="chain-num">#'+(i+1)+'</b><span><strong>'+esc(e.date+(e.time?" "+e.time:""))+'　'+esc(action(e))+'</strong><small>'+esc(detail.join(" · "))+'</small></span>'+
        (c?'<strong class="'+(c.netRealizedUSD>0?"positive":c.netRealizedUSD<0?"negative":"")+'">'+esc(cash(c.netRealizedUSD))+'</strong>':"");
      button.onclick=()=>jump(i);
      row.append(button);
      if (c) {
        const chips=[c.rating && "评级 "+c.rating,...(c.tags||[]).map(t=>t.name)].filter(Boolean);
        const info=document.createElement("details");
        const summary=document.createElement("summary");
        summary.textContent=[c.source==="broker"?"券商整笔已实现":c.lots.length+" 个配对批次",...chips].join(" · ");
        info.append(summary);
        for (const part of c.lots) {
          const p=document.createElement("p");
          const from=numbers.get(part.openEventKey);
          p.textContent=[!from?"无对应开仓明细":"开仓 #"+from,count(part.qty),"净费用 "+price(part.netFeesUSD),
            part.netRealizedUSD==null?"未分配批次盈亏":"贡献 "+cash(part.netRealizedUSD)].join(" · ");
          info.append(p);
        }
        row.append(info);
      }
      return row;
    }));
    $("#chain-timeline").hidden=$("#chain-top").hidden=false;
  }

  function jump(i,source="timeline") {
    state.index=i;
    const date=state.data.events[i].date;
    const page=state.ranges.findIndex(r=>date>=r.from && date<=r.to);
    if (page!==state.page) showPage(page);
    else selectDay(date);
    updateSelection();
    if (source === "timeline") $("#spy-chart").scrollIntoView({block:"nearest"});
  }
  function showPage(page) {
    state.page=page;
    const r=state.ranges[page];
    $("#chain-pages").hidden=state.ranges.length===1;
    $("#chain-prev").disabled=page===0;
    $("#chain-next").disabled=page===state.ranges.length-1;
    $("#chain-chunk").textContent=(page+1)+" / "+state.ranges.length+" · "+r.from+" 至 "+r.to+" · 其余区间按需加载";
    $("#chain-missing").hidden=true;
    segment(state.data.events[state.index].date);
  }
  $("#chain-prev").onclick=()=>showPage(state.page-1);
  $("#chain-next").onclick=()=>showPage(state.page+1);
  function updateSelection() {
    if (!state) return;
    for (const el of document.querySelectorAll("[data-chain-row],[data-chain-point]")) {
      el.setAttribute("aria-pressed",String(Number(el.dataset.chainRow??el.dataset.chainPoint)===state.index));
    }
  }
  function checkDates(candles) {
    if (!state) return;
    const {from,to}=state.ranges[state.page];
    const available=new Set(candles.map(c=>c.date));
    const missing=[...state.byDay.keys()].filter(d=>d>=from&&d<=to&&!available.has(d));
    $("#chain-missing").hidden=!missing.length;
    $("#chain-missing").textContent=missing.length?"以下成交日缺少日 K，已保留时间线 · "+missing.join("、"):"";
    if (missing.length) $("#spy-retry").hidden=false;
    updateSelection();
  }
  function reset(restore=false) {
    cancelRequest();
    dialog.close();
    if (!state) return;
    state=null;
    $("#chain-timeline").hidden=$("#chain-top").hidden=true;
    for (const id of ["events","metrics","evidence","warning","title","missing","count","chunk"]) {
      $("#chain-"+id).replaceChildren();
    }
    leave(restore);
    if (restore && focusReturn) {
      const {spyDay,side,position}=focusReturn.dataset;
      const target=focusReturn.isConnected ? focusReturn : [...document.querySelectorAll(".spy-marker")].find(el=>
        el.dataset.spyDay===spyDay && el.dataset.side===side && el.dataset.position===position);
      target?.focus({preventScroll:true});
    }
    focusReturn=null;
  }
  $("#chain-exit").onclick=async()=>{
    const original=state.original;
    cancelRequest();
    if (!original) return reset(true);
    const token=pending=new AbortController();
    try {
      await recheck(original);
      if (pending!==token) return;
      const fresh=await refresh(token.signal);
      if (pending!==token) return;
      if (!valid(state.data,state.fill,fresh,original)) return expire();
      reset(true);
    } catch(error) {
      if (pending!==token) return;
      if ([401,403,404,409,422].includes(error.status)) expire();
      else notice("暂时无法核对原交易，请重试退出。");
    }
  };

  function stair(candles,x,zero,left,right) {
    const s=state.data.summary;
    if (s.peakQty==null) return '<text class="chart-label" x="'+left+'" y="'+zero+'">持仓变化 · 缺少完整仓位依据</text>';
    const y=n=>zero+48-92*n/s.peakQty;
    let path="",connected=false;
    const events=state.data.events;
    let j=0;
    candles.forEach(({date},i)=>{
      if (date<s.startDate || date>s.endDate) return;
      // A missing execution day breaks the step. Never slide its vertical
      // transition onto an adjacent candle. The timeline retains every fill.
      while (j<events.length && events[j].date<date) {
        connected=false;
        j++;
      }
      const before=j ? events[j-1].qtyAfter : 0;
      path+=connected ? " H "+x(i) : " M "+x(i)+" "+y(before);
      while (j<events.length && events[j].date===date) {
        path+=" V "+y(events[j++].qtyAfter);
      }
      connected=true;
    });
    return '<text class="chart-label" x="'+left+'" y="'+(zero-60)+'">持仓变化 · 张</text>'+
      '<text class="chart-label" x="'+(left-8)+'" y="'+(y(s.peakQty)+4)+'" text-anchor="end">'+s.peakQty+'</text>'+
      '<line class="chart-zero" x1="'+left+'" x2="'+right+'" y1="'+y(0)+'" y2="'+y(0)+'"/>'+
      '<path class="chain-stair" d="'+path+'"/>';
  }
  return {choose,reset,jump,checkDates,stair,action,quantity,get active(){return state;},get range(){return state?.ranges[state.page];}};
}
