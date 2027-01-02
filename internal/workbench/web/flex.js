// All secrets stay in the current form only until submission. The server sends
// presence flags and a revision, so leaving a field blank can preserve it.
window.createFlexConnection = function createFlexConnection(api, changed, fillGap) {
  const el = id => document.getElementById("flex-" + id);
  const form = el("form");
  const fields = [...form.querySelectorAll("[data-flex-field]")];
  const clears = [...form.querySelectorAll("[data-flex-clear]")];
  const reports = [...form.querySelectorAll("[data-flex-kind]")];
  const path = "/api/ibkr/flex-config";
  let status, revision, generation = 0;
  let saving = false, stopped = false, stale = false, editing = false;

  const report = kind => status?.reports?.[kind];
  const configured = kind => Boolean(report(kind)?.configured);
  const available = () => Object.values(status?.reports || {}).some(item => item.configured);
  const label = kind => {
    if (status?.state === "unavailable") return "连接不可用";
    if (!configured(kind)) return "未配置";
    if (status.state === "legacy") return "待迁移";
    return report(kind).verified ? "已验证" : "待验证";
  };

  const planPath = "/api/ibkr/schedule";
  const toggle = el("schedule-toggle");
  const update = el("schedule-update");
  const names = {trades: "成交", nav: "账户净值", cash: "资金流水", positions: "日终持仓"};
  const phases = {running: "同步中", done: "已到齐", waiting: "等待同步", paused: "需处理"};
  const ny = new Intl.DateTimeFormat("zh-CN", {timeZone: "America/New_York", dateStyle: "short", timeStyle: "short", hourCycle: "h23"});
  const timeText = date => date ? ny.format(new Date(date)) : "暂无";
  const accounts = rows => (rows || []).map(r => [r.account, r.currency].filter(Boolean).join(" ")).join("、");
  let plan, planRequest = 0, changing = false, planTimer;

  function planMessage(text, error = false) {
    const box = el("schedule-feedback");
    box.textContent = text;
    box.hidden = !text;
    box.classList.toggle("negative", error);
  }

  function renderPlan(data) {
    plan = data;
    const ready = plan.reports.filter(r => r.verified);
    const active = plan.reports.filter(r => r.included);
    const paused = active.find(r => r.status === "paused");
    const waiting = active.find(r => r.status === "waiting");
    const working = active.some(r => r.status === "running");
    const next = plan.nextAttemptAt && "下次检查 " + timeText(plan.nextAttemptAt) + " 纽约时间";
    const latest = active.every(r => r.through) && active.map(r => r.through).sort()[0];
    const state = !plan.enabled ? "自动同步已关闭" : paused ? names[paused.kind] + " · " + paused.reason :
      working ? "正在同步" : waiting ? names[waiting.kind] + " · " + (waiting.reason || "等待同步") :
      plan.gapCount ? "最新数据已到齐" : "自动同步正常";
    const summary = [state, plan.enabled && plan.complete + "/" + plan.total, latest && "实际至 " + latest,
      plan.gapCount && "历史待补 " + plan.gapCount + " 项", next].filter(Boolean).join(" · ");
    el("schedule-state").textContent = plan.enabled ? summary :
      plan.reason || (ready.length ? "已关闭 · 可开启 " + ready.length + " 项，请核对范围并重新确认" : "已关闭 · 请先手动同步，验证报表范围");
    el("schedule-times").textContent = "纽约时间 · 上次尝试 " + timeText(plan.lastAttemptAt) + " · 下次检查 " + timeText(plan.nextAttemptAt);
    toggle.textContent = plan.enabled ? "关闭自动同步" : "开启自动同步";
    toggle.setAttribute("aria-checked", String(plan.enabled));
    toggle.disabled = !plan.enabled && !ready.length;
    update.hidden = !plan.enabled || !ready.length || (!paused && ready.length === active.length &&
      ready.every(r => r.included && accounts(r.accounts) === accounts(r.authorized)));
    update.disabled = false;
    for (const id of ["schedule-brief", "schedule-summary"]) {
      el(id).textContent = summary;
      el(id).hidden = !plan.enabled;
    }
    const items = el("schedule-items"), progress = el("schedule-progress");
    items.replaceChildren();
    progress.replaceChildren();
    for (const r of plan.reports) {
      const row = document.createElement("li"), name = document.createElement("strong"), scope = document.createElement("span");
      name.textContent = names[r.kind];
      const validation = r.verified ? "可确认 " + accounts(r.accounts) : r.configured ? "待验证" : "未配置";
      scope.textContent = r.included ? ["已纳入 " + accounts(r.authorized), r.reason,
        accounts(r.accounts) !== accounts(r.authorized) && validation].filter(Boolean).join(" · ") : validation;
      row.append(name, scope);
      items.append(row);
      if (!r.included) continue;
      const line = document.createElement("div");
      line.textContent = [names[r.kind], phases[r.status], r.target && "目标 " + r.target,
        r.through ? "实际至 " + r.through : "暂无回执", r.reason].filter(Boolean).join(" · ");
      progress.append(line);
      if (r.actual?.length > 1) {
        const dates = document.createElement("div");
        dates.textContent = r.actual.map(row => accounts([row]) + " " + (row.through || "暂无回执")).join(" · ");
        progress.append(dates);
      }
      if (r.review) {
        const note = document.createElement("div");
        note.textContent = r.review.from + " 至 " + r.review.to + " 适用范围待核实，可按日期手动验证。";
        progress.append(note);
      }
      if (!r.gaps?.length) continue;
      const details = document.createElement("details"), title = document.createElement("summary");
      title.textContent = names[r.kind] + "待补 " + r.gaps.length + " 项";
      details.append(title);
      details.addEventListener("toggle", () => {
        if (!details.open || details.childElementCount > 1) return;
        for (const gap of r.gaps) {
          const item = document.createElement("div"), button = document.createElement("button");
          item.textContent = [gap.date, accounts(gap.accounts), gap.reason,
            gap.nextAttemptAt && "下次 " + timeText(gap.nextAttemptAt) + " 纽约时间"].filter(Boolean).join(" · ");
          button.type = "button";
          button.className = "leaps-link";
          button.textContent = "按日期补齐";
          button.onclick = () => fillGap(r.kind, {from: gap.date, to: gap.date});
          item.append(button);
          details.append(item);
        }
      });
      progress.append(details);
    }
    clearTimeout(planTimer);
    if (plan.enabled) planTimer = setTimeout(loadSchedule, working ? 5000 : 60000);
  }

  async function loadSchedule() {
    if (stopped || changing) return;
    const request = ++planRequest;
    try {
      const data = await api(planPath);
      if (request === planRequest && !stopped) renderPlan(data);
    } catch (error) {
      if (request !== planRequest || stopped) return;
      toggle.disabled = update.disabled = true;
      el("schedule-state").textContent = "暂时无法读取计划，请刷新核对。";
      el("schedule-brief").hidden = el("schedule-summary").hidden = true;
      el("schedule-progress").replaceChildren();
    }
  }

  async function changePlan(enabled) {
    if (!plan || changing || stopped) return;
    const list = plan.reports.filter(r => r.verified).map(r => names[r.kind] + " · " + accounts(r.accounts)).join("\n");
    if (!confirm(enabled ? "确认以下全部账户的自动同步范围？退出登录后仍会运行。\n" + list :
        "关闭自动同步并取消进行中的自动请求？已保存的数据和历史会保留。")) return;
    ++planRequest;
    clearTimeout(planTimer);
    changing = toggle.disabled = update.disabled = true;
    const headers = {"X-Schedule-Revision": plan.revision};
    if (enabled) headers["X-Flex-Revision"] = plan.flexRevision;
    try {
      const data = await api(planPath, {method: "PUT", headers, body: JSON.stringify({enabled})});
      if (stopped) return;
      renderPlan(data);
      planMessage(enabled ? "已确认自动同步范围。" : "自动同步已关闭。");
    } catch (error) {
      if (!stopped) planMessage(error.message + " 请刷新计划后核对。", true);
    } finally {
      changing = false;
    }
  }
  toggle.onclick = () => changePlan(!plan.enabled);
  update.onclick = () => changePlan(true);
  el("schedule-reload").onclick = () => { planMessage(""); loadSchedule(); };

  function clearFields() {
    form.reset();
    for (const input of fields) {
      input.value = "";
      input.disabled = false;
    }
    editing = false;
  }

  function feedback(message = "", error = false) {
    const box = el("feedback");
    box.textContent = message;
    box.hidden = !message;
    box.classList.toggle("negative", error);
  }

  function controls() {
    const locked = stopped || saving || stale || revision == null;
    const readonly = locked || !status?.canSave;
    el("fields").disabled = readonly;
    el("save").disabled = readonly;
    el("delete").disabled = locked;
    el("reload").disabled = saving || stopped;
    if (el("migrate")) el("migrate").disabled = readonly;
  }

  function render() {
    const saved = status.state === "connected";
    const legacy = status.state === "legacy";
    const count = Object.values(status.reports).filter(item => item.configured).length;
    const title = {
      unconfigured: "尚未配置 Flex 连接",
      disconnected: "连接已断开",
      connected: "已保存连接 · " + count + " 项已配置",
      unavailable: "连接不可用",
      legacy: "现有连接待迁移 · " + count + " 项已配置",
      "legacy-invalid": "现有连接需要检查"
    }[status.state];
    const note = status.message || (saved
      ? "只有成功同步过的报表才会标为已验证。下方日期表示实际数据覆盖。"
      : legacy ? "现有连接仍可同步。请在管理连接中确认迁移，或完整填写新连接。"
      : "配置至少一项报表即可在线同步。也可以直接上传 XML，已导入的数据会保留。");
    el("overview-state").textContent = title;
    el("overview-note").textContent = note;
    el("state").textContent = title + (saved ? "。留空保留原值，勾选移除可停用单项。" : "");
    el("instructions").textContent = saved ? "仅填写需要更改的项目" : "填写 Token 和至少一项 Query ID";
    el("save").textContent = saved ? "保存修改" : "保存连接";
    el("delete").hidden = !saved && status.state !== "unavailable";
    if (el("legacy")) el("legacy").hidden = !legacy;
    el("warning").hidden = !status.message;
    el("warning").textContent = status.message || "";
    el("token").placeholder = saved ? "已保存，留空保留" : "填写数字 Token";
    el("navCurrency").placeholder = saved && status.hasCurrency ? "已保存，留空保留" : "如 USD";
    const removable = new Set();
    if (saved && status.hasCurrency) removable.add("navCurrency");
    for (const row of reports) {
      const kind = row.dataset.flexKind;
      const state = row.querySelector(".flex-report-state");
      state.textContent = label(kind);
      state.dataset.status = configured(kind) ? (report(kind).verified ? "verified" : "pending") : "";
      const input = row.querySelector("[data-flex-field]");
      input.placeholder = saved && configured(kind) ? "已保存，留空保留" : "选填数字 ID";
      if (saved && configured(kind)) removable.add(input.dataset.flexField);
    }
    for (const check of clears) check.closest("label").hidden = !removable.has(check.dataset.flexClear);
    controls();
    changed();
  }

  async function load(force = false) {
    if (stopped || saving || (!force && (editing || stale))) return;
    const request = ++generation;
    try {
      const next = await api(path);
      if (request !== generation || stopped || editing) return;
      status = next;
      revision = status.revision;
      stale = false;
      render();
      loadSchedule();
    } catch (error) {
      if (request !== generation || stopped) return;
      revision = null;
      status = null;
      controls();
      el("state").textContent = el("overview-state").textContent = "暂时无法读取连接，请刷新状态。";
      el("overview-note").textContent = "";
      feedback(error.message, true);
      changed();
    }
  }

  async function submit(method, patch) {
    if (stopped || saving || stale || revision == null) return;
    const migrate = method === "POST";
    const request = { method, headers: { "X-Flex-Revision": revision } };
    if (patch) request.body = JSON.stringify(patch);
    ++generation;
    saving = true;
    clearFields();
    controls();
    feedback("正在提交…");
    try {
      await api(path + (migrate ? "/migrate" : ""), request);
      if (stopped) return;
      revision = null;
      feedback(method === "DELETE" ? "已删除连接。历史数据和运行记录已保留。"
        : (migrate ? "已迁移连接。" : "已保存连接。") + "请同步报表，核对账户、日期和实际覆盖。");
    } catch (error) {
      if (stopped) return;
      stale = error.status === 409 && !error.message.includes("正在同步");
      if (stale) revision = null;
      feedback(stale ? "连接已变化，请刷新状态，核对后重新填写。此次操作未执行。" : error.message, true);
    } finally {
      saving = false;
      controls();
      if (!stopped && !stale) await load();
    }
  }

  form.addEventListener("input", () => { editing = true; feedback(); });
  for (const check of clears) check.addEventListener("change", () => {
    const input = el(check.dataset.flexClear);
    input.value = "";
    input.disabled = check.checked;
  });
  form.addEventListener("submit", event => {
    event.preventDefault();
    if (el("save").disabled) return;
    const patch = {};
    for (const input of fields) {
      const key = input.dataset.flexField;
      const value = input.value.trim();
      if (!value || input.disabled) continue;
      if (key === "navCurrency" ? !/^[a-zA-Z]{3}$/.test(value) : !/^[0-9]+$/.test(value)) {
        feedback(key === "navCurrency" ? "备用基础币种须为三个英文字母。" : "Token 和 Query ID 只允许填写数字。", true);
        input.focus();
        return;
      }
      patch[key] = value;
    }
    for (const check of clears) if (check.checked) patch[check.dataset.flexClear] = "";
    if (!Object.keys(patch).length) return feedback("请填写要保存的连接信息。", true);
    const saved = status.state === "connected";
    if (!saved && !patch.token) return feedback("请填写 Flex Token。", true);
    if (!reports.some(row => {
      const key = row.querySelector("[data-flex-field]").dataset.flexField;
      return patch[key] ?? (saved && configured(row.dataset.flexKind));
    })) return feedback("请至少保留一项 Query ID。要断开连接，请使用删除连接。", true);
    if (status.state === "legacy" && !confirm("使用新填写的连接替代现有配置？保存后将忽略原部署配置。")) return;
    submit("PUT", patch);
  });
  el("migrate")?.addEventListener("click", () => {
    if (confirm("将当前有效的 Flex 设置加密保存到本人的管理员库？确认后不会再读取原部署配置。")) submit("POST");
  });
  el("delete").addEventListener("click", () => {
    if (confirm("删除本人保存的 Flex 连接？凭据将被清除，历史数据和运行记录会保留。再次同步需重新配置。")) submit("DELETE");
  });
  el("reload").addEventListener("click", () => {
    clearFields();
    feedback();
    revision = null;
    controls();
    load(true);
  });

  function stop() {
    stopped = true;
    ++planRequest;
    clearTimeout(planTimer);
    ++generation;
    revision = status = null;
    clearFields();
    controls();
  }
  return {load, loadSchedule, stop, clearFields, report, configured, available, label, ready: () => Boolean(status)};
};
