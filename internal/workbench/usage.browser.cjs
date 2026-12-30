const openView = require("./navigation.cjs");
const {chromium}=require("playwright");
const assert=require("node:assert/strict");

(async()=>{
  const base=process.argv[2];
  assert.match(base,/^http:\/\/127\.0\.0\.1:\d+$/);
  const browser=await chromium.launch({channel:"chrome"});
  try {
    const ctx=await browser.newContext({viewport:{width:1360,height:940}});
    const page=await ctx.newPage(), issues=[], uploads=[];
    page.setDefaultTimeout(7000);
    ctx.on("page",p=>p.on("pageerror",e=>issues.push(e.message)));
    page.on("pageerror",e=>issues.push(e.message));
    const headerChecks=[];
    function checkUpload(res,expectedStatus) {
      const req=res.request();
      if(res.status()!==expectedStatus)issues.push("upload status "+res.status()+", expected "+expectedStatus);
      headerChecks.push(req.allHeaders().then(headers=>{
        if(headers.cookie || headers.referer)issues.push("guest upload included cookie or referer");
      }));
    }
    page.on("response",res=>{
      if(!res.url().endsWith("/telemetry/guest"))return;
      checkUpload(res,204);
      uploads.push(res.request().postDataJSON());
    });
    const call=async(op,body)=>{
      const res=await ctx.request.post(base+"/api/auth/"+op,{headers:{origin:base},data:body});
      assert.equal(res.status(),204,op);
    };
    const admin={username:"dongyu",password:process.env.QA_INITIAL||"test-secret"};
    await call("login",admin);
    admin.password="qa-new-password";
    await call("change-password",{password:admin.password,confirm:admin.password});
    await call("login",admin);
    // A real session cookie must never accompany the guest event POST.
    await page.goto(base+"/guest#risk");
    await page.click("#risk-stress-panel > summary");
    await page.waitForSelector("#risk-grid [data-cell]");
    const stored=()=>page.evaluate(()=>JSON.parse(sessionStorage.getItem("huikan.guest.visit")));
    const first=await stored();
    assert.equal(first.seq,1);
    await page.reload();
    await page.click("#risk-stress-panel > summary");
    await page.waitForSelector("#risk-grid [data-cell]");
    assert.equal((await stored()).id,first.id);
    const [second]=await Promise.all([ctx.waitForEvent("page"),page.evaluate(()=>{window.open("/guest","_blank");})]);
    await second.bringToFront();
    await second.waitForFunction(()=>sessionStorage.getItem("huikan.guest.visit") && JSON.parse(sessionStorage.getItem("huikan.guest.visit")).seq>0);
    await second.waitForLoadState();
    await second.waitForFunction(old=>JSON.parse(sessionStorage.getItem("huikan.guest.visit")).id!==old,first.id);
    await second.close();
    await page.bringToFront();
    await page.click("#risk-size");
    await page.click('#risk-plan [data-act="plus"]');
    await page.click('[data-view="calendar"]:visible');
    await page.click("#calendar-prev");
    await openView(page, "trades");
    await page.click("#position-open");
    await page.click("#position-closed");
    const loginHit=page.waitForRequest(r=>r.url().endsWith("/telemetry/guest") && r.postDataJSON().events.some(e=>e.code==="login"));
    await page.route("**/login",route=>route.fulfill({status:200,body:"login"}));
    await page.click(".guest-login");
    await loginHit;
    await page.goto(base+"/admin");
    await page.waitForSelector("#u-table button");
    const batches=uploads.filter(b=>b.id===first.id);
    assert(batches.length);
    assert.equal(batches[0].events[0].code,"risk");
    assert(!JSON.stringify(batches).includes("SPY"));
    await page.selectOption("#u-feature","size");
    await page.waitForFunction(()=>document.querySelectorAll("#u-table button").length===1);
    await page.click("#u-table button");
    await page.waitForSelector("#u-events li");
    const detail=await page.innerText("#u-events");
    for(const label of ["进入风险工作台","打开模拟调仓","调整模拟持仓","进入复盘日历","点击登录工作台"]) assert(detail.includes(label),detail);
    assert(!detail.includes("进入复盘总览"),detail);
    assert(!detail.includes("序号有缺口"),detail);
    assert.equal(await page.locator("#u-events li").filter({hasText:"调整模拟持仓"}).count(),1);
    await page.click("#u-close");
    assert.equal(await page.inputValue("#u-feature"), "size");
    assert(await page.evaluate(()=>document.activeElement.matches("#u-table button")));
    await page.selectOption("#u-device","other");
    await page.waitForSelector("#u-table .u-empty");
    await page.click("#u-reset");
    await page.waitForSelector("#u-table button");
    for (const f of ["device","feature"]) assert.equal(await page.inputValue("#u-"+f),"");
    for(const width of [1360,390]){
      await page.setViewportSize({width,height:900});
      for(const d of [1,30,7]){
        const response=page.waitForResponse(r=>r.url().includes("visits?days="+d+"&"));
        await page.click('[data-days="'+d+'"]');
        assert.equal((await response).status(),200);
        await page.waitForFunction(n=>document.querySelectorAll("#u-trend rect").length===n,d);
        assert(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),"overflow at "+width);
      }
      await page.locator("#u-trend").press("Home");
      assert.equal(await page.getAttribute("#u-trend","aria-valuenow"),"1");
      await page.locator("#u-trend").press("ArrowRight");
      assert.equal(await page.getAttribute("#u-trend","aria-valuenow"),"2");
      await page.click('[data-insight="paths"]');
      assert.equal(await page.locator("#u-paths .u-bar").count(),6);
      assert.equal(await page.isVisible("#u-trend"),width>820);
      await page.click('[data-insight="features"]');
      assert(await page.isVisible("#u-features"));
      if(width<=820)await page.click('[data-insight="daily"]');
      await page.waitForSelector("#u-trend svg");
      if(process.env.QA_DIR)await page.screenshot({path:process.env.QA_DIR+"/admin"+width+".png",fullPage:true});
      await page.click("#u-table button");
      await page.waitForSelector("#u-events li");
      assert(await page.evaluate(()=>document.querySelector("dialog").scrollWidth<=innerWidth));
      if(process.env.QA_DIR)await page.screenshot({path:process.env.QA_DIR+"/detail"+width+".png"});
      await page.keyboard.press("Escape");
    }
    await page.click('[data-panel="invite-panel"]');
    await page.waitForSelector("#create");
    await page.click('[data-panel="accounts"]');
    await page.waitForSelector("#users");
    await page.click('[data-panel="usage"]');
    await page.waitForSelector("#u-trend svg");
    // The admin chart must preserve both year labels on narrow screens.
    let now = Date.UTC(2027,0,3);
    await page.route("**/api/admin/usage/visits?*",async route=>{
      const response=await route.fetch(),data=await response.json();
      data.daily.forEach((d,i)=>d.date=new Date(now-(data.daily.length-i-1)*86400000).toISOString().slice(0,10));
      await route.fulfill({response,json:data});
    });
    for(const n of [30,7]){
      await page.click('[data-days="'+n+'"]');
      await page.waitForFunction(n=>document.querySelectorAll("#u-trend rect").length===n &&
        document.querySelector("#u-trend").textContent.includes("2027年"),n);
      assert((await page.locator("#u-trend").textContent()).includes("2026年"));
    }
    now=Date.UTC(2027,3,2);
    await page.setViewportSize({width:320,height:680});
    await page.click('[data-days="30"]');
    await page.waitForFunction(()=>document.querySelector("#u-trend").textContent.includes("4月"));
    assert((await page.locator("#u-trend").textContent()).includes("2027年3月"));
    assert(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));
    // Exercise rollover without sending a forged clock to the server.
    await page.route("**/telemetry/guest",route=>route.fulfill({status:204}));
    await page.clock.setFixedTime(new Date("2026-12-31T23:59:55+08:00"));
    await page.goto(base+"/guest");
    await page.waitForSelector("#log-view #words[readonly]");
    const old=(await stored()).id;
    await page.clock.setFixedTime(new Date("2027-01-01T00:00:01+08:00"));
    await page.click('[data-view="calendar"]:visible');
    const today=(await stored()).id;
    assert.notEqual(today,old);
    await page.clock.setFixedTime(new Date("2027-01-01T00:30:01+08:00"));
    await openView(page, "trades");
    assert.notEqual((await stored()).id,today);
    // Keep the simulated outage separate from late 204 responses on the rollover page.
    const degraded=await ctx.newPage();
    await degraded.addInitScript(()=>Object.defineProperty(window,"sessionStorage",{get(){throw new Error("blocked");}}));
    await degraded.route("**/telemetry/guest",route=>route.fulfill({status:503}));
    const failedUpload=degraded.waitForResponse(r=>r.url().endsWith("/telemetry/guest"));
    await degraded.goto(base+"/guest");
    checkUpload(await failedUpload,503);
    await degraded.click('[data-view="calendar"]:visible');
    await degraded.waitForSelector("#calendar-grid .has-trades");
    await Promise.all(headerChecks);
    assert.deepEqual(issues,[]);
  } finally {await browser.close();}
})().catch(e=>{console.error(e);process.exitCode=1});
