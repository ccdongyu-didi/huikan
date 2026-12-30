const { chromium } = require("playwright");
const assert = require("node:assert/strict");

(async () => {
  const base = process.argv[2];
  assert.match(base, /^http:\/\/127\.0\.0\.1:\d+$/);
  const browser = await chromium.launch({channel: "chrome"});
  try {
    const ctx = await browser.newContext({ viewport: {width: 1280, height: 820} });
    const member = await browser.newContext();
    const post = (client, path, data) => client.request.post(base + "/api/auth/" + path, {
      headers: { origin: base }, data,
    });
    const admin = {username: "dongyu", password: "test-secret"};
    assert.equal((await post(ctx, "login", admin)).status(), 204);
    admin.password = "test-admin-updated";
    assert.equal((await post(ctx, "change-password", {...admin, confirm: admin.password})).status(), 204);
    assert.equal((await post(ctx, "login", admin)).status(), 204);

    const page = await ctx.newPage();
    page.setDefaultTimeout(6000);
    const issues = [];
    page.on("pageerror", e => issues.push(e.message));
    page.on("response", r => { if (r.status() >= 400) issues.push(r.url()); });
    // Test clipboard handling without touching the host clipboard.
    await page.addInitScript(() => Object.defineProperty(navigator, "clipboard", {
      value: {writeText: async value => { window.copied = value; }},
    }));
    await page.goto(base + "/admin");
    await page.waitForSelector("#u-table .u-empty");
    assert.equal(await page.locator(".insights").isVisible(), false);
    assert.equal(await page.locator(".auth-layout,#example,#visit").count(), 0);
    await page.click('[data-panel="accounts"]');
    await page.waitForSelector("#users .empty");

    await page.click('[data-panel="invite-panel"]');
    await page.waitForSelector("#invites button");
    await page.click("#create");
    await page.waitForSelector("#secret[open]");
    const code = await page.innerText("#code");
    assert(code.length > 12);
    await page.click("#copy");
    await page.waitForFunction(() => document.querySelector("#copy").textContent === "已复制");
    assert(await page.evaluate(() => window.copied === document.querySelector("#code").textContent));
    await page.click("#close");
    await page.waitForFunction(() => document.querySelector("#code").textContent === "");
    assert(!(await page.content()).includes(code));

    const credentials = { username: "复盘用户Alpha", password: "browser-member" };
    assert.equal((await post(member, "register", {
      ...credentials, confirm: credentials.password, invite: code,
    })).status(), 204);
    await page.reload();
    await page.setViewportSize({width: 320, height: 640});
    await page.click('[data-panel="invite-panel"]');
    await page.waitForSelector("#invites tbody");
    assert(!(await page.content()).includes(code));
    await page.getByRole("button", { name: /^已使用/ }).click();
    assert.equal(await page.locator("#invites tbody tr").count(), 1);
    assert((await page.innerText("#invites")).includes(credentials.username));
    assert.equal(await page.locator("#invites button").count(), 0);

    await page.getByRole("button", { name: /^未使用/ }).click();
    await page.getByRole("button", { name: "撤销 INV-2", exact: true }).click();
    await page.waitForFunction(() => document.querySelectorAll("#invites tbody tr").length === 1);
    await page.getByRole("button", { name: /^已撤销/ }).click();
    assert.match(await page.innerText("#invites"), /INV-2/);
    assert.equal(await page.locator("#invites button").count(), 0);
    await page.click("#create");
    await page.waitForSelector("#secret[open]");
    await page.keyboard.press("Escape");
    await page.waitForFunction(() => document.querySelector("#code").textContent === "");
    assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));

    await page.click('[data-panel="accounts"]');
    await page.waitForSelector("#users button");
    await page.fill("#user-search", "不存在");
    assert(await page.isVisible("#users .empty"));
    await page.fill("#user-search", "alpha");
    const action = page.locator("#users button");
    assert.equal(await action.innerText(), "禁用");
    await action.click();
    await page.waitForFunction(() => document.querySelector("#users button")?.textContent === "恢复");
    assert.equal((await member.request.get(base + "/api/me")).status(), 401);
    await page.getByRole("button", { name: /^已禁用/ }).click();
    await action.click();
    await page.waitForSelector("#users .empty");
    await page.getByRole("button", { name: /^正常/ }).click();
    assert.equal(await action.innerText(), "禁用");
    assert.equal((await member.request.get(base + "/api/me")).status(), 401);
    assert.equal((await post(member, "login", credentials)).status(), 204);
    assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
    assert.equal(await page.locator(".admin-tools a").getAttribute("href"), "/");
    await page.click("[data-logout]");
    await page.waitForURL(base + "/login");
    assert.deepEqual(issues, []);
  } finally {
    await browser.close();
  }
})().catch(e => { console.error(e); process.exitCode = 1; });
