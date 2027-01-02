const openView = require("./navigation.cjs");
const {chromium} = require("playwright");
const assert = require("node:assert/strict");

(async () => {
  const browser = await chromium.launch({channel:"chrome"});
  const base = process.argv[2];
  try {
    for (const [name,width] of [["one",1440],["two",390]]) {
      const page = await browser.newPage({viewport:{width,height:860}});
      const errors = [];
      page.on("pageerror",e=>errors.push(e.message));
      const prompts=[];
      page.on("dialog",async dialog=>{prompts.push(dialog.message()); await dialog.accept();});
      page.on("response",r=>{
        if (r.status()===422 && r.url().endsWith("/api/agent") && r.request().postDataJSON().consent===false) return;
        if(r.status()>=400 && r.url().includes("/api/"))errors.push(r.url()+" "+r.status());
      });
      page.setDefaultTimeout(5500);
      await page.goto(base+"/register");
      await page.evaluate(()=>localStorage.setItem("huikan.trade-journal.v1","[]"));
      for(const [field,value] of Object.entries({username:name,password:"member-secret",confirm:"member-secret",invite:"invite-"+name})) {
        await page.fill('[name="'+field+'"]',value);
      }
      await page.click('form button[type="submit"]');
      await page.waitForSelector('html[data-demo=true] #switch-space');
      await page.waitForFunction(()=>document.querySelector("#trade-count")?.textContent==="12");
      assert.equal(await page.locator('a[href="/admin"]').count(),0);
      assert.equal(await page.evaluate(()=>localStorage.getItem("huikan.trade-journal.v1")),"[]");
      await openView(page, "overview");
      await page.waitForSelector('#nav-chart .nav-series[data-series="periodProfit"]');
      assert.equal(await page.innerText("#nav-end-profit"),"+$510.00");
      await page.route("**/api/ibkr/nav/adjusted?*",route=>route.fulfill({json:[]}));
      await page.dispatchEvent("#nav-account","change");
      await page.locator("#nav-status").getByText(/资金流水待核对/).waitFor();
      assert.equal(await page.isVisible("#nav-open-import"),false);
      assert.equal(await page.isVisible("#ibkr-refresh"),false);
      await page.unroute("**/api/ibkr/nav/adjusted?*");
      await openView(page, "journal");
      await page.click("#ag-open");
      await page.waitForSelector("#ag-log article");
      await page.fill("#ag-input","亏损前三笔");
      await page.click("#ag-send");
      await page.waitForSelector(".ag-trade");
      assert.equal(await page.locator(".ag-trade").count(),3);
      assert.equal(prompts.length,0);
      await page.fill("#ag-input","分析亏损前三笔的共同点");
      await page.click("#ag-send");
      await page.locator("#ag-log").getByText(/模型分析已完成/).first().waitFor();
      assert.equal(prompts.length,1);
      assert.match(prompts[0],/示例空间/);
      assert.match(prompts[0],/DeepSeek/);
      await page.waitForSelector("#ag-send:enabled");
      assert.equal(await page.locator(".ag-trade").count(),6);
      await page.click("#ag-close");
      await page.route("**/api/market/candles?*",r=>r.fulfill({json:{source:"fixture",candles:[]}}));
      await openView(page, "trades");
      await page.locator(".trade-chart").first().click();
      await page.waitForSelector("#chain-expand");
      const writes=[];
      const observe=req=>{ if(req.method()!=="GET" && req.url().includes("/api/")) writes.push(req.method()); };
      page.on("request",observe);
      await page.click("#chain-expand");
      await page.waitForSelector("#chain-top");
      assert.equal(await page.locator("#chain-events [contenteditable],#chain-events input,#chain-events select").count(),0);
      await page.click("#chain-exit");
      await page.waitForSelector("#chain-expand");
      page.off("request",observe);
      assert.deepEqual(writes,[]);
      await page.unroute("**/api/market/candles?*");
      await page.click('[data-view="risk"]:visible');
      await page.waitForSelector("#risk-grid [data-cell]");
      assert.equal(await page.inputValue("#risk-symbol"),"SPY");
      assert.match(await page.innerText("#risk-stress-base"),/1\/1/);
      assert.match(await page.innerText("#risk-stress-status"),/测试空间模拟收盘价/);
      assert.equal(await page.isVisible("#risk-exclusions"),false);
      await page.click("#ag-open");
      await page.fill("#ag-input","风险概览");
      await page.click("#ag-send");
      await page.locator("#ag-log").getByText(/账户 DEMO.*USD/).waitFor();
      const amount = (await page.innerText("#risk-drawdown")).match(/[0-9,]+\.\d{2}/)[0].replaceAll(",","");
      assert.ok((await page.innerText("#ag-log article:last-child")).includes("金额回撤 "+amount+" USD"));
      await page.click("#ag-close");
      await page.click('[data-view="leaps"]:visible');
      await page.waitForSelector("#leaps-compare tbody tr");
      assert.equal(await page.innerText("#page-title"), "交易信号");
      assert.equal(await page.locator("#leaps-option-title, #leaps-option-form, #leaps-option-results").count(), 0);
      assert.match(await page.innerText("#leaps-market-title"), /仅支持 SPY/);
      assert.match(await page.innerText("#leaps-scope"), /近 2 年/);
      assert.equal(await page.locator("#leaps-view input[type=file],#leaps-local-only,#leaps-open-import").count(),0);
      assert.match(await page.innerText("#leaps-sync"), /公开行情.*SPY.*VIX/);
      assert.match(await page.innerText("#leaps-data"), /内置 SPY 与 VIX/);
      for (const horizon of ["20", "63", "252"]) {
        await page.selectOption("#leaps-horizon", horizon);
        assert.ok(Number(await page.innerText("#leaps-compare tbody tr:first-child td:nth-child(2)")) > 0);
      }
      // Native details already works while the new personal-space script
      // loads. Finishing startup must not close the menu under the pointer.
      let release;
      const blocked = new Promise(resolve => { release = resolve; });
      await page.route("**/assets/review-groups.js", async route => {
        await blocked;
        await route.continue();
      }, {times:1});
      const asset = page.waitForRequest("**/assets/review-groups.js");
      const switching = page.click("#switch-space");
      await asset;
      await page.waitForSelector('html[data-demo=false] #switch-space');
      try {
        await page.click("#workspace-menu summary");
        assert.equal(await page.isVisible('#workspace-menu [data-view="import"]'),true);
      } finally {
        release();
      }
      await switching;
      await page.waitForSelector('.workspace-nav [aria-current="page"]');
      assert.equal(await page.isVisible('#workspace-menu [data-view="import"]'),true);
      await page.click("#workspace-menu summary");
      await page.waitForFunction(()=>document.querySelector("#trade-count")?.textContent==="0");
      await page.click("#ag-open");
      await page.waitForSelector("#ag-log article");
      assert.equal(await page.locator("#ag-history option").count(),1);
      await page.fill("#ag-input","请解释复盘思路");
      await page.click("#ag-send");
      await page.locator("#ag-log").getByText(/模型分析已完成/).first().waitFor();
      await page.waitForSelector("#ag-send:enabled");
      assert.equal(prompts.length,2);
      assert.match(prompts[1],/DeepSeek/);
      assert.doesNotMatch(prompts[1],/示例空间/);
      await page.click("#ag-close");
      await openView(page, "import");
      await page.waitForSelector("#flex-manage");
      assert.equal(await page.isVisible("#ibkr-refresh-workbench"),true);
      assert.equal(await page.locator("#trade-backfill-start,#nav-backfill-start,#flex-migrate").count(),0);
      await page.click('[data-import-pane="history-sync"]');
      await page.waitForSelector("#import-ibkr");
      assert.equal(await page.isVisible("#ibkr-sync-kind"),true);
      await openView(page, "trades");
      await page.click("#new-trade");
      await page.fill("#asset","SPY");
      await page.selectOption("#option-type","call");
      await page.fill("#strike","100");
      await page.fill("#expiration","2025-10-31");
      await page.fill("#trade-date","2025-10-15");
      await page.fill("#entry","2");
      await page.fill("#exit","3");
      await page.fill("#quantity","1");
      await page.click('#trade-form button[type="submit"]');
      await page.waitForSelector("#trade-rows [data-edit]");
      await page.reload();
      await page.waitForSelector("#trade-rows [data-edit]");
      assert.deepEqual(errors,[]);
      await page.close();
    }
  } finally { await browser.close(); }
})().catch(e=>{console.error(e);process.exitCode=1;});
