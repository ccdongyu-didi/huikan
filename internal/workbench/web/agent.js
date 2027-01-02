window.mountWorkbenchAgent = function(request, context, apply) {
  const $ = id => document.getElementById("ag-" + id);
  const log = $("log"), panel = $("panel"), input = $("input"), list = $("list");
  const guest = document.documentElement.dataset.guest === "true";
  const demo = document.documentElement.dataset.demo === "true";
  const memoryLabel = guest ? "临时记忆" : "记忆";
  // A fresh page obtains its own capability only when the panel is opened.
  // Keep it out of storage, URLs, analytics and any context sent to the model.
  let guestToken = "", queue = Promise.resolve();
  function post(op, data, token, keepalive=false) {
    const headers = token ? {"X-Guest-Agent":token} : {};
    return request("/api/agent", {method:"POST",headers,keepalive,body:JSON.stringify({op,...data})});
  }
  function api(op, data={}) {
    if (!guest) return post(op,data);
    const next = queue.then(async () => {
      if (!guestToken) guestToken = (await post("start")).token;
      return post(op,data,guestToken);
    });
    queue = next.catch(()=>{});
    return next;
  }
  if (guest) {
    addEventListener("pagehide", () => {
      if (guestToken) post("end",{},guestToken,true).catch(()=>{});
    });
    addEventListener("pageshow", event => { if (event.persisted) location.reload(); });
  }
  let thread = 0, busy = false, consent = false, version = 0, pending = 0;
  let returnRow;
  const status = text => { $("status").textContent = text; };
  const report = error => status(error.message);
  function element(parent,tag,text) {
    const el = document.createElement(tag);
    if (text != null) el.textContent = text;
    parent.append(el);
    return el;
  }
  function button(parent,text,run) {
    const b = element(parent,"button",text);
    b.type = "button";
    b.onclick = async () => {
      if (busy) return;
      b.disabled = true;
      try { await run(); } catch(e) { report(e); } finally { b.disabled = false; }
    };
    return b;
  }
  // Render only assistant text. Cards and actions remain separate DOM nodes.
  const md = window.markdownit?.({html:false, breaks:true, linkify:false});
  if (md) {
    md.validateLink = href => /^https?:\/\//i.test(href);
    md.renderer.rules.image = (tokens,i) => md.utils.escapeHtml(tokens[i].content);
    md.renderer.rules.table_open = () => '<div class="ag-table"><table>';
    md.renderer.rules.table_close = () => '</table></div>';
  }
  function message(text,user=false) {
    const card = element(log,"article");
    if (user) card.className = "ag-user";
    if (user || !md) {
      card.textContent = text;
    } else {
      const body = element(card,"div");
      body.className = "ag-markdown";
      body.innerHTML = md.render(text || "");
      for (const link of body.querySelectorAll("a")) {
        link.target = "_blank";
        link.rel = "noopener noreferrer";
      }
    }
    log.scrollTop = log.scrollHeight;
    return card;
  }
  function refresh() {
    if (panel.hidden) return;
    const {page,account,selected} = context();
    for (const row of log.querySelectorAll(".ag-trade")) {
      const active = row.dataset.key===selected;
      row.classList.toggle("is-active",active);
      row.querySelector(".ag-state").textContent = active ? (page.view==="spy" ? "图表展示中" : "记录已选中") : "";
      row.querySelector(".ag-chart").setAttribute("aria-pressed",String(active && page.view==="spy"));
    }
    $("context").textContent = [guest ? "游客 · 模拟数据" : demo ? "示例空间" : "",page.title,account,page.selected && "已选交易",page.from && page.from+" 至 "+page.to].filter(Boolean).join(" · ");
  }
  new MutationObserver(refresh).observe(document.getElementById("page-title"),{childList:true});
  new MutationObserver(refresh).observe(document.getElementById("trade-rows"),{childList:true});
  new MutationObserver(refresh).observe($("reset"),{attributes:true,attributeFilter:["hidden"]});
  document.addEventListener("change",refresh);
  function close() {
    version++;
    panel.hidden = true;
    $("open").hidden = false;
    $("open").setAttribute("aria-expanded","false");
    document.body.classList.remove("ag-visible");
  }
  async function showTrade(turn,position,target,row) {
    const token = ++pending, snapshot=JSON.stringify(context());
    lock(true);
    status("");
    const note = row.querySelector(".ag-note");
    for (const previous of log.querySelectorAll(".ag-note:not(:empty)")) previous.textContent="";
    note.textContent = "正在核对交易…";
    try {
      const reply = await api("card",{thread,id:turn,position,target});
      if (token!==pending || panel.hidden || snapshot!==JSON.stringify(context()) || !row.isConnected) {
        note.textContent = "页面已变化，请重新选择。";
        return;
      }
      const origin={thread,id:turn,position,target};
      const receipt = await apply({...reply,recheck:()=>api("card",origin)});
      note.textContent = receipt;
      refresh();
      if (innerWidth<1300 && context().selected===row.dataset.key) {returnRow=row;close();}
    } catch(e) {
      note.textContent = e.message;
    } finally {lock(false);}
  }
  const usd = new Intl.NumberFormat("en-US",{style:"currency",currency:"USD",signDisplay:"exceptZero"});
  function tradeCards(parent,turn,items) {
    if (!items?.length) return;
    const group = element(parent,"div");
    group.className = "ag-trade-group";
    items.forEach((item,i)=>{
      const row = element(group,"div");
      row.className = "ag-trade";
      row.dataset.key = item.Key;
      const main = button(row,"",()=>showTrade(turn,i+1,"chart",row));
      main.className = "ag-chart";
      main.title = "查看 "+item.Asset+" 买卖点";
      const head = element(main,"span");
      head.className = "ag-head";
      element(head,"b",(i+1)+". "+item.Asset);
      element(head,"b",item.Unknown?"盈亏未知":usd.format(item.PnL)).className = item.Unknown ? "" : item.PnL<0 ? "ag-loss" : "ag-profit";
      const dates = item.OpenDates?.join("、") || "开仓日未知";
      element(main,"span",dates+" → "+item.Date).className = "ag-dates";
      element(main,"span",(item.Partial?"分组 · 仅范围内 · ":item.Key.startsWith("group:")?"分组 · ":"")+(item.Mixed ? "多合约" : [item.Side==="short"?"卖出开仓":"买入开仓",item.OptionType.toUpperCase(),item.Strike,"到期 "+item.Expiration].join(" · "))).className = "ag-contract";
      const foot = element(row,"div");
      foot.className = "ag-actions";
      button(foot,"买卖点",()=>showTrade(turn,i+1,"chart",row));
      button(foot,"交易记录",()=>showTrade(turn,i+1,"locate",row));
      element(foot,"span").className = "ag-state";
      element(row,"div").className = "ag-note";
    });
  }
  function historyOptions(threads) {
    $("history").replaceChildren(new Option(guest ? "新对话 · 本页历史" : "新对话 · 查看历史","0"));
    for (const item of threads) $("history").add(new Option(item.Body,String(item.ID)));
    $("history").value = String(thread);
  }
  async function load(id, memories=false) {
    const token = ++version;
    const data = await api("state",{thread:id});
    if (token !== version) return;
    thread = id;
    status("");
    historyOptions(data.threads);
    list.hidden = !memories;
    $("form").hidden = log.hidden = memories;
    $("memory").textContent = memories ? "返回对话" : memoryLabel;
    if (memories) {
      list.replaceChildren();
      if (guest) element(list,"p","记忆仅供本页使用，刷新或闲置 30 分钟后失效。请勿填写真实账户或个人信息。");
      button(list,"＋ 新增记忆",()=>edit(element(list,"article"),{}));
      element(list,"p","可记住「K 线默认使用逐日明细」「默认查询今年交易」「默认按净盈亏降序」。同类偏好以最近更新为准。");
      for (const item of data.memories) {
        const card = element(list,"article",item.Usage+"\n"+item.Kind+" · "+item.Body+"\n");
        button(card,"编辑",()=>edit(card,item));
        button(card,"删除",async()=>{
          if (!confirm("删除这条"+memoryLabel+"？历史对话将保留。")) return;
          await api("delete",{id:item.ID});
          await load(thread,true);
        });
      }
      return;
    }
    log.replaceChildren();
    for (const t of data.turns) {message(t.Question,true);tradeCards(message(t.Answer),t.ID,t.Charts);}
    log.scrollTop=log.scrollHeight;
    if (!data.turns.length) {
      const card = message(guest
        ? "可以查模拟交易、看买卖点，也可以在你确认后用 DeepSeek 分析。对话和记忆仅在本页有效，刷新或闲置 30 分钟后失效。"
        : "我可以帮你查交易、打开页面，或记住你的交易理念。");
      const prompts = demo
        ? ["亏损前三笔","分析亏损前三笔的共同点","当前持仓","风险概览","工作台有哪些功能？"]
        : ["工作台有哪些功能？","查看近三个月交易表现","近三个月交易是否符合我的理念？","打开复盘总览","如何按天查看盈亏？"];
      for (const text of prompts) {
        button(card,text,()=>send(text));
      }
    }
    refresh();
  }
  function edit(card,item) {
    card.replaceChildren();
    const kind = element(card,"select");
    for (const name of ["理念","规则","经验","偏好"]) kind.add(new Option(name,name));
    kind.value = item.Kind || "理念";
    const body = element(card,"textarea");
    body.value = item.Body || "";
    body.maxLength = 1000;
    body.focus();
    button(card,"保存",async()=>{
      await api("save",{id:item.ID,kind:kind.value,body:body.value});
      await load(thread,true);
    });
    button(card,"取消",()=>load(thread,true));
  }
  function lock(value) {
    busy = value;
    for (const id of ["send","history","memory","new"]) $(id).disabled = value;
  }
  async function send(q) {
    q = q.trim();
    if (!q || busy) return;
    const snapshot = context(), token = ++pending;
    lock(true);
    input.value = "";
    message(q,true);
    status("正在处理…");
    try {
      const remember = q.match(/^(?:请|帮我|请帮我)?记住[：:，,\s]*(.+)$/s);
      let answer, reply, cardOrigin;
      if (remember && !/[？?]/.test(q)) {
        const body = remember[1].trim();
        const kind = /规则|必须|禁止|不得|VIX/i.test(body) ? "规则" : /偏好|喜欢|默认/.test(body) ? "偏好" : /经验|教训/.test(body) ? "经验" : "理念";
        await api("save",{kind,body});
        answer = (guest ? "本页已记住 · " : "已记住 · ")+kind+"\n"+body;
      } else if (/按天.*盈亏|每日.*盈亏/.test(q)) {
        answer = "打开顶部「日历」，点「显示盈亏」可按平仓日查看已实现净盈亏。";
      } else {
        const ask = () => api("ask",{...snapshot,thread,question:q,consent});
        try {reply = await ask();}
        catch(e) {
          if (e.message !== "需要授权") throw e;
          const scope = guest ? "游客模式仅查询模拟交易。请勿输入个人信息。" : demo ? "当前为示例空间，仅查询模拟交易。" : "仅查询当前工作空间。";
          if (!confirm(scope+"\n需要模型时，会向 DeepSeek 发送问题、当前对话最近三轮问答、页面筛选和相关记忆。还可能发送交易摘要（标的、日期、合约、数量、盈亏和临时引用）。请求使用站点额度，可能产生费用。\n允许本页使用 DeepSeek，直到刷新吗？")) throw Error("未发送。仍可使用本地快捷操作。");
          consent = true;
          reply = await ask();
        }
        answer = reply.Text;
        if (reply.Action && reply.Action !== "suggest") {
          try {
            if (panel.hidden || token !== pending || JSON.stringify(snapshot)!==JSON.stringify(context())) throw Error("页面或筛选已变化，未执行，请重试。");
            const receipt = await apply({...reply,recheck:()=>cardOrigin && api("card",cardOrigin)});
            answer = [receipt,reply.Action==="selected" ? reply.Samples[0] : "",answer].filter(Boolean).join("\n");
          } catch (error) {
            if (!reply.Charts?.length) throw error;
            answer = [answer,"页面操作未完成 · "+error.message].filter(Boolean).join("\n");
          }
          refresh();
        }
      }
      if (reply?.Trace) answer+="\n\n"+reply.Trace;
      const card = message(answer);
      if (reply?.Suggestion) {
        const suggestion = reply.Suggestion;
        const controls = element(card,"div",suggestion+"\n");
        button(controls,"确认记住",async()=>{
          await api("save",{kind:"经验",body:suggestion});
          controls.textContent = (guest ? "本页已记住 · " : "已记住 · ")+suggestion;
        });
        button(controls,"忽略",()=>controls.remove());
      }
      if (!reply?.Charts?.length && reply?.Samples?.length && reply.Action !== "selected") {
        const details = element(card,"details");
        element(details,"summary","查看交易证据 · "+reply.Samples.length+" 笔");
        reply.Samples.forEach((label,i)=>button(details,label,async()=>{
          if (busy) return;
          lock(true);
          try {
            await apply({...reply,Action:"locate",sampleKey:reply.Keys[i]});
            refresh();
            if (innerWidth<1300) close();
          } catch(e) { report(e); }
          finally { lock(false); }
        }));
      }
      log.scrollTop = log.scrollHeight;
      status("");
      try {
        const saved = await api("append",{thread,question:q,answer,scope:reply?.Scope,charts:reply?.Charts,proof:reply?.Proof});
        thread = saved.Thread ?? saved;
        if (reply?.Charts?.length) {
          cardOrigin={thread,id:saved.ID,position:1,target:"chart"};
          tradeCards(card,saved.ID,reply.Charts);
          refresh();
          log.scrollTop += card.getBoundingClientRect().top-log.getBoundingClientRect().top;
          if (reply.Action==="chart" && innerWidth<1300 && context().selected===reply.Keys[0]) {
            returnRow=card.querySelector(".ag-trade");
            close();
          }
        }
        historyOptions((await api("state",{thread:0})).threads);
      } catch(e) { status("未能保存对话。"+e.message); }
    } catch(e) {
      report(e);
      if (!input.value) input.value = q;
    } finally {lock(false);}
  }
  $("open").onclick = ()=>{
    panel.hidden=false;
    $("open").hidden=true;
    $("open").setAttribute("aria-expanded","true");
    document.body.classList.add("ag-visible");
    refresh();
    if (!log.childElementCount && !busy) load(thread).catch(report);
    if (returnRow?.isConnected) {
      returnRow.scrollIntoView({block:"nearest"});
      returnRow.querySelector(".ag-chart").focus({preventScroll:true});
      returnRow=undefined;
    } else if (innerWidth>=760) input.focus();
  };
  $("close").onclick = ()=>{pending++;close();};
  $("history").onchange = e=>load(Number(e.target.value)).catch(report);
  $("new").onclick = ()=>{input.value="";load(0).catch(report);};
  $("memory").onclick = ()=>load(thread,list.hidden).catch(report);
  $("form").onsubmit = event=>{event.preventDefault();send(input.value);};
  input.onkeydown = event=>{
    if (event.key==="Enter" && !event.shiftKey && !event.isComposing) {
      event.preventDefault();
      send(input.value);
    }
  };
  return {refresh};
};
