const {chromium} = require("playwright");
const assert = require("node:assert/strict");
const [base, scenario] = process.argv.slice(2);
const sessions = JSON.parse(process.env.TEST_SESSIONS);
const errors = [];
const sensitive = /71000\d{3}|61000[1-4]|scopeKeys|ibkr-flex\.json/;
const tab = key => '[data-import-pane="' + key + '"]';

async function openView(p, view) {
  const button = p.locator('[data-view="'+view+'"]:visible').first();
  if (!await button.isVisible() && await p.locator("#workspace-menu summary").isVisible()) {
    await p.click("#workspace-menu summary");
  }
  await button.click();
}

async function workbench(browser, name, width) {
  const ctx = await browser.newContext({viewport:{width,height:900}});
  await ctx.addCookies([{name:"huikan_session_"+new URL(base).port, value:sessions[name], url:base}]);
  ctx.on("page", page => {
    page.setDefaultTimeout(7500);
    page.on("pageerror", err => errors.push(err.message));
    page.on("request", req => {
      if (sensitive.test(req.url()) || !req.url().startsWith(base)) errors.push("unexpected URL");
      if (req.method()!=="GET" && req.url().includes("/api/") && !req.headers()["x-workspace"]) errors.push("missing workspace");
    });
    page.on("console", m => { if(sensitive.test(m.text())) errors.push("secret logged"); });
  });
  const p = await ctx.newPage();
  await p.goto(base + "/#import");
  if (name!=="admin") {
    await p.waitForSelector("html[data-demo=true] #switch-space");
    assert.equal(await p.locator("#flex-form").count(),0);
    await p.click("#switch-space");
    await p.waitForSelector("html[data-demo=false] #switch-space");
    await openView(p,"import");
    assert.equal(await p.locator("#flex-migrate,#trade-backfill-start,#nav-backfill-start").count(),0);
  }
  await p.waitForSelector("#flex-manage");
  return p;
}
async function state(p, phrase) {
  await p.waitForFunction(s => document.querySelector("#flex-state").textContent.includes(s), phrase);
}
async function manage(p, phrase) {
  await p.click(tab("connection"));
  await state(p, phrase);
  await p.waitForFunction(()=>!document.getElementById("flex-save").disabled);
}
async function feedback(p, phrase) {
  await p.waitForFunction(s => document.querySelector("#flex-feedback").textContent.includes(s), phrase);
}
async function save(p, data, phrase="已保存连接") {
  for(const [key,value] of Object.entries(data)) await p.fill("#flex-"+key,value);
  await p.click("#flex-save");
  await feedback(p,phrase);
  await p.waitForFunction(()=>!document.getElementById("flex-save").disabled);
  await clean(p);
}
async function clean(p) {
  const clear = await p.evaluate(() => ({
    values:[...document.querySelectorAll("[data-flex-field]")].map(i=>i.value).join(""),
    stored:JSON.stringify([localStorage,sessionStorage]),
    text:document.body.innerText,
    width:document.documentElement.scrollWidth - innerWidth
  }));
  assert.equal(clear.values,"");
  assert(!sensitive.test(clear.stored + clear.text));
  assert(clear.width<=1, "horizontal overflow: "+clear.width);
}
async function confirmClick(p, selector, yes=true) {
  p.once("dialog",d=>yes ? d.accept() : d.dismiss());
  await p.click(selector);
}
async function shot(p, label) {
  if (process.env.FLEX_SCREENSHOTS) await p.screenshot({path:process.env.FLEX_SCREENSHOTS+"/"+label+".png",fullPage:true});
}
async function summary(p, text) {
  await p.waitForFunction(s => {
    const value=document.querySelector("#ibkr-workbench-summary").textContent;
    return !value.includes("同步中") && value.includes(s);
  },text);
}
async function legacy(browser) {
  const p=await workbench(browser,"admin",1280);
  await p.click(tab("history"));
  await p.locator("#ibkr-run-list").getByText(/已完成 3\/3 个已配置项，另 1 项未配置/).first().waitFor();
  await p.locator("#ibkr-run-list").getByText(/范围待核实/).first().waitFor();
  await p.check("#ibkr-history-issues-only");
  await p.waitForFunction(()=>{
    const list=document.querySelector("#ibkr-run-list").textContent;
    return list.includes("范围待核实") && !list.includes("3/3");
  });
  await p.uncheck("#ibkr-history-issues-only");
  await p.click(tab("connection"));
  await state(p,"待迁移");
  if (scenario==="missing-key") {
    assert(await p.isDisabled("#flex-save"));
    assert(await p.isDisabled("#flex-migrate"));
    assert.match(await p.innerText("#flex-warning"),/密钥/);
    await p.click(tab("status"));
    await p.click("#ibkr-refresh-workbench");
    await summary(p,"已完成 1/1");
    return;
  }
  await shot(p,"legacy");
  let migrations=0;
  p.on("request",r=>{if(r.url().endsWith("/migrate"))migrations++;});
  await confirmClick(p,"#flex-migrate",false);
  assert.equal(migrations,0);
  await p.route("**/api/ibkr/flex-config/migrate", r=>r.fulfill({status:503,json:{error:"迁移失败，请重试"}}), {times:1});
  await confirmClick(p,"#flex-migrate");
  await feedback(p,"迁移失败");
  await state(p,"待迁移");
  const old=await p.context().newPage();
  await old.goto(base+"/#import");
  await manage(old,"待迁移");
  await old.fill("#flex-token","71000333");
  await old.fill("#flex-queryId","610001");
  await confirmClick(p,"#flex-migrate");
  await state(p,"已保存连接");
  assert.equal(await p.isVisible("#flex-legacy"),false);
  await confirmClick(old,"#flex-save");
  await feedback(old,"刷新状态");
  assert(await old.isDisabled("#flex-save"));
  await clean(old);
  await old.close();
  await clean(p);
  assert.equal(migrations,2);
}

