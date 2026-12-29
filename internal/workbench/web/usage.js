(() => {
  const box = document.getElementById("usage");
  const $ = id => document.getElementById(id);
  const sources = {login:"登录页",register:"注册页",direct:"直接 / 其他"};
  const devices = {mobile:"移动端",desktop:"电脑",other:"其他"};
  const depths = {deep:"深度体验",browse:"一般浏览",quick:"快速离开"};
  const features = {overview:"复盘总览",trades:"交易记录",positions:"当前持仓",spy:"买卖点",chain:"交易链路",
    risk:"风险工作台",size:"模拟调仓",calendar:"盈亏日历",leaps:"交易信号"};
  const pages = ["overview","trades","spy","risk","calendar","leaps"];
  const labels = {...features,period:"切换收益周期",positions:"查看当前持仓",closed:"查看已平仓",filter:"筛选交易",month:"切换日历月份",day:"选择交易日",
    symbol:"切换买卖点标的",range:"调整买卖点范围",params:"调整风险参数",chain:"展开交易链路",size:"打开模拟调仓",
    adjust:"调整模拟持仓",closeSize:"退出模拟",reset:"恢复模拟持仓",scenario:"选择压力情景",signal:"调整信号条件",login:"点击登录工作台"};
  const cn = ms=>new Date(ms+28800000).toISOString().slice(0,19).replace("T"," ");
  const duration = ms=>`${Math.floor(ms/60000)} 分 ${String(Math.floor(ms/1000)%60).padStart(2,"0")} 秒`;
  const percent = (n,d)=>d ? (n*100/d).toFixed(1)+"%" : "—";
  const select = (id,title,options)=>`<select aria-label="${title}" id="u-${id}"><option value="">全部${title}</option>${
    Object.entries(options).map(([v,l])=>`<option value="${v}">${l}</option>`).join("")}</select>`;
  let days=7,offset=0,version=0,request=0,report;
  box.innerHTML=`
    <div class="row u-tools">
      <div><h2>游客体验</h2><span id="u-time"></span></div>
      <div class="u-controls"><div class="u-range">${[[1,"今天"],[7,"近 7 天"],[30,"近 30 天"]].map(([n,label])=>
        `<button data-days="${n}" aria-pressed="${n===days}">${label}</button>`).join("")}</div><button id="u-refresh" class="light">刷新</button></div>
    </div>
    <div class="u-filters">${select("source","来源",sources)}${select("device","设备",devices)}${select("depth","深度",depths)}${select("feature","功能",{...features,login:"点击登录"})}</div>
    <div id="u-status" role="status"></div>
    <div id="u-results" hidden>
      <div class="u-metrics" id="u-metrics"></div>
      <div class="u-block">
        <div class="row"><h3>最近访问</h3><span id="u-count"></span></div>
        <div id="u-table"></div>
        <div id="u-page" class="row"><button class="light" id="u-prev">上一页</button><span id="u-page-num"></span><button class="light" id="u-next">下一页</button></div>
      </div>
      <div class="u-panels">
        <div class="u-block"><h3>每日访问次数</h3><div id="u-trend"></div><small>按北京时间统计，空白表示未收到记录。今天的数据仍在更新。</small></div>
        <div class="u-block"><h3>功能覆盖</h3><div id="u-features"></div></div>
      </div>
      <div class="u-block"><h3>核心体验路径</h3><div class="u-panels" id="u-paths"></div>
        <small>按同次体验依次到达的步骤统计，占比以筛选后的全部访问为分母。</small></div>
      <details><summary>查看统计口径</summary>
        <p>每次体验单独计数，不代表独立人数。只统计上线后收到的匿名记录，保留 90 天。管理员打开游客模式也会计入。活跃时长仅估算页面可见且最近 60 秒有交互的时间。</p>
        <p>访问至少 3 个不同页面，或展开交易链路、选择压力情景、实际调整模拟持仓，即计为深度体验。只看一页、无主动操作且活跃不足 15 秒的访问暂列为快速离开。登录按钮点击仅表示意愿。</p>
        <p>闲置 30 分钟或跨北京时间零点会重新编号。设备根据屏幕和输入方式估计。拦截上报、断网或关闭页面可能造成缺失，最后操作时间不代表退出时间。</p>
      </details>
    </div>
    <dialog id="u-detail" aria-labelledby="u-visit-title">
      <div class="row"><h2 id="u-visit-title">访问时间线</h2><button class="light" id="u-close">关闭</button></div>
      <div id="u-events"></div>
    </dialog>`;
  const dialog=$("u-detail");
  $("u-close").onclick=()=>dialog.close();
  dialog.onclose=()=>request++;
  async function detail(key) {
    const token=++request;
    $("u-visit-title").textContent="访问 #"+key.slice(0,8).toUpperCase();
    const body=$("u-events");
    body.textContent="正在读取时间线…";
    dialog.showModal();
    try {
      const v=await authAPI("/api/admin/usage/visits/"+encodeURIComponent(key));
      if(token!==request)return;
      body.innerHTML=`<p>${cn(v.start).slice(0,10)} · 北京时间 · ${devices[v.device]} · ${sources[v.source]}</p>
        <div class="u-summary"><strong>${depths[v.depth]}</strong> · 活跃 ${duration(v.active)} · ${v.pages} 页 · ${v.actions} 次操作</div>
        ${v.gap?'<p class="u-warn">事件序号有缺口，部分记录可能未送达。</p>':""}
        <h3>操作时间线</h3>
        <ol>${v.events.map(e=>`<li><time>${cn(e.at).slice(11)}</time><span class="${pages.includes(e.code)?"is-page":""}">${pages.includes(e.code)?"进入":""}${labels[e.code]||"其他操作"}</span></li>`).join("")}</ol>
        <small>按操作顺序排列，最后一条为最近收到的操作。</small>`;
    } catch(e) {if(token===request)body.textContent=e.message;}
  }
  function trend() {
    const plot=$("u-trend"),w=plot.clientWidth;
    if(!report || !w || $("u-results").hidden)return;
    const points=report.daily,step=w/points.length,bar=Math.min(35,step*.62);
    const max=Math.max(1,...points.map(d=>d.count));
    const x=i=>step*(i+.5);
    const ticks=chartMonthTicks(points.map(d=>d.date));
    plot.innerHTML=`<svg viewBox="0 0 ${w} 178" role="img" aria-label="每日访问次数">
      ${points.map((d,i)=>{
        const h=110*d.count/max;
        return `<g><title>${d.date} · ${d.count||"暂无"} 次</title>
          <rect x="${x(i)-bar/2}" y="${134-h}" width="${bar}" height="${h}" rx="3" fill="#268161"/>
          ${d.count && (step>29 || d.count===max && i===points.findIndex(p=>p.count===max)) ? `<text x="${x(i)}" y="${127-h}" text-anchor="middle">${d.count}</text>`:""}
          ${i%Math.ceil(24/step)===0?`<text x="${x(i)}" y="150" text-anchor="middle">${d.date.slice(-2)}</text>`:""}</g>`;
      }).join("")}
      <line x1="0" x2="${w}" y1="135" y2="135" stroke="#d3dfd8"/>
      ${chartDateLabels(ticks,x,w,172)}</svg>`;
  }
  function bars(rows,total) {
    return rows.map(([title,n])=>`<div class="u-bar"><span>${title}</span><div><i style="width:${total ? 100*n/total : 0}%"></i></div><b>${n}</b><span>${percent(n,total)}</span></div>`).join("");
  }
  function render(r) {
    report=r;
    $("u-results").hidden=false;
    $("u-time").textContent="北京时间 · "+cn(Date.now()).slice(11)+" 更新";
    $("u-metrics").innerHTML=[["访问次数",r.total],["深度体验率",percent(r.deep,r.total)],["平均活跃时长",r.total?duration(r.active/r.total):"—"],["登录点击率",percent(r.login,r.total)]]
      .map(([name,value])=>`<div><span>${name}</span><strong>${value}</strong></div>`).join("");
    $("u-count").textContent=`共 ${r.total} 次 · 点击记录查看时间线`;
    $("u-table").innerHTML= !r.total ? '<p class="u-empty">这个范围内还没有收到游客访问记录。</p>' :
      `<div class="u-visit u-head"><span>访问编号 / 来源</span><span>进入 / 最近操作</span><span>活跃时长</span><span>浏览 / 操作</span><span>体验深度</span><span>最近使用</span></div>`+
      (r.visits||[]).map(v=>`<button class="u-visit" data-key="${v.key}">
        <span><b>#${v.key.slice(0,8).toUpperCase()}</b><small>${sources[v.source]} · ${devices[v.device]}</small></span>
        <span>${cn(v.start).slice(5)}<small>最近 ${cn(v.last).slice(11)}</small></span>
        <span>${duration(v.active)}</span><span>${v.pages} 页 / ${v.actions} 次</span>
        <span><em class="${v.depth}">${depths[v.depth]}</em>${v.gap?" · 缺失":""}</span>
        <span>${labels[v.latest]||"其他操作"} ›</span></button>`).join("");
    $("u-page").hidden=r.total<=20;
    $("u-prev").disabled=offset===0;
    $("u-next").disabled=offset+20>=r.total;
    $("u-page-num").textContent=`第 ${1+offset/20} / ${Math.ceil(r.total/20)} 页`;
    $("u-features").innerHTML=bars(Object.entries(features).map(([k,name])=>[name,r.features[k]||0]).sort((a,b)=>b[1]-a[1]),r.total);
    $("u-paths").innerHTML=[["交易复盘",r.review,["交易记录","买卖点","展开链路"]],["风险管理",r.risk,["风险工作台","打开模拟","调整持仓"]]].map(([name,counts,steps])=>
      `<div><h4>${name}</h4>${bars(steps.map((title,i)=>[title,counts[i]]),r.total)}</div>`).join("");
    trend();
  }
  async function load(start=0) {
    const token=++version;
    const q=new URLSearchParams({days,offset:start});
    for(const f of ["source","device","feature","depth"]) if($("u-"+f).value)q.set(f,$("u-"+f).value);
    $("u-status").textContent="读取中…";
    try {
      const data=await authAPI("/api/admin/usage/visits?"+q);
      if(token!==version)return;
      if(start && start>=data.total)return load();
      offset=start;
      $("u-status").textContent="";
      render(data);
    } catch(e) {
      if(token!==version)return;
      $("u-results").hidden=true;
      $("u-status").textContent=e.message;
    }
  }
  box.addEventListener("click",e=>{
    const button=e.target.closest("button");
    if(!button)return;
    if(button.dataset.key)detail(button.dataset.key);
    if(button.dataset.days){
      days=Number(button.dataset.days);
      box.querySelectorAll("[data-days]").forEach(b=>b.setAttribute("aria-pressed",b===button));
      load();
    }
  });
  $("u-prev").onclick=()=>load(offset-20);
  $("u-next").onclick=()=>load(offset+20);
  $("u-refresh").onclick=()=>load();
  box.onchange=()=>load();
  new ResizeObserver(trend).observe($("u-trend"));
  load();
})();
