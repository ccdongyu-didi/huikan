function setupPMCCPage(template, { $, apiRequest, money, navigateView }) {
  let pmccSelectedID = 0;
  let saving;
  return createPage(template, ({ signal, on, observe }) => {
    const pmccMoney = new Intl.NumberFormat("zh-CN", { style: "currency", currency: "USD" });
    let pmccData = { legs: [], strategies: [] };
    let pmccEditing;
    let pmccShortsToConfirm = new Map();
    let pmccPicked = new Set();
    let pmccCandidates = [];
    let pmccPageSize = 18;
    let pmccPane = "holdings";
    let pmccLoadVersion = 0;
    let pmccResidualVersion = 0;
    let pmccResidual, pmccResidualNotice = "";
    const pmccPaneButtons = [...$("#pmcc-panes").querySelectorAll("[data-pmcc-pane]")];
    function showPMCCPane(pane) {
      pmccPane = pane;
      const hasStrategy = Boolean(pmccSelected());
      $("#pmcc-panes").hidden = !hasStrategy;
      for (const button of pmccPaneButtons) {
        const selected = pane === button.dataset.pmccPane;
        button.setAttribute("aria-pressed", String(selected));
        $("#" + button.getAttribute("aria-controls")).hidden = !hasStrategy || !selected;
      }
      const status = pmccData.statuses?.[pmccSelectedID];
      updatePMCCScenario(pmccSelectedID, status?.snapshotDate || pmccData.targetDate, status, pane === "scenario" && !signal.aborted);
    }
    const updatePMCCScenario = setupPMCCScenario({ $, apiRequest, money, accountSeriesPath, signal, on, observe });

    const pmccLegs = () => new Map(pmccData.legs.map((leg) => [leg.id, leg]));
    const pmccSelected = () => pmccData.strategies.find(({id}) => id === pmccSelectedID);
    const pmccScopeKey = (leg) => JSON.stringify([leg.account, leg.asset]);
    const pmccSide = (leg) => leg.side === "long" ? "长腿" : "短腿";
    const pmccContract = (leg) => `${leg.asset} ${leg.expiration} Call ${leg.strike} · ${leg.quantity} 张`;

    function pmccRollCandidates(legs) {
      const openings = new Map();
      const shorts = legs.filter((leg) => leg.side === "short");
      for (const leg of shorts) {
        if (!openings.has(leg.date)) openings.set(leg.date, []);
        openings.get(leg.date).push(leg);
      }
      const candidates = [];
      for (const old of shorts) {
        for (const close of old.closes) {
          for (const next of openings.get(close.date) || []) {
            if (old.id === next.id || old.date > next.date || old.multiplier !== next.multiplier ||
                close.kind || close.quantity !== next.quantity || (old.strike === next.strike && old.expiration === next.expiration)) continue;
            candidates.push({ roll: { from: old.id, close: close.id, to: next.id }, old, close, next });
          }
        }
      }
      return candidates;
    }

    function pmccClosedQuantity(leg) {
      return leg.closes.reduce((sum, close) => sum + close.quantity, 0);
    }

    function pmccAmount(id, value) {
      const field = $(id);
      field.textContent = Number.isFinite(value) ? pmccMoney.format(value) : "—";
      field.classList.toggle("negative", value < 0);
      field.classList.toggle("positive", value > 0);
    }

    async function loadPMCC(selected = pmccSelectedID) {
      const version = ++pmccLoadVersion;
      // A strategy write can outlive the previous visit. Read only after it settles.
      if (saving) await saving.catch(() => {});
      if (signal.aborted || version !== pmccLoadVersion) return false;
      const status = $("#pmcc-status");
      $("#pmcc-new").disabled = true;
      status.hidden = false;
      status.textContent = "正在读取已归档的 Call 开仓和策略档案…";
      try {
        const data = await apiRequest("/api/pmcc", { signal });
        if (version !== pmccLoadVersion || signal.aborted) return false;
        pmccData = data;
        pmccSelectedID = pmccData.strategies.some(({id}) => id === selected) ? selected : pmccData.strategies[0]?.id || 0;
        const select = $("#pmcc-strategy");
        select.replaceChildren(...pmccData.strategies.map(({id, name}) => new Option(name, id)));
        select.value = String(pmccSelectedID);
        renderPMCC();
        return true;
      } catch {
        if (signal.aborted || version !== pmccLoadVersion) return false;
        status.textContent = "无法读取 PMCC 档案，请切换页面后重试。";
        return false;
      }
    }

    function renderPMCC() {
      const strategy = pmccSelected();
      const hasOpenings = pmccData.legs.some(({side}) => side === "long");
      $("#pmcc-title").textContent = strategy?.name || "持仓工作台";
      $("#pmcc-strategy").hidden = pmccData.strategies.length < 2;
      $("#pmcc-edit").hidden = !strategy || !hasOpenings;
      const create = $("#pmcc-new");
      create.disabled = !hasOpenings;
      create.classList.toggle("button-primary", !strategy);
      create.classList.toggle("button-secondary", Boolean(strategy));
      $("#pmcc-open-import").hidden = hasOpenings;
      $("#pmcc-account-summary").hidden = !strategy;
      $("#pmcc-account-label").hidden = !strategy;
      $("#pmcc-rolling").hidden = !strategy;
      $("#pmcc-timeline").hidden = !strategy;
      $("#pmcc-status").textContent = strategy ? "" : hasOpenings
        ? "新建档案后选择长期 Call，再确认属于这个组合的短腿。"
        : "暂无归档的 Long Call 开仓。可先回填 IBKR 成交历史。";
      $("#pmcc-status").hidden = Boolean(strategy);
      showPMCCPane(pmccPane);
      if (!strategy) return;
      const byID = pmccLegs();
      const legs = strategy.legs.map((id) => byID.get(id)).filter(Boolean);
      const first = legs[0];
      $("#pmcc-account-label").textContent = first
        ? `${first.asset} · 账户尾号 ${first.account.slice(-4)}`
        : "档案关联的开仓暂不可用";
      renderPMCCPosition(pmccData.statuses?.[strategy.id]);
      renderPMCCRolls(strategy, legs);
      renderPMCCTimeline(legs);
    }

    function renderPMCCOverview(status) {
      const target = pmccData.targetDate;
      const snapshot = status.snapshotDate;
      const holdings = status.holdings;
      const shorts = holdings.filter((leg) => leg.side === "short");
      const earliest = holdings.reduce((first, leg) => !first || leg.expiration < first.expiration ? leg : first, null);
      const reconciled = holdings.length > 0 && Number.isFinite(status.total);
      const issues = status.dataIssues || [];
      const action = $("#pmcc-data-action");
      const scope = issues.includes("settlement") ? "settlement" : issues.includes("snapshot") ? "snapshot"
        : issues.includes("trades") ? "trades" : "";
      action.hidden = !scope;
      action.dataset.scope = scope;
      action.textContent = {settlement: "补齐结算报表", snapshot: "前往同步持仓", trades: "补齐成交归档"}[scope] || "";

      const asOf = $("#pmcc-asof");
      const dates = [];
      if (snapshot) dates.push(`IBKR ${reconciled ? "已核对" : "快照"} ${snapshot}（美东）`);
      if (issues.includes("snapshot")) dates.push(snapshot ? `估值沿用该快照 · ${target} 快照待更新` : `目标 ${target} · 缺少快照`);
      if (snapshot && status.latestTrade > snapshot) dates.push(`${status.latestTrade} 成交或结算待纳入快照`);
      if (issues.includes("settlement")) dates.push("结算待核对");
      if (!dates.length && status.latestTrade) dates.push(`最近成交或结算 ${status.latestTrade}（美东）`);
      if (issues.includes("trades")) dates.push("成交待核对");
      const holdingStatuses = new Set(holdings.map(({status}) => status));
      const other = status.review.filter((message) => !holdingStatuses.has(message) && !message.includes("张短腿未找到"));
      asOf.textContent = [...dates, ...other].join(" · ");

      $("#pmcc-nearest-expiry").textContent = earliest?.expiration || "—";
      $("#pmcc-expiry-note").textContent = earliest
        ? `${pmccSide(earliest)} · ${earliest.days > 0 ? "剩 " + earliest.days + " 个自然日" : "到期日已结束"}` : "";
      const unassigned = (status.unassignedShorts || []).reduce((total, leg) => total + leg.quantity, 0);
      const validCoverage = shorts.length && status.state !== "待核对" && shorts.every((leg) => leg.days > 0);
      const covered = shorts.reduce((total, leg) => total + leg.covered, 0);
      const count = $("#pmcc-coverage-count");
      count.textContent = validCoverage ? `${covered} / ${status.shortQuantity} 张` : shorts.length ? "待核对" : unassigned ? "待归档" : "—";
      count.classList.toggle("negative", validCoverage && status.uncovered > 0);
      const note = validCoverage
        ? status.uncovered ? `${status.uncovered} 张未覆盖` : "按到期日与剩余张数匹配"
        : shorts.length || status.state === "待核对" ? "持仓记录待核对" : unassigned ? "" : "档案内暂无在持短腿";
      $("#pmcc-coverage-note").textContent = [note, unassigned ? `${unassigned} 张在持短腿待确认归属` : ""].filter(Boolean).join(" · ");
      $("#pmcc-confirm-shorts").hidden = unassigned === 0;
    }

    function renderPMCCResidual(status) {
      const controls = $("#pmcc-residual-controls");
      controls.hidden = !status?.holdings.length;
      if (controls.hidden) return;
      const perPosition = $("#pmcc-residual-mode").value === "position";
      const residuals = new Map((pmccResidual?.legs || []).map((leg) => [leg.id, leg]));
      const hasSnapshot = Boolean(status.snapshotDate);
      const values = new Map(status.holdings.map((leg) => {
        const scale = perPosition ? leg.quantity : 1;
        const record = residuals.get(leg.id);
        const fallback = hasSnapshot && Number.isFinite(leg.mark) ? leg.mark * leg.multiplier : undefined;
        const total = pmccResidual ? (record?.quantity === leg.quantity ? record.total : undefined) : fallback;
        return [leg.id, {leg, record, scale, total: total * scale}];
      }));
      const maximum = Math.max(0, ...[...values.values()].map(({total}) => Number.isFinite(total) ? total : 0));
      const legend = $("#pmcc-residual-legend");
      legend.replaceChildren();
      for (const [kind, label] of [["intrinsic", "内在价值"], ["time", "时间价值"], ["unknown", "构成待核对"]]) {
        const entry = document.createElement("span");
        entry.className = `pmcc-residual-key pmcc-residual-${kind}`;
        entry.textContent = label;
        legend.append(entry);
      }
      if ([...values.values()].some(({total}) => Number.isFinite(total))) {
        const extent = document.createElement("span");
        extent.textContent = `共用刻度 $0 – ${pmccMoney.format(maximum)}`;
        legend.append(extent);
      }

      $("#pmcc-holdings").querySelectorAll("[data-residual]").forEach((slot) => {
        const {leg, record, scale, total} = values.get(slot.dataset.residual);
        if (!Number.isFinite(total)) {
          slot.textContent = "残值待核对";
          return;
        }
        const previous = slot.querySelector("details");
        const focused = previous?.querySelector("summary") === document.activeElement;
        const details = document.createElement("details");
        details.open = previous?.open || false;
        const heading = document.createElement("summary");
        const label = document.createElement("span");
        const amountLabel = leg.side === "short" ? "估算回补成本" : "持仓市值";
        label.textContent = `${amountLabel} ${pmccMoney.format(total)}`;
        const track = document.createElement("span");
        track.className = "pmcc-residual-track";
        track.setAttribute("aria-hidden", "true");
        const known = Number.isFinite(record?.intrinsic) && Number.isFinite(record?.timeValue);
        const segments = known ? [["intrinsic", record.intrinsic * scale], ["time", record.timeValue * scale]] : [["unknown", total]];
        for (const [kind, value] of segments) {
          const segment = document.createElement("span");
          segment.className = `pmcc-residual-fill pmcc-residual-${kind}`;
          segment.style.width = `${maximum > 0 ? (100 * value / maximum).toFixed(5) : 0}%`;
          track.append(segment);
        }
        heading.append(label, track);
        if (!known) {
          const state = document.createElement("small");
          state.textContent = record?.reason || pmccResidualNotice || "构成待核对";
          heading.append(state);
        }
        const breakdown = document.createElement("dl");
        breakdown.className = "pmcc-residual-breakdown";
        for (const [name, value] of [
          ["内在价值", record?.intrinsic * scale], ["时间价值", record?.timeValue * scale],
          ["期权日终价", record?.mark ?? leg.mark], ["标的同日收盘价", pmccResidual?.spot], ["行权价", leg.strike]
        ]) {
          const term = document.createElement("dt");
          const field = document.createElement("dd");
          term.textContent = name;
          field.textContent = Number.isFinite(value) ? pmccMoney.format(value) : "待核对";
          breakdown.append(term, field);
        }
        const source = document.createElement("p");
        source.className = "panel-subtitle";
        source.textContent = `${status.snapshotDate}（美东） · 乘数 ${leg.multiplier} · 剩余 ${leg.quantity} 张`;
        details.append(heading, breakdown, source);
        slot.replaceChildren(details);
        if (focused) heading.focus({preventScroll: true});
      });
    }

    async function loadPMCCResidual(status) {
      const version = ++pmccResidualVersion;
      const id = pmccSelectedID;
      const date = status?.snapshotDate;
      pmccResidual = undefined;
      pmccResidualNotice = "正在读取残值构成…";
      renderPMCCResidual(status);
      if (!date || !status?.holdings.some(({mark}) => Number.isFinite(mark))) return;
      try {
        const params = new URLSearchParams({strategyId: id, date});
        const response = await apiRequest("/api/pmcc/residual?" + params, { signal });
        if (version !== pmccResidualVersion || id !== pmccSelectedID || date !== pmccData.statuses?.[id]?.snapshotDate ||
            response.strategyId !== id || response.date !== date || signal.aborted) return;
        pmccResidual = response.snapshotDate === status.snapshotDate ? response : {legs: []};
      } catch (error) {
        if (version !== pmccResidualVersion || signal.aborted) return;
        pmccResidualNotice = error.message;
      }
      renderPMCCResidual(status);
    }

    function renderPMCCPosition(status) {
      if (!status) return;
      $("#pmcc-state").textContent = status.state;
      $("#pmcc-state").classList.toggle("pmcc-warning", status.state === "待核对" || status.uncovered > 0);
      renderPMCCOverview(status);
      pmccAmount("#pmcc-total-pnl", status.total);
      pmccAmount("#pmcc-unrealized-pnl", status.unrealized);
      pmccAmount("#pmcc-realized-pnl", status.longRealized + status.shortRealized);
      $("#pmcc-realized-label").textContent = status.realizedPartial ? "已核对的实现盈亏" : "已实现";
      pmccAmount("#pmcc-short-cash", status.shortCash);
      pmccAmount("#pmcc-long-pnl", status.longRealized);
      pmccAmount("#pmcc-short-pnl", status.shortRealized);
      const panels = ["long", "short"].map((side) => {
        const holdings = status.holdings.filter((leg) => leg.side === side);
        const title = side === "long" ? "长腿" : "短腿";
        const quantity = side === "long" ? status.longQuantity : status.shortQuantity;
        const section = document.createElement("section");
        section.className = "pmcc-holding-panel";
        const heading = document.createElement("h3");
        const meta = document.createElement("span");
        heading.textContent = title;
        meta.textContent = quantity + " 张" + (side === "short" && status.uncovered ? ` · ${status.uncovered} 张待补覆盖` : "");
        if (side === "short" && status.uncovered) meta.className = "negative";
        heading.append(meta);
        section.append(heading);
        if (!holdings.length) {
          const empty = document.createElement("p");
          empty.className = "panel-subtitle";
          empty.textContent = "档案暂无剩余" + title;
          section.append(empty);
          return section;
        }
        const list = document.createElement("ul");
        list.className = "pmcc-list";
        for (const leg of holdings) {
          const row = document.createElement("li");
          const contract = document.createElement("strong");
          const details = document.createElement("span");
          const mark = document.createElement("span");
          const price = leg.mark == null ? "报价—" : "日终价 " + pmccMoney.format(leg.mark);
          contract.textContent = `${leg.expiration} Call ${leg.strike} · ${leg.quantity} 张`;
          const due = leg.days > 0 ? `剩 ${leg.days} 个自然日` : "到期日已结束";
          details.textContent = `${due} · 入场价 ${pmccMoney.format(leg.unitCost)}`;
          if (side === "short" && leg.days > 0 && leg.status !== "非标准乘数，待核对合约") {
            details.textContent += ` · 长腿覆盖 ${leg.covered}/${leg.quantity} 张`;
          }
          mark.textContent = leg.unrealized == null
            ? `${price} · ${leg.status}`
            : `${price} · 未实现 ${pmccMoney.format(leg.unrealized)}`;
          const residual = document.createElement("div");
          residual.className = "pmcc-residual";
          residual.dataset.residual = leg.id;
          row.append(contract, details, mark, residual);
          list.append(row);
        }
        section.append(list);
        return section;
      });
      $("#pmcc-holdings").replaceChildren(...panels);
      loadPMCCResidual(status);
    }

    function renderPMCCRolls(strategy, legs) {
      const all = pmccRollCandidates(legs);
      const confirmed = strategy.rolls || [];
      pmccCandidates = all.filter(({roll}) => !confirmed.some((existing) =>
        existing.to === roll.to || (existing.from === roll.from && existing.close === roll.close)));
      const shortcut = $("#pmcc-roll-shortcut");
      shortcut.hidden = pmccCandidates.length === 0;
      shortcut.textContent = `确认滚仓（${pmccCandidates.length} 个候选）`;
      $("#pmcc-roll-actions").hidden = !pmccCandidates.length;
      $("#pmcc-rolling").hidden = !pmccCandidates.length && !confirmed.length;
      const selector = $("#pmcc-roll-candidate");
      selector.replaceChildren(...pmccCandidates.map(({old, close, next}, index) =>
        new Option(`${close.date} · ${old.strike} / ${old.expiration} → ${next.strike} / ${next.expiration}`, index)));
      $("#pmcc-roll-status").textContent = pmccCandidates.length
        ? `${pmccCandidates.length} 个同日且同张数的候选。确认后会关联旧腿平仓和新腿开仓。`
        : "暂无可确认的滚仓候选。";
      const entries = confirmed.map((roll) => {
        const match = all.find((entry) => entry.roll.from === roll.from && entry.roll.close === roll.close && entry.roll.to === roll.to);
        const row = document.createElement("li");
        const heading = document.createElement("strong");
        const amounts = document.createElement("span");
        if (match) {
          const { old, close, next } = match;
          heading.textContent = `${close.date} · ${old.strike} / ${old.expiration} → ${next.strike} / ${next.expiration} · ${close.quantity} 张`;
          amounts.textContent = `滚仓净现金流 ${pmccMoney.format(close.cash + next.openCash)} · 旧腿已实现盈亏 ${pmccMoney.format(close.realized)}`;
        } else {
          heading.textContent = "归档变更后该滚仓暂无法核对";
        }
        const unlink = document.createElement("button");
        unlink.type = "button";
        unlink.className = "button-secondary";
        unlink.textContent = "解除关联";
        on(unlink, "click", () => updatePMCCRolls(strategy, confirmed.filter((item) => item !== roll)));
        row.append(heading, amounts, unlink);
        return row;
      });
      $("#pmcc-roll-list").replaceChildren(...entries);
    }

    function renderPMCCTimeline(legs) {
      const side = $("#pmcc-timeline-side").value;
      const events = legs.filter((leg) => side === "all" || side === leg.side).flatMap((leg) => [
        { leg, date: leg.date, kind: "开仓", cash: leg.openCash, quantity: leg.quantity },
        ...leg.closes.map((close) => ({
          leg, ...close, kind: { assignment: "指派", exercise: "行权", expiration: "到期" }[close.kind] || "平仓"
        }))
      ]).sort((a, b) => b.date.localeCompare(a.date) || Number(b.kind !== "开仓") - Number(a.kind !== "开仓"));
      const items = events.slice(0, pmccPageSize).map((event) => {
        const row = document.createElement("li");
        const title = document.createElement("strong");
        title.textContent = `${event.date} · ${pmccSide(event.leg)}${event.kind} · ${event.leg.asset} ${event.leg.expiration} Call ${event.leg.strike} · ${event.quantity} 张`;
        const details = document.createElement("span");
        const matched = pmccClosedQuantity(event.leg);
        const outcome = Number.isFinite(event.realized) ? "已实现 " + pmccMoney.format(event.realized)
          : `已匹配平仓 ${matched}/${event.leg.quantity} 张`;
        details.textContent = event.unpriced ? "来自券商结算记录 · 损益待核对"
          : `净现金流 ${pmccMoney.format(event.cash)} · ${outcome}`;
        row.append(title, details);
        if (event.executionId) {
          const evidence = document.createElement("span");
          evidence.textContent = "券商交易 ID " + event.executionId;
          row.append(evidence);
        }
        return row;
      });
      $("#pmcc-timeline-list").replaceChildren(...items);
      $("#pmcc-timeline-more").hidden = items.length >= events.length;
    }

    function pmccEligible(long, short) {
      const closedBefore = long.closes.filter((close) => close.date < short.date).reduce((sum, close) => sum + close.quantity, 0);
      return long.date <= short.date && long.expiration > short.expiration && closedBefore < long.quantity;
    }

    function renderPMCCChoices() {
      const scope = $("#pmcc-scope").value;
      const search = $("#pmcc-leg-search").value.trim().toLowerCase();
      const used = new Set(pmccData.strategies.filter(({id}) => id !== pmccEditing.id).flatMap(({legs}) => legs));
      const current = pmccData.legs.filter((leg) => pmccScopeKey(leg) === scope && !used.has(leg.id));
      const selectedLongs = current.filter((leg) => leg.side === "long" && pmccPicked.has(leg.id));
      const visible = current.filter((leg) => !search || `${leg.date} ${pmccContract(leg)}`.toLowerCase().includes(search));
      for (const side of ["long", "short"]) {
        const container = $(`#pmcc-${side}-candidates`);
        const rows = visible.filter((leg) => leg.side === side && (side === "long" || pmccPicked.has(leg.id) ||
          pmccShortsToConfirm.has(leg.id) || selectedLongs.some((long) => pmccEligible(long, leg))));
        if (side === "short") {
          rows.sort((a, b) => Number(pmccShortsToConfirm.has(b.id)) - Number(pmccShortsToConfirm.has(a.id)));
        }
        container.replaceChildren(...rows.map((leg) => {
          const label = document.createElement("label");
          const checkbox = document.createElement("input");
          checkbox.type = "checkbox";
          checkbox.dataset.legId = leg.id;
          checkbox.checked = pmccPicked.has(leg.id);
          const remaining = pmccShortsToConfirm.get(leg.id);
          if (remaining !== undefined && !checkbox.checked) {
            checkbox.disabled = !selectedLongs.some((long) => pmccEligible(long, leg));
          }
          const status = remaining === undefined ? "" : ` · 剩余 ${remaining} 张${checkbox.disabled ? " · 先选符合条件的长腿" : " · 待归档"}`;
          label.append(checkbox, `${leg.date} · ${pmccContract(leg)}${status}`);
          return label;
        }));
        if (!rows.length) container.textContent = side === "short" && !selectedLongs.length ? "先选择长期 Call。" : "没有符合条件的开仓。";
      }
      $("#pmcc-editor-status").textContent = `已选择 ${pmccPicked.size} 笔开仓`;
    }

    function openPMCCEditor(strategy = { id: 0, name: "", legs: [], rolls: [] }, pendingShorts = []) {
      pmccEditing = strategy;
      pmccShortsToConfirm = new Map(pendingShorts.map(({id, quantity}) => [id, quantity]));
      const byID = pmccLegs();
      pmccPicked = new Set(strategy.legs.filter((id) => byID.has(id)));
      const scopes = new Map();
      for (const leg of pmccData.legs) {
        if (leg.side === "long") scopes.set(pmccScopeKey(leg), `${leg.asset} · 账户尾号 ${leg.account.slice(-4)}`);
      }
      const selector = $("#pmcc-scope");
      selector.replaceChildren(...[...scopes].sort((a,b) => a[1].localeCompare(b[1])).map(([key, label]) => new Option(label, key)));
      const first = byID.get([...pmccPicked][0]);
      if (first) selector.value = pmccScopeKey(first);
      $("#pmcc-name").value = strategy.name;
      $("#pmcc-leg-search").value = "";
      renderPMCCChoices();
      if (pmccPicked.size !== strategy.legs.length) {
        $("#pmcc-editor-status").textContent += ` · ${strategy.legs.length - pmccPicked.size} 笔未找到，保存会移出档案`;
      }
      $("#pmcc-editor").showModal();
      if (pmccShortsToConfirm.size) $("#pmcc-short-candidates-title").focus();
    }

    async function savePMCC(strategy, status, closeEditor = false) {
      if (saving) return;
      try {
        saving = apiRequest("/api/pmcc", {
          method: "POST", headers: { "X-PMCC": "1" }, body: JSON.stringify(strategy)
        });
        const saved = await saving;
        if (signal.aborted) return;
        if (closeEditor) $("#pmcc-editor").close();
        loadPMCC(saved.id);
      } catch (error) {
        if (!signal.aborted) status.textContent = error.message;
      } finally {
        saving = undefined;
      }
    }

    function updatePMCCRolls(strategy, rolls) {
      return savePMCC({ ...strategy, rolls }, $("#pmcc-roll-status"));
    }

    on($("#pmcc-residual-mode"), "change", () => renderPMCCResidual(pmccData.statuses?.[pmccSelectedID]));
    on($("#pmcc-panes"), "click", (event) => {
      const button = event.target.closest("[data-pmcc-pane]");
      if (button) showPMCCPane(button.dataset.pmccPane);
    });
    on($("#pmcc-roll-shortcut"), "click", () => {
      showPMCCPane("history");
      $("#pmcc-roll-candidate").focus();
    });
    on($("#pmcc-new"), "click", () => openPMCCEditor());
    on($("#pmcc-edit"), "click", () => openPMCCEditor(pmccSelected()));
    on($("#pmcc-confirm-shorts"), "click", () => {
      const strategy = pmccSelected();
      if (strategy) openPMCCEditor(strategy, pmccData.statuses?.[strategy.id]?.unassignedShorts);
    });
    on($("#pmcc-editor-close"), "click", () => $("#pmcc-editor").close());
    on($("#pmcc-open-import"), "click", () => navigateView("import", "pmcc", {kind: "trades"}));
    on($("#pmcc-data-action"), "click", (event) => {
      const issue = event.currentTarget.dataset.scope;
      const ids = new Set(pmccSelected()?.legs || []);
      const account = pmccData.legs.find(({id}) => ids.has(id))?.account;
      navigateView("import", "pmcc", {
        kind: issue === "trades" ? "trades" : "positions",
        scope: {id: account}, upload: issue === "settlement"
      });
    });
    on($("#pmcc-strategy"), "change", (event) => {
      pmccLoadVersion++;
      pmccSelectedID = Number(event.target.value);
      pmccPageSize = 18;
      renderPMCC();
    });
    on($("#pmcc-scope"), "change", () => {
      pmccPicked.clear();
      renderPMCCChoices();
    });
    on($("#pmcc-leg-search"), "input", renderPMCCChoices);
    on($("#pmcc-form"), "change", (event) => {
      const id = event.target.dataset.legId;
      if (!id) return;
      if (event.target.checked) pmccPicked.add(id);
      else pmccPicked.delete(id);
      const checked = pmccPicked.size;
      if (pmccLegs().get(id).side === "long") {
        renderPMCCChoices();
        $("#pmcc-long-candidates").querySelector(`[data-leg-id="${id}"]`)?.focus({preventScroll:true});
      }
      $("#pmcc-editor-status").textContent = `已选择 ${checked} 笔开仓`;
    });
    on($("#pmcc-form"), "submit", (event) => {
      event.preventDefault();
      const legs = [...pmccPicked];
      const rolls = (pmccEditing.rolls || []).filter(({from, to}) => pmccPicked.has(from) && pmccPicked.has(to));
      savePMCC({ id: pmccEditing.id, name: $("#pmcc-name").value, legs, rolls }, $("#pmcc-editor-status"), true);
    });
    on($("#pmcc-roll-confirm"), "click", () => {
      const candidate = pmccCandidates[Number($("#pmcc-roll-candidate").value)];
      if (!candidate) return;
      const strategy = pmccSelected();
      updatePMCCRolls(strategy, [...(strategy.rolls || []), candidate.roll]);
    });
    function refreshPMCCTimeline() {
      const byID = pmccLegs();
      renderPMCCTimeline(pmccSelected().legs.map((id) => byID.get(id)).filter(Boolean));
    }

    on($("#pmcc-timeline-side"), "change", () => {
      pmccPageSize = 18;
      refreshPMCCTimeline();
    });
    on($("#pmcc-timeline-more"), "click", () => {
      pmccPageSize += 18;
      refreshPMCCTimeline();
    });

    $("#pmcc-view").hidden = false;
    showPMCCPane("holdings");
    loadPMCC();
    return loadPMCC;
  });
}
