const openView = require("./navigation.cjs");
const {chromium} = require("playwright");
const assert = require("node:assert/strict");
(async () => {
  const browser = await chromium.launch({channel:"chrome"});
  try {
    for (const width of [1440,390]) {
      const page = await browser.newPage({viewport:{width,height:880}});
      const errors = [];
      page.on("pageerror", e => { errors.push(e.message); console.error(e.message); });
      page.setDefaultTimeout(4000);
      const base = process.argv[2];
      assert.equal((await (await page.request.get(base+"/api/health")).json()).status,"ok");
      await page.goto(base);
      await page.waitForSelector("#log-view");
      await openView(page, "overview");
      await page.waitForSelector("#stats-section");
      assert.equal(await page.isVisible("#trades-section"),false);
      assert.equal(await page.isVisible("#new-trade"),false);
      await openView(page, "trades");
      await page.waitForSelector("#trade-search");
      assert.equal(await page.isVisible("#journal-view"),false);
      assert.equal(await page.isVisible("#new-trade"),true);
      await page.goBack();
      await page.waitForSelector("#stats-section");
      assert.equal(await page.isVisible("#trades-section"),false);
      await page.goForward();
      await page.waitForSelector("#trade-search");
      await page.click("#position-open");
      await page.waitForSelector(".pos-summary");
      assert.equal(await page.isVisible("#stats-section"),false);
      assert.match(await page.innerText("#pos-status"),/滞后/);
      assert.match(await page.innerText("#pos-body"),/260.00/);
      assert.match(await page.innerText("#pos-body"),/买入 4 张/);
      assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));
      await page.click(".pos-group button");
      assert.equal(await page.locator("#pos-body tbody tr").count(),1);
      await page.selectOption("#pos-filter [name=result]","loss");
      assert.match(await page.innerText("#pos-body"),/无匹配/);
      await page.click("#pos-filter button");
      await page.selectOption("#pos-account","B");
      await page.getByText(/该日无美元期权/).waitFor();
      await page.click("#ag-open");
      await page.waitForSelector("#ag-log article");
      await page.fill("#ag-input","当前持仓");
      await page.click("#ag-send");
      await page.locator("#ag-log").getByText(/账户 B.*报表日空仓/).waitFor();
      await page.click("#ag-close");
      await page.selectOption("#pos-account","A");
      await page.waitForSelector(".pos-summary");
      await page.click("#pos-sync");
      if (await page.locator("#pos-legacy").count()) await page.waitForSelector("#pos-legacy");
      else {
        assert.match(page.url(),/#import.*positions.*account=A/);
        await page.waitForSelector('#import-source-grid [data-source="positions"].selected');
        assert.equal(JSON.parse(await page.inputValue("#import-account"))[0], "A");
      }
      await page.click("#ibkr-import-back");
      await page.waitForSelector(".pos-summary");
      assert.equal(await page.getAttribute(".workspace-nav [aria-current=page]", "data-view"), "trades");
      await page.reload();
      await page.waitForSelector(".pos-summary");
      const data = await (await page.request.get(base+"/api/positions?account=A")).json();
      const many = Array.from({length:21},(_,i)=>({...data.rows[0],symbol:"SYM"+i,id:String(i),dte:i,pnl:1}));
      let release;
      const gate = new Promise(resolve => { release = resolve; });
      await page.route("**/api/positions?account=*",async route=>{
        if (route.request().url().endsWith("=B")) {
          await gate;
          return route.fulfill({json:{...data,account:"B",rows:[]}});
        }
        return route.fulfill({json:{...data,rows:many}});
      });
      await page.selectOption("#pos-account","B");
      await page.selectOption("#pos-account","A");
      await page.getByText("共 21 个标的",{exact:false}).waitFor();
      release();
      await page.click('[data-page="1"]');
      assert.match(await page.innerText(".pos-summary"),/21.00/);
      await page.selectOption("#pos-filter [name=days]","7");
      assert.equal(await page.locator(".pos-group").count(),8);
      await page.selectOption("#pos-filter [name=days]","30");
      assert.equal(await page.locator(".pos-group").count(),20);
      await page.click("#position-closed");
      await page.waitForSelector("#trade-search");
      assert.deepEqual(errors,[]);
      await page.close();
    }
  } finally { await browser.close(); }
})().catch(e=>{console.error(e);process.exitCode=1});
