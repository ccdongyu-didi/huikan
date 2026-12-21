window.mountWorkbenchAgent = function(request, context, apply, locate) {
  const $ = id => document.getElementById("ag-" + id);
  const log = $("log"), panel = $("panel"), input = $("input"), list = $("list");
  const api = (op, data = {}) => request("/api/agent", {method:"POST",body:JSON.stringify({op,...data})});
  let thread = 0, busy = false, consent = false, version = 0, pending = 0;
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
  function message(text,user=false) {
    const card = element(log,"article",text);
    if (user) card.className = "ag-user";
    log.scrollTop = log.scrollHeight;
    return card;
  }
  function refresh() {
    if (panel.hidden) return;
    const {page,account} = context();
    $("context").textContent = [page.title,account,page.selected && "已选交易",page.from && page.from+" 至 "+page.to].filter(Boolean).join(" · ");
  }
  new MutationObserver(refresh).observe(document.getElementById("page-title"),{childList:true});
  document.addEventListener("change",refresh);
  function close() {
    version++;
    panel.hidden = true;
    $("open").hidden = false;
    $("open").setAttribute("aria-expanded","false");
    document.body.classList.remove("ag-visible");
  }
  function historyOptions(threads) {
    $("history").replaceChildren(new Option("新对话 · 查看历史","0"));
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
    $("memory").textContent = memories ? "返回对话" : "记忆";
    if (memories) {
      list.replaceChildren();
      button(list,"＋ 新增记忆",()=>edit(element(list,"article"),{}));
      element(list,"p","可记住「K 线默认使用逐日明细」「默认查询今年交易」「默认按净盈亏降序」。同类偏好以最近更新为准。");
      for (const item of data.memories) {
        const card = element(list,"article",item.Usage+"\n"+item.Kind+" · "+item.Body+"\n");
        button(card,"编辑",()=>edit(card,item));
        button(card,"删除",async()=>{
          if (!confirm("删除这条长期记忆？历史对话将保留。")) return;
          await api("delete",{id:item.ID});
          await load(thread,true);
        });
      }
      return;
    }
    log.replaceChildren();
    for (const t of data.turns) {message(t.Question,true);message(t.Answer);}
    if (!data.turns.length) {
      const card = message("我可以帮你查交易、打开页面，或记住你的交易理念。\n");
      for (const text of ["工作台有哪些功能？","查看近三个月交易表现","近三个月交易是否符合我的理念？","打开复盘总览","如何按天查看盈亏？"]) {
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
      let answer, reply;
      if (remember && !/[？?]/.test(q)) {
        const body = remember[1].trim();
        const kind = /规则|必须|禁止|不得|VIX/i.test(body) ? "规则" : /偏好|喜欢|默认/.test(body) ? "偏好" : /经验|教训/.test(body) ? "经验" : "理念";
        await api("save",{kind,body});
        answer = "已记住 · "+kind+"\n"+body;
      } else if (/按天.*盈亏|每日.*盈亏/.test(q)) {
        answer = "打开「盈亏日历」可按天查看已平仓盈亏。";
      } else {
        const ask = () => api("ask",{...snapshot,thread,question:q,consent});
        try {reply = await ask();}
        catch(e) {
          if (e.message !== "需要授权") throw e;
          if (!confirm("本页后续需要模型的问题将发送至 DeepSeek，包括问题、最近三轮对话、页面筛选和相关记忆，可能产生费用。连续调用还可能发送交易摘要（标的、日期、合约、数量、盈亏、临时引用），不发送本地交易 ID。允许至页面刷新吗？")) throw Error("未发送。仍可使用本地快捷操作。");
          consent = true;
          reply = await ask();
        }
        answer = reply.Text;
        if (reply.Action && reply.Action !== "suggest") {
          if (panel.hidden || token !== pending || JSON.stringify(snapshot)!==JSON.stringify(context())) throw Error("页面或筛选已变化，未执行，请重试。");
          const receipt = await apply(reply);
          answer = [receipt,reply.Action==="selected" ? reply.Samples[0] : "",answer].filter(Boolean).join("\n");
          refresh();
        }
      }
      if (reply?.Trace) answer+="\n\n"+reply.Trace;
      const card = message(answer);
      if (reply?.Action==="chart" && innerWidth<1300 && document.getElementById("ag-focus").hidden===false) close();
      if (reply?.Suggestion) {
        const suggestion = reply.Suggestion;
        const controls = element(card,"div",suggestion+"\n");
        button(controls,"确认记住",async()=>{
          await api("save",{kind:"经验",body:suggestion});
          controls.textContent = "已记住 · "+suggestion;
        });
        button(controls,"忽略",()=>controls.remove());
      }
      if (reply?.Samples?.length && reply.Action !== "selected") {
        const details = element(card,"details");
        element(details,"summary","查看交易证据 · "+reply.Samples.length+" 笔");
        reply.Samples.forEach((label,i)=>button(details,label,()=>{
          locate(reply.Keys[i]);
          refresh();
          if (innerWidth<1300) close();
        }));
      }
      log.scrollTop = log.scrollHeight;
      status("");
      try {
        thread = await api("append",{thread,question:q,answer,scope:reply?.Scope});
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
    input.focus();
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