async function afterRestart(browser) {
  const p=await workbench(browser,"admin",390);
  if (scenario==="disconnected") {
    await manage(p,"已断开");
    assert.equal(await p.isVisible("#flex-migrate"),false);
    await p.click(tab("history"));
    await p.locator("#ibkr-run-list").getByText(/已完成 1\/1/).first().waitFor();
    return;
  }
  await manage(p,"已保存连接");
  await p.click("#flex-back");
  await p.click("#ibkr-refresh-workbench");
  await summary(p,"已完成 1/1");
  await manage(p,"已保存连接");
  await p.locator('[data-flex-kind="trades"]').getByText("已验证").waitFor();
  await confirmClick(p,"#flex-delete",false);
  await state(p,"已保存连接");
  await confirmClick(p,"#flex-delete");
  await state(p,"已断开");
  await p.reload();
  await manage(p,"已断开");
  assert.equal(await p.isVisible("#flex-migrate"),false);
}

// Use deterministic snapshots to exercise intermediate states between scans.
// The surrounding test enables and disables the real plan through the server.
async function scheduleStates(p) {
  const path = "**/api/ibkr/schedule";
  const next = "2026-12-16T13:30:00Z";
  const reports = ["trades","nav","cash","positions"].map(kind => ({
    kind, configured:true, verified:true, included:true, accounts:[{account:"C"}],
    authorized:[{account:"C"}], target:"2026-12-15", through:"2026-12-15", status:"done"
  }));
  const plan = {revision:"old", enabled:true, reports, total:4, complete:3, nextAttemptAt:next};
  const last = reports[3];
  Object.assign(last,{through:"2026-12-14",status:"waiting",reason:"等待券商发布"});
  await p.route(path,r=>r.request().method()==="GET" ? r.fulfill({json:plan}) :
    r.fulfill({status:409,json:{error:"授权范围或连接已变化"}}));
  async function show(phrase){
    await p.click("#flex-schedule-reload");
    await p.waitForFunction(text => document.querySelector("#flex-schedule-state").textContent.includes(text),phrase);
    assert.match(await p.innerText("#flex-schedule-times"),/纽约时间/);
    await clean(p);
  }
  await show("等待券商发布");
  assert.match(await p.innerText("#flex-schedule-state"),/3\/4/);
  Object.assign(last,{through:last.target,status:"done",reason:"",gaps:["2026-12-10","2026-12-11"].map(date=>({
    date,accounts:last.accounts,reason:"等待券商发布",nextAttemptAt:next
  }))});
  Object.assign(plan,{complete:4,gapCount:2});
  await show("历史待补 2 项");
  assert.match(await p.innerText("#flex-schedule-state"),/4\/4/);
  await p.click(tab("status"));
  await p.click("#flex-schedule-progress summary");
  await p.locator("#flex-schedule-progress button").first().waitFor();
  assert.equal(await p.locator("#flex-schedule-progress button").count(),2);
  await clean(p);
  await p.click(tab("connection"));
  Object.assign(last,{status:"paused",reason:"连接凭据失效，请在管理连接中更新"});
  await show("连接凭据失效");
  await confirmClick(p,"#flex-schedule-toggle");
  await p.locator("#flex-schedule-feedback").getByText(/刷新计划/).waitFor();
  await p.unroute(path);
  const reload=p.waitForResponse(r=>r.url().endsWith("/api/ibkr/schedule"));
  await p.click("#flex-schedule-reload");
  await reload;
  await p.locator('#flex-schedule-toggle[aria-checked="true"]:enabled').waitFor();
}

