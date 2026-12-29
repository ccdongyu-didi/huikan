const {chromium} = require("playwright");
const assert = require("node:assert/strict");

(async () => {
  const browser = await chromium.launch({channel:"chrome"});
  const base = process.argv[2];
  try {
    for (const width of [1440,390]) {
      const page = await browser.newPage({viewport:{width,height:860}});
      const errors = [];
      page.setDefaultTimeout(6000);
      page.on("pageerror", e => errors.push(e.message));
      page.on("response", r => { if (r.status() >= 400) errors.push(r.url()+" "+r.status()); });
      page.on("request", req => {
        const path = new URL(req.url()).pathname;
        if (path.includes("/api/") && (!path.startsWith("/guest/api/") || req.method() !== "GET" ||
            req.headers()["x-workspace"] !== "guest")) errors.push(req.method()+" "+path);
      });
      await page.goto(base + (width > 720 ? "/" : "/register"));
      await page.evaluate(() => localStorage.setItem("huikan.trade-journal.v1", "private"));
      await page.getByRole("link", {name:/游客体验/}).click();
      await page.waitForSelector('html[data-guest=true] .member-guide');
      await page.waitForFunction(() => document.querySelector("#trade-count").textContent === "12");
      await page.waitForSelector("#nav-chart svg");
      assert.match(await page.innerText("#nav-amount"), /50,510/);
      assert.ok(await page.locator("#nav-amount").evaluate(el => el.offsetHeight < 2 * parseFloat(getComputedStyle(el).fontSize)));
      assert.equal(await page.locator('#ag-open,#switch-space,[data-view="import"],[data-logout],a[href="/admin"]').count(),0);
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth),true);
      const view = name => page.click('[data-view="'+name+'"]:visible');
      await view("calendar");
      await page.waitForSelector("#calendar-grid .has-trades");
      await view("trades");
      await page.waitForSelector("#trade-rows .trade-chart");
      assert.equal(await page.locator("#new-trade:visible,[data-edit]:visible,[data-delete]:visible").count(),0);
      await page.click("#position-open");
      await page.waitForSelector("#pos-body tbody");
      assert.match(await page.innerText("#pos-body"),/SPY/);
      assert.equal(await page.isVisible("#pos-sync"),false);
      await page.click("#position-closed");
      await page.locator(".trade-chart").first().click();
      await page.waitForSelector("#spy-chart .spy-marker");
      assert.match(await page.innerText("#spy-status"),/模拟日线/);
      await page.click("#chain-expand");
      await page.waitForSelector("#chain-top");
      await page.click("#chain-exit");
      await page.waitForSelector("#chain-expand");
      await view("risk");
      await page.waitForSelector("#risk-grid [data-cell]");
      await page.waitForSelector("#risk-budget-content");
      assert.match(await page.innerText("#risk-budget-floor"),/50,000/);
      assert.equal(await page.isVisible("#risk-budget-edit"),false);
      await page.click("#risk-size");
      await page.waitForSelector("#risk-plan");
      await view("leaps");
      await page.waitForSelector("#leaps-compare tbody tr");
      assert.match(await page.innerText("#leaps-data"), /内置 SPY 与 VIX/);
      assert.equal(await page.isVisible("#leaps-open-import"),false);
      await page.goto(base+"/guest#import");
      await page.reload();
      await page.waitForSelector("#journal-view");
      await page.waitForFunction(() => document.querySelector("#trade-count").textContent === "12");
      assert.equal(await page.isVisible("#ibkr-import-page"),false);
      assert.equal(await page.evaluate(() => localStorage.getItem("huikan.trade-journal.v1")),"private");
      assert.deepEqual(await page.context().cookies(),[]);
      await page.click(".guest-login");
      await page.waitForSelector('form input[name="username"]');
      assert.equal(page.url(),base+"/login");
      assert.deepEqual(errors,[]);
      await page.close();
    }
  } finally { await browser.close(); }
})().catch(e=>{console.error(e);process.exitCode=1;});
