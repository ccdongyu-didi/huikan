const { chromium } = require("playwright");
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const openView = require("./navigation.cjs");

(async () => {
  const [base, peer, id, target] = process.argv.slice(2);
  const browser = await chromium.launch({ channel: "chrome" });
  const errors = [], writes = [];
  try {
    const page = await browser.newPage({ viewport:{width:1240,height:840} });
    page.setDefaultTimeout(6000);
    page.on("pageerror", e => errors.push(e.message));
    page.on("request", r => {
      if (r.url().includes("/api/trades/")) writes.push([r.method(),r.headers()["x-trade-target"],r.headers()["if-none-match"]]);
    });
    await page.route("**/api/market/candles?*", r => r.fulfill({json:{candles:[]}}));
    const trigger = async action => assert.equal((await page.request.post(peer+"/"+action)).status(),200);
    const submit = async (method, action, status) => {
      const wait = page.waitForResponse(r => r.request().method()===method && r.url().includes("/api/trades/"));
      await action();
      const res = await wait;
      assert.equal(res.status(),status,await res.text());
    };
    const csv = async () => {
      const event = page.waitForEvent("download");
      await page.click("#export-csv");
      return fs.readFile(await (await event).path(),"utf8");
    };
    await page.goto(base);
    await page.waitForSelector("#words");
    assert.equal(await page.inputValue("#words"),"原行隔离笔记");
    await openView(page,"trades");
    await page.click('[data-edit]');
    await page.fill("#note","修改未提交");
    await trigger("convert");
    await submit("PUT", () => page.click('#trade-form [type="submit"]'),409);
    assert.equal(await page.inputValue("#note"),"修改未提交");
    await page.click("#cancel-modal");
    await submit("PATCH",()=>page.selectOption(".trade-rating","C"),409);
    await page.waitForSelector("[data-retry-rating]");
    assert.equal(await page.inputValue(".trade-rating"),"C");
    await submit("PATCH",()=>page.click("[data-retry-rating]"),409);
    await page.click("[data-tags]");
    const btn = page.locator("#tag-editor .tag-chip").first();
    await btn.click();
    await submit("PATCH",()=>page.click("#tag-save"),409);
    assert.equal(await btn.getAttribute("aria-pressed"),"true");
    assert.match(await page.innerText("#tag-error"), /未保存/);
    await page.click("#tag-cancel");
    await submit("DELETE",()=>page.click("[data-delete]"),409);
    await openView(page,"journal");
    await submit("PATCH",()=>page.fill("#words","原目标的迟到笔记"),409);
    await page.waitForSelector("#retry-note:visible");
    await submit("PATCH",()=>page.click("#retry-note"),409);
    assert.equal(await page.inputValue("#words"),"原目标的迟到笔记");
    assert.ok(writes.length>=7 && writes.every(([m,t]) => t===target),JSON.stringify(writes));
    page.once("dialog", d => d.accept());
    await page.click("#discard-note");
    await page.reload();
    const clean = async () => {
      await page.waitForSelector("#words");
      assert.doesNotMatch(await page.inputValue("#words"), /原行隔离笔记/);
      await openView(page,"trades");
      assert.doesNotMatch(await page.innerText("#trade-rows"), /原行隔离笔记|原行标签/);
      await page.fill("#trade-search","原行隔离笔记");
      assert.equal(await page.locator("#trade-rows tr").count(),0);
      await page.fill("#trade-search","");
      assert.doesNotMatch(await csv(),/原行隔离笔记|原行标签/);
    };
    await clean();
    await page.click("#group-closed");
    await page.waitForSelector(".rg-issues");
    assert.match(await page.innerText(".rg-issues"),/原行隔离笔记/);
    assert.match(await page.innerText(".rg-issues"),/原行标签/);
    await page.click('[data-rg="resolve"]');
    await page.click('[data-rg="commit"]');
    await page.waitForSelector(".rg-history");
    await page.click(".rg-history > summary");
    assert.match(await page.innerText(".rg-history"),/原行隔离笔记/);
    await trigger("upgrade");
    await page.goto(base+"/#journal");
    await page.reload();
    await clean();

    // A late write using the deleted row's token cannot edit the replacement.
    const row = {id:"recreated",asset:"IWM",side:"long",optionType:"call",strike:500,multiplier:100,quantity:1,
      entry:1,exit:2,date:"2026-03-05",expiration:"2026-04-17",note:"旧交易"};
    const add = async data => {
      const res = await page.request.post(base+"/api/trades",{data});
      assert.equal(res.status(),201);
      return res.json();
    };
    const before = await add(row);
    await page.goto(base+"/#journal");
    await page.reload();
    await page.waitForSelector("#words");
    assert.equal(await page.inputValue("#words"),"旧交易");
    let release;
    const blocked = new Promise(r=>release=r);
    await page.route("**/api/trades/recreated",async route=>{
      if (route.request().method()==="PATCH") await blocked;
      await route.continue();
    });
    const started = page.waitForRequest(r=>r.method()==="PATCH");
    await page.fill("#words","同名旧草稿");
    await started;
    const del = await page.request.delete(base+"/api/trades/recreated",{headers:{"X-Trade-Target":before.tradeTarget}});
    assert.equal(del.status(),204);
    const replacement = await add({...row,note:"新交易"});
    assert.notEqual(replacement.tradeTarget,before.tradeTarget);
    release();
    await page.waitForSelector("#retry-note:visible");
    assert.equal(await page.inputValue("#words"),"同名旧草稿");
    const all = await (await page.request.get(base+"/api/trades")).json();
    assert.equal(all.find(r=>r.id===row.id).note,"新交易");
    page.once("dialog",d=>d.accept());
    await page.click("#discard-note");
    const storage = "huikan.trade-journal.v1";
    await page.evaluate(([k,x])=>localStorage.setItem(k,JSON.stringify([x,{...x,id:"fresh"}])),[storage,row]);
    writes.length=0;
    await page.reload();
    await page.waitForSelector("#words");
    assert.equal(writes.length,2);
    assert.ok(writes.every(([m,t,c])=>m==="PUT" && !t && c==="*"));
    assert.deepEqual(await page.evaluate(k=>JSON.parse(localStorage.getItem(k)),storage),[row]);
    await page.reload();
    await page.waitForSelector("#words");
    assert.deepEqual(await page.evaluate(k=>JSON.parse(localStorage.getItem(k)),storage),[row]);
    assert.equal((await (await page.request.get(base+"/api/trades")).json()).find(r=>r.id===row.id).note,"新交易");
    assert.deepEqual(errors,[]);
  } finally { await browser.close(); }
})().catch(error=>{ console.error(error); process.exitCode=1; });
