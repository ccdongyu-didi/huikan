const openView = require("./navigation.cjs");
const {chromium}=require("playwright");
const assert=require("node:assert/strict");
(async()=>{
 const browser=await chromium.launch({channel:"chrome"});
 try{
 const mobile=process.argv[3]==="1",base=process.argv[2];
 const p=await browser.newPage({viewport:{width:mobile?390:1460,height:880}});
 p.setDefaultTimeout(4500);
 const errors=[];
 p.on("pageerror",e=>errors.push(e.message));
 p.on("dialog",dialog=>dialog.accept());
 await p.clock.setFixedTime(new Date("2026-12-21T08:00:00Z"));
 await p.goto(base+"#pmcc");
 await p.waitForSelector("#journal-view");
 assert.equal(await p.locator('[data-view="pmcc"], #pmcc-view, #pmcc-editor').count(),0);
 assert.equal(await p.locator("#page-title").textContent(),"复盘总览");
 await p.click("#ag-open");
 await p.waitForSelector("#ag-log article");
 const send=async text=>{
  await p.fill("#ag-input",text);
  await p.click("#ag-send");
  await p.waitForSelector("#ag-send:enabled",{state:"attached"});
  const status=await p.textContent("#ag-status");
  if(status)throw Error(status);
 };
 assert.equal((await (await p.request.get(base+"/api/health")).json()).status,"ok");
 if(!mobile){
  await send("记住我主要做超卖抄底");
  await send("查看近三个月交易表现");
  await send("我容易追涨");
  await p.getByText("忽略",{exact:true}).click();
  await p.click("#ag-memory");
  await p.waitForSelector("#ag-list article");
  assert.equal(await p.locator("#ag-list article").count(),1);
  await p.click("#ag-memory");
  await p.waitForSelector("#ag-log .ag-user");
  await send("打开复盘总览");
  await p.click("#ag-new");
  await p.waitForSelector("#ag-log article button");
  await openView(p, "trades");
  await p.selectOption("#ag-history","1");
  await p.waitForSelector("#ag-log .ag-user");
  assert.equal(await p.innerText("#page-title"),"交易记录");
  await send("查看近三个月交易表现");
 }else{
  await send("近三个月交易是否符合我的理念？");
  assert.match(await p.innerText("#ag-log"),/超卖抄底/);
  await p.click("#ag-log summary");
  await p.locator("#ag-log details button").first().click();
  await p.waitForSelector(".ag-selected");
  assert.equal(await p.locator(".ag-selected").count(),1);
  await p.click("#ag-open");
  await send("这笔呢");
  assert.match(await p.innerText("#ag-log"),/已定位/);
 }
 const text=await p.innerText("#ag-log");
 assert.match(text,/1,287.00/);
 assert.match(text,/2026-09-21/);
 assert.match(await p.textContent("#visible-count"),/共 13 笔/);
 console.log(mobile?"mobile":"desktop",await p.textContent("#visible-count"),errors);
 if(!mobile){
  let resume,started;
  const barrier=new Promise(r=>resume=r), observed=new Promise(r=>started=r);
  await p.route("**/api/agent",async route=>{
    if(route.request().postDataJSON().op==="ask"){started();await barrier}
    await route.continue();
  });
  await p.fill("#ag-input","打开复盘总览");
  await p.click("#ag-send");
  await observed;
  await p.fill("#trade-search","SPY");
  resume();
  await p.waitForSelector("#ag-send:enabled",{state:"attached"});
  assert.match(await p.innerText("#ag-status"),/未执行/);
  assert.equal(await p.innerText("#page-title"),"交易记录");
 }
 await p.route("**/api/market/candles?*",route=>route.fulfill({json:{source:"fixture",candles:["2025-10-29","2025-10-30","2025-10-31","2026-10-30","2026-11-01"].map(date=>({date,open:500,close:501,high:504,low:495,volume:200}))}}));
 await send("打开复盘总览");
 await send("找到亏损最大的交易，并在K线图上展示买入和平仓点");
 const focus=await p.textContent("#ag-log article:last-child");
 console.log(focus);
 assert.match(focus,/2025-10-30 买入开仓/);
 assert.match(focus,/2025-10-31 卖出平仓/);
 assert.equal(await p.locator("#spy-chart .spy-marker").count(),2);
 if(mobile) await p.click("#ag-open");
 await send("把盈利最大的交易显示在K线上");
 const partial=await p.textContent("#ag-log article:last-child");
 console.log(partial);
 assert.match(partial,/2025-10-29 卖出开仓/);
 assert.match(partial,/2025-10-31 买入平仓/);
 assert.match(partial,/未展示：2025-10-28/);
 assert.equal(await p.locator("#spy-chart .spy-marker").count(),2);
 if(mobile) await p.click("#ag-open");
 await p.click("#ag-reset");
 assert.equal(await p.locator(".ag-trade.is-active").count(),0);
 if(!mobile){
   await send("记住K线图打开时默认使用逐日明细");
   await p.click("#ag-memory");
   await p.getByText(/工具偏好 · K 线 · 逐日明细/).first().waitFor();
   await p.click("#ag-new");
   await p.waitForSelector("#ag-log article button");
 }
 await send("找出今年盈利的Top3交易，并展示买卖点");
 assert.ok(await p.locator("#spy-chart .spy-marker text").count() > 0);
 assert.equal(await p.locator("#spy-scale").count(),0);
 assert.match(await p.textContent("#ag-log"),/长期偏好 · K 线 · 逐日明细/);
 if(mobile) await p.click("#ag-open");
 assert.equal(await p.locator("#ag-ranks,#spy-view .ag-trade,#spy-view #ag-reset").count(),0);
 const list=p.locator(".ag-trade-group").filter({hasText:"AAPL"}).first();
 const ranks=list.locator(".ag-trade");
 assert.equal(await ranks.count(),3);
 assert.match(await ranks.first().innerText(),/图表展示中/);
 assert.match(await p.innerText("#ag-log"),/2026-01-01 至 2026-12-21/);
 const cardClick=async (i,selector)=>{
   if (selector.startsWith(".")) await ranks.nth(i).locator(selector).click(); else await ranks.nth(i).getByRole("button",{name:selector,exact:true}).click();
   await p.waitForSelector("#ag-send:enabled",{state:"attached"});
   if(mobile) await p.click("#ag-open");
 };
 let asks=0;
 p.on("request",r=>{if(r.url().endsWith("/api/agent")&&r.postDataJSON().op==="ask")asks++});
 let releaseChain;
 for(let i=0;i<3;i++){
   await cardClick(i,".ag-chart");
   if(i===1 && releaseChain) {
     releaseChain();
     await p.evaluate(()=>new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve))));
     assert.equal(await p.isVisible("#chain-top"),false);
   }
   if(i===0){
     const before=await p.innerText("#spy-summary");
     await p.locator("#ag-input").press("ArrowLeft");
     assert.equal(await p.innerText("#spy-summary"),before);
     if(mobile) await p.click("#ag-close");
     let seen;
     const started=new Promise(resolve=>seen=resolve);
     const hold=new Promise(resolve=>releaseChain=resolve);
     await p.route("**/api/trade-chain?*",async route=>{
       const response=await route.fetch();
       seen();
       await hold;
       await route.fulfill({response});
     },{times:1});
     await p.click("#chain-expand");
     await started;
     if(mobile) await p.click("#ag-open");
   }
   assert.ok(await p.locator("#spy-chart .spy-marker text").count() > 0);
   assert.equal(await ranks.nth(i).locator(".ag-chart").getAttribute("aria-pressed"),"true");
   assert.match(await ranks.nth(i).innerText(),/2026-10-30 买入开仓、2026-11-01 卖出平仓/);
   assert.ok((await p.innerText("#spy-title")).includes(["AAPL","QQQ","SPY"][i]));
   assert.equal(await p.locator("#spy-chart .spy-marker").count(),2);
   if(i===1){
     if(mobile) await p.click("#ag-close");
     await p.click("#spy-prev-step");
     assert.match(await p.innerText("#spy-summary"),/2026-10-30.*已匹配/);
     assert.ok(await p.isDisabled("#spy-prev-step"));
     await p.locator("#spy-chart").press("ArrowRight");
     assert.match(await p.innerText("#spy-summary"),/2026-11-01.*卖出平仓/);
     assert.ok(await p.isDisabled("#spy-next-step"));
     assert.equal(await ranks.nth(i).locator(".ag-chart").getAttribute("aria-pressed"),"true");
     assert.equal(await p.isVisible("#chain-top"),false);
     await p.click("#chain-expand");
     await p.waitForSelector("#chain-top");
     assert.match(await p.innerText("#chain-title"),/QQQ/);
     assert.match(await p.innerText("#chain-metrics"),/原单笔平仓/);
     if(mobile) await p.click("#ag-open");
     assert.equal(await ranks.locator(".ag-chart[aria-pressed=true]").count(),0);
     if(mobile) await p.click("#ag-close");
     await p.click("#chain-exit");
     await p.waitForSelector("#chain-expand");
     if(mobile) await p.click("#ag-open");
     assert.equal(await ranks.nth(1).locator(".ag-chart").getAttribute("aria-pressed"),"true");
     assert.equal(await p.locator("#spy-chart .spy-marker").count(),2);
     if(mobile) await p.click("#ag-close");
     await p.click("#chain-expand");
     await p.waitForSelector("#chain-top");
     await p.route("**/api/agent",route=>{
       const input=route.request().postDataJSON();
       assert.equal(input.op,"card");
       assert.equal(input.position,2);
       return route.fulfill({status:422,json:{error:"交易已变更"}});
     },{times:1});
     await p.click("#chain-exit");
     await p.getByText(/交易已变化或不可用/).waitFor();
     assert.equal(await p.locator("#spy-chart .spy-marker,.chain-point").count(),0);
     if(mobile) await p.click("#ag-open");
   }
 }
 assert.equal(asks,0);
 console.log(await ranks.locator(".ag-head").allTextContents());
 await send("这次用全景打开第二笔");
 assert.ok(await p.locator("#spy-chart .spy-marker text").count() > 0);
 assert.match(await p.innerText("#spy-title"),/QQQ/);
 if(mobile) await p.click("#ag-open");
 await send("打开第三笔");
 assert.ok(await p.locator("#spy-chart .spy-marker text").count() > 0);
 assert.match(await p.innerText("#spy-title"),/SPY/);
 if(mobile) await p.click("#ag-open");
 await send("这些交易符合我的交易理念吗？");
 assert.match(await p.innerText("#visible-count"),/共 3 笔/);
 await send("记住默认按净盈亏降序");
 await send("查看交易记录");
 assert.equal(await p.getAttribute('#trade-head [aria-sort] button','data-sort'),'pnl');
 const history=await p.inputValue("#ag-history");
 const count=asks;
 await cardClick(1,"交易记录");
 assert.match(await p.innerText("#trade-rows .ag-selected"),/QQQ/);
 assert.match(await ranks.nth(1).innerText(),/记录已选中/);
 await p.reload();
 await p.click("#ag-open");
 await p.waitForSelector("#ag-log article button");
 const title=await p.innerText("#page-title");
 await p.selectOption("#ag-history",history);
 await ranks.first().waitFor();
 assert.equal(await p.innerText("#page-title"),title);
 assert.equal(await p.locator(".ag-trade.is-active").count(),0);
 await cardClick(0,"买卖点");
 assert.match(await p.innerText("#spy-title"),/AAPL/);
 assert.ok(await p.locator("#spy-chart .spy-marker text").count() > 0);
 assert.equal(asks,count);
 await send("打开复盘总览");
 const question="近半年盈利 Top10";
 await send(question);
 assert.equal(await p.innerText("#page-title"),"复盘总览");
 const recent=p.locator("#ag-log article:last-child .ag-trade");
 assert.equal(await recent.count(),10);
 const keys=async rows=>rows.evaluateAll(nodes=>nodes.map(n=>n.dataset.key||n.dataset.reviewRow));
 const ordered=await keys(recent);
 await recent.last().scrollIntoViewIfNeeded();
 assert.equal(await p.locator("#ag-log").evaluate(el=>el.scrollTop>0),true);
 await send("在交易记录中筛选"+question);
 assert.equal(await p.innerText("#page-title"),"交易记录");
 const table=p.locator("#trade-rows [data-review-row]");
 assert.deepEqual(await keys(table),ordered);
 await p.click("#ag-close");
 await p.click("#drawdown-clear-filter");
 assert.match(await p.innerText("#visible-count"),/共 15 笔/);
 const closing=p.locator('[data-review-row="close:short-close"]');
 const scrollLeft=()=>p.locator("#trade-scroll").evaluate(el=>el.scrollLeft);
 for(const cell of [closing.locator(".asset-name"),closing.locator("td.trade-number").nth(1)]){
   await cell.evaluate(el=>el.scrollIntoView({block:"center",inline:"center",behavior:"instant"}));
   const left=await scrollLeft();
   for(const expanded of ["true","false"]){
     await cell.click();
     assert.equal(await closing.locator(".trade-expand").getAttribute("aria-expanded"),expanded);
     assert.equal(await scrollLeft(),left);
   }
 }
 const expand=closing.locator(".trade-expand");
 await expand.focus();
 for(const key of ["Enter","Space"]){
   await expand.press(key);
   assert.ok(await expand.evaluate(el=>el===document.activeElement));
 }
 const rating=closing.locator("[data-rate]");
 const grade=mobile?"B":"A";
 const saved=p.waitForResponse(r=>r.request().method()==="PATCH");
 await rating.selectOption(grade);
 assert.equal((await saved).status(),204);
 await closing.locator("[data-rate]:enabled").waitFor();
 assert.equal(await rating.inputValue(),grade);
 assert.equal(await closing.locator(".trade-expand").getAttribute("aria-expanded"),"false");
 const lots=(await (await p.request.get(base+"/api/trades")).json()).filter(t=>t.ibkrCloseId==="short-close");
 assert.deepEqual(lots.map(t=>t.rating),[grade,grade]);
 const tagButton=closing.locator("[data-tags]");
 await tagButton.click();
 const editor=p.locator("#tag-dialog");
 assert.ok(await editor.evaluate(el=>el.scrollWidth<=el.clientWidth));
 if(mobile) {
   assert.equal(await editor.locator('[aria-pressed="true"]').count(),2);
   await editor.getByText("低位卖 CALL",{exact:true}).click();
   await editor.getByText("按计划减仓",{exact:true}).click();
 } else {
   await editor.getByText("低位卖 CALL",{exact:true}).click();
   await editor.getByLabel("新增值得重复标签").fill("按计划减仓");
 }
 await p.click("#tag-save");
 await editor.waitFor({state:"hidden"});
 assert.equal(await tagButton.locator(".tag-chip").count(),mobile?0:2);
 assert.equal(await rating.inputValue(),grade);
 assert.equal(await closing.locator(".trade-expand").getAttribute("aria-expanded"),"false");
 const taggedLots=(await (await p.request.get(base+"/api/trades")).json()).filter(t=>t.ibkrCloseId==="short-close");
 for(const lot of taggedLots) assert.deepEqual(lot.tags.map(t=>t.name),mobile?[]:["低位卖 CALL","按计划减仓"]);
 if(!mobile){
   await p.selectOption("#tag-filter","repeat:按计划减仓");
   assert.equal(await table.count(),1);
   await p.selectOption("#tag-filter","");
   await table.first().locator("[data-tags]").click();
   await editor.getByText("按计划减仓",{exact:true}).waitFor();
   await p.click("#tag-cancel");
 }
 await closing.locator(".trade-chart").click();
 await p.waitForSelector("#spy-chart .spy-marker",{state:"attached"});
 assert.equal(await p.locator("#spy-chart .spy-marker").count(),2);
 assert.match(await p.innerText("#spy-status"),/仅当前平仓/);
 await p.click("#spy-reset");
 await p.goBack();
 await closing.waitFor();
 await p.click("#ag-open");
 await send("打开复盘总览");
 await p.route("**/api/agent",async route=>{
   if (route.request().postDataJSON().op!=="ask") return route.fallback();
   const response=await route.fetch();
   const json=await response.json();
   // Simulate two stale amounts whose combined P&L did not change.
   json.Charts[1].PnL+=5;
   json.Charts[2].PnL-=5;
   await route.fulfill({response,json});
 },{times:1});
 await assert.rejects(send("在交易记录中筛选"+question),/未能保存对话.*交易结果已变化/);
 assert.equal(await p.innerText("#page-title"),"复盘总览");
 assert.match(await p.innerText("#ag-log article:last-child"),/页面操作未完成/);
 assert.equal(await recent.count(),0);
 await send("在交易记录中筛选全部历史 SPY SHORT PUT 盈利 Top10");
 assert.equal(await recent.count(),1);
 assert.match(await recent.first().innerText(),/卖出开仓 · PUT/);
 assert.match(await p.innerText("#drawdown-trade-range"),/Short · Put/);
 assert.deepEqual(await keys(table),["close:short-close"]);
 await send("全部历史 SPY Long Put 亏损 Top10");
 assert.match(await p.innerText("#ag-log article:last-child"),/没有匹配/);
 assert.equal(await recent.count(),0);
 const markdown=["## 复盘","**盈利** 与 `USD`","- 第一笔","- 第二笔","","|标的|净盈亏|","|---|---:|","|SPY|100|","","```js","x".repeat(150),"```","[说明](https://example.com)","<img src=x onerror=alert(1)>","![图](https://example.com/image)","[无效](javascript:alert(1))"].join("\n");
 await p.route("**/api/agent",route=>route.fulfill({json:{Text:markdown}}),{times:1});
 await send("**保留原文**");
 const checkMarkdown=async()=>{
   const body=p.locator("#ag-log article:last-child .ag-markdown");
   await body.locator("h2").waitFor();
   assert.equal(await body.locator("strong").innerText(),"盈利");
   assert.equal(await body.locator("li").count(),2);
   assert.equal(await body.locator("td").last().innerText(),"100");
   assert.equal(await body.locator("pre code").count(),1);
   assert.equal(await body.locator("img,script").count(),0);
   assert.equal(await body.locator("a").count(),1);
   assert.equal(await body.locator("a").getAttribute("rel"),"noopener noreferrer");
   assert.equal(await p.locator("#ag-log .ag-user").last().innerText(),"**保留原文**");
   assert(await p.locator("#ag-log").evaluate(el=>el.scrollWidth<=el.clientWidth+1));
 };
 await checkMarkdown();
 await p.click("#ag-memory");
 await p.click("#ag-memory");
 await checkMarkdown();
 assert.deepEqual(errors,[]);
 }finally{await browser.close()}
})().catch(e=>{console.error(e);process.exitCode=1});