async function fresh(browser) {
  for (const [name,width,token] of [["admin",1360,"71000111"],["one",390,"71000222"],["two",1280,"71000333"]]) {
    const p=await workbench(browser,name,width);
    await manage(p,"尚未配置");
    await save(p,{token,queryId:"610001"});
    await state(p,"1 项已配置");
    await shot(p,name+"-settings");
    await p.click("#flex-back");
    await p.click("#ibkr-refresh-workbench");
    await summary(p,"已完成 1/1 个已配置项，另 3 项未配置");
    assert.equal(await p.locator("#ibkr-workbench-results li").count(),name==="admin"?4:1);
    await manage(p,"已保存连接");
    await p.locator('[data-flex-kind="trades"]').getByText("已验证").waitFor();
    await save(p,{navQueryId:"610002",navCurrency:"USD"});
    await state(p,"2 项已配置");
    await p.click("#flex-back");
    if(name==="admin") await p.locator("#ibkr-workbench-results").getByText("按原目标补齐").click();
    else await p.click("#ibkr-refresh-workbench");
    await summary(p,"已完成 1/2 个已配置项，另 2 项未配置");
    if (name==="two") {
      await manage(p,"已保存连接");
      await save(p,{navQueryId:"610012"});
      await p.click("#flex-back");
    }
    await p.locator("#ibkr-workbench-results").getByText("重试此项").click();
    if (name==="two") {
      await summary(p,"已暂停");
      assert.match(await p.innerText("#ibkr-refresh-results"),/已暂停.*1\/2/);
      await p.locator("#ibkr-workbench-results").getByRole("button",{name:"开始新任务"}).click();
    }
    await summary(p,"已完成 2/2 个已配置项");
    await p.click(tab("history"));
    await p.locator("#ibkr-run-list").getByText(/已完成 2\/2/).first().waitFor();
    assert.match(await p.locator("#ibkr-run-list").textContent(),/已完成 1\/1/);
    const nav=await (await p.request.get(base+"/api/ibkr/nav")).json();
    assert.equal(nav.length,1);
    assert.equal(nav[0].nav,Number(token.slice(-3)));
    await manage(p,"2 项已配置");
    await p.waitForFunction(()=>!document.getElementById("flex-schedule-toggle").disabled &&
      document.getElementById("flex-schedule-state").textContent.includes("2 项"));
    assert.equal(await p.getAttribute("#flex-schedule-toggle","aria-checked"),"false");
    await confirmClick(p,"#flex-schedule-toggle");
    await p.locator('#flex-schedule-toggle[aria-checked="true"]').waitFor();
    await p.reload();
    await manage(p,"2 项已配置");
    await p.locator('#flex-schedule-toggle[aria-checked="true"]').waitFor();
    await clean(p);
    if (name!=="two") await scheduleStates(p);
    await confirmClick(p,"#flex-schedule-toggle");
    await p.locator('#flex-schedule-toggle[aria-checked="false"]:enabled').waitFor();
    await save(p,{positionsQueryId:"610004",cashFlowQueryId:"610003"});
    await state(p,"4 项已配置");
    await p.click(tab("history-sync"));
    await p.selectOption("#ibkr-sync-kind","positions");
    await p.fill("#ibkr-sync-from","2025-09-09");
    await p.fill("#ibkr-sync-to","2025-09-09");
    await p.click("#ibkr-sync-form button");
    await p.locator("#ibkr-feedback").getByText(/实际截至 2025-09-09/).waitFor();
    if(name==="admin"){
      for(const kind of ["trade","nav"]){
        await p.click("#"+kind+"-backfill-start");
        await p.waitForFunction(k=>/已处理|同步完成/.test(document.querySelector("#"+k+"-backfill-status").textContent),kind);
      }
    }
    const xml='<FlexQueryResponse><FlexStatements><FlexStatement accountId="C"><Trades><Trade currency="USD" levelOfDetail="EXECUTION" assetCategory="OPT" conid="4321" underlyingSymbol="AAPL" expiry="20251017" strike="100" multiplier="100" putCall="C" ibCommissionCurrency="USD" tradeID="123" dateTime="20250909;110000" buySell="BUY" openCloseIndicator="O" quantity="2" tradePrice="2" ibCommission="-2"/></Trades></FlexStatement></FlexStatements></FlexQueryResponse>';
    await p.setInputFiles("#ibkr-files",{name:"sample.xml",mimeType:"application/xml",buffer:Buffer.from(xml)});
    await p.waitForSelector("#ibkr-upload-confirm");
    if (name==="one") {
      let submissions=0;
      const upload="**/api/import/ibkr";
      await p.route(upload,r=>{
        submissions++;
        return r.fulfill({status:409,json:{error:"此项正在同步，请稍后重新提交"}});
      });
      await p.click("#ibkr-upload-confirm");
      await p.locator("#ibkr-upload-feedback").getByText(/稍后重新提交/).waitFor();
      await p.locator("#ibkr-upload-confirm:enabled").waitFor();
      assert.equal(submissions,1);
      assert.doesNotMatch(await p.innerText("#ibkr-upload-preview"),/导入结果/);
      await p.unroute(upload);
    }
    await p.click("#ibkr-upload-confirm");
    await p.locator("#ibkr-upload-preview").getByText(/导入结果/).waitFor();
    await p.click(tab("status"));
    await p.waitForSelector('#import-source-grid [data-source="nav"]');
    await shot(p,name+"-status");
    await clean(p);
    await manage(p,"4 项已配置");
    await entryPoints(p);
    await manage(p,"4 项已配置");
    await pageChecks(p,name);
    await p.context().close();
  }
}

