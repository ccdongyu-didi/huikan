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
    await page.waitForSelector("#risk-grid [data-cell]");
    const stored=()=>page.evaluate(()=>JSON.parse(sessionStorage.getItem("huikan.guest.visit")));
    const browserID=p=>p.evaluate(()=>JSON.parse(localStorage.getItem("huikan.guest.visitor"))?.id);
    const waitUpload=p=>p.waitForResponse(r=>r.url().endsWith("/telemetry/guest"));
    const visitor=await browserID(page);
    assert.match(visitor,/^[0-9a-f]{32}$/);
    const first=await stored();
    assert(!JSON.stringify(first).includes(visitor));
    assert((await page.textContent("body")).includes("同一浏览器的回访"));
    assert.equal(first.seq,1);
    await page.reload();
    await page.waitForSelector("#risk-grid [data-cell]");
    assert.equal((await stored()).id,first.id);
    assert.equal(await browserID(page),visitor);
    const nextUpload=ctx.waitForEvent("response",r=>r.url().endsWith("/telemetry/guest")&&r.request().postDataJSON().id!==first.id);
    const [second]=await Promise.all([ctx.waitForEvent("page"),page.evaluate(()=>{window.open("/guest","_blank");})]);
    await second.bringToFront();
    await second.waitForFunction(()=>sessionStorage.getItem("huikan.guest.visit") && JSON.parse(sessionStorage.getItem("huikan.guest.visit")).seq>0);
    await second.waitForLoadState();
    await second.waitForFunction(old=>JSON.parse(sessionStorage.getItem("huikan.guest.visit")).id!==old,first.id);
    const another=await nextUpload;
    checkUpload(another,204);
    assert.equal(another.request().postDataJSON().visitor,visitor);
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
    // A fresh, isolated browser profile starts two tabs concurrently.
    const fresh=await browser.newContext();
    const enter=async()=> {
      const tab=await fresh.newPage();
      const uploaded=waitUpload(tab);
      await tab.goto(base+"/guest");
      const res=await uploaded;
      checkUpload(res,204);
      return res.request().postDataJSON();
    };
    const pair=await Promise.all([enter(),enter()]);
    assert.match(pair[0].visitor,/^[0-9a-f]{32}$/);
    assert.notEqual(pair[0].visitor,visitor);
    assert.equal(pair[0].visitor,pair[1].visitor);
    assert.notEqual(pair[0].id,pair[1].id);
    await Promise.all(fresh.pages().map(p=>p.close()));
    assert.equal((await enter()).visitor,pair[0].visitor);
    const unknown=async i=>{
      const res=await ctx.request.post(base+"/telemetry/guest",{
        headers:{origin:base},data:{id:i.toString(16).padStart(32,"0"),source:"register",device:"mobile",
          events:[{seq:1,at:Date.now(),active:0,code:"leaps"}]}
      });
      assert.equal(res.status(),204);
    };
    await unknown(1);
    await page.goto(base+"/admin");
    await page.waitForSelector("#u-table button[data-key]");
    const batches=uploads.filter(b=>b.id===first.id);
    assert(batches.length);
    assert(batches.every(b=>b.visitor===visitor));
    assert.equal(batches[0].events[0].code,"risk");
    assert(!JSON.stringify(batches).includes("SPY"));
    assert.match(await page.textContent(".visitor-total"),/2 位游客.*1 次未识别/);
    assert.equal(await page.locator(".visitor.muted").count(),1);
    assert.equal(await page.locator("button.visitor").count(),5);
    assert(!(await page.innerText("#u-table")).includes(visitor));
    await page.selectOption("#u-feature","size");
    await page.waitForFunction(()=>document.querySelectorAll("#u-table button[data-key]").length===1);
    await page.click("#u-table button[data-key]");
    await page.waitForSelector("#u-events li");
    const detail=await page.innerText("#u-events");
    for(const label of ["进入风险工作台","打开模拟调仓","调整模拟持仓","进入复盘日历","点击登录工作台"]) assert(detail.includes(label),detail);
    assert(!detail.includes("进入复盘总览"),detail);
    assert(!detail.includes("序号有缺口"),detail);
    assert.equal(await page.locator("#u-events li").filter({hasText:"调整模拟持仓"}).count(),1);
    await page.click("#u-close");
    assert.equal(await page.inputValue("#u-feature"), "size");
    assert(await page.evaluate(()=>document.activeElement.matches("#u-table button[data-key]")));
    await page.selectOption("#u-device","other");
    await page.waitForSelector("#u-table .u-empty");
    await page.click("#u-reset");
    await page.waitForSelector("#u-table button[data-key]");
    for (const f of ["device","feature"]) assert.equal(await page.inputValue("#u-"+f),"");
    const waitTotal=n=>page.waitForFunction(n=>document.querySelector("#u-count").textContent==="共 "+n+" 次" &&
      document.querySelector("#u-results").getAttribute("aria-busy")==="false",n);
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
      const matching=page.locator("button.visitor").filter({hasText:"2 次访问 · 1 天"}).first();
      const key=await matching.getAttribute("data-visitor");
      const request=page.waitForResponse(r=>r.url().includes("visitor="+key));
      await matching.click();
      assert.equal((await request).status(),200);
      await waitTotal(2);
      assert.match(await page.innerText(".visitor-total"),/1 位游客/);
      assert.equal(await page.locator("#u-features .u-bar").filter({hasText:"交易信号"}).locator("b").textContent(),"0");
      assert.equal(await page.locator("#u-features .u-bar").filter({hasText:"模拟调仓"}).locator("b").textContent(),"1");
      assert.equal(await page.locator("#u-trend rect").count(),7);
      assert(await page.isVisible("#u-visitor"));
      if(process.env.QA_DIR)await page.screenshot({path:process.env.QA_DIR+"/filtered"+width+".png",fullPage:true});
      await page.click("#u-table button[data-key]");
      await page.waitForSelector("#u-events li");
      assert(await page.evaluate(()=>document.querySelector("dialog").scrollWidth<=innerWidth));
      if(process.env.QA_DIR)await page.screenshot({path:process.env.QA_DIR+"/detail"+width+".png"});
      await page.keyboard.press("Escape");
      assert(await page.isVisible("#u-visitor"));
      await page.click("#u-visitor");
      await waitTotal(6);
    }
    await page.selectOption("#u-source","register");
    await waitTotal(1);
    assert.match(await page.innerText(".visitor-total"),/全部未识别/);
    assert.equal(await page.locator("button.visitor").count(),0);
    for(let i=2;i<=20;i++)await unknown(i);
    await page.click("#u-reset");
    await waitTotal(25);
    await page.click("#u-next");
    await page.waitForFunction(()=>document.querySelector("#u-page-num").textContent==="2 / 2");
    await page.locator("button.visitor").first().click();
    await page.waitForSelector("#u-table span.visitor:not(.muted)");
    await page.click("#u-table button[data-key]");
    await page.waitForSelector("#u-events li");
    await page.click("#u-close");
    await page.click("#u-visitor");
    await page.waitForFunction(()=>document.querySelector("#u-page-num").textContent==="2 / 2");
    await page.click("#u-prev");
    await page.waitForFunction(()=>document.querySelector("#u-page-num").textContent==="1 / 2");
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
      for (const [i,v] of data.visits.slice(0,2).entries()) {
        v.visitorKey=v.visitorLabel="abcdef12"+String(i).repeat(24);
        v.visitorVisits=v.visitorDays=1;
      }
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
    const labels=await page.locator("button.visitor b").allTextContents();
    assert.notEqual(labels[0],labels[1]);
    assert(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));
    // Exercise rollover without sending a forged clock to the server.
    await page.route("**/telemetry/guest",route=>route.fulfill({status:204}));
    await page.evaluate(()=>localStorage.removeItem("huikan.guest.visitor"));
    await page.clock.setFixedTime(new Date("2026-12-31T23:59:55+08:00"));
    const firstDay=waitUpload(page);
    await page.goto(base+"/guest");
    const initial=(await firstDay).request().postDataJSON().visitor;
    assert.match(initial,/^[0-9a-f]{32}$/);
    assert.notEqual(initial,visitor);
    await page.waitForSelector("#log-view #words[readonly]");
    const old=(await stored()).id;
    await page.clock.setFixedTime(new Date("2027-01-01T00:00:01+08:00"));
    await page.click('[data-view="calendar"]:visible');
    const today=(await stored()).id;
    assert.notEqual(today,old);
    await page.clock.setFixedTime(new Date("2027-01-01T00:30:01+08:00"));
    await openView(page, "trades");
    assert.notEqual((await stored()).id,today);
    assert.equal(await browserID(page),initial);
    const reopen=async date=>{
      await page.clock.setFixedTime(new Date(date+"T00:01:00+08:00"));
      const uploaded=waitUpload(page);
      await page.goto(base+"/guest");
      return (await uploaded).request().postDataJSON().visitor;
    };
    assert.equal(await reopen("2027-01-29"),initial);
    const rotated=await reopen("2027-01-30");
    assert.match(rotated,/^[0-9a-f]{32}$/);
    assert.notEqual(rotated,initial);
    // Keep the simulated outage separate from late 204 responses on the rollover page.
    const degraded=await ctx.newPage();
    await degraded.addInitScript(()=>{
      for (const key of ["sessionStorage","localStorage"]) Object.defineProperty(window,key,{get(){throw new Error("blocked");}});
    });
    await degraded.route("**/telemetry/guest",route=>route.fulfill({status:503}));
    const failedUpload=degraded.waitForResponse(r=>r.url().endsWith("/telemetry/guest"));
    await degraded.goto(base+"/guest");
    const failed=await failedUpload;
    checkUpload(failed,503);
    assert(!("visitor" in failed.request().postDataJSON()));
    await degraded.click('[data-view="calendar"]:visible');
    await degraded.waitForSelector("#calendar-grid .has-trades");
    await Promise.all(headerChecks);
    await fresh.close();
    assert.deepEqual(issues,[]);
  } finally {await browser.close();}
})().catch(e=>{console.error(e);process.exitCode=1});
