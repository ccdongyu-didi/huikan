const openView = require("./navigation.cjs");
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
      const questions=[], telemetry=[], prompts=[];
      let allow=false;
      page.on("dialog", async dialog => {
        prompts.push(dialog.message());
        if (allow) await dialog.accept();
        else await dialog.dismiss();
      });
      page.on("response", r => {
        if (r.status()===422 && r.url().endsWith("/guest/api/agent") && r.request().postDataJSON().consent===false) return;
        if (r.status() >= 400) errors.push(r.url()+" "+r.status());
      });
      await page.addInitScript(() => {
        const fetchRequest=window.fetch.bind(window);
        window.unsafeGuestRequests=[];
        window.fetch=(path,options={})=>{
          if (path==="/guest/api/agent" && options.credentials!=="omit") window.unsafeGuestRequests.push(path);
          return fetchRequest(path,options);
        };
      });
      page.on("request", req => {
        const path = new URL(req.url()).pathname;
        const agent = path==="/guest/api/agent" && req.method()==="POST";
        if (path.includes("/api/") && (!path.startsWith("/guest/api/") || (!agent && req.method() !== "GET") ||
            req.headers()["x-workspace"] !== "guest")) errors.push(req.method()+" "+path);
        if (path==="/telemetry/guest") telemetry.push(req.postData());
        if (agent) {
          const input=req.postDataJSON();
          if (input.op==="ask") questions.push(input);
          if (input.op!=="start" && !req.headers()["x-guest-agent"]) errors.push("missing guest token");
        }
      });
      await page.goto(base + (width > 720 ? "/" : "/register"));
      await page.evaluate(() => localStorage.setItem("huikan.trade-journal.v1", "private"));
      await page.getByRole("link", {name:/游客体验/}).click();
      await page.waitForSelector('html[data-guest=true] .member-guide');
      await page.waitForFunction(() => document.querySelector("#trade-count").textContent === "12");
      await page.waitForSelector("#log-view #words[readonly]");
      await openView(page, "overview");
      await page.waitForSelector('#nav-chart .nav-series[data-series="periodProfit"]');
      assert.equal(await page.isVisible("#nav-open-import"),false);
      assert.equal(await page.isVisible("#ibkr-refresh"),false);
      assert.match(await page.innerText("#nav-amount"), /50,510/);
      assert.ok(await page.locator("#nav-amount").evaluate(el => el.offsetHeight < 2 * parseFloat(getComputedStyle(el).fontSize)));
      assert.equal(await page.locator('#switch-space,[data-view="import"],[data-logout],a[href="/admin"]').count(),0);
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth),true);
      await page.click("#ag-open");
      await page.waitForSelector("#ag-log article");
      assert.match(await page.innerText("#ag-log"), /模拟交易/);
      assert.match(await page.innerText("#ag-context"), /游客/);
      if (width>=1300) {
        assert.equal(await page.locator(".stat-value").evaluateAll(items=>items.every(el=>el.offsetHeight<1.5*parseFloat(getComputedStyle(el).lineHeight))),true);
      }
      assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
      const send = async text => {
        await page.fill("#ag-input",text);
        await page.click("#ag-send");
        await page.waitForSelector("#ag-send:enabled");
      };
      await send("亏损前三笔");
      assert.equal(await page.locator(".ag-trade").count(),3);
      assert.equal(prompts.length,0);
      await page.locator(".ag-chart").nth(1).click();
      await page.waitForSelector("#spy-chart .spy-marker");
      assert.match(await page.innerText("#spy-status"),/模拟日线/);
      if (width<1300) await page.click("#ag-open");
      await page.waitForSelector("#ag-send:enabled");
      await send("分析亏损前三笔的共同点");
      assert.match(await page.innerText("#ag-status"),/未发送/);
      assert.match(prompts[0],/DeepSeek/);
      assert.match(prompts[0],/模拟交易/);
      assert.equal(questions.filter(q=>q.consent).length,0);
      allow=true;
      await send("分析亏损前三笔的共同点");
      assert.match(await page.innerText("#ag-log"),/模型分析已完成/);
      assert.equal(await page.locator(".ag-trade").count(),6);
      await send("请解释复盘思路");
      assert.equal(prompts.length,2);
      assert.equal(questions.filter(q=>q.consent).length,2);
      await send("记住我偏好临时练习示例");
      await page.click("#ag-memory");
      await page.locator("#ag-list").getByText(/临时练习示例/).waitFor();
      assert.deepEqual(await page.evaluate(()=>window.unsafeGuestRequests),[]);
      assert.doesNotMatch(await page.evaluate(()=>JSON.stringify(sessionStorage)+JSON.stringify(localStorage)),/临时练习示例|分析亏损前三笔|模型分析已完成/);
      await page.reload();
      await page.waitForFunction(()=>document.querySelector("#trade-count")?.textContent==="12");
      await page.click("#ag-open");
      await page.waitForSelector("#ag-log article");
      assert.equal(await page.locator("#ag-history option").count(),1);
      await page.click("#ag-memory");
      await page.waitForSelector("#ag-list:visible");
      assert.doesNotMatch(await page.innerText("#ag-list"),/临时练习示例/);
      await page.click("#ag-close");
      assert.doesNotMatch(telemetry.join(""),/临时练习示例|分析亏损前三笔|模型分析已完成/);
      const view = name => openView(page, name);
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
      assert.equal(await page.locator("#leaps-view input[type=file], #leaps-local-only").count(),0);
      assert.equal(await page.isVisible("#leaps-settings"),false);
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