async function entryPoints(p) {
  const open = view => openView(p,view);
  const focused = kind => p.waitForSelector('#import-source-grid [data-source="'+kind+'"].selected');
  await open("overview");
  await p.click("#ibkr-status-sync");
  await focused("nav");
  assert.match(await p.innerText("#import-coverage-hint"),/选择账户只筛选/);
  await open("trades");
  await p.click("#position-closed");
  await p.click("#open-ibkr-sync");
  await focused("trades");
  await p.click("#ibkr-import-back");
  await p.click("#position-open");
  await p.waitForFunction(()=>document.querySelector("#pos-account").value==="C");
  await p.click("#pos-sync");
  await focused("positions");
  assert.match(await p.inputValue("#import-account"),/"C"/);
  await open("risk");
  await p.waitForSelector("#risk-sync-gaps button");
  await p.locator("#risk-sync-gaps button").first().click();
  const params = new URLSearchParams(new URL(p.url()).hash.split("?")[1]);
  assert.equal(params.get("account"),"C");
  assert.equal(params.get("currency"),"USD");
  await focused(params.get("kind"));
  await p.waitForFunction(()=>document.querySelector("#import-account").value==='["C","USD"]');
}

async function pageChecks(p,name) {
  if(name==="admin") await p.setViewportSize({width:390,height:844});
  const other=await p.context().newPage();
  await other.goto(base+"/#import");
  await manage(other,"已保存连接");
  await other.fill("#flex-token","71000222");
  await save(p,{token:"71000444"});
  await p.waitForFunction(()=>[...document.querySelectorAll(".flex-report-state")].every(item=>item.textContent==="待验证"));
  await other.click("#flex-save");
  await feedback(other,"刷新状态");
  await clean(other);
  await other.click("#flex-reload");
  await other.waitForFunction(()=>!document.querySelector("#flex-save").disabled);
  await p.check('[data-flex-clear="positionsQueryId"]');
  await save(p,{});
  await state(p,"3 项已配置");
  await confirmClick(p,"#flex-delete");
  await state(p,"已断开");
  await save(p,{token:"71000444",queryId:"610001"});
  await confirmClick(other,"#flex-delete");
  await feedback(other,"刷新状态");
  await state(p,"1 项已配置");
  await other.close();
  await p.fill("#flex-token","71000444");
  if(name==="admin"){
    let attempts=0;
    p.on("request",r=>{if(r.method()==="PUT")attempts++;});
    await p.context().clearCookies();
    await p.click("#flex-save");
    await p.waitForURL(base+"/login");
    assert.equal(attempts,1);
  }else{
    await p.click("#switch-space");
    await p.waitForSelector("html[data-demo=true] #switch-space");
    assert.equal(await p.locator("#flex-form").count(),0);
  }
}

(async()=>{
  const browser=await chromium.launch({channel:"chrome"});
  try {
    if(scenario==="fresh") await fresh(browser);
    else if(scenario==="migrated" || scenario==="disconnected") await afterRestart(browser);
    else await legacy(browser);
    assert.deepEqual(errors,[]);
  }finally{await browser.close();}
})().catch(error=>{ console.error(error);process.exitCode=1; });
