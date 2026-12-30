(() => {
  const $ = id => document.getElementById(id);
  const tabs = document.querySelectorAll("[data-panel]");
  const notice = $("notice");
  const secret = $("secret");

  function node(tag, text, className) {
    const element = document.createElement(tag);
    if (text !== undefined) element.textContent = text;
    if (className) element.className = className;
    return element;
  }

  // Only the invitation creation response contains the full code. Keep the
  // list, search and status filters on the public fields returned by GET.
  function records(kind, filterID, states) {
    const invites = kind === "invites";
    const table = $(kind), filter = $(filterID);
    const path = "/api/admin/" + kind;
    const headings = invites ? ["编号", "状态", "使用者", "操作"] : ["用户名", "账号状态", "操作"];
    const buttons = states.map((name, i) => {
      const button = node("button", name);
      button.append(node("span"));
      button.onclick = () => { selected = i; render(); };
      filter.append(button);
      return button;
    });
    let items = [], selected = 0, revision = 0, busy = false;

    function state(item) {
      if (!invites) return item.enabled ? 1 : 2;
      return item.username ? 2 : item.enabled ? 1 : 3;
    }

    function render() {
      const query = invites ? "" : $("user-search").value.trim().toLowerCase();
      const matches = items.filter(item => !query || item.username.toLowerCase().includes(query));
      const counts = states.map(() => 0);
      counts[0] = matches.length;
      for (const item of matches) counts[state(item)]++;
      buttons.forEach((btn, i) => {
        btn.setAttribute("aria-pressed", selected === i);
        btn.lastChild.textContent = counts[i];
      });
      const rows = selected ? matches.filter(item => state(item) === selected) : matches;
      if (!rows.length) {
        const text = !items.length ? (invites ? "还没有生成过邀请码" : "暂无普通用户")
          : invites ? "没有符合条件的邀请码" : "没有符合条件的用户";
        table.replaceChildren(node("p", text, "empty"));
        return;
      }

      const grid = node("table");
      const head = grid.createTHead().insertRow();
      for (const title of headings) head.append(node("th", title));
      const body = grid.createTBody();
      for (const item of rows) {
        const row = body.insertRow();
        const name = invites ? "INV-" + item.id : item.username;
        const status = state(item);
        const label = node("th", name);
        label.scope = "row";
        row.append(label);
        row.insertCell().append(node("span", states[status], "state" + (status === 1 ? " active" : "")));
        if (invites) row.insertCell().textContent = item.username || "—";
        const actions = row.insertCell();
        if (invites && !item.enabled) continue;
        const action = invites ? "撤销" : item.enabled ? "禁用" : "恢复";
        const button = node("button", action, "row-action");
        button.setAttribute("aria-label", action + " " + name);
        button.disabled = busy;
        button.onclick = async () => {
          if (busy) return;
          busy = true;
          notice.textContent = "";
          table.querySelectorAll("button").forEach(btn => btn.disabled = true);
          try {
            if (invites) await authAPI(path + "/revoke", { id: item.id });
            else await authAPI(path, { id: item.id, enabled: !item.enabled });
            await load();
          } catch (err) {
            if (!table.parentElement.hidden) notice.textContent = err.message;
          } finally {
            busy = false;
            table.querySelectorAll("button").forEach(btn => btn.disabled = false);
          }
        };
        actions.append(button);
      }
      table.replaceChildren(grid);
    }

    async function load(reset = false) {
      const token = ++revision;
      if (reset) {
        filter.hidden = true;
        table.replaceChildren(node("p", "正在加载…", "empty"));
      }
      try {
        const rows = await authAPI(path);
        if (token !== revision) return;
        items = rows;
        filter.hidden = false;
        render();
      } catch (err) {
        if (token !== revision) return;
        filter.hidden = true;
        table.replaceChildren(node("p", err.message, "empty"));
      }
    }
    if (!invites) $("user-search").oninput = () => { if (!filter.hidden) render(); };
    return { load, showAll() { selected = 0; } };
  }

  const invites = records("invites", "invite-filter", ["全部", "未使用", "已使用", "已撤销"]);
  const users = records("users", "user-filter", ["全部", "正常", "已禁用"]);

  for (const tab of tabs) {
    tab.onclick = () => {
      notice.textContent = "";
      for (const button of tabs) {
        if (button === tab) button.setAttribute("aria-current", "page");
        else button.removeAttribute("aria-current");
        $(button.dataset.panel).hidden = button !== tab;
      }
      window.scrollTo(0, 0);
      if (tab.dataset.panel === "accounts") users.load(true);
      if (tab.dataset.panel === "invite-panel") invites.load(true);
    };
  }

  $("create").onclick = async () => {
    $("create").disabled = true;
    notice.textContent = "";
    try {
      const result = await authAPI("/api/admin/invites", {});
      $("code").textContent = result.invite;
      $("copy-status").textContent = "";
      $("copy").textContent = "复制邀请码";
      secret.showModal();
      invites.showAll();
      await invites.load();
    } catch (err) {
      notice.textContent = err.message;
    } finally {
      $("create").disabled = false;
    }
  };
  $("copy").onclick = async () => {
    try {
      await navigator.clipboard.writeText($("code").textContent);
      $("copy").textContent = "已复制";
    } catch {
      $("copy-status").textContent = "无法自动复制，请选中上方邀请码手动复制。";
    }
  };
  $("close").onclick = () => secret.close();
  secret.onclose = () => { $("code").textContent = ""; };
  window.addEventListener("pagehide", () => { $("code").textContent = ""; });
})();
