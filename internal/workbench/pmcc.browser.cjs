const openView = require("./navigation.cjs");
const {chromium} = require("playwright");
const assert = require("node:assert/strict");

(async () => {
  const browser = await chromium.launch({channel:"chrome"});
  try {
    for (const width of [1440,390]) {
      const page = await browser.newPage({viewport:{width,height:880}});
      const errors = [];
      page.on("pageerror", e => {errors.push(e.message); console.error(e.message);});
      page.setDefaultTimeout(5500);
      const base = process.argv[2];
      assert.equal((await (await page.request.get(base+"/api/health")).json()).status,"ok");
      await page.goto(base+"/#pmcc");
      const go = view => openView(page, view);
      await page.waitForSelector("#pmcc-pane-holdings");
      assert.match(await page.innerText("#pmcc-total-pnl"),/999/);
      await page.click('[data-pmcc-pane="scenario"]');
      await page.waitForSelector("#pmcc-scenario-result");
      await page.click('[data-pmcc-pane="history"]');
      await page.waitForSelector("#pmcc-timeline-list li");
      await page.click("#pmcc-edit");
      await page.waitForSelector("#pmcc-editor[open]");
      await page.click("#pmcc-editor-close");
      await go("overview");
      assert.equal(await page.locator("#pmcc-view,#pmcc-editor").count(),0);
      const pending = page.waitForRequest(base+"/api/pmcc");
      await page.route("**/api/pmcc", route => {}, {times:1});
      await go("pmcc");
      const request = await pending;
      const cancelled = page.waitForEvent("requestfailed", r => r===request);
      await go("overview");
      await cancelled;
      for(let i=0;i<2;i++){
        await go("pmcc");
        await page.waitForSelector("#pmcc-pane-holdings");
        assert.equal(await page.locator("#pmcc-view").count(),1);
        await go("overview");
      }
      const labels = await page.evaluate(() => {
        const months = Array.from({length:16},(_,i)=>new Date(Date.UTC(2025,9+i,3)).toISOString().slice(0,10));
        const result=[];
        for(const dates of [months,months.slice(3,10),months]){
          const ticks=chartMonthTicks(dates.flatMap(d=>[d,d]));
          const w=Math.min(innerWidth-40,1100);
          const svg=document.createElementNS("http://www.w3.org/2000/svg","svg");
          svg.innerHTML=chartDateLabels(ticks,i=>w*i/(2*dates.length-2),w,18);
          document.body.append(svg);
          const nodes=[...svg.children];
          const overlap=nodes.some((n,i)=>i && n.getBoundingClientRect().left<nodes[i-1].getBoundingClientRect().right);
          result.push({overlap, labels:nodes.map(n=>n.textContent),ticks});
          svg.remove();
        }
        return result;
      });
      assert.deepEqual(labels[0],labels[2]);
      assert.equal(labels[1].labels[0],"2026年1月");
      assert.equal(labels[0].ticks[3].index,6);
      for(const range of labels)assert.equal(range.overlap,false);
      for(const m of ["2025年10月","2026年1月","2027年1月"])assert.ok(labels[0].labels.includes(m));
      if(width>400)for(const m of ["4月","7月","10月"])assert.ok(labels[0].labels.includes(m));
      assert.deepEqual(errors,[]);
      await page.close();
    }
  } finally { await browser.close(); }
})().catch(e=>{console.error(e);process.exitCode=1;});
