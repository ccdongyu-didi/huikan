const {chromium}=require("playwright");
const assert=require("node:assert/strict");
const path=require("node:path");

(async()=>{
  const [base,dir]=process.argv.slice(2);
  const browser=await chromium.launch({channel:"chrome"});
  try {
    const p=await browser.newPage({viewport:{width:1460,height:900}});
    p.setDefaultTimeout(6500);
    const errors=[];
    p.on("pageerror",e=>errors.push(e.message));
    await p.clock.setFixedTime(new Date("2026-12-21T08:00:00Z"));
    await p.goto(base+"/#trades");
    const rows=p.locator("#trade-rows tr[data-review-row]");
    await rows.first().waitFor();
    assert.equal(await rows.count(),2);
    await p.locator('#trade-head [data-sort="pnl"]').click();
    if (!(await rows.first().getAttribute("data-review-row")).startsWith("group:"))
      await p.locator('#trade-head [data-sort="pnl"]').click();
    // Exercise a single visible row without changing the production page sizes.
    await p.locator("#trade-page-size").evaluate(el=>el.add(new Option("1","1")));
    await p.selectOption("#trade-page-size","1");
    assert.equal(await rows.count(),1);
    const download=async(name,button)=>{
      const event=p.waitForEvent("download");
      await p.click(button);
      await (await event).saveAs(path.join(dir,name));
    };
    await download("full","#export-csv");
    await download("lots","#export-lots");
    await p.selectOption("#side-filter","long");
    await p.getByText("清除筛选后可核对整组").waitFor();
    assert.match(await rows.first().innerText(),/300\.00/);
    assert.equal(await rows.locator("[data-log-key], [data-manage-group], [data-pick-group]").count(),0);
    await download("part","#export-csv");
    await download("narrow","#export-lots");
    await p.selectOption("#side-filter","all");
    await p.waitForSelector(".unit-title");
    await p.click("#ag-open");
    await p.waitForSelector("#ag-log article");
    const send=async q=>{
      await p.fill("#ag-input",q);
      await p.click("#ag-send");
      await p.waitForSelector("#ag-send:enabled",{state:"attached"});
      assert.equal(await p.innerText("#ag-status"),"");
    };
    await send("在交易记录中筛选今年 SPY Long Call 盈利 Top10");
    const card=p.locator("#ag-log article:last-child .ag-trade");
    assert.equal(await card.count(),1);
    assert.match(await card.innerText(),/仅范围内/);
    assert.match(await rows.first().innerText(),/300\.00/);
    await card.getByRole("button",{name:"交易记录",exact:true}).click();
    await p.waitForSelector("#ag-send:enabled",{state:"attached"});
    assert.equal(await p.locator(".unit-row.ag-selected").count(),1);
    assert.doesNotMatch(await rows.first().innerText(),/QQQ|360\.00/);
    await p.route("**/api/market/candles?*",route=>route.fulfill({json:{source:"fixture",candles:["2026-03-03","2026-03-04"].map(date=>({date,open:500,close:501,high:505,low:495,volume:200}))}}));
    await card.locator(".ag-chart").click();
    await p.waitForSelector("#spy-unit:visible");
    await p.waitForSelector("#ag-send:enabled",{state:"attached"});
    assert.match(await p.innerText("#spy-unit"),/300\.00/);
    assert.doesNotMatch(await p.innerText("#spy-unit"),/QQQ|360\.00/);
    assert.ok(await p.isHidden("#chain-expand"));
    assert.ok(await p.isHidden("#spy-unit [data-journal]"));
    await send("这笔呢");
    assert.match(await p.innerText("#ag-log article:last-child"),/仅范围内.*300\.00/);
    assert.doesNotMatch(await rows.first().innerText(),/QQQ|360\.00/);
    // A bad server version must never trigger client-side reconstruction.
    await p.route("**/api/trade-view",route=>route.fulfill({json:{schemaVersion:99}}),{times:1});
    await p.goto(base+"/#trades");
    await p.reload();
    await p.waitForFunction(()=>document.querySelector("#empty-state")?.innerText.includes("刷新"));
    assert.equal(await rows.count(),0);
    assert.deepEqual(errors,[]);
  } finally { await browser.close(); }
})().catch(e=>{console.error(e);process.exitCode=1;});
