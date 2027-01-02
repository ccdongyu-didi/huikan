// All secrets stay in the current form only until submission. The server sends
// presence flags and a revision, so leaving a field blank can preserve it.
window.createFlexConnection = function createFlexConnection(api, changed) {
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
    ++generation;
    revision = status = null;
    clearFields();
    controls();
  }
  return {load, stop, clearFields, report, configured, available, label, ready: () => Boolean(status)};
};
