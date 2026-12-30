    (() => {
      const member = document.documentElement.dataset.member === "true";
      const demo = document.documentElement.dataset.demo === "true";
      const guest = document.documentElement.dataset.guest === "true";
      let sessionEnded = false;
      const STORAGE_KEY = "huikan.trade-journal.v1";
      const $ = (selector) => document.querySelector(selector);
      const escapeHTML = (value) => String(value).replace(/[&<>"']/g, (char) => ({
        "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;"
      })[char]);
      const money = (value) => `${value < 0 ? "−" : ""}$${Math.abs(value).toLocaleString("en-US", { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`;
      const pnlPercent = new Intl.NumberFormat("zh-CN", { style: "percent", minimumFractionDigits: 2, maximumFractionDigits: 2, signDisplay: "exceptZero" });
      const formatUSD = (value) => `$${Number(value).toLocaleString("en-US", { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`;
      const hasOptionDetails = (trade) => ["call", "put"].includes(trade.optionType) &&
        Number.isFinite(trade.strike) && trade.strike > 0 &&
        typeof trade.expiration === "string" && trade.expiration !== "" &&
        Number.isFinite(trade.multiplier) && trade.multiplier > 0;
      const calcPnl = (trade) => {
        if (trade.lots || Number.isFinite(trade.netPnL)) return trade.netPnL ?? null;
        if (!hasOptionDetails(trade)) return null;
        if (Number.isFinite(trade.ibkrRealized)) return trade.ibkrRealized;
        const premiumChange = trade.side === "long" ? trade.exit - trade.entry : trade.entry - trade.exit;
        return premiumChange * trade.quantity * trade.multiplier - trade.fees;
      };
      const localDateString = () => {
        const now = new Date();
        return new Date(now.getTime() - now.getTimezoneOffset() * 60000).toISOString().slice(0, 10);
      };
      let tradesLoaded = false;
      let trades = [];
      let tradePage = 1;
      const expandedClosings = new Set();
      let tradeSort = { field: "date", descending: true };
      let editingTradeId = null;
      let serverError = "";
      let toastTimer;

      async function apiRequest(path, options = {}) {
        // Guest tabs stay independent of sign-in, even if another tab has a session.
        if (guest) {
          path = "/guest" + path;
          options = { ...options, credentials: "omit", headers: { ...options.headers, "X-Workspace": "guest" } };
        }
        let response;
        try {
          response = await fetch(path, {
            ...options,
            headers: { Accept: "application/json", ...(options.body instanceof FormData ? {} : { "Content-Type": "application/json" }), ...options.headers }
          });
        } catch (error) {
          throw new Error("无法连接 Go 服务端。请先在项目目录运行 go run .，然后刷新页面。", { cause: error });
        }
        const payload = response.status === 204 ? null : await response.json().catch(() => null);
        if (!response.ok) throw Object.assign(new Error(payload?.error || `服务端请求失败（${response.status}）`), {status: response.status});
        return payload;
      }

      async function migrateLegacyRecords() {
        let stored;
        try {
          stored = localStorage.getItem(STORAGE_KEY);
        } catch (error) {
          console.error("读取旧版本地记录失败：", error);
          showToast("无法读取旧版浏览器数据，原数据未更改。");
          return;
        }
        if (stored === null) return;
        try {
          const legacyTrades = JSON.parse(stored);
          if (!Array.isArray(legacyTrades)) throw new Error("本地记录格式不正确");
          if (legacyTrades.some((trade) => !hasOptionDetails(trade))) {
            throw new Error("旧版记录缺少期权类型、行权价、到期日或合约乘数，原数据已保留且未导入");
          }
          const currentTrades = await apiRequest("/api/trades");
          const existingIds = new Set(currentTrades.map((trade) => trade.id));
          for (const trade of legacyTrades) {
            if (!trade || typeof trade.id !== "string") throw new Error("旧记录缺少有效 ID");
            if (existingIds.has(trade.id)) continue;
            await apiRequest(`/api/trades/${encodeURIComponent(trade.id)}`, {
              method: "PUT",
              body: JSON.stringify(trade)
            });
            existingIds.add(trade.id);
          }
          localStorage.removeItem(STORAGE_KEY);
          if (legacyTrades.length) showToast(`已将 ${legacyTrades.length} 笔旧记录迁移到 MySQL。`);
        } catch (error) {
          console.error("迁移旧版本地记录失败：", error);
          showToast(`旧版记录未能全部迁移，原数据已保留：${error.message}`);
        }
      }

      async function initialize() {
        if (!guest) loadIBKRSyncStatus();
        try {
          if (!member) await migrateLegacyRecords();
          trades = await apiRequest("/api/trades");
          tradesLoaded = true;
          serverError = "";
          render();
        } catch (error) {
          console.error("加载交易记录失败：", error);
          tradesLoaded = true;
          serverError = guest ? "模拟数据暂时不可用，请稍后刷新重试。" : "无法连接 Go 服务端。请先在项目目录运行 go run .，然后刷新页面。";
          render();
          showToast(serverError);
        }
      }

      function showToast(message) {
        const toast = $("#toast");
        toast.textContent = message;
        toast.classList.add("show");
        clearTimeout(toastTimer);
        toastTimer = setTimeout(() => toast.classList.remove("show"), 2600);
      }

      function formatDate(dateString) {
        const date = new Date(`${dateString}T00:00:00`);
        return new Intl.DateTimeFormat("zh-CN", { month: "2-digit", day: "2-digit" }).format(date);
      }

      function renderStats() {
        const sorted = [...trades].sort((a, b) => a.date.localeCompare(b.date));
        const optionTrades = sorted.filter(hasOptionDetails);
        const legacyCount = trades.length - optionTrades.length;
        const pnls = optionTrades.map(calcPnl);
        const total = pnls.reduce((sum, pnl) => sum + pnl, 0);
        const winners = pnls.filter((pnl) => pnl > 0);
        const losers = pnls.filter((pnl) => pnl < 0);
        const grossWin = winners.reduce((sum, pnl) => sum + pnl, 0);
        const grossLoss = Math.abs(losers.reduce((sum, pnl) => sum + pnl, 0));
        $("#total-pnl").textContent = money(total);
        $("#total-pnl").className = `stat-value ${total > 0 ? "positive" : total < 0 ? "negative" : ""}`;
        $("#total-caption").textContent = optionTrades.length
          ? `${winners.length} 盈利 · ${losers.length} 亏损 · 美元计价，已扣手续费${legacyCount ? ` · ${legacyCount} 笔旧版记录未计入` : ""}`
          : legacyCount ? `${legacyCount} 笔旧版记录未计入期权统计` : "美元计价 · 扣除手续费后的已平仓结果";
        const winRate = optionTrades.length ? winners.length / optionTrades.length * 100 : 0;
        $("#win-rate").textContent = `${Math.round(winRate)}%`;
        $("#win-caption").textContent = `${winners.length} 笔盈利 / ${optionTrades.length} 笔已完成期权`;
        const averageWin = winners.length ? grossWin / winners.length : 0;
        const averageLoss = losers.length ? grossLoss / losers.length : 0;
        $("#profit-factor").textContent = averageLoss ? (averageWin / averageLoss).toFixed(2) : averageWin ? "∞" : "—";
        $("#trade-count").textContent = String(optionTrades.length);
        $("#streak-caption").textContent = optionTrades.length ? `${winners.length} 笔盈利交易` : "开始记录你的交易";
        const feeTrades = optionTrades.filter((trade) => !Number.isFinite(trade.ibkrRealized) && Number.isFinite(trade.fees));
        const netFees = feeTrades.reduce((sum, trade) => sum + trade.fees, 0);
        const unitemized = optionTrades.length - feeTrades.length;
        $("#total-fees").textContent = feeTrades.length ? money(Math.abs(netFees) < 0.005 ? 0 : netFees) : "—";
        $("#fees-caption").textContent = unitemized
          ? "已按返佣净额统计 · " + unitemized + " 笔无费用明细"
          : "已平仓期权 · 扣减返佣";
      }

      function tradePnLRatio(trade, pnl = calcPnl(trade)) {
        const premium = trade.lots ? trade.openingPremium : trade.entry * trade.quantity * trade.multiplier;
        if (pnl === null || !Number.isFinite(premium) || premium <= 0) return null;
        const ratio = pnl / premium;
        return Number.isFinite(ratio) ? ratio : null;
      }

      function holdingDays(trade) {
        if (!trade.openDate || !trade.date) return null;
        const days = (Date.parse(trade.date) - Date.parse(trade.openDate)) / 86400000;
        return Number.isInteger(days) && days >= 0 ? days : null;
      }

      const tradeSortValues = {
        asset: (trade) => trade.asset,
        side: (trade) => trade.side,
        openDate: (trade) => trade.openDate || null,
        date: (trade) => trade.date,
        holdingDays,
        entry: (trade) => trade.entry ?? null,
        quantity: (trade) => trade.quantity,
        pnl: calcPnl,
        ratio: tradePnLRatio,
        rating: (trade) => trade.rating || null,
        note: (trade) => (trade.reviewNote ?? trade.note) || null
      };

      function sortTrades(records, { field, descending }) {
        const valueFor = tradeSortValues[field];
        return records.map((trade) => ({ trade, value: valueFor(trade) })).sort((a, b) => {
          if (a.value === null && b.value !== null) return 1;
          if (b.value === null && a.value !== null) return -1;
          const comparison = typeof a.value === "number" ? a.value - b.value
            : (a.value ?? "").localeCompare(b.value ?? "", "zh-CN");
          return comparison * (descending ? -1 : 1) || b.trade.date.localeCompare(a.trade.date);
        }).map(({ trade }) => trade);
      }

      function openingOrderKey(lot) {
        return lot.openedAt || (lot.openDate ? lot.openDate + "T~" : "~");
      }

      function groupClosedTrades(records) {
        const closings = new Map();
        const rows = [];
        for (const trade of records) {
          if (!trade.ibkrCloseId) {
            rows.push([trade]);
            continue;
          }
          if (!closings.has(trade.ibkrCloseId)) {
            const lots = [];
            closings.set(trade.ibkrCloseId, lots);
            rows.push(lots);
          }
          closings.get(trade.ibkrCloseId).push(trade);
        }
        return rows.map((lots) => {
          const first = lots[0];
          if (lots.length === 1) return first;
          lots.sort((a, b) => {
            const left = openingOrderKey(a);
            const right = openingOrderKey(b);
            return left < right ? -1 : left > right ? 1 : 0;
          });
          const quantity = lots.reduce((sum, lot) => sum + lot.quantity, 0);
          const amounts = lots.map(calcPnl);
          const openingPremium = lots.reduce((sum, lot) => sum + lot.entry * lot.quantity * lot.multiplier, 0);
          const weightedPrice = (field) => lots.reduce((sum, lot) => sum + lot[field] * lot.quantity, 0) / quantity;
          return {
            ...first, lots, quantity, openingPremium,
            openDate: lots.every((lot) => lot.openDate === first.openDate) ? first.openDate : "",
            entry: weightedPrice("entry"), exit: weightedPrice("exit"),
            netPnL: amounts.every(Number.isFinite) ? amounts.reduce((sum, n) => sum + n, 0) : null,
            note: [...new Set(lots.map((lot) => lot.note).filter(Boolean))].join(" / ")
          };
        });
      }

      let ibkrBatchClosings;
      let drawdownTradeRange;
      let currentView = "journal";

      function filteredTrades() {
        const query = $("#trade-search").value.trim().toLocaleLowerCase();
        const side = $("#side-filter").value;
        const result = $("#result-filter").value;
        const tagFilter = $("#tag-filter").value;
        const filtered = groupClosedTrades(trades)
          .filter((trade) => currentView !== "trades" || !ibkrBatchClosings || ibkrBatchClosings.has(trade.ibkrCloseId))
          .filter((trade) => currentView !== "trades" || !drawdownTradeRange ||
            (trade.date >= drawdownTradeRange.from && trade.date <= drawdownTradeRange.to &&
              (!drawdownTradeRange.keys || drawdownTradeRange.keys.has(reviewTradeKey(trade))) &&
              (!drawdownTradeRange.ids || drawdownTradeRange.ids.has(trade.ibkrCloseId))))
          .filter(trade => !tagFilter || (tagFilter === "none" ? !trade.tags?.length :
            trade.tags?.some(tag => tag.kind === tagFilter || tagKey(tag) === tagFilter)))
          .filter((trade) => side === "all" || trade.side === side)
          .filter((trade) => {
            const pnl = calcPnl(trade);
            return result === "all" || (pnl !== null && result === "win" && pnl > 0) ||
              (pnl !== null && result === "loss" && pnl < 0) || (pnl !== null && result === "flat" && pnl === 0);
          })
          .filter((trade) => !query || `${trade.asset} ${trade.market} ${trade.optionType} ${trade.strike} ${trade.expiration} ${trade.reviewNote ?? ""} ${trade.note} ${tagText(trade, "improve")} ${tagText(trade, "repeat")}`.toLocaleLowerCase().includes(query));
        const rank = currentView === "trades" && drawdownTradeRange?.rank;
        if (rank) return filtered.sort((a,b) => rank.get(reviewTradeKey(a)) - rank.get(reviewTradeKey(b)));
        return sortTrades(filtered, tradeSort);
      }

      function renderTrades(resetScroll = false) {
        updateTagFilter();
        if (resetScroll) $("#trade-scroll").scrollTop = 0;
        const ranked = currentView === "trades" && drawdownTradeRange?.rank;
        $("#trade-head th[aria-sort]")?.removeAttribute("aria-sort");
        const column = ranked ? (drawdownTradeRange.resultSort==="recent" ? "date" : "pnl") : tradeSort.field;
        const descending = ranked ? drawdownTradeRange.resultSort!=="largest_loss" : tradeSort.descending;
        $('#trade-head [data-sort="'+column+'"]')?.parentElement.setAttribute("aria-sort", descending?"descending":"ascending");
        const filtered = filteredTrades();
        const pageSize = Number($("#trade-page-size").value);
        const pageCount = Math.ceil(filtered.length / pageSize);
        tradePage = Math.max(1, Math.min(tradePage, pageCount));
        const start = (tradePage - 1) * pageSize;
        const page = filtered.slice(start, start + pageSize);
        $("#visible-count").textContent = page.length
          ? `显示第 ${start + 1}–${start + page.length} 笔，共 ${filtered.length} 笔`
          : "显示 0 笔";
        $("#trade-page-status").textContent = pageCount ? `第 ${tradePage} / ${pageCount} 页` : "0 页";
        $("#trade-prev-page").disabled = tradePage === 1;
        $("#trade-next-page").disabled = tradePage >= pageCount;
        $("#empty-state").hidden = filtered.length !== 0;
        $("#empty-state").innerHTML = serverError
          ? escapeHTML(serverError)
          : currentView === "trades" && drawdownTradeRange ? "该日期区间内没有符合筛选条件的平仓。"
          : "还没有符合条件的交易记录。<br>添加一笔交易，开始建立自己的复盘习惯。";
        $("#trade-rows").innerHTML = page.map((trade) => {
          const expanded = trade.lots && expandedClosings.has(trade.ibkrCloseId);
          return renderTradeRow(trade, false, expanded) +
            (expanded ? trade.lots.map((lot) => renderTradeRow(lot, true)).join("") : "");
        }).join("");
      }

      const tagKinds = {
        improve: { label: "需要改进", defaults: ["低位卖 CALL", "高位卖 PUT"] },
        repeat: { label: "值得重复", defaults: ["按计划分批止盈", "遵守仓位上限"] }
      };
      const tagKey = tag => tag.kind + ":" + tag.name.toLowerCase();
      const tagText = (trade, kind) => (trade.tags || []).filter(tag => tag.kind === kind).map(tag => tag.name).join("、");

      function usedTags() {
        const tags = new Map();
        for (const trade of trades) {
          for (const tag of trade.tags || []) tags.set(tagKey(tag), tag);
        }
        return [...tags.values()];
      }

      function updateTagFilter() {
        const filter = $("#tag-filter");
        const selected = filter.value;
        filter.replaceChildren(new Option("全部标签", ""), new Option("未打标", "none"));
        const tags = usedTags();
        for (const [kind, {label}] of Object.entries(tagKinds)) {
          const group = document.createElement("optgroup");
          group.label = label;
          group.append(new Option("全部" + label, kind));
          for (const tag of tags) {
            if (tag.kind === kind) group.append(new Option(tag.name, tagKey(tag)));
          }
          filter.append(group);
        }
        filter.value = selected;
        if (filter.selectedIndex < 0) filter.value = "";
      }

      function renderTradeTags(trade) {
        const chips = (trade.tags || []).map(tag =>
          `<span class="tag-chip ${tag.kind}" title="${tagKinds[tag.kind].label}">${tag.kind === "repeat" ? "↻" : "△"} ${escapeHTML(tag.name)}</span>`).join("");
        if (demo) return `<div class="trade-tags">${chips || "—"}</div>`;
        return `<button type="button" class="trade-tags" data-tags="${escapeHTML(trade.id)}"
          aria-label="编辑 ${escapeHTML(trade.asset)} ${escapeHTML(trade.date)} 复盘标签">${chips || "＋ 打标签"}</button>`;
      }

      const tagDialog = $("#tag-dialog");
      const tagEditor = $("#tag-editor");
      let tagTrade;
      function openTagEditor(trade) {
        tagTrade = trade;
        $("#tag-error").textContent = "";
        $("#tag-trade").textContent = [trade.asset, trade.date + " 平仓", "可多选，再点取消"].join(" · ");
        const groups = $("#tag-groups");
        groups.replaceChildren();
        const tags = usedTags();
        const selected = new Set((trade.tags || []).map(tagKey));
        for (const [kind, {label, defaults}] of Object.entries(tagKinds)) {
          const section = document.createElement("section");
          section.innerHTML = `<h3>${label}</h3><div class="tag-choices"></div>
            <form><input aria-label="新增${label}标签" placeholder="自定义标签" maxlength="32">
            <button type="submit" class="button-secondary">添加</button></form>`;
          const choices = section.querySelector(".tag-choices");
          const buttons = new Map();
          function addChoice(name, choose = false) {
            const key = tagKey({kind, name});
            let button = buttons.get(key);
            if (!button) {
              button = document.createElement("button");
              button.type = "button";
              button.className = "tag-chip " + kind;
              button.dataset.kind = kind;
              button.textContent = name;
              button.setAttribute("aria-pressed", String(selected.has(key)));
              button.onclick = () => button.setAttribute("aria-pressed", String(button.getAttribute("aria-pressed") !== "true"));
              buttons.set(key, button);
              choices.append(button);
            }
            if (choose) button.setAttribute("aria-pressed", "true");
          }
          for (const name of defaults) addChoice(name);
          for (const tag of tags) if (tag.kind === kind) addChoice(tag.name);
          const input = section.querySelector("input");
          section.querySelector("form").onsubmit = event => {
            event.preventDefault();
            const name = input.value.trim().replace(/\s+/g, " ");
            if (name) addChoice(name, true);
            input.value = "";
          };
          groups.append(section);
        }
        tagDialog.showModal();
      }

      $("#tag-cancel").onclick = () => tagDialog.close();
      tagDialog.oncancel = event => { if (tagEditor.disabled) event.preventDefault(); };
      $("#tag-save").onclick = async () => {
        for (const form of tagEditor.querySelectorAll("form")) form.requestSubmit();
        const tags = [...tagEditor.querySelectorAll('[aria-pressed="true"]')].map(button => ({
          kind: button.dataset.kind, name: button.textContent
        }));
        const key = reviewTradeKey(tagTrade);
        tagEditor.disabled = true;
        try {
          const saved = await apiRequest("/api/trades/" + encodeURIComponent(tagTrade.id), {
            method: "PATCH", body: JSON.stringify({tags})
          });
          for (const item of trades) if (reviewTradeKey(item) === key) item.tags = saved;
          tagDialog.close();
          if (currentView === "trades") renderTrades();
          journal.refreshReview();
          showToast(saved.length ? "复盘标签已保存" : "复盘标签已清除");
        } catch (error) {
          $("#tag-error").textContent = "标签未保存：" + error.message;
        } finally {
          tagEditor.disabled = false;
        }
      };

      const ratingOptions = [["", "未评"], ["A", "A · 按计划"], ["B", "B · 有偏差"], ["C", "C · 需改进"]];
      const savingRatings = new Set();

      function renderRating(trade, key) {
        const rating = trade.rating || "";
        if (demo) return ratingOptions.find(([value]) => value === rating)?.[1] || "未评";
        return `<select class="trade-rating" data-rate="${escapeHTML(trade.id)}"
          aria-label="${escapeHTML(trade.asset)} ${escapeHTML(trade.date)} 执行评级"
          ${savingRatings.has(key) ? "disabled" : ""}>
          ${ratingOptions.map(([value, label]) => `<option value="${value}" ${rating === value ? "selected" : ""}>${label}</option>`).join("")}
        </select>`;
      }

      function renderTradeRow(trade, isLot, expanded = false) {
        const pnl = calcPnl(trade);
        const ratio = tradePnLRatio(trade, pnl);
        const days = holdingDays(trade);
        const optionLabel = hasOptionDetails(trade)
          ? trade.optionType === "call" ? "看涨 Call" : "看跌 Put"
          : "";
        const directionLabel = optionLabel
          ? trade.side === "long" ? "买入期权" : "卖出期权"
          : trade.side === "long" ? "旧版做多" : "旧版做空";
        const openingLabel = isLot && trade.openedAt
          ? trade.openedAt.replace("T", " ")
          : trade.openDate || (trade.lots && trade.lots.some((lot) => lot.openDate) ? "见批次" : "—");
        const rowAttributes = trade.lots
          ? ` class="trade-summary" data-expand-close="${escapeHTML(trade.ibkrCloseId)}"`
          : isLot ? ' class="trade-lot"' : "";
        const evidenceKey = reviewTradeKey(trade);
        const note = isLot ? trade.note : trade.reviewNote ?? trade.note;
        const logLink = isLot ? "" : `<button type="button" class="trade-log" data-log-key="${escapeHTML(evidenceKey)}" aria-label="复盘 ${escapeHTML(trade.asset)} ${escapeHTML(trade.date)}">日志</button>`;
        const chartLink = !isLot && optionLabel && spySymbolPattern.test(trade.asset.toUpperCase())
          ? `<button type="button" class="trade-chart" data-chart-key="${escapeHTML(evidenceKey)}" aria-label="查看 ${escapeHTML(trade.asset)} ${escapeHTML(trade.date)} 买卖点">买卖点 ↗</button>` : "";
        return `<tr${rowAttributes}${isLot ? "" : ` data-review-row="${escapeHTML(evidenceKey)}" tabindex="-1"`}>
          <td><span class="asset-name">${isLot ? "开仓批次 · " : ""}${escapeHTML(trade.asset)}</span>${logLink}${chartLink}<span class="asset-market">${optionLabel ? `${optionLabel} · 行权 ${escapeHTML(formatUSD(trade.strike))} · 到期 ${escapeHTML(trade.expiration)}` : "旧版记录 · 缺少期权信息，币种未知"}</span></td>
          <td>${isLot ? "" : renderRating(trade, evidenceKey)}</td>
          <td>${isLot ? "" : renderTradeTags(trade)}</td>
          <td><span class="side-pill ${trade.side}">${directionLabel}</span></td>
          <td class="trade-number">${escapeHTML(openingLabel)}</td>
          <td class="trade-number">${escapeHTML(trade.date)}</td>
          <td class="trade-number">${days === null ? "—" : days.toLocaleString("zh-CN") + " 天"}</td>
          <td class="trade-number">${Number.isFinite(trade.ibkrRealized) ? `— → ${formatUSD(trade.exit)}` : optionLabel ? `${formatUSD(trade.entry)} → ${formatUSD(trade.exit)}` : `${Number(trade.entry).toLocaleString()} → ${Number(trade.exit).toLocaleString()}`}</td>
          <td class="trade-number">${Number(trade.quantity).toLocaleString("en-US")}</td>
          <td class="trade-number result-cell ${pnl > 0 ? "positive" : pnl < 0 ? "negative" : ""}">${pnl === null ? "—" : `${pnl > 0 ? "+" : ""}${money(pnl)}`}</td>
          <td class="trade-number ${ratio > 0 ? "positive" : ratio < 0 ? "negative" : ""}">${ratio === null ? "—" : pnlPercent.format(ratio)}</td>
          <td class="note-cell" title="${escapeHTML(note || "")}">${escapeHTML(note || "—")}</td>
          <td>${trade.lots ? `<button class="row-action trade-expand" type="button" aria-expanded="${Boolean(expanded)}">${expanded ? "收起" : "展开"} ${trade.lots.length} 个批次</button>` : `${Number.isFinite(trade.ibkrRealized) ? "" : `<button class="row-action" type="button" data-edit="${escapeHTML(trade.id)}" aria-label="编辑 ${escapeHTML(trade.asset)} 交易">${optionLabel ? "编辑" : "补全"}</button>`}<button class="row-action" type="button" data-delete="${escapeHTML(trade.id)}" aria-label="删除 ${escapeHTML(trade.asset)} 交易">删除</button>`}</td>
        </tr>`;
      }

      function render() {
        renderStats();
        journal.refresh();
        if (currentView === "trades") renderTrades();
        if (!$("#spy-view").hidden) {
          renderSPYSymbols();
          if (spyHistory) renderSPY();
        }
      }

      const tradeDialog = $("#modal-backdrop");
      function openModal(trade = null) {
        editingTradeId = trade?.id || null;
        $("#trade-form").reset();
        $("#modal-title").textContent = editingTradeId ? "补全期权交易" : "记录一笔期权交易";
        $("#trade-form button[type='submit']").textContent = editingTradeId ? "保存修改" : "保存交易";
        $("#asset").value = trade?.asset || "";
        $("#market").value = "美股期权";
        $("#option-type").value = ["call", "put"].includes(trade?.optionType) ? trade.optionType : "";
        $("#side").value = trade?.side || "long";
        $("#trade-open-date").value = trade?.openDate || "";
        $("#trade-date").value = trade?.date || localDateString();
        $("#strike").value = trade?.strike > 0 ? trade.strike : "";
        $("#expiration").value = trade?.expiration || "";
        $("#entry").value = trade?.entry ?? "";
        $("#exit").value = trade?.exit ?? "";
        $("#quantity").value = trade?.quantity > 0 ? trade.quantity : "";
        $("#multiplier").value = hasOptionDetails(trade || {}) ? trade.multiplier : 100;
        $("#fees").value = trade?.fees ?? 0;
        $('label[for="note"]').textContent = trade?.ibkrCloseId ? "批次备注（整笔复盘请打开日志）" : "交易复盘";
        $("#note").value = trade?.note || "";
        $("#form-error").style.display = "none";
        tradeDialog.showModal();
        tradeDialog.scrollTop = 0;
        $("#asset").focus();
      }

      function closeModal() {
        tradeDialog.close();
        editingTradeId = null;
        $("#modal-title").textContent = "记录一笔期权交易";
        $("#trade-form button[type='submit']").textContent = "保存交易";
        if (document.activeElement === document.body) $("#workspace-menu summary").focus({ preventScroll: true });
      }

      function escapeCSV(value) {
        let text = String(value ?? "");
        if (/^[\s]*[=+\-@]/.test(text)) text = `'${text}`;
        return `"${text.replace(/"/g, '""')}"`;
      }

      function exportCSV() {
        const headers = ["标的", "记录类型", "期权类型", "行权价 USD", "到期日", "持仓方向", "开仓日期", "平仓日期", "持有天数", "入场权利金", "出场权利金", "合约张数", "合约乘数", "手续费", "净盈亏 USD", "复盘笔记", "执行评级", "需要改进", "值得重复", "原始批次备注"];
        const rows = [...trades].sort((a, b) => b.date.localeCompare(a.date)).map((trade) => [
          trade.asset, hasOptionDetails(trade) ? "单腿美股期权" : "旧版记录（币种未知）",
          trade.optionType === "put" ? "看跌 Put" : trade.optionType === "call" ? "看涨 Call" : "",
          trade.strike || "", trade.expiration || "",
          trade.side === "long" ? "买入期权" : "卖出期权",
          trade.openDate || "", trade.date, holdingDays(trade) ?? "", trade.entry, trade.exit, trade.quantity, trade.multiplier || "",
          trade.fees, calcPnl(trade) ?? "", trade.reviewNote ?? trade.note ?? "", trade.rating || "", tagText(trade, "improve"), tagText(trade, "repeat"), trade.ibkrCloseId ? trade.note : ""
        ]);
        const csv = "\uFEFF" + [headers, ...rows].map((row) => row.map(escapeCSV).join(",")).join("\r\n");
        const url = URL.createObjectURL(new Blob([csv], { type: "text/csv;charset=utf-8" }));
        const link = document.createElement("a");
        link.href = url;
        link.download = `回看-交易记录-${new Date().toISOString().slice(0, 10)}.csv`;
        link.click();
        URL.revokeObjectURL(url);
        showToast("CSV 已导出。");
      }

      $("#today-chip").textContent = new Intl.DateTimeFormat("zh-CN", { year: "numeric", month: "long", day: "numeric", weekday: "short" }).format(new Date());
      $("#new-trade").addEventListener("click", () => openModal());
      $("#menu-new-trade")?.addEventListener("click", () => {
        $("#workspace-menu").open = false;
        openModal();
      });
      $("#close-modal").addEventListener("click", closeModal);
      $("#cancel-modal").addEventListener("click", closeModal);
      tradeDialog.addEventListener("click", event => {
        if (event.target !== tradeDialog) return;
        const rect = tradeDialog.getBoundingClientRect();
        if (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom) closeModal();
      });
      tradeDialog.addEventListener("cancel", event => {
        event.preventDefault();
        closeModal();
      });
      $("#trade-form").addEventListener("submit", async (event) => {
        event.preventDefault();
        const formData = new FormData(event.currentTarget);
        const trade = {
          id: editingTradeId || globalThis.crypto?.randomUUID?.() || `${Date.now()}-${Math.random().toString(36).slice(2)}`,
          asset: String(formData.get("asset")).trim().toUpperCase(),
          market: String(formData.get("market")),
          optionType: String(formData.get("optionType")),
          side: String(formData.get("side")),
          date: String(formData.get("date")),
          openDate: String(formData.get("openDate")),
          strike: Number(formData.get("strike")),
          expiration: String(formData.get("expiration")),
          entry: Number(formData.get("entry")),
          exit: Number(formData.get("exit")),
          quantity: Number(formData.get("quantity")),
          multiplier: Number(formData.get("multiplier")),
          fees: Number(formData.get("fees") || 0),
          note: String(formData.get("note")).trim()
        };
        const error = $("#form-error");
        const today = localDateString();
        if (!trade.asset || !trade.date || trade.date > today || (trade.openDate && trade.openDate > trade.date) || !["long", "short"].includes(trade.side) ||
            !["call", "put"].includes(trade.optionType) || !trade.expiration || trade.expiration < trade.date ||
            !Number.isFinite(trade.strike) || trade.strike <= 0 ||
            !Number.isFinite(trade.entry) || trade.entry <= 0 || !Number.isFinite(trade.exit) || trade.exit < 0 ||
            !Number.isInteger(trade.quantity) || trade.quantity <= 0 ||
            !Number.isInteger(trade.multiplier) || trade.multiplier <= 0 || !Number.isFinite(trade.fees)) {
          error.textContent = "请检查期权信息：开仓日不能晚于平仓日，到期日不能早于平仓日，价格、张数、乘数和手续费需有效。";
          error.style.display = "block";
          return;
        }
        const submitButton = $("#trade-form button[type='submit']");
        const editId = editingTradeId;
        submitButton.disabled = true;
        try {
          const savedTrade = await apiRequest(
            editId ? `/api/trades/${encodeURIComponent(editId)}` : "/api/trades",
            {
            method: editId ? "PUT" : "POST",
            body: JSON.stringify(trade)
          });
          if (editId) {
            trades = trades.map((item) => item.id === editId ? { ...savedTrade, rating: item.rating, tags: item.tags, reviewNote: item.reviewNote } : item);
          } else {
            trades.unshift(savedTrade);
            if (currentView === "journal") journal.select(reviewTradeKey(savedTrade));
          }
          render();
          closeModal();
          if (currentView === "journal") {
            showToast("交易已保存");
            return;
          }
          const pnl = calcPnl(savedTrade);
          showToast(pnl === null
            ? `已保存 ${savedTrade.asset} 记录，请补全期权信息后纳入统计。`
            : `已保存 ${savedTrade.asset} 期权，净盈亏 ${money(pnl)}`);
        } catch (requestError) {
          console.error("保存交易记录失败：", requestError);
          error.textContent = requestError.message;
          error.style.display = "block";
        } finally {
          submitButton.disabled = false;
        }
      });
      $("#trade-rows").addEventListener("change", async (event) => {
        const select = event.target.closest("[data-rate]");
        if (!select || demo) return;
        const trade = trades.find(item => item.id === select.dataset.rate);
        if (!trade) return;
        select.disabled = true;
        await saveRating(trade, select.value);
      });

      async function saveRating(trade, rating) {
        const key = reviewTradeKey(trade);
        if (demo || savingRatings.has(key)) return;
        savingRatings.add(key);
        journal.refreshReview();
        try {
          await apiRequest("/api/trades/" + encodeURIComponent(trade.id), {
            method: "PATCH", body: JSON.stringify({rating})
          });
          for (const item of trades) {
            if (reviewTradeKey(item) === key) item.rating = rating;
          }
          showToast(rating ? "已保存执行评级 " + rating : "已清除执行评级");
        } catch (error) {
          showToast("评级未保存：" + error.message);
        } finally {
          savingRatings.delete(key);
          if (currentView === "trades") renderTrades();
          journal.refreshReview();
        }
      }

      async function saveJournalNote(trade, note) {
        const key = reviewTradeKey(trade);
        await apiRequest("/api/trades/" + encodeURIComponent(trade.id), {
          method: "PATCH", body: JSON.stringify({note})
        });
        if (sessionEnded) return;
        for (const item of trades) {
          if (reviewTradeKey(item) !== key) continue;
          if (item.ibkrCloseId) item.reviewNote = note;
          else item.note = note;
        }
        if (currentView === "trades") renderTrades();
      }

      $("#trade-rows").addEventListener("click", async (event) => {
        if (event.target.closest("[data-rate]")) return;
        const log = event.target.closest("[data-log-key]");
        if (log) {
          journal.select(log.dataset.logKey);
          navigateView("journal");
          return;
        }
        const tagButton = event.target.closest("[data-tags]");
        if (tagButton) {
          const trade = trades.find(item => item.id === tagButton.dataset.tags);
          if (trade && !demo) openTagEditor(trade);
          return;
        }
        const chart = event.target.closest("[data-chart-key]");
        if (chart) {
          const message = await showClosingChart(chart.dataset.chartKey);
          if (currentView === "spy" && agentFocus?.key === chart.dataset.chartKey) {
            agent?.refresh();
            if (!agentFocus.shown) showToast(message);
          } else if (chart.isConnected && currentView === "trades") showToast(message);
          return;
        }
        const summaryRow = event.target.closest("tr[data-expand-close]");
        if (summaryRow) {
          const closeId = summaryRow.dataset.expandClose;
          const scroll = $("#trade-scroll");
          const left = scroll.scrollLeft;
          const focusButton = document.activeElement === summaryRow.querySelector(".trade-expand");
          const restoreFocus = focusButton || document.activeElement === summaryRow;
          if (expandedClosings.has(closeId)) expandedClosings.delete(closeId);
          else expandedClosings.add(closeId);
          renderTrades();
          if (restoreFocus) {
            const row = $("#trade-rows").querySelector(`[data-expand-close="${CSS.escape(closeId)}"]`);
            (focusButton ? row?.querySelector(".trade-expand") : row)?.focus({ preventScroll: true });
          }
          scroll.scrollLeft = left;
          return;
        }
        const editButton = event.target.closest("[data-edit]");
        if (editButton) {
          const trade = trades.find((item) => item.id === editButton.dataset.edit);
          if (trade && await journal.beforeTradeChange(trade) && currentView === "trades") openModal(trade);
          return;
        }
        const button = event.target.closest("[data-delete]");
        if (!button) return;
        const tradeId = button.dataset.delete;
        const trade = trades.find(item => item.id === tradeId);
        if (!trade || !await journal.beforeTradeChange(trade) || currentView !== "trades") return;
        button.disabled = true;
        try {
          await apiRequest(`/api/trades/${encodeURIComponent(tradeId)}`, { method: "DELETE" });
          trades = trades.filter((trade) => trade.id !== tradeId);
          render();
          showToast("交易记录已删除。");
        } catch (error) {
          console.error("删除交易记录失败：", error);
          showToast(`删除失败：${error.message}`);
          button.disabled = false;
        }
      });
      ["trade-search", "side-filter", "result-filter", "tag-filter", "trade-page-size"].forEach((selector) => {
        $(`#${selector}`).addEventListener(selector === "trade-search" ? "input" : "change", () => {
          tradePage = 1;
          renderTrades(true);
        });
      });
      $("#trade-head").addEventListener("click", (event) => {
        const button = event.target.closest("button[data-sort]");
        if (!button) return;
        const field = button.dataset.sort;
        const descending = field === tradeSort.field
          ? !tradeSort.descending
          : ["date", "openDate", "holdingDays", "entry", "quantity", "pnl", "ratio"].includes(field);
        if (drawdownTradeRange?.rank) delete drawdownTradeRange.rank;
        tradeSort = { field, descending };
        $("#trade-head th[aria-sort]")?.removeAttribute("aria-sort");
        button.parentElement.setAttribute("aria-sort", descending ? "descending" : "ascending");
        tradePage = 1;
        renderTrades(true);
      });
      $("#trade-prev-page").addEventListener("click", () => {
        tradePage--;
        renderTrades(true);
      });
      $("#trade-next-page").addEventListener("click", () => {
        tradePage++;
        renderTrades(true);
      });
      async function loadIBKRSyncStatus() {
        const issues = $("#ibkr-status-issues");
        issues.replaceChildren();
        issues.hidden = true;
        try {
          const status = await apiRequest("/api/import/ibkr/sync/status");
          if (!status) return;
          const pending = status.result.pending || [];
          const conflicts = status.result.conflicts || [];
          appendIBKRIssues(issues, pending, conflicts);
          issues.hidden = !pending.length && !conflicts.length;
        } catch {
          // The detailed workbench can reload these batch results.
        }
      }

      function appendIBKRIssues(feedback, pending, conflicts, repairActions = false) {
        if (pending.length) {
          const details = document.createElement("details");
          const label = document.createElement("summary");
          label.textContent = `待补 ${pending.length} 笔`;
          const list = document.createElement("ul");
          for (const item of pending) {
            const row = document.createElement("li");
            row.textContent = `${item.date} · ${item.asset} · ${item.quantity} 张 · 成交 ${item.tradeId}`;
            list.append(row);
          }
          details.append(label, list);
          if (repairActions) {
            const note = document.createElement("p");
            note.textContent = "这些成交在本批处理时未计入复盘。可扩大同步范围，或上传包含原开仓的报表。";
            const sync = document.createElement("button");
            sync.type = "button";
            sync.className = "button-secondary";
            sync.textContent = "调整同步日期";
            sync.addEventListener("click", () => openScopedImport("trades"));
            const upload = document.createElement("button");
            upload.type = "button";
            upload.className = "button-secondary";
            upload.textContent = "上传补充 XML";
            upload.addEventListener("click", () => {
              showImportPane("upload");
              $("#import-ibkr").focus();
            });
            const actions = document.createElement("div");
            actions.className = "ibkr-import-actions";
            actions.append(sync, upload);
            details.append(note, actions);
          }
          feedback.append(details);
        }
        if (conflicts.length) {
          const details = document.createElement("details");
          const label = document.createElement("summary");
          label.textContent = `配对差异 ${conflicts.length} 笔 · 已保留原记录`;
          const list = document.createElement("ul");
          for (const item of conflicts) {
            const row = document.createElement("li");
            row.textContent = `${item.date} · ${item.asset} · ${item.quantity} 张`;
            list.append(row);
          }
          details.append(label, list);
          feedback.append(details);
        }
      }

      const syncForm = $("#ibkr-sync-form");
      const uploadButton = $("#import-ibkr");
      const syncButton = syncForm.querySelector("button");
      const importKind = $("#ibkr-sync-kind");
      const uploadConfirm = $("#ibkr-upload-confirm");
      const uploadClear = $("#ibkr-upload-clear");
      let lastSyncKind = "trades";
      let uploadFiles = [];
      let uploadPreviewReady = false;
      const retryYesterday = $("#ibkr-retry-yesterday");

      function ibkrReportEndDate() {
        const end = new Date(localDateString() + "T00:00:00Z");
        end.setUTCDate(end.getUTCDate() - 1);
        return end.toISOString().slice(0, 10);
      }

      function prepareImportPage() {
        if (member) {
          showImportPane("history-sync");
          return;
        }
        if (!$("#ibkr-sync-from").value) {
          const end = ibkrReportEndDate();
          const start = new Date(end + "T00:00:00Z");
          start.setUTCDate(start.getUTCDate() - 29);
          $("#ibkr-sync-from").value = start.toISOString().slice(0, 10);
          $("#ibkr-sync-to").value = end;
        }
        $("#import-position-scope").hidden = true;
        if (viewScope().get("action") === "positions-upload") {
          showImportPane("history-sync");
          const title = $("#import-position-title");
          const account = viewScope().get("account");
          const scope = $("#import-position-scope");
          scope.hidden = !account;
          scope.textContent = account ? `待核对账户尾号 ${account.slice(-4)}` : "";
          requestAnimationFrame(() => {
            if (currentView !== "import") return;
            title.scrollIntoView({block: "start"});
            title.focus({preventScroll: true});
          });
        } else {
          showImportPane(activeImportPane);
        }
      }

      let activeImportPane = "status";
      const importPanes = [...$("#ibkr-import-tabs").querySelectorAll("[data-import-pane]")];
      const ibkrSourceNames = { trades: "成交", nav: "账户净值", cash: "资金流水", positions: "日终持仓" };
      const coverageAccount = $("#import-account");
      let coverageReport, coverageRequest = 0, scopedSource = "";
      const rangeText = ({from, to}) => from === to ? from : `${from} 至 ${to}`;
      const viewScope = () => new URLSearchParams(location.hash.split("?")[1]);
      const scopeKey = (account, currency) => JSON.stringify([account, currency || ""]);
      const scopeLabel = (account, currency) => [`账户 · ${account.slice(-4)}`, currency].filter(Boolean).join(" · ");

      function showImportPane(pane) {
        const upload = pane === "upload";
        activeImportPane = upload ? "history-sync" : pane;
        for (const button of importPanes) {
          const selected = button.dataset.importPane === activeImportPane;
          button.setAttribute("aria-pressed", String(selected));
          $("#" + button.getAttribute("aria-controls")).hidden = !selected;
        }
        if (activeImportPane === "status") loadIBKRSourceStatus();
        if (activeImportPane === "history") {
          if (!member) loadIBKRCoverage();
          loadIBKRImportHistory();
        }
        if (upload) $("#import-xml-title").scrollIntoView({block: "start"});
      }

      function openScopedImport(kind, range) {
        importKind.value = kind;
        if (range) {
          $("#ibkr-sync-from").value = range.from;
          const limit = new Date(range.from + "T00:00:00Z");
          limit.setUTCDate(limit.getUTCDate() + 364);
          const last = limit.toISOString().slice(0, 10);
          $("#ibkr-sync-to").value = range.to < last ? range.to : last;
        }
        showImportPane("history-sync");
        $("#ibkr-sync-from").focus();
      }

      function visibleIBKRCoverage(kind) {
        const [account, currency] = coverageAccount.value ? JSON.parse(coverageAccount.value) : [];
        const items = coverageReport.sources.filter((source) => source.kind === kind);
        const currencyScoped = kind === "nav" || kind === "cash";
        const selected = items.filter((source) => source.account && (!account || source.account === account)
          && (!currencyScoped || !currency || source.currency === currency));
        return selected.length ? selected : items.filter((source) => !source.account);
      }

      function showIBKRCoverage() {
        if (!coverageReport) return;
        const hint = $("#import-coverage-hint");
        hint.textContent = "日期以美东报表为准。选择账户只筛选下方数据，更新范围由 Flex 报表决定。";
        const grid = $("#import-source-grid");
        const cards = Object.entries(ibkrSourceNames).map(([kind, name]) => {
          const card = document.createElement("article");
          card.className = "import-source";
          card.dataset.source = kind;
          card.tabIndex = -1;
          if (kind === scopedSource) card.classList.add("selected");
          const label = document.createElement("h3");
          label.textContent = name;
          const sources = visibleIBKRCoverage(kind);
          const configuration = document.createElement("p");
          configuration.className = "import-subtitle";
          configuration.textContent = `目标 ${sources[0].target} · ${sources[0].configured ? "已配置" : "待配置报表"}`;
          card.append(label, configuration);
          for (const source of sources) {
            const detail = document.createElement("div");
            detail.className = "sync-scope-detail";
            const heading = document.createElement("strong");
            const state = source.through ? (kind === "cash" ? "已核对至 " : "实际截至 ") + source.through : "暂无已核对覆盖";
            heading.textContent = source.account ? scopeLabel(source.account, source.currency) : name;
            const date = document.createElement("p");
            date.textContent = state;
            if (source.account) detail.append(heading);
            detail.append(date);
            const notes = [];
            if (source.through && source.through < source.target) {
              notes.push(kind === "positions" ? "等待目标日报表" : "尚未覆盖目标日");
            }
            if (source.requested && !source.through) notes.push(`最近请求 ${rangeText(source.requested)} · 覆盖待核对`);
            if (source.executions === 0) notes.push("最近归档区间无受支持的成交");
            if (source.openPositions === 0) notes.push("快照内无美元期权持仓");
            if (notes.length) {
              const meta = document.createElement("p");
              meta.className = "import-subtitle";
              meta.textContent = notes.join(" · ");
              detail.append(meta);
            }
            if (source.periods?.length || source.gaps?.length) {
              const ranges = document.createElement("details");
              ranges.open = Boolean(source.gaps?.length) && Boolean(coverageAccount.value);
              const title = document.createElement("summary");
              title.textContent = [source.periods?.length && `${source.periods.length} 段覆盖`, source.gaps?.length && `${source.gaps.length} 处待补`].filter(Boolean).join(" · ");
              const list = document.createElement("ul");
              for (const period of source.periods || []) {
                const row = document.createElement("li");
                row.textContent = rangeText(period);
                list.append(row);
              }
              for (const gap of source.gaps || []) {
                const row = document.createElement("li");
                const action = document.createElement("button");
                action.type = "button";
                action.className = "leaps-link";
                action.textContent = `补齐 ${rangeText(gap)}`;
                action.addEventListener("click", () => openScopedImport(kind, gap));
                row.append(action);
                list.append(row);
              }
              ranges.append(title, list);
              detail.append(ranges);
            }
            card.append(detail);
          }
          const action = document.createElement("button");
          action.type = "button";
          action.className = "button-secondary";
          action.textContent = "按日期补齐";
          action.addEventListener("click", () => openScopedImport(kind, sources[0].gaps?.[0] ||
            (kind === "positions" ? {from: sources[0].target, to: sources[0].target} : undefined)));
          card.append(action);
          return card;
        });
        grid.replaceChildren(...cards);
      }

      async function loadIBKRCoverage() {
        const request = ++coverageRequest;
        const hint = $("#import-coverage-hint");
        try {
          const report = await apiRequest("/api/ibkr/coverage");
          if (request !== coverageRequest) return;
          coverageReport = report;
          const params = viewScope();
          const previous = coverageAccount.value;
          const desired = params.get("account") ? scopeKey(params.get("account"), params.get("currency")) : previous;
          coverageAccount.replaceChildren(new Option("全部账户", ""), ...report.accounts.map(({account, currency}) =>
            new Option(scopeLabel(account, currency), scopeKey(account, currency))));
          coverageAccount.value = desired;
          if (coverageAccount.selectedIndex < 0 && params.get("account")) {
            coverageAccount.value = scopeKey(params.get("account"), "");
          }
          if (coverageAccount.selectedIndex < 0) coverageAccount.value = "";
          const link = params.get("kind");
          scopedSource = Object.hasOwn(ibkrSourceNames, link) ? link : "";
          showIBKRCoverage();
          if (lastIBKRRefresh && !refreshSubmitting) renderIBKRRefresh(lastIBKRRefresh);
          if (scopedSource && currentView === "import" && activeImportPane === "status" && focusSyncSource) {
            focusSyncSource = false;
            const card = gridSource(scopedSource);
            card?.scrollIntoView({block: "nearest"});
            card?.focus({preventScroll: true});
          }
          if (report.sources.some(({configured}) => !configured)) $("#ibkr-config-help").open = true;
        } catch {
          if (request === coverageRequest) hint.textContent = "暂时无法读取数据覆盖。";
        }
      }

      const gridSource = (kind) => $("#import-source-grid").querySelector(`[data-source="${kind}"]`);
      let focusSyncSource = false;
      coverageAccount.addEventListener("change", () => {
        const params = viewScope();
        params.delete("account");
        params.delete("currency");
        if (coverageAccount.value) {
          const [account, currency] = JSON.parse(coverageAccount.value);
          params.set("account", account);
          if (currency) params.set("currency", currency);
        }
        history.replaceState(history.state, "", location.pathname + location.search + "#import" + (params.size ? "?" + params : ""));
        showIBKRCoverage();
      });

      async function loadIBKRSourceStatus() {
        if (member) return;
        if (currentView === "import") loadIBKRCoverage();
        try {
          const sources = await apiRequest("/api/ibkr/sources");
          $("#ibkr-status").replaceChildren(...Object.entries(ibkrSourceNames).filter(([kind]) => sources[kind]).map(([kind, label]) => {
            const source = sources[kind];
            const item = document.createElement("span");
            item.textContent = `${label} ${source.through ? (source.requested ? "最近请求至 " : "至 ") + source.through : "暂无记录"}`;
            return item;
          }));
        } catch {
          $("#ibkr-status").textContent = "暂时无法读取数据截至日期。";
        }
      }

      $("#ibkr-import-tabs").addEventListener("click", (event) => {
        const tab = event.target.closest("[data-import-pane]");
        if (tab) showImportPane(tab.dataset.importPane);
      });
      $("#ibkr-open-import-history").addEventListener("click", () => {
        showImportPane("history");
        $("#ibkr-history-issues-only").focus();
      });
      $("#ibkr-history-issues-only").addEventListener("change", loadIBKRImportHistory);

      function clearIBKRBatch() {
        ibkrBatchClosings = undefined;
        $("#ibkr-batch-filter").hidden = true;
      }

      function viewIBKRBatch(closings, label) {
        clearDrawdownTrades();
        ibkrBatchClosings = new Set(closings);
        $("#ibkr-batch-filter-label").textContent = `本批写入 · ${label}`;
        $("#ibkr-batch-filter").hidden = false;
        $("#trade-search").value = $("#tag-filter").value = "";
        $("#side-filter").value = "all";
        $("#result-filter").value = "all";
        tradePage = 1;
        positions.locateClosed();
        navigateView("trades");
      }

      function ibkrBatchSummary(result) {
        const parts = [`新增 ${result.imported} 笔`];
        if (result.upgraded) parts.push(`补全 ${result.upgraded} 笔`);
        if (result.pending?.length) parts.push(`待补 ${result.pending.length} 笔`);
        if (result.conflicts?.length) parts.push(`配对差异 ${result.conflicts.length} 笔`);
        return parts.join(" · ");
      }

      async function loadIBKRImportHistory() {
        const list = $("#ibkr-history-list");
        loadIBKRRunHistory();
        list.setAttribute("aria-busy", "true");
        list.textContent = "正在读取导入记录…";
        try {
          const [batches, activity] = await Promise.allSettled([
            apiRequest("/api/import/ibkr/history"), apiRequest("/api/ibkr/import-activity")
          ]);
          if (batches.status === "rejected" && activity.status === "rejected") throw new Error("读取导入记录失败");
          const dateTime = new Intl.DateTimeFormat("zh-CN", { dateStyle: "medium", timeStyle: "short" });
          const issuesOnly = $("#ibkr-history-issues-only").checked;
          const labels = { ...ibkrSourceNames, positions: "日终持仓", xml: "XML 上传", "nav-history": "净值历史回填", "trade-history": "成交历史回填" };
          const records = [
            ...(batches.value || []).map((batch) => ({ ...batch, time: batch.syncedAt })),
            ...(activity.value || []).map((item) => ({ ...item, time: item.occurredAt }))
          ].sort((a, b) => Date.parse(b.time) - Date.parse(a.time)).slice(0, 20);
          const visible = issuesOnly ? records.filter(({result, outcome}) =>
            result?.pending?.length || result?.conflicts?.length || ["failed", "partial"].includes(outcome)) : records;
          const entries = visible.map(({ range, time, result, kind, outcome, detail }, index) => {
            if (!result) {
              const entry = document.createElement("div");
              entry.className = "ibkr-history-entry";
              const status = outcome === "completed" ? "已完成" : outcome === "partial" ? "部分区间未获取" : "失败";
              entry.textContent = [labels[kind], dateTime.format(new Date(time)), status, detail].filter(Boolean).join(" · ");
              if (outcome !== "completed") entry.classList.add("negative");
              if (outcome === "partial") {
                const view = document.createElement("button");
                view.type = "button";
                view.className = "button-secondary";
                view.textContent = "查看未获取区间";
                view.addEventListener("click", () => {
                  showImportPane("history-sync");
                  const task = $(kind === "nav-history" ? "#nav-backfill-issues" : "#trade-backfill-issues");
                  task.open = true;
                  task.scrollIntoView({block: "nearest"});
                });
                entry.append(" ", view);
              }
              return entry;
            }
            const entry = document.createElement("details");
            entry.className = "ibkr-history-entry";
            entry.open = index === 0;
            const label = document.createElement("summary");
            label.textContent = [range ? "IBKR 同步" : "XML 上传", dateTime.format(new Date(time)), ibkrBatchSummary(result)].join(" · ");
            const context = document.createElement("p");
            context.textContent = [
              range && `报表请求范围 ${range.from} 至 ${range.to}`,
              `重复 ${result.duplicates} 笔`,
              `新增中按券商盈亏入账 ${result.realized} 笔`,
              `忽略 ${result.skipped} 行`,
              `本批报表内未匹配平仓 ${result.openContracts} 张`
            ].filter(Boolean).join(" · ");
            entry.append(label, context);
            if (result.writtenClosings?.length) {
              const view = document.createElement("button");
              view.type = "button";
              view.className = "button-secondary";
              view.textContent = "查看本批交易";
              view.addEventListener("click", () => viewIBKRBatch(result.writtenClosings, dateTime.format(new Date(time))));
              entry.append(view);
            }
            appendIBKRIssues(entry, result.pending || [], result.conflicts || [], true);
            return entry;
          });
          list.replaceChildren(...(entries.length ? entries : [issuesOnly ? "最近 20 条记录没有异常。" : "暂无已保存的导入结果。"]));
          if (batches.status === "rejected" || activity.status === "rejected") list.append(" · 部分记录暂时无法读取");
        } catch {
          list.textContent = "暂时无法读取导入记录。";
        } finally {
          list.removeAttribute("aria-busy");
        }
      }

      function setImportFeedback(message, state = "", upload = false) {
        const feedback = $(upload ? "#ibkr-upload-feedback" : "#ibkr-feedback");
        feedback.textContent = message;
        feedback.dataset.state = state;
        feedback.hidden = false;
      }

      function setImportBusy(busy) {
        syncButton.disabled = busy;
        importKind.disabled = busy;
        $("#ibkr-sync-from").disabled = busy;
        $("#ibkr-sync-to").disabled = busy;
        uploadButton.disabled = busy;
        uploadConfirm.disabled = busy;
        uploadClear.disabled = busy;
        retryYesterday.disabled = busy;
      }

      async function showIBKRImportResult(result, sync) {
        const action = sync ? "同步完成" : "上传完成";
        setImportFeedback(action + " · " + ibkrBatchSummary(result), "", !sync);
        if (sync) loadIBKRSyncStatus();
        loadIBKRSourceStatus();
        await loadIBKRImportHistory();
        try {
          trades = await apiRequest("/api/trades");
          serverError = "";
          render();
        } catch {
          showToast("成交已保存，请刷新页面查看交易记录。");
        }
      }

      $("#open-ibkr-sync").addEventListener("click", () => {
        navigateView("import", "trades", {kind: "trades"});
      });
      $("#ibkr-status-sync").addEventListener("click", () => {
        navigateView("import", "overview", {kind: "nav", scope: navSyncScope()});
      });
      $("#ibkr-back-to-import").addEventListener("click", () => navigateView("import", "trades", {kind: "trades"}));
      $("#ibkr-import-back").addEventListener("click", () => {
        const previous = history.state?.returnView;
        navigateView(["journal", "trades", "pmcc", "risk"].includes(previous) ? previous : "overview");
      });
      $("#ibkr-clear-batch").addEventListener("click", () => {
        clearIBKRBatch();
        tradePage = 1;
        renderTrades(true);
      });

      retryYesterday.addEventListener("click", () => {
        $("#ibkr-sync-to").value = ibkrReportEndDate();
        importKind.value = lastSyncKind;
        syncForm.requestSubmit(syncButton);
      });

      syncForm.addEventListener("submit", async (event) => {
        event.preventDefault();
        if (syncButton.disabled) return;
        lastSyncKind = importKind.value;
        const nav = lastSyncKind === "nav";
        const cashFlow = lastSyncKind === "cash";
        const positions = lastSyncKind === "positions";
        const from = $("#ibkr-sync-from").value;
        const to = $("#ibkr-sync-to").value;
        retryYesterday.hidden = true;
        if (from > to || (Date.parse(to) - Date.parse(from)) / 86400000 > 364) {
          setImportFeedback("请选择有效起止日期，单次最多同步 365 天。", "error");
          return;
        }
        setImportBusy(true);
        setImportFeedback(positions ? "正在读取 IBKR 日终持仓…" : cashFlow ? "正在核对 IBKR 资金流水…" :
          nav ? "正在同步 IBKR 日终净值…" : "正在请求 IBKR 生成成交报表并同步…");
        try {
          const endpoints = {cash: "/api/ibkr/cash-flow/sync", nav: "/api/ibkr/nav/sync", positions: "/api/pmcc/positions/sync", trades: "/api/import/ibkr/sync"};
          const endpoint = endpoints[lastSyncKind];
          const result = await apiRequest(endpoint, {
            method: "POST",
            headers: { "X-IBKR-Import": "1" },
            body: JSON.stringify({ from, to })
          });
          if (positions) {
            loadIBKRSourceStatus();
            setImportFeedback(`持仓已保存 · ${result.snapshots} 份快照 · 实际截至 ${result.date}`);
          } else if (cashFlow) {
            loadIBKRSourceStatus();
            setImportFeedback(`资金流水同步完成 · 核对 ${result.periods} 个账户区间 · ${result.days} 天有资金变动`);
            await loadAdjustedNAV();
          } else if (nav) {
            loadIBKRSourceStatus();
            const skipped = result.outsideRange ? ` · 跳过 ${result.outsideRange} 条区间外记录` : "";
            setImportFeedback(`净值同步完成 · 保存 ${result.snapshots} 条报表快照${skipped}`);
            await loadNAV();
          } else {
            await showIBKRImportResult(result, true);
          }
        } catch (error) {
          setImportFeedback("IBKR 同步失败 · " + error.message, "error");
          const yesterday = ibkrReportEndDate();
          retryYesterday.hidden = !(String(error.message).includes("1003") && from <= yesterday && to > yesterday);
        } finally {
          setImportBusy(false);
        }
      });

      function resetIBKRUpload() {
        uploadFiles = [];
        uploadPreviewReady = false;
        $("#ibkr-files").value = "";
        $("#ibkr-upload-files").hidden = true;
        $("#ibkr-upload-preview").hidden = true;
        $("#ibkr-upload-feedback").hidden = true;
        uploadConfirm.hidden = true;
        uploadClear.hidden = true;
      }

      function ibkrUploadBody() {
        const form = new FormData();
        for (const file of uploadFiles) form.append("files", file);
        return form;
      }

      function showUploadResult(result, preview) {
        const panel = $("#ibkr-upload-preview");
        const summary = document.createElement("strong");
        summary.textContent = (preview ? "预计结果 · " : "导入结果 · ") + ibkrBatchSummary(result) + ` · 重复 ${result.duplicates} 笔`;
        const context = document.createElement("p");
        context.textContent = `按券商盈亏入账 ${result.realized} 笔 · 忽略 ${result.skipped} 行 · 报表内剩余未平仓 ${result.openContracts} 张`;
        panel.replaceChildren(summary, context);
        appendIBKRIssues(panel, result.pending || [], result.conflicts || [], !preview);
        if (!preview && result.writtenClosings?.length) {
          const button = document.createElement("button");
          button.className = "button-secondary";
          button.type = "button";
          button.textContent = "查看本批交易";
          button.addEventListener("click", () => viewIBKRBatch(result.writtenClosings, "XML 上传"));
          panel.append(button);
        }
        panel.hidden = false;
      }

      uploadButton.addEventListener("click", () => $("#ibkr-files").click());
      uploadClear.addEventListener("click", resetIBKRUpload);
      $("#ibkr-files").addEventListener("change", async (event) => {
        if (!event.target.files.length || uploadButton.disabled) return;
        const files = [...event.target.files];
        resetIBKRUpload();
        if (files.some((file) => !file.name.toLowerCase().endsWith(".xml")) ||
            files.reduce((sum, file) => sum + file.size, 0) > 20 * 1024 * 1024) {
          setImportFeedback("请选择 XML 文件，总大小不得超过 20 MiB。", "error", true);
          return;
        }
        uploadFiles = files;
        const list = $("#ibkr-upload-files");
        list.replaceChildren(...files.map((file) => {
          const item = document.createElement("li");
          item.textContent = file.name;
          return item;
        }));
        list.hidden = false;
        uploadClear.hidden = false;
        setImportBusy(true);
        setImportFeedback("正在检查文件并预览导入结果…", "", true);
        try {
          const result = await apiRequest("/api/import/ibkr", {
            method: "POST",
            headers: { "X-IBKR-Import": "1", "X-IBKR-Preview": "1" },
            body: ibkrUploadBody()
          });
          showUploadResult(result, true);
          uploadPreviewReady = true;
          uploadConfirm.hidden = false;
          setImportFeedback("检查完成，确认后才会写入交易记录。", "", true);
        } catch (error) {
          setImportFeedback(error.message, "error", true);
        } finally {
          setImportBusy(false);
        }
      });

      uploadConfirm.addEventListener("click", async () => {
        if (!uploadPreviewReady || uploadConfirm.disabled) return;
        setImportBusy(true);
        setImportFeedback("正在保存已确认的成交…", "", true);
        try {
          const result = await apiRequest("/api/import/ibkr", {
            method: "POST",
            headers: { "X-IBKR-Import": "1" },
            body: ibkrUploadBody()
          });
          resetIBKRUpload();
          showUploadResult(result, false);
          await showIBKRImportResult(result, false);
        } catch (error) {
          setImportFeedback("导入失败 · " + error.message, "error", true);
        } finally {
          setImportBusy(false);
        }
      });
      const navSeries = new Map();
      const accountMetrics = [
        { key: "principal", label: "本金", id: "#nav-principal", stepped: true },
        { key: "nav", label: "账户净值", id: "#nav-amount" },
        { key: "profit", label: "扣除本金盈亏", id: "#nav-profit" }
      ];
      let adjustedPoints = [];
      let navLoadVersion = 0;
      let selectedNAVDate = "";
      let navPeriod = "6m";
      let navDrilldown;

      function showNAVEmpty(message, canSync = true) {
        $("#nav-status").textContent = message;
        $("#nav-period-summary").hidden = true;
        $("#nav-metrics").hidden = true;
        $("#drawdown-panel").hidden = true;
        $("#nav-controls").hidden = true;
        $("#nav-chart").hidden = true;
        $("#nav-detail").hidden = true;
        $("#nav-funding-summary").hidden = true;
        $("#nav-open-import").textContent = member ? "上传账户净值" : "前往同步账户净值";
        $("#nav-open-import").dataset.sync = "nav";
        $("#nav-open-import").hidden = !canSync;
      }

      async function loadAdjustedNAV() {
        const version = ++navLoadVersion;
        const key = $("#nav-account").value;
        adjustedPoints = [];
        renderNAV("正在读取已核对的出入金…", false);
        if (!navSeries.has(key)) return;
        const [account, currency] = JSON.parse(key);
        try {
          const query = new URLSearchParams({ account, currency });
          const points = await apiRequest("/api/ibkr/nav/adjusted?" + query.toString());
          if (version !== navLoadVersion) return;
          adjustedPoints = points || [];
          renderNAV();
        } catch {
          if (version === navLoadVersion) renderNAV("暂时无法读取已核对的出入金。");
        }
      }

      async function loadNAV() {
        const version = ++navLoadVersion;
        showNAVEmpty("正在读取账户表现…", false);
        try {
          const points = await apiRequest("/api/ibkr/nav");
          if (version !== navLoadVersion) return;
          const account = $("#nav-account");
          const previous = account.value;
          navSeries.clear();
          for (const point of points) {
            const key = JSON.stringify([point.account, point.currency]);
            if (!navSeries.has(key)) navSeries.set(key, []);
            navSeries.get(key).push(point);
          }
          account.replaceChildren(...[...navSeries].map(([key, [point]]) =>
            new Option(`账户 · ${point.account.slice(-4)} · ${point.currency}`, key)));
          if (navSeries.has(previous)) account.value = previous;
          await loadAdjustedNAV();
        } catch {
          if (version === navLoadVersion) showNAVEmpty("暂时无法读取 IBKR 账户净值。");
        }
      }



      function navPeriodStart(asOf, period) {
        if (period === "all") return "";
        if (period === "ytd") return asOf.slice(0, 4) + "-01-01";
        const months = { "1m": 1, "3m": 3, "6m": 6, "1y": 12 }[period];
        const end = new Date(asOf + "T00:00:00Z");
        const start = new Date(Date.UTC(end.getUTCFullYear(), end.getUTCMonth() - months, 1));
        const lastDay = new Date(Date.UTC(start.getUTCFullYear(), start.getUTCMonth() + 1, 0)).getUTCDate();
        start.setUTCDate(Math.min(end.getUTCDate(), lastDay));
        return start.toISOString().slice(0, 10);
      }

      function navBucket(date, granularity) {
        if (granularity === "month") return date.slice(0, 7);
        if (granularity === "day") return date;
        const monday = new Date(date + "T00:00:00Z");
        monday.setUTCDate(monday.getUTCDate() - (monday.getUTCDay() + 6) % 7);
        return monday.toISOString().slice(0, 10);
      }

      function navDisplayPoints(daily, granularity, prior, drawdowns = new Map()) {
        if (granularity === "day") return daily;
        const keys = daily.map(({ date }) => navBucket(date, granularity));
        const deepest = new Map();
        daily.forEach(({ date }, index) => {
          const amount = drawdowns.get(date)?.amount || 0;
          if (amount > (deepest.get(keys[index])?.amount || 0)) deepest.set(keys[index], { date, amount });
        });
        return daily.filter((point, index) => {
          const previous = daily[index - 1] || prior;
          const fundingChanged = Number.isFinite(point.deposits) && Number.isFinite(previous?.deposits) &&
            (point.deposits !== previous.deposits || point.withdrawals !== previous.withdrawals);
          const coverageChanged = Number.isFinite(point.principal) !== Number.isFinite(previous?.principal);
          return index === 0 || keys[index] !== keys[index + 1] || fundingChanged || coverageChanged || deepest.get(keys[index])?.date === point.date;
        });
      }

      function drawdownDays(from, to) {
        return Math.round((Date.parse(to) - Date.parse(from)) / 86400000);
      }

      function accountDrawdowns(points) {
        const byDate = new Map();
        const episodes = [];
        let peak, active;
        for (const point of points) {
          if (!Number.isFinite(point.profit) || (peak && point.baseline !== peak.baseline)) {
            if (active) active.interrupted = true;
            peak = active = undefined;
            if (!Number.isFinite(point.profit)) continue;
          }
          if (!peak || point.profit >= peak.profit - 1e-7) {
            if (active) {
              active.recovered = point.date;
              active.end = point.date;
              active = undefined;
            }
            peak = point;
            byDate.set(point.date, { amount: 0, peak: point.date });
            continue;
          }
          const amount = peak.profit - point.profit;
          if (!active) {
            active = { peak: peak.date, trough: point.date, end: point.date, depth: amount };
            episodes.push(active);
          } else {
            active.end = point.date;
            if (amount > active.depth) {
              active.depth = amount;
              active.trough = point.date;
            }
          }
          byDate.set(point.date, { amount, peak: peak.date });
        }
        return { byDate, episodes };
      }

      function clearDrawdownTrades() {
        drawdownTradeRange = undefined;
        $("#drawdown-trade-filter").hidden = true;
      }

      function drawdownFirstDate(episode) {
        const first = new Date(episode.peak + "T00:00:00Z");
        first.setUTCDate(first.getUTCDate() + 1);
        return first.toISOString().slice(0, 10);
      }

      function viewDrawdownTrades(episode, scope) {
        const from = drawdownFirstDate(episode);
        const to = scope ? episode.trough : episode.end;
        const dialog = $("#drawdown-dialog");
        if (dialog.open) dialog.close();
        clearIBKRBatch();
        drawdownTradeRange = { from, to, ids: scope?.ids };
        $("#drawdown-trade-range").textContent = `${scope ? scope.label : "回撤区间 · 本地平仓"} ${from} 至 ${to}`;
        $("#trade-search").value = $("#tag-filter").value = "";
        $("#side-filter").value = "all";
        $("#result-filter").value = "all";
        tradePage = 1;
        positions.locateClosed();
        navigateView("trades");
      }

      function groupDrawdownPNL(rows, dimension) {
        const labels = { long: "Long", short: "Short", call: "Call", put: "Put" };
        const groups = new Map();
        for (const row of rows) {
          const key = row[dimension];
          if (!groups.has(key)) groups.set(key, { label: dimension === "asset" ? key : labels[key], pnl: 0, ids: new Set() });
          const group = groups.get(key);
          group.pnl += calcPnl(row);
          group.ids.add(row.ibkrCloseId);
        }
        return [...groups.values()].sort((a, b) => a.pnl - b.pnl || a.label.localeCompare(b.label));
      }

      function drawdownClosedPNL(rows, from, to) {
        let lifecycle = 0, inWindow = 0, otherLots = 0;
        for (const row of rows) {
          for (const lot of row.lots || [row]) {
            const pnl = calcPnl(lot);
            lifecycle += pnl;
            if (lot.openDate && lot.openDate >= from && lot.date <= to) inWindow += pnl;
            else otherLots++;
          }
        }
        return { lifecycle, inWindow, otherLots };
      }

      function setDrawdownMoney(id, value, amount) {
        const field = $(id);
        field.textContent = Number.isFinite(value) ? amount.format(value) : "—";
        field.classList.toggle("negative", value < 0);
        field.classList.toggle("positive", value > 0);
      }

      let drawdownDetailVersion = 0;
      let drawdownDetailEpisode;

      async function openDrawdownDetail(episode) {
        const key = $("#nav-account").value;
        if (!key) return;
        const [account, currency] = JSON.parse(key);
        const amount = new Intl.NumberFormat("zh-CN", { style: "currency", currency });
        const version = ++drawdownDetailVersion;
        drawdownDetailEpisode = episode;
        const dialog = $("#drawdown-dialog");
        const from = drawdownFirstDate(episode);
        const to = episode.trough;
        $("#drawdown-detail-window").textContent = `峰值 ${episode.peak} → 谷底 ${to} · 平仓核对区间 ${from} 至 ${to}`;
        setDrawdownMoney("#drawdown-account-loss", -episode.depth, amount);
        setDrawdownMoney("#drawdown-closed-pnl", null, amount);
        setDrawdownMoney("#drawdown-unexplained", null, amount);
        const status = $("#drawdown-reconcile-status");
        const lifecycleNote = $("#drawdown-lifecycle-pnl");
        lifecycleNote.hidden = true;
        status.textContent = "正在核对平仓记录的账户归属…";
        const breakdown = $("#drawdown-breakdown");
        breakdown.hidden = true;
        const openScoped = $("#drawdown-open-scoped");
        openScoped.hidden = true;
        $("#drawdown-open-whole").onclick = () => viewDrawdownTrades(episode);
        if (!dialog.open) dialog.showModal();
        if (currency !== "USD") {
          status.textContent = "该账户以 " + currency + " 计价。本地期权盈亏为 USD，当前无法直接对账。";
          return;
        }
        try {
          const query = new URLSearchParams({ account, from, to });
          const scope = await apiRequest("/api/ibkr/drawdown/trades?" + query);
          if (!dialog.open || version !== drawdownDetailVersion) return;
          const sameAccount = new Set(scope.matched);
          const knownOther = new Set(scope.other);
          const candidates = groupClosedTrades(trades).filter((row) => row.date >= from && row.date <= to && hasOptionDetails(row));
          const matched = candidates.filter((row) => sameAccount.has(row.ibkrCloseId));
          const unknown = candidates.filter((row) => !sameAccount.has(row.ibkrCloseId) && !knownOther.has(row.ibkrCloseId)).length;
          if (!matched.length && !scope.covered) {
            status.textContent = `没有可确认属于该账户的平仓，且成交归档未覆盖整个区间。${unknown ? `本地有 ${unknown} 笔归属未确认的平仓。` : ""}`;
            return;
          }
          const { lifecycle, inWindow, otherLots } = drawdownClosedPNL(matched, from, to);
          setDrawdownMoney("#drawdown-closed-pnl", inWindow, amount);
          setDrawdownMoney("#drawdown-unexplained", -episode.depth - inWindow, amount);
          lifecycleNote.textContent = `同账户平仓的全周期盈亏 ${amount.format(lifecycle)}${otherLots ? ` · ${otherLots} 个批次在峰值前开仓或缺开仓日期，留在其余账户变动` : ""}`;
          lifecycleNote.hidden = false;
          status.textContent = [
            `已核对 ${matched.length} 笔同账户期权平仓`,
            unknown ? `${unknown} 笔本地平仓的账户归属未确认` : "",
            scope.covered ? "" : "成交归档未覆盖整个区间",
            "其余账户变动还可能包含其他资产、账户费用及待核对成交"
          ].filter(Boolean).join(" · ");
          if (!matched.length) return;
          openScoped.hidden = false;
          openScoped.onclick = () => viewDrawdownTrades(episode, { ids: new Set(matched.map((row) => row.ibkrCloseId)), label: "峰值至谷底 · 已核对平仓" });
          breakdown.hidden = false;
          const dimension = $("#drawdown-breakdown-by");
          dimension.value = "asset";
          function renderGroups() {
            const groups = groupDrawdownPNL(matched, dimension.value);
            const rows = groups.map((group) => {
              const row = document.createElement("li");
              const label = document.createElement("span");
              label.textContent = `${group.label} · ${group.ids.size} 笔`;
              const value = document.createElement("strong");
              value.textContent = amount.format(group.pnl);
              value.className = group.pnl < 0 ? "negative" : group.pnl > 0 ? "positive" : "";
              const view = document.createElement("button");
              view.type = "button";
              view.className = "button-secondary";
              view.textContent = "查看交易";
              view.setAttribute("aria-label", `查看 ${group.label} 交易`);
              view.addEventListener("click", () => viewDrawdownTrades(episode, { ids: group.ids, label: `峰值至谷底 · ${group.label}` }));
              row.append(label, value, view);
              return row;
            });
            $("#drawdown-breakdown-list").replaceChildren(...rows);
          }
          dimension.onchange = renderGroups;
          renderGroups();
        } catch {
          if (dialog.open && version === drawdownDetailVersion) status.textContent = "暂时无法核对平仓记录，请关闭详情后重试。";
        }
      }

      $("#drawdown-clear-filter").addEventListener("click", () => {
        clearDrawdownTrades();
        tradePage = 1;
        renderTrades(true);
      });
      $("#drawdown-back").addEventListener("click", () => {
        navigateView("overview");
        $("#drawdown-panel").scrollIntoView({ block: "start" });
        $("#drawdown-sort").focus({ preventScroll: true });
        if (drawdownDetailEpisode) openDrawdownDetail(drawdownDetailEpisode);
      });

      function renderDrawdownHistory(episodes, amount) {
        const list = $("#drawdown-list");
        const sort = $("#drawdown-sort");
        const more = $("#drawdown-more");
        let limit = 8;
        function drawList() {
          const sorted = [...episodes].sort((a, b) => {
            if (sort.value === "duration") return drawdownDays(b.peak, b.end) - drawdownDays(a.peak, a.end) || b.depth - a.depth;
            if (sort.value === "recent") return b.peak.localeCompare(a.peak);
            return b.depth - a.depth || b.peak.localeCompare(a.peak);
          });
          list.replaceChildren(...sorted.slice(0, limit).map((episode) => {
            const row = document.createElement("li");
            const title = document.createElement("strong");
            title.textContent = `${amount.format(episode.depth)} · ${episode.recovered ? "已恢复" : episode.interrupted ? "核算中断" : "尚未恢复"}`;
            title.className = "negative";
            const dates = document.createElement("p");
            dates.textContent = `峰值 ${episode.peak} · 谷底 ${episode.trough} · ${episode.recovered ? "恢复" : "截至"} ${episode.end} · ${drawdownDays(episode.peak, episode.end)} 自然日`;
            const view = document.createElement("button");
            view.type = "button";
            view.className = "button-secondary";
            view.textContent = "查看回撤详情";
            view.addEventListener("click", () => openDrawdownDetail(episode));
            row.append(title, dates, view);
            return row;
          }));
          if (!sorted.length) {
            const empty = document.createElement("li");
            empty.textContent = "所选区间没有回撤记录。";
            list.append(empty);
          }
          more.hidden = limit >= sorted.length;
        }
        sort.onchange = () => {
          limit = 8;
          drawList();
        };
        more.onclick = () => {
          limit += 8;
          drawList();
        };
        drawList();
      }

      function renderDrawdownChart(points, daily, drawdowns, plot, amount, selectPoint) {
        const { x, width, left, right } = plot;
        const values = points.map(({ date }) => drawdowns.byDate.get(date)?.amount);
        const confirmed = daily.filter(({ date }) => drawdowns.byDate.has(date));
        const chart = $("#drawdown-chart");
        const selection = $("#drawdown-selection");
        selection.hidden = true;
        $("#drawdown-panel").hidden = false;
        $("#drawdown-metrics").hidden = !confirmed.length;
        $("#drawdown-history").hidden = !confirmed.length;
        chart.hidden = !confirmed.length;
        if (!confirmed.length) {
          $("#drawdown-status").textContent = "所选区间暂无已核对出入金的净值，无法计算回撤。";
          return () => {};
        }
        const maximum = confirmed.reduce((max, { date }) => Math.max(max, drawdowns.byDate.get(date).amount), 0);
        const lastAdjusted = adjustedPoints.at(-1);
        const current = drawdowns.byDate.get(lastAdjusted.date);
        $("#drawdown-current").textContent = current ? amount.format(current.amount) : "—";
        $("#drawdown-maximum").textContent = amount.format(maximum);
        $("#drawdown-status").textContent = `按扣除本金盈亏的历史高点计算 · 当前回撤截至 ${lastAdjusted.date}`;
        renderDrawdownHistory(drawdowns.episodes.filter((item) => item.peak <= daily.at(-1).date && item.end >= daily[0].date), amount);
        const top = 13, height = chart.clientHeight || 135, bottom = height - 25;
        const y = (value) => top + value / (maximum || 1) * (bottom - top - 7);
        const ticks = chartMonthTicks(points.map(({ date }) => date));
        const segments = [];
        let segment;
        values.forEach((value, index) => {
          if (!Number.isFinite(value)) {
            segment = undefined;
            return;
          }
          if (!segment || points[index - 1]?.baseline !== points[index].baseline) {
            segment = [];
            segments.push(segment);
          }
          segment.push([x(index), y(value)]);
        });
        const curves = segments.map((line) => {
          const path = line.map(([xx, yy]) => `${xx},${yy}`).join(" ");
          return `<polygon class="drawdown-area" points="${line[0][0]},${top} ${path} ${line.at(-1)[0]},${top}"/><polyline class="drawdown-line" points="${path}"/>`;
        }).join("");
        const compact = new Intl.NumberFormat("zh-CN", { notation: "compact", maximumFractionDigits: 2 });
        const axis = maximum ? `<line x1="${left}" x2="${width - right}" y1="${y(maximum)}" y2="${y(maximum)}" class="chart-gridline"/>
          <text x="${left - 7}" y="${y(maximum) + 4}" text-anchor="end" class="chart-label">${compact.format(-maximum)}</text>` : "";
        chart.innerHTML = `<svg viewBox="0 0 ${width} ${height}" role="img" aria-label="从累计盈亏高点计算的金额回撤">
          <line x1="${left}" x2="${width - right}" y1="${top}" y2="${top}" class="performance-zero"/>
          <text x="${left - 7}" y="${top + 4}" text-anchor="end" class="chart-label">0</text>
          ${axis}${curves}
          <line class="nav-selection-guide" y1="${top}" y2="${bottom}"/>
          <circle class="drawdown-marker" r="4"/>
          ${chartDateLabels(ticks, x, width, height - 5)}</svg>`;
        const marker = chart.querySelector(".drawdown-marker");
        const guide = chart.querySelector(".nav-selection-guide");
        chart.querySelector("svg").addEventListener("click", (event) => {
          const position = event.clientX - chart.getBoundingClientRect().left;
          const nearest = points.reduce((best, _, index) =>
            Math.abs(x(index) - position) < Math.abs(x(best) - position) ? index : best, 0);
          selectPoint(nearest);
        });
        return (index) => {
          const value = values[index];
          const selected = drawdowns.byDate.get(points[index].date);
          $("#drawdown-selected").textContent = selected ? amount.format(value) : "—";
          selection.hidden = false;
          selection.textContent = !selected ? `${points[index].date} · 回撤未核算`
            : selected.amount > 0 ? `${points[index].date} · 距 ${selected.peak} 高点 ${amount.format(value)}` : `${points[index].date} · 位于盈亏高点`;
          guide.setAttribute("x1", x(index));
          guide.setAttribute("x2", x(index));
          marker.setAttribute("visibility", Number.isFinite(value) ? "visible" : "hidden");
          if (Number.isFinite(value)) {
            marker.setAttribute("cx", x(index));
            marker.setAttribute("cy", y(value));
          }
        };
      }

      function renderNAV(message, canSync = true) {
        const nav = navSeries.get($("#nav-account").value) || [];
        const last = nav.at(-1);
        if (!last) {
          showNAVEmpty(member ? "上传账户净值 XML 后可查看账户表现。手工记录的交易单独统计。" : "暂无 IBKR 日终净值，请先同步账户净值。");
          return;
        }
        const adjustments = new Map(adjustedPoints.map((point) => [point.date, point]));
        const firstActive = nav.findIndex((point) => {
          const adjusted = adjustments.get(point.date);
          return [point.nav, adjusted?.principal, adjusted?.profit].some((value) => Number.isFinite(value) && value !== 0);
        });
        if (firstActive === -1) {
          showNAVEmpty("此账户目前只有零值快照，暂无账户表现可绘制。", false);
          $("#nav-controls").hidden = false;
          return;
        }
        const updated = adjustedPoints.at(-1);
        const coverage = updated && `本金 = ${updated.baseline} 净值 + 此后净入金 · 盈亏核算至 ${updated.date}`;
        $("#nav-status").textContent = message || (coverage
          ? coverage + (updated.date < last.date ? " · 后续仅有净值" : "")
          : "暂无已核对的资金流水，目前仅显示净值。");
        const sync = $("#nav-open-import");
        sync.textContent = member ? "上传资金流水" : "同步资金流水";
        sync.dataset.sync = "funding";
        sync.hidden = !canSync || Boolean(updated && updated.date >= last.date);
        $("#nav-controls").hidden = false;
        $("#nav-metrics").hidden = false;

        const chart = $("#nav-chart");
        chart.hidden = false;
        $("#nav-detail").hidden = false;
        const cutoff = navPeriodStart(last.date, navPeriod);
        const firstIndex = nav.findIndex((point, index) => index >= firstActive && point.date >= cutoff);
        const daily = nav.slice(firstIndex).map((point) => ({ ...adjustments.get(point.date), ...point }));
        const prior = firstIndex > firstActive ? adjustments.get(nav[firstIndex - 1].date) : undefined;
        const periodGranularity = navPeriod === "all" ? "month" : ["ytd", "1y"].includes(navPeriod) ? "week" : "day";
        const drilled = navDrilldown ? daily.filter(({ date }) => navBucket(date, periodGranularity) === navDrilldown) : [];
        if (!drilled.length) navDrilldown = undefined;
        const granularity = navDrilldown ? "day" : periodGranularity;
        const drawdowns = accountDrawdowns(adjustedPoints);
        const visibleDaily = navDrilldown ? drilled : daily;
        const points = navDisplayPoints(visibleDaily, granularity, prior, drawdowns.byDate);
        const from = points[0], to = points.at(-1);
        const amount = new Intl.NumberFormat("zh-CN", { style: "currency", currency: last.currency });
        const openingIndex = navDrilldown ? nav.findIndex(({ date }) => date === from.date) : firstIndex;
        const opening = openingIndex === firstActive ? from : adjustments.get(nav[openingIndex - 1]?.date);
        const periodSummary = $("#nav-period-summary");
        const profit = Number.isFinite(opening?.profit) && Number.isFinite(to.profit) && opening.baseline === to.baseline
          ? `区间盈亏 ${amount.format(to.profit - opening.profit)}${opening.date === from.date ? "（首末快照）" : ""}`
          : "区间盈亏待核算";
        const grain = {day: "逐日", week: "按周", month: "按月"}[granularity];
        periodSummary.textContent = `${from.date} 至 ${to.date} · ${grain} · 数据截至 ${last.date} · ${profit}`;
        periodSummary.hidden = false;
        const values = points.flatMap((point) => accountMetrics.map(({ key }) => point[key]).filter(Number.isFinite));
        const hasProfit = points.some((point) => Number.isFinite(point.profit));
        if (hasProfit) values.push(0);
        const min = values.reduce((low, value) => Math.min(low, value), Infinity);
        const max = values.reduce((high, value) => Math.max(high, value), -Infinity);
        const width = chart.clientWidth || 620, height = chart.clientHeight || 255;
        const left = 62, right = 14, top = 14, bottom = 25;
        const pad = (max - min) * .1 || Math.max(Math.abs(max) * .005, 1);
        const y = (amount) => top + (max + pad - amount) / (max - min + 2 * pad) * (height - top - bottom);
        const plotWidth = width - left - right;
        const x = (index) => left + (points.length > 1 ? index / (points.length - 1) : .5) * plotWidth;
        const ticks = chartMonthTicks(points.map((point) => point.date));
        const guides = ticks.map(({ index, priority }) =>
          `<line x1="${x(index)}" x2="${x(index)}" y1="${top}" y2="${height - bottom}" class="chart-date-tick${priority >= 2 ? " is-key-month" : ""}"/>`).join("");
        const compact = new Intl.NumberFormat("zh-CN", { notation: "compact", maximumFractionDigits: 2 });
        const gridValues = min === max ? [min] : [min, (min + max) / 2, max];
        if (hasProfit && !gridValues.includes(0)) gridValues.push(0);
        const grid = gridValues.filter((amount) => !hasProfit || amount === 0 || Math.abs(y(amount) - y(0)) >= 13).map((amount) =>
          `<line x1="${left}" x2="${width - right}" y1="${y(amount)}" y2="${y(amount)}" class="${hasProfit && amount === 0 ? "performance-zero" : "chart-gridline"}"/>
           <text x="${left - 7}" y="${y(amount) + 3}" text-anchor="end" class="chart-label">${compact.format(amount)}</text>`).join("");
        const lines = [accountMetrics[1], accountMetrics[0], accountMetrics[2]].map((metric) =>
          `<path class="nav-series" data-series="${metric.key}" d="${accountSeriesPath(points, metric, x, y)}"/>`).join("");
        const markers = accountMetrics.map(({ key }) => `<circle r="4" class="nav-marker" data-series="${key}"/>`).join("");
        chart.innerHTML = `<svg viewBox="0 0 ${width} ${height}" role="img" aria-label="本金、账户净值和扣除本金盈亏">
          ${grid}${guides}${lines}<line class="nav-selection-guide" y1="${top}" y2="${height - bottom}"/>${markers}
          ${chartDateLabels(ticks, x, width, height - 5)}</svg>`;
        const picker = $("#nav-point");
        const selection = chart.querySelector(".nav-selection-guide");
        const selectDrawdown = renderDrawdownChart(points, visibleDaily, drawdowns, { x, width, left, right }, amount, selectPoint);
        function selectPoint(index) {
          const point = points[index];
          selectedNAVDate = point.date;
          selectDrawdown(index);
          const labels = accountMetrics.map(({ key, label, id }) => {
            const value = point[key];
            const present = Number.isFinite(value);
            const metric = $(id);
            metric.textContent = present ? amount.format(value) : "—";
            if (key === "profit") {
              metric.classList.toggle("positive", value > 0);
              metric.classList.toggle("negative", value < 0);
            }
            const marker = chart.querySelector(`.nav-marker[data-series="${key}"]`);
            marker.setAttribute("visibility", present ? "visible" : "hidden");
            if (present) {
              marker.setAttribute("cx", x(index));
              marker.setAttribute("cy", y(value));
            }
            return `${label} ${metric.textContent}`;
          });
          selection.setAttribute("x1", x(index));
          selection.setAttribute("x2", x(index));
          const funding = $("#nav-funding-summary");
          funding.hidden = !Number.isFinite(point.principal);
          if (!funding.hidden) {
            funding.textContent = `基线后累计入金 ${amount.format(point.deposits)} · 累计出金 ${amount.format(point.withdrawals)} · 净入金 ${amount.format(point.deposits - point.withdrawals)}`;
          }
          picker.value = String(index);
          picker.setAttribute("aria-valuetext", [point.date, ...labels].join(" · "));
          $("#nav-value").textContent = `${point.date}${funding.hidden ? " · 本金和盈亏未核算" : ""}`;
          const drill = $("#nav-drill");
          const bucket = navBucket(point.date, periodGranularity);
          drill.hidden = granularity === "day";
          drill.textContent = periodGranularity === "week" ? "查看本周逐日" : "查看本月逐日";
          drill.onclick = () => {
            navDrilldown = bucket;
            renderNAV();
          };
          $("#nav-return-period").hidden = !navDrilldown;
        }
        picker.max = String(points.length - 1);
        picker.hidden = points.length === 1;
        picker.oninput = () => selectPoint(Number(picker.value));
        chart.querySelector("svg").addEventListener("click", (event) => {
          const position = event.clientX - chart.getBoundingClientRect().left;
          const nearest = points.reduce((best, _, index) =>
            Math.abs(x(index) - position) < Math.abs(x(best) - position) ? index : best, 0);
          selectPoint(nearest);
        });
        const previous = points.findIndex(({ date }) => date === selectedNAVDate);
        selectPoint(previous === -1 ? points.length - 1 : previous);
      }

      function navSyncScope() {
        const value = $("#nav-account").value;
        if (!value) return undefined;
        const [account, currency] = JSON.parse(value);
        return {id: account, currency};
      }

      $("#nav-open-import").addEventListener("click", () => {
        const kind = $("#nav-open-import").dataset.sync === "funding" ? "cash" : "nav";
        navigateView("import", "overview", {kind, scope: navSyncScope()});
      });
      $("#nav-account").addEventListener("change", () => {
        drawdownDetailEpisode = undefined;
        selectedNAVDate = "";
        navDrilldown = undefined;
        loadAdjustedNAV();
      });
      $("#nav-periods").addEventListener("click", (event) => {
        const button = event.target.closest("[data-nav-period]");
        if (!button) return;
        navPeriod = button.dataset.navPeriod;
        selectedNAVDate = "";
        navDrilldown = undefined;
        $("#nav-periods").querySelectorAll("[data-nav-period]").forEach((item) => {
          item.setAttribute("aria-pressed", String(item === button));
        });
        renderNAV();
      });
      $("#nav-return-period").addEventListener("click", () => {
        navDrilldown = undefined;
        renderNAV();
      });
      let navChartWidth = 0;
      new ResizeObserver(([entry]) => {
        const width = Math.round(entry.contentRect.width);
        if (width && width !== navChartWidth && navSeries.size) {
          navChartWidth = width;
          renderNAV();
        }
      }).observe($("#nav-chart"));

      const backfillButton = $("#nav-backfill-start");
      const backfillStatus = $("#nav-backfill-status");
      let backfillPoll;
      let backfillSubmitting = false;

      function showNAVBackfill(job) {
        const batches = job?.batches || [];
        const completed = batches.filter((batch) => batch.status === "done");
        const failures = batches.filter((batch) => batch.status === "failed");
        const running = job?.status === "running";
        const resumable = job?.status === "partial" || job?.status === "paused";
        backfillButton.disabled = running;
        backfillButton.textContent = running ? "同步中…" : resumable ? "继续未完成区间" : "回填净值历史";
        const first = completed.map((batch) => batch.first).sort()[0];
        const last = completed.map((batch) => batch.last).sort().at(-1);
        const snapshots = completed.reduce((sum, batch) => sum + batch.snapshots, 0);
        const state = { running: "正在回填", completed: "所请求批次已处理", partial: "有区间未获取", paused: "任务已暂停" }[job?.status];
        backfillStatus.textContent = job ? [
          state,
          `已保存 ${completed.length}/${batches.length} 批`,
          first && `${snapshots} 条快照（${first} 至 ${last}）`,
          failures.length && `${failures.length} 批未获取`
        ].filter(Boolean).join(" · ") : "";
        $("#nav-backfill-issues").hidden = failures.length === 0;
        $("#nav-backfill-issues-list").replaceChildren(...failures.map(({range, error}) => {
          const row = document.createElement("li");
          row.textContent = `${range.from} 至 ${range.to} · ${error}`;
          return row;
        }));
        return running;
      }

      async function checkNAVBackfill() {
        clearTimeout(backfillPoll);
        let pollAgain = false;
        try {
          const job = await apiRequest("/api/ibkr/nav/backfill");
          if (!backfillSubmitting) pollAgain = showNAVBackfill(job);
        } catch {
          backfillStatus.textContent = "暂时无法读取回填进度，正在重试。";
          pollAgain = true;
        }
        if (!sessionEnded && pollAgain && currentView === "import") backfillPoll = setTimeout(checkNAVBackfill, 2500);
      }

      backfillButton.addEventListener("click", async () => {
        if (backfillButton.disabled) return;
        backfillSubmitting = true;
        backfillButton.disabled = true;
        backfillStatus.textContent = "正在启动 NAV 回填…";
        try {
          const job = await apiRequest("/api/ibkr/nav/backfill", {
            method: "POST", headers: { "X-IBKR-Import": "1" }
          });
          showNAVBackfill(job);
          if (currentView === "import") backfillPoll = setTimeout(checkNAVBackfill, 1000);
        } catch (error) {
          backfillStatus.textContent = error.message;
          backfillButton.disabled = false;
        } finally {
          backfillSubmitting = false;
        }
      });

      const tradeBackfillButton = $("#trade-backfill-start");
      const tradeBackfillStatus = $("#trade-backfill-status");
      let tradeBackfillPoll;
      let tradeBackfillSubmitting = false;
      let tradeBackfillWasRunning = false;

      function showTradeBackfill(job) {
        const batches = job?.batches || [];
        const done = batches.filter((batch) => batch.status === "done");
        const failures = batches.filter((batch) => batch.status === "failed");
        const running = job?.status === "running";
        const retry = job?.status === "partial" || job?.status === "paused";
        tradeBackfillButton.disabled = running;
        tradeBackfillButton.textContent = running ? "同步中…" : retry ? "继续未完成区间" : "回填成交历史";
        const state = { running: "正在回填成交", completed: "同步完成", partial: "部分区间未获取", paused: "任务已暂停" }[job?.status];
        tradeBackfillStatus.textContent = job ? [
          state,
          `已归档 ${done.length}/${batches.length} 批 · ${done.reduce((sum, batch) => sum + batch.executions, 0)} 条原始成交`,
          job.first && `实际成交 ${job.first} 至 ${job.last}`,
          job.error
        ].filter(Boolean).join(" · ") : "";
        $("#trade-backfill-issues").hidden = failures.length === 0;
        $("#trade-backfill-issues-list").replaceChildren(...failures.map(({range, error}) => {
          const row = document.createElement("li");
          row.textContent = `${range.from} 至 ${range.to} · ${error}`;
          return row;
        }));
        const details = $("#trade-backfill-result");
        details.replaceChildren();
        if (!running && job?.result) {
          const result = job.result;
          const summary = document.createElement("p");
          summary.className = "review-feedback";
          summary.textContent = ibkrBatchSummary(result) + ` · 重复 ${result.duplicates} 笔`;
          details.append(summary);
          appendIBKRIssues(details, result.pending || [], result.conflicts || [], true);
          if (result.writtenClosings?.length) {
            const button = document.createElement("button");
            button.className = "button-secondary";
            button.type = "button";
            button.textContent = "查看本批交易";
            button.addEventListener("click", () => viewIBKRBatch(result.writtenClosings, "历史成交回填"));
            details.append(button);
          }
        }
        if (!running && tradeBackfillWasRunning && job?.result) refreshTradeBackfillResults();
        tradeBackfillWasRunning = running;
        return running;
      }

      async function refreshTradeBackfillResults() {
        loadIBKRSyncStatus();
        loadIBKRSourceStatus();
        if (currentView === "import") loadIBKRImportHistory();
        try {
          trades = await apiRequest("/api/trades");
          serverError = "";
          render();
        } catch {
          showToast("请刷新页面查看已同步的成交。");
        }
      }

      async function checkTradeBackfill() {
        clearTimeout(tradeBackfillPoll);
        let pollAgain = false;
        try {
          const job = await apiRequest("/api/import/ibkr/backfill");
          if (!tradeBackfillSubmitting) pollAgain = showTradeBackfill(job);
        } catch {
          tradeBackfillStatus.textContent = "暂时无法读取历史成交同步进度，正在重试。";
          pollAgain = true;
        }
        if (!sessionEnded && pollAgain && (currentView === "import" || tradeBackfillWasRunning)) tradeBackfillPoll = setTimeout(checkTradeBackfill, 2500);
      }

      tradeBackfillButton.addEventListener("click", async () => {
        if (tradeBackfillButton.disabled) return;
        tradeBackfillSubmitting = true;
        tradeBackfillButton.disabled = true;
        tradeBackfillStatus.textContent = "正在启动历史成交同步…";
        try {
          const job = await apiRequest("/api/import/ibkr/backfill", {
            method: "POST", headers: { "X-IBKR-Import": "1" }
          });
          showTradeBackfill(job);
          tradeBackfillPoll = setTimeout(checkTradeBackfill, 1000);
        } catch (error) {
          tradeBackfillStatus.textContent = error.message;
          tradeBackfillButton.disabled = false;
        } finally {
          tradeBackfillSubmitting = false;
        }
      });

      const refreshButton = $("#ibkr-refresh");
      const refreshResults = $("#ibkr-refresh-results");
      const workbenchRefresh = $("#ibkr-refresh-workbench");
      const refreshRetry = $("#ibkr-refresh-retry");
      const workbenchSummary = $("#ibkr-workbench-summary");
      function endWorkspace() {
        sessionEnded = true;
        clearTimeout(refreshTimer);
        clearTimeout(backfillPoll);
        clearTimeout(tradeBackfillPoll);
      }
      window.addEventListener("huikan-session-ended", endWorkspace);
      window.addEventListener("pagehide", endWorkspace);

      let refreshTimer;
      let refreshSubmitting = false;
      let refreshWasRunning = false;

      const refreshStates = {pending: "等待", running: "同步中", done: "已更新", failed: "未完成", skipped: "待配置"};
      const runStates = {running: "同步中", completed: "已完成", failed: "失败", partial: "待补齐", paused: "已中断"};
      let lastIBKRRefresh;

      function renderIBKRAttempt(stage, job, canRetry) {
        const row = document.createElement("li");
        const name = document.createElement("strong");
        name.textContent = ibkrSourceNames[stage.kind] || stage.kind;
        const body = document.createElement("div");
        const target = stage.requestTo || job.target;
        const requested = stage.from && target ? `请求 ${rangeText({from: stage.from, to: target})}` : target && `目标 ${target}`;
        const actual = stage.through ? `报表实际至 ${stage.through}` : "";
        const description = document.createElement("span");
        description.textContent = [refreshStates[stage.status], requested, actual,
          stage.result && ibkrBatchSummary(stage.result), stage.error].filter(Boolean).join(" · ");
        body.append(description);
        if (stage.receipts?.length) {
          const scopes = document.createElement("p");
          scopes.className = "import-subtitle";
          scopes.textContent = stage.receipts.map(({account, currency, through}) =>
            `${scopeLabel(account, currency)} 至 ${through}`).join(" / ");
          body.append(scopes);
        }
        if (canRetry && ["failed", "skipped"].includes(stage.status)) {
          const configured = coverageReport?.sources.find(({kind}) => kind === stage.kind)?.configured;
          const action = document.createElement("button");
          action.type = "button";
          action.className = "leaps-link";
          action.dataset.retrySync = "true";
          const needsConfig = configured === false || (configured === undefined && stage.status === "skipped");
          action.textContent = needsConfig ? "查看报表配置" : "重试此项";
          action.disabled = refreshWasRunning || refreshSubmitting;
          action.addEventListener("click", () => {
            if (needsConfig) {
              showImportPane("status");
              const help = $("#ibkr-config-help");
              help.open = true;
              help.querySelector("summary").focus();
              help.scrollIntoView({block: "nearest"});
            } else {
              submitIBKRRefresh(true, job.runId, stage.kind);
            }
          });
          body.append(action);
        }
        row.append(name, body);
        return row;
      }

      async function loadIBKRRunHistory() {
        const list = $("#ibkr-run-list");
        try {
          const records = await apiRequest("/api/ibkr/runs");
          const groups = new Map();
          for (const item of records) {
            if (!groups.has(item.runId)) groups.set(item.runId, []);
            groups.get(item.runId).push(item);
          }
          const issuesOnly = $("#ibkr-history-issues-only").checked;
          const labels = {...ibkrSourceNames, refresh: "一键增量同步", xml: "成交 XML", "positions-xml": "持仓 XML",
            "nav-history": "净值历史回填", "trade-history": "成交历史回填"};
          const dateTime = new Intl.DateTimeFormat("zh-CN", {dateStyle: "medium", timeStyle: "short"});
          const entries = [];
          for (const attempts of groups.values()) {
            const latest = attempts[0];
            if (issuesOnly && attempts.every(({result}) => !["failed", "partial", "paused"].includes(result.status) &&
              !result.result?.pending?.length && !result.result?.conflicts?.length &&
              !result.stages?.some((stage) => stage.result?.pending?.length || stage.result?.conflicts?.length))) continue;
            const entry = document.createElement("details");
            entry.className = "ibkr-history-entry";
            entry.open = entries.length === 0;
            const title = document.createElement("summary");
            title.textContent = [labels[latest.kind], dateTime.format(new Date(latest.startedAt)),
              runStates[latest.result.status], attempts.length > 1 && `${attempts.length} 次尝试`].filter(Boolean).join(" · ");
            entry.append(title);
            for (const [index, item] of attempts.entries()) {
              const attempt = document.createElement("section");
              const result = item.result;
              const header = document.createElement("p");
              const range = result.range ? rangeText(result.range) : result.target;
              const trigger = item.attempt === 1 ? "首次运行" : `重试 ${item.attempt - 1}`;
              header.textContent = [trigger, dateTime.format(new Date(item.startedAt)), range && `请求 ${range}`,
                result.through && `实际至 ${result.through}`, runStates[result.status], result.error].filter(Boolean).join(" · ");
              attempt.append(header);
              const rows = document.createElement("ul");
              rows.className = "import-job-list";
              for (const stage of result.stages || []) {
                const canRetry = index === 0 && !refreshWasRunning && result.status !== "running";
                rows.append(renderIBKRAttempt(stage, result, canRetry));
              }
              for (const batch of result.batches || []) {
                const row = document.createElement("li");
                row.textContent = [rangeText(batch.range), refreshStates[batch.status],
                  batch.last && `实际至 ${batch.last}`, batch.error].filter(Boolean).join(" · ");
                rows.append(row);
              }
              if (rows.children.length) attempt.append(rows);
              if (result.retryKinds?.length) {
                const note = document.createElement("p");
                note.textContent = `本次重试 ${result.retryKinds.map((kind) => ibkrSourceNames[kind]).join("、")}`;
                attempt.append(note);
              }
              entry.append(attempt);
            }
            entries.push(entry);
          }
          list.replaceChildren(...(entries.length ? entries : [issuesOnly ? "没有符合筛选的运行。" : "暂无同步运行记录。"]));
        } catch {
          list.textContent = "暂时无法读取运行记录。";
        }
      }

      function renderIBKRRefresh(job) {
        const running = job?.status === "running";
        lastIBKRRefresh = job;
        const finished = refreshWasRunning && !running && job;
        refreshWasRunning = running;
        for (const button of [refreshButton, workbenchRefresh]) {
          button.disabled = running;
          button.textContent = running ? "正在同步…" : "同步最新数据";
        }
        const stages = job?.stages || [];
        const failed = stages.filter((stage) => stage.status === "failed");
        const completed = stages.filter((stage) => stage.status === "done");
        const skipped = stages.filter((stage) => stage.status === "skipped");
        const configNow = (kind) => coverageReport?.sources.find((source) => source.kind === kind)?.configured;
        refreshRetry.hidden = running || ![...failed, ...skipped].some((stage) =>
          configNow(stage.kind) ?? stage.status === "failed");
        refreshRetry.disabled = running;
        refreshResults.hidden = !job;
        const headline = !job ? "暂无增量同步记录。" : running ? `正在同步 · ${completed.length}/${stages.length} 项完成`
          : failed.length || skipped.length
            ? [`${completed.length} 项完成`, failed.length && `${failed.length} 项待补齐`, skipped.length && `${skipped.length} 项配置待核对`].filter(Boolean).join(" · ")
            : "最新数据同步完成";
        workbenchSummary.textContent = headline + (job?.target ? ` · 本轮目标 ${job.target}` : "");
        refreshResults.textContent = headline;
        const list = $("#ibkr-workbench-results");
        list.replaceChildren(...stages.map((stage) => renderIBKRAttempt(stage, job, !running)));
        const issues = $("#ibkr-workbench-issues");
        issues.replaceChildren();
        const result = stages.find(({kind}) => kind === "trades")?.result;
        if (result) appendIBKRIssues(issues, result.pending || [], result.conflicts || [], true);
        if (finished) {
          refreshTradeBackfillResults();
          loadNAV();
          if (currentView === "pmcc" && stages.some(({kind}) => kind === "positions")) pmccPage?.load();
          if (currentView === "import" && activeImportPane === "history") loadIBKRImportHistory();
          loadIBKRSourceStatus();
        }
        return running;
      }

      function showRefreshError(message) {
        refreshResults.hidden = false;
        refreshResults.textContent = message;
        workbenchSummary.textContent = message;
      }

      async function checkIBKRRefresh() {
        clearTimeout(refreshTimer);
        try {
          const job = await apiRequest("/api/ibkr/refresh");
          if (!sessionEnded && !refreshSubmitting && renderIBKRRefresh(job)) refreshTimer = setTimeout(checkIBKRRefresh, 2200);
        } catch {
          showRefreshError("暂时无法读取同步进度。");
          if (!sessionEnded && refreshWasRunning) refreshTimer = setTimeout(checkIBKRRefresh, 3500);
        }
      }

      async function submitIBKRRefresh(retry = false, runId, kind) {
        if (refreshSubmitting || refreshWasRunning) return;
        refreshSubmitting = true;
        for (const button of [refreshButton, workbenchRefresh, refreshRetry]) button.disabled = true;
        showRefreshError("正在启动增量同步…");
        try {
          const params = new URLSearchParams();
          if (retry) params.set("retry", "failed");
          if (runId) params.set("run", runId);
          if (kind) params.set("kind", kind);
          const job = await apiRequest("/api/ibkr/refresh" + (params.size ? "?" + params : ""), {
            method: "POST", headers: { "X-IBKR-Import": "1" }
          });
          if (currentView === "import") showImportPane("status");
          if (!sessionEnded && renderIBKRRefresh(job)) refreshTimer = setTimeout(checkIBKRRefresh, 1000);
        } catch (error) {
          showRefreshError(error.message);
          for (const button of [refreshButton, workbenchRefresh, refreshRetry]) button.disabled = false;
          loadIBKRSourceStatus();
        } finally {
          refreshSubmitting = false;
        }
      }

      refreshButton.addEventListener("click", () => submitIBKRRefresh());
      workbenchRefresh.addEventListener("click", () => {
        showImportPane("status");
        submitIBKRRefresh();
      });
      refreshRetry.addEventListener("click", () => {
        showImportPane("status");
        submitIBKRRefresh(true);
      });

      $("#import-position-file").addEventListener("change", async (event) => {
        const input = event.currentTarget;
        const file = input.files[0];
        if (!file) return;
        const feedback = $("#import-position-feedback");
        input.disabled = true;
        feedback.textContent = "正在核对持仓与结算报表…";
        try {
          const saved = await apiRequest("/api/pmcc/positions/import", {
            method: "POST", headers: {"Content-Type": "application/xml", "X-PMCC": "1"}, body: file
          });
          feedback.textContent = `已保存 ${saved.snapshots} 份持仓快照和 ${saved.settlements} 条结算记录`;
          loadIBKRSourceStatus();
        } catch (error) {
          feedback.textContent = error.message;
        } finally {
          input.disabled = false;
          input.value = "";
        }
      });

      const pmccTemplate = $("#pmcc-template");
      const pmccPage = pmccTemplate ? setupPMCCPage(pmccTemplate, { $, apiRequest, money, navigateView }) : null;

      function reviewTradeKey(trade) {
        return trade.closingKey || (trade.ibkrCloseId ? "close:" + trade.ibkrCloseId : "trade:" + trade.id);
      }

      function spyEvidenceDates(records, key) {
        const matching = records.filter((trade) => reviewTradeKey(trade) === key && spySymbolPattern.test(trade.asset.toUpperCase()));
        if (!matching.length) return [];
        const openings = [...new Set(matching.map((trade) => trade.openDate).filter(Boolean))].sort();
        const closings = [...new Set(matching.map((trade) => trade.date).filter(Boolean))].sort();
        const { side, asset } = matching[0];
        const symbol = asset.toUpperCase();
        return [
          ...openings.map((date) => ({ date, side, symbol, kind: "open", label: openings.length > 1 ? "开仓 " + date.slice(5) + " 日 K" : "开仓日 K" })),
          ...closings.map((date) => ({ date, side, symbol, label: closings.length > 1 ? "平仓 " + date.slice(5) + " 日 K" : "平仓日 K" }))
        ];
      }

      $("#export-csv").addEventListener("click", exportCSV);
      let spyHistory;
      const spySymbolPattern = /^[A-Z0-9][A-Z0-9.-]{0,14}$/;
      let spySymbol = "SPY";
      const spySymbols = new Set([spySymbol]);
      let spyHistoryKey = "";
      let spyHistoryFetched = 0;
      let spyRequestKey = "";
      let spyRequestNumber = 0;
      let spyCustomRange;
      let spyRenderedWidth = 0;
      let spyPriceWindow = "";
      let spyTimeAxis;
      let spyScaleTimer;
      let spyDays = new Map();
      let selectedSPYDay = "";
      let selectedSPYSide = ""; // The buy/sell marker on a single closing, including same-day round trips.

      // Mirror ledger.chainOpen. A reference by itself does not prove an opening.
      function spyOpenKey(trade) {
        if (!trade.openDate || !(trade.entry > 0) || Number.isFinite(trade.ibkrRealized)) return undefined;
        return trade.ibkrOpenId && trade.ibkrCloseId ? "open:" + trade.ibkrOpenId : "entry:" + trade.id;
      }

      function spyTradeDays(records, position, symbol = spySymbol) {
        const days = new Map();
        const add = (date, side, key, trade, isOpen) => {
          if (!days.has(date)) days.set(date, { buy: new Map(), sell: new Map() });
          const fills = days.get(date)[side];
          const prior = fills.get(key);
          const price = isOpen ? trade.entry : trade.exit;
          const premium = price * trade.quantity * trade.multiplier;
          if (prior) {
            if (trade.id < prior.id) prior.id = trade.id;
            prior.quantity += trade.quantity;
            prior.premium += premium;
          } else {
            fills.set(key, { ...trade, isOpen, price, premium });
          }
        };
        for (const trade of records) {
          if (trade.asset.toUpperCase() !== symbol || !hasOptionDetails(trade) ||
              (trade.side !== "long" && trade.side !== "short") ||
              (position !== "all" && trade.side !== position)) continue;
          const isLong = trade.side === "long";
          const openKey = spyOpenKey(trade);
          if (openKey) add(trade.openDate, isLong ? "buy" : "sell", openKey, trade, true);
          if (trade.date) add(trade.date, isLong ? "sell" : "buy", reviewTradeKey(trade), trade, false);
        }
        return days;
      }

      function renderSPYSymbols() {
        const candidates = new Set(spySymbols);
        candidates.add("SPY");
        for (const trade of trades) {
          const symbol = trade.asset.toUpperCase();
          if (hasOptionDetails(trade) && spySymbolPattern.test(symbol)) candidates.add(symbol);
        }
        const options = [...candidates].sort().map((symbol) => {
          const label = document.createElement("label");
          const check = document.createElement("input");
          check.type = "checkbox";
          check.value = symbol;
          check.checked = spySymbols.has(symbol);
          check.disabled = check.checked && spySymbols.size === 1;
          check.addEventListener("change", () => {
            if (check.checked) {
              spySymbols.add(symbol);
              switchSPYSymbol(symbol);
            } else {
              spySymbols.delete(symbol);
              if (spySymbol === symbol) switchSPYSymbol([...spySymbols][0]);
              else renderSPYSymbols();
            }
            $("#spy-symbol-options").querySelectorAll("input").forEach((input) => {
              if (input.value === symbol && !input.disabled) input.focus();
            });
          });
          label.append(check, symbol);
          return label;
        });
        $("#spy-symbol-options").replaceChildren(...options);
        const tabs = [...spySymbols].map((symbol) => {
          const button = document.createElement("button");
          button.type = "button";
          button.className = "button-secondary";
          button.textContent = symbol;
          button.setAttribute("aria-pressed", String(spySymbol === symbol));
          button.addEventListener("click", () => {
            switchSPYSymbol(symbol);
            [...$("#spy-symbol-tabs").children].find((item) => item.textContent === symbol)?.focus();
          });
          return button;
        });
        $("#spy-symbol-tabs").replaceChildren(...tabs);
        $("#spy-title").textContent = spySymbol + " 日 K 与期权买卖点";
        $("#spy-chart").setAttribute("aria-label", spySymbol + " 日 K 图表");
      }

      let agentFocus, agentChartReady;
      const agentReset = $("#ag-reset");
      let beforeChain;
      const chain = createTradeChain({
        $, request: apiRequest, esc: escapeHTML, money, signed: signedCash, keyOf: reviewTradeKey, openKeyOf: spyOpenKey,
        pnl: calcPnl, today: localDateString, trades: () => trades, source: () => agentFocus,
        enter() {
          beforeChain = { history:spyHistory, key:spyHistoryKey, fetched:spyHistoryFetched,
            date:selectedSPYDay, side:selectedSPYSide, x:$("#spy-chart").scrollLeft, y:window.scrollY };
          $("#spy-view").classList.add("chain-on");
          if (agentReset) agentReset.hidden = true;
          agent?.refresh();
        },
        segment(date) {
          ++spyRequestNumber;
          spyRequestKey = "";
          selectedSPYDay = date;
          loadSPY();
        },
        selectDay(date) {
          selectSPYDay(date);
        },
        leave(restore) {
          ++spyRequestNumber;
          spyRequestKey = "";
          $("#spy-view").classList.remove("chain-on");
          if (agentReset) agentReset.hidden = !agentFocus;
          clearSPYChart();
          const old = beforeChain;
          beforeChain = null;
          if (restore) {
            spyHistory = old.history;
            spyHistoryKey = old.key;
            spyHistoryFetched = old.fetched;
            selectedSPYDay = old.date;
            selectedSPYSide = old.side;
            if (spyHistory) {
              renderSPY();
              $("#spy-chart").scrollLeft = old.x;
              syncSPYScroll();
            } else loadSPY();
            window.scrollTo({top:old.y,behavior:"instant"});
            agent?.refresh();
          }
        },
        expire() {
          clearAgentFocus();
          clearSPYChart();
          $("#spy-retry").hidden = true;
          $("#spy-status").textContent = "交易已变化或不可用，请刷新后重新查询。";
          agent?.refresh();
        }
      });
      function clearAgentFocus() {
        chain.reset();
        ++spyRequestNumber;
        spyRequestKey = "";
        $("#chain-expand").hidden = true;
        agentFocus = undefined;
        selectedSPYSide = "";
        $("#spy-reset").hidden = true;
        if (agentReset) agentReset.hidden = true;
      }
      $("#spy-reset").onclick = () => {
        clearAgentFocus();
        $("#spy-position").value = "all";
        if (spyHistory) renderSPY();
        agent?.refresh();
      };
      if (agentReset) agentReset.onclick = $("#spy-reset").onclick;
      function switchSPYSymbol(symbol) {
        spySymbol = symbol;
        clearAgentFocus();
        renderSPYSymbols();
        loadSPY();
      }

      function setSPYCustomRange(from, to) {
        spyCustomRange = { from, to };
        $("#spy-range").value = "custom";
        $("#spy-custom-dates").hidden = false;
        $("#spy-from").value = from;
        $("#spy-to").value = to;
      }

      function clearSPYChart() {
        clearTimeout(spyScaleTimer);
        const chart = $("#spy-chart");
        chart.style.minHeight = chain.active && chart.offsetHeight ? chart.offsetHeight + "px" : "";
        if (chart.contains(document.activeElement)) chart.focus({preventScroll:true});
        chart.removeAttribute("aria-busy");
        $("#spy-review").hidden = true;
        $("#spy-action").textContent = $("#spy-observation").textContent = "";
        $("#spy-values").replaceChildren();
        selectedSPYSide = "";
        spyHistory = undefined;
        spyHistoryKey = "";
        spyTimeAxis = undefined;
        selectedSPYDay = "";
        $("#spy-chart").replaceChildren();
        $("#spy-chart").scrollLeft = 0;
        $("#spy-visible-dates").textContent = "";
        $("#spy-price-readout").hidden = true;
        $("#spy-details").hidden = true;
        $("#spy-pan").hidden = true;
      }

      async function loadSPY(force = false) {
        const params = new URLSearchParams({ symbol: spySymbol });
        const queryRange = chain.range || ($("#spy-range").value === "custom" && spyCustomRange);
        if (queryRange) {
          params.set("from", queryRange.from);
          params.set("to", queryRange.to);
        }
        const key = params.toString();
        if (!force && spyHistoryKey === key && !spyHistory.stale && !spyHistory.missingSession && Date.now() - spyHistoryFetched < 5 * 60000) {
          renderSPY();
          return;
        }
        if (spyRequestKey === key && (!agentFocus || chain.active)) return;
        const request = ++spyRequestNumber;
        spyRequestKey = key;
        if (spyHistoryKey !== key) {
          clearSPYChart();
          if (chain.active) {
            selectedSPYDay = chain.active.data.events[chain.active.index].date;
            $("#spy-chart").setAttribute("aria-busy","true");
            updateSPYReview();
          }
        }
        $("#spy-status").textContent = "正在读取 " + spySymbol + " 日线…";
        $("#spy-retry").hidden = true;
        try {
          const history = await apiRequest("/api/market/candles?" + key);
          if (request !== spyRequestNumber) return;
          $("#spy-chart").removeAttribute("aria-busy");
          $("#spy-chart").style.minHeight = "";
          spyHistory = history;
          spyHistoryKey = key;
          spyHistoryFetched = Date.now();
          renderSPY();
        } catch (error) {
          if (request !== spyRequestNumber) return;
          $("#spy-chart").removeAttribute("aria-busy");
          $("#spy-chart").style.minHeight = "";
          if (chain.active) updateSPYReview();
          $("#spy-status").textContent = error.message + (chain.active ? " · 成交时间线仍可查看" : "");
          $("#spy-retry").hidden = false;
        } finally {
          if (request === spyRequestNumber) spyRequestKey = "";
        }
      }

      function spyContractTotal(fills) {
        let total = 0;
        for (const fill of fills.values()) total += fill.quantity;
        return total;
      }

      function spyDayNet(day) {
        const total = (fills) => fills ? [...fills.values()].reduce((sum, fill) => sum + fill.premium, 0) : 0;
        const net = total(day?.sell) - total(day?.buy);
        return Math.round(net * 100) / 100 || 0;
      }

      function signedCash(value) {
        return (value > 0 ? "+" : "") + money(value);
      }

      function spyDailyQuote(history, date) {
        const index = history.findIndex((candle) => candle.date === date);
        if (index < 0) return null;
        const close = history[index].close;
        const previous = history[index - 1]?.close;
        return { close, change: previous > 0 ? (close - previous) / previous : null };
      }

      function spyCloseText(close) {
        if (close == null) return "—";
        return spySymbol === "SPX" || spySymbol === "XSP"
          ? close.toLocaleString("en-US", {maximumFractionDigits:spySymbol === "XSP" ? 3 : 2}) + " 点"
          : formatUSD(close);
      }

      // Build targets from the whole displayed range, independent of the SVG viewport.
      function spyTargets(candles, days, single) {
        const targets = [];
        for (const {date} of candles) {
          const day = days.get(date);
          if (!day) continue;
          if (!single) targets.push({date});
          else {
            const sides = day.buy.values().next().value?.isOpen ? ["buy","sell"] : ["sell","buy"];
            for (const side of sides) if (day[side].size) targets.push({date,side});
          }
        }
        return targets;
      }

      function adjacentSPYTargets(targets, date, side) {
        const index = targets.findIndex(t => t.date === date && (!side || t.side === side));
        if (index >= 0) return [targets[index-1], targets[index+1]];
        // The user can still inspect a session with no fills.
        const after = targets.findIndex(t => t.date > date);
        return after < 0 ? [targets.at(-1), null] : [targets[after-1], targets[after]];
      }

      function spySteps() {
        const focus = chain.active;
        if (focus) return [focus.data.events[focus.index-1], focus.data.events[focus.index+1]];
        return adjacentSPYTargets(spyTimeAxis?.targets || [], selectedSPYDay, selectedSPYSide);
      }

      function stepSPYReview(offset) {
        const target = spySteps()[offset < 0 ? 0 : 1];
        if (!target) return false;
        if (chain.active) chain.jump(chain.active.index + offset, "step");
        else {
          chain.reset();
          selectSPYDay(target.date, true, target.side);
        }
        return true;
      }

      $("#spy-prev-step").onclick = () => stepSPYReview(-1);
      $("#spy-next-step").onclick = () => stepSPYReview(1);

      function updateSPYReview() {
        const focus = chain.active;
        $("#spy-review").hidden = !focus && !spyTimeAxis;
        if ($("#spy-review").hidden) return;
        const steps = spySteps();
        const labels = focus ? ["上一步","下一步"] : agentFocus
          ? ["上一个开平仓点","下一个开平仓点"] : ["上一成交日","下一成交日"];
        const buttons = [$("#spy-prev-step"),$("#spy-next-step")];
        buttons.forEach((button,i) => {
          button.textContent = labels[i];
          button.disabled = !steps[i];
        });
        const event = focus?.data.events[focus.index];
        const date = event?.date ?? selectedSPYDay;
        // Only use a candle from the displayed segment, never the extra prior sessions.
        const close = spyTimeAxis?.candles.find(c => c.date === date)?.close;
        const values = [];
        let title = date, note = "";
        if (event) {
          title = `#${focus.index+1}　${date}　${chain.action(event)} ${chain.quantity(event)}`;
          if (date < chain.range.from || date > chain.range.to) note = "所选操作在当前分段外";
          else if (close == null) note = $("#spy-chart").hasAttribute("aria-busy") ? "行情加载中" : "成交日缺日 K";
          if (selectedSPYDay && date !== selectedSPYDay) {
            const observed = spyTimeAxis?.candles.find(c => c.date === selectedSPYDay);
            if (observed) note = [note, `观察日 ${observed.date} 收盘 ${spyCloseText(observed.close)}`].filter(Boolean).join(" · ");
          }
          values.push(["成交权利金",money(event.price)],
            ["操作后持仓",event.qtyAfter == null ? "—" : event.qtyAfter + " 张"],
            ["剩余均价",event.avgCostAfter == null ? "—" : money(event.avgCostAfter)]);
        } else {
          const day = spyDays.get(date);
          if (!day) note = "当日无符合条件的成交";
          else if (agentFocus) {
            const fills = day[selectedSPYSide];
            const fill = fills.values().next().value;
            const action = (selectedSPYSide === "buy" ? "买入" : "卖出") + (fill.isOpen ? "开仓" : "平仓");
            title += "　" + action + (fill.isOpen ? " · 已匹配 " : " ") + spyContractTotal(fills) + " 张";
          } else {
            values.push(["买入",spyContractTotal(day.buy)+" 张"], ["卖出",spyContractTotal(day.sell)+" 张"],
              ["权利金净额（未扣费）",signedCash(spyDayNet(day))]);
          }
        }
        values.push([event ? "成交日标的收盘" : "标的收盘", spyCloseText(close)]);
        $("#spy-action").textContent = title;
        $("#spy-observation").textContent = note;
        $("#spy-values").innerHTML = values.map(([label,value]) =>
          `<div><dt>${label}</dt><dd>${escapeHTML(value)}</dd></div>`).join("");
      }

      function highlightSPYDay() {
        $("#spy-chart").querySelectorAll("[data-spy-day]").forEach(marker => {
          const match = marker.dataset.spyDay === selectedSPYDay &&
            (!selectedSPYSide || !marker.dataset.side || marker.dataset.side === selectedSPYSide);
          marker.classList.toggle("is-selected",match);
        });
      }

      function selectSPYDay(date, reveal = true, side = "") {
        selectedSPYDay = date;
        selectedSPYSide = "";
        const day = spyDays.get(date);
        if (agentFocus && !chain.active && day) {
          selectedSPYSide = day[side]?.size ? side : spyTimeAxis?.targets.find(t => t.date === date)?.side;
        }
        const dateSelect = $("#spy-trade-day");
        dateSelect.value = date;
        $("#spy-prev-day").disabled = dateSelect.selectedIndex <= 0;
        $("#spy-next-day").disabled = dateSelect.selectedIndex < 0 || dateSelect.selectedIndex >= dateSelect.options.length - 1;
        const quote = spyTimeAxis?.candles.some(c => c.date === date) && spyDailyQuote(spyHistory.candles, date);
        $("#spy-price-readout").hidden = !quote;
        if (quote) {
          $("#spy-price-close").textContent = date + " · 收盘 " + spyCloseText(quote.close) + " · 较前收";
          const change = $("#spy-price-change");
          change.textContent = quote.change === null ? "—（无上一交易日收盘价）" : pnlPercent.format(quote.change);
          change.className = quote.change > 0 ? "positive" : quote.change < 0 ? "negative" : "";
        }
        const chart = $("#spy-chart");
        if (reveal && spyTimeAxis) {
          const { candles, layout } = spyTimeAxis;
          const index = candles.findIndex((candle) => candle.date === date);
          const x = layout.left + layout.step * (index + 0.5);
          const margin = chain.active ? spyBadgeWidth(chain.active.index + 1) / 2 + 4 : day ? 10 : 0;
          if (index >= 0 && (x - margin < chart.scrollLeft + layout.axis || x + margin > chart.scrollLeft + chart.clientWidth)) {
            chart.scrollLeft = x - chart.clientWidth / 2;
          }
        }
        syncSPYDateGuide();
        highlightSPYDay();
        updateSPYReview();
        if (chain.active) return;
        const net = spyDayNet(day);
        $("#spy-day-summary").textContent = day
          ? `当日净额 ${signedCash(net)} ｜ 买入 ${spyContractTotal(day.buy)} 张 · ${day.buy.size} 笔 ｜ 卖出 ${spyContractTotal(day.sell)} 张 · ${day.sell.size} 笔`
          : "当日无符合筛选条件的期权成交。";
        const byExecutionTime = (a, b) => (a.isOpen ? a.openedAt || "~" : "~")
          .localeCompare(b.isOpen ? b.openedAt || "~" : "~");
        const buys = [...(day?.buy.values() || [])].sort(byExecutionTime);
        const sells = [...(day?.sell.values() || [])].sort(byExecutionTime);
        const fillRow = (fill, isBuy) => {
          const row = document.createElement("li");
          const type = fill.optionType === "call" ? "Call" : "Put";
          const time = fill.isOpen && fill.openedAt ? fill.openedAt.replace("T", " ") + " · " : "";
          const side = (isBuy ? "买入" : "卖出") + (fill.isOpen ? "开仓" : "平仓");
          const quantity = fill.isOpen ? "已匹配 " + fill.quantity : fill.quantity;
          const position = fill.side === "long" ? "Long " : "Short ";
          row.textContent = side + " · " + time + fill.asset.toUpperCase() + " " + position + type + " " + formatUSD(fill.strike) +
            " · 到期 " + fill.expiration + " · " + quantity + " 张 · 权利金 " + formatUSD(fill.price) + " · 合计 " + money(fill.premium);
          return row;
        };
        $("#spy-fills").replaceChildren(...buys.map((fill) => fillRow(fill, true)), ...sells.map((fill) => fillRow(fill, false)));
      }

      function spyMarkerGroups(fills) {
        const groups = { long: { quantity: 0, count: 0 }, short: { quantity: 0, count: 0 } };
        for (const fill of fills?.values() || []) {
          groups[fill.side].quantity += fill.quantity;
          groups[fill.side].count++;
        }
        return groups;
      }

      function spyVisibleBounds(count, layout, scrollLeft, viewportWidth) {
        const first = Math.min(count - 1, Math.max(0, Math.floor((scrollLeft + layout.axis - layout.left) / layout.step)));
        const last = Math.min(count, Math.max(first + 1, Math.ceil((scrollLeft + viewportWidth - layout.left) / layout.step)));
        return { first, last };
      }

      function syncSPYDateGuide() {
        const guide = $("#spy-day-guide");
        if (!guide || !spyTimeAxis) return;
        const { candles, layout } = spyTimeAxis;
        const index = candles.findIndex((candle) => candle.date === selectedSPYDay);
        const chart = $("#spy-chart");
        const x = layout.left + layout.step * (index + 0.5);
        const viewportEnd = Math.min(layout.width, chart.scrollLeft + chart.clientWidth);
        const visible = index >= 0 && x >= chart.scrollLeft && x <= viewportEnd;
        guide.setAttribute("visibility", visible ? "visible" : "hidden");
        if (!visible) return;
        guide.setAttribute("transform", `translate(${x} 0)`);
        const minX = chart.scrollLeft + 72;
        const maxX = viewportEnd - 72;
        const label = $("#spy-day-guide-label");
        label.setAttribute("x", Math.max(minX, Math.min(maxX, x)) - x);
        const change = spyDailyQuote(spyHistory.candles, selectedSPYDay)?.change;
        label.textContent = change == null ? selectedSPYDay : selectedSPYDay + " · " + pnlPercent.format(change);
      }

      function syncSPYScroll() {
        const chart = $("#spy-chart");
        const slider = $("#spy-scroll");
        const max = Math.max(0, chart.scrollWidth - chart.clientWidth);
        slider.max = String(max);
        slider.value = String(Math.round(chart.scrollLeft));
        $("#spy-pan").hidden = max === 0;
        $("#spy-price-axis")?.setAttribute("transform", "translate(" + chart.scrollLeft + " 0)");
        if (spyTimeAxis && chart.clientWidth) {
          const { candles, layout } = spyTimeAxis;
          const { first, last } = spyVisibleBounds(candles.length, layout, chart.scrollLeft, chart.clientWidth);
          const range = `当前可见：${candles[first].date} 至 ${candles[last - 1].date}`;
          if ($("#spy-visible-dates").textContent !== range) $("#spy-visible-dates").textContent = range;
          syncSPYDateGuide();
        }
      }

      function spyBadgeWidth(number) {
        return 18 + String(number).length * 8;
      }

      function spyChartLayout(candleCount, viewportWidth, packed, inset) {
        const axis = viewportWidth < 440 && packed ? 46 : 59;
        const left = axis + inset;
        const width = packed ? viewportWidth : candleCount * 14 + 80 + 2 * inset;
        const right = width - Math.max(16, inset);
        return { width, axis, left, right, step: (right - left) / candleCount };
      }

      // Reserve the entire selected outline even for unselected points so stepping never moves them.
      function placeSPYMarker(placed, x, initialY, direction, halfWidth, halfHeight) {
        const nearby = placed.filter(p => Math.abs(x - p.x) < halfWidth + p.halfWidth + 2);
        let y = initialY;
        for (const point of nearby.sort((a,b) => direction * (a.y - b.y))) {
          const clearance = halfHeight + point.halfHeight + 2;
          if (Math.abs(y - point.y) < clearance) y = point.y + direction * clearance;
        }
        placed.push({x,y,halfWidth,halfHeight});
        return y;
      }

      function spyVisiblePrices(candles, layout, scrollLeft, viewportWidth, localScale) {
        const { first, last } = localScale
          ? spyVisibleBounds(candles.length, layout, scrollLeft, viewportWidth)
          : { first: 0, last: candles.length };
        const visible = candles.slice(first, last);
        const low = Math.min(...visible.map((candle) => candle.low));
        const high = Math.max(...visible.map((candle) => candle.high));
        const pad = localScale ? Math.max((high - low) * 0.08, 0.05) : 0;
        return { low: low - pad, high: high + pad, key: first + ":" + last };
      }

      function scheduleSPYScale() {
        clearTimeout(spyScaleTimer);
        const chart = $("#spy-chart");
        if (spyHistory?.candles.length && chart.clientWidth && chart.scrollWidth > chart.clientWidth &&
            (chain.active || $("#spy-range").value !== "6")) {
          spyScaleTimer = setTimeout(() => renderSPY(true), 120);
        }
      }

      function spyDateTicks(candles, byMonth) {
        const months = chartMonthTicks(candles.map((candle) => candle.date));
        if (byMonth) return months;
        const boundaries = new Set(months.map((tick) => tick.index));
        let previousWeek = "";
        const weeks = candles.flatMap(({ date }, index) => {
          const monday = new Date(date + "T00:00:00Z");
          monday.setUTCDate(monday.getUTCDate() - (monday.getUTCDay() + 6) % 7);
          const week = monday.toISOString().slice(0, 10);
          if (week === previousWeek) return [];
          previousWeek = week;
          return boundaries.has(index) ? [] : [{ index, label: date.slice(5), priority: 0 }];
        });
        return [...months, ...weeks].sort((a, b) => a.index - b.index);
      }

      function spyRangeStart(latest, months) {
        const end = new Date(latest + "T00:00:00Z");
        const start = new Date(Date.UTC(end.getUTCFullYear(), end.getUTCMonth() - months, 1));
        const lastDay = new Date(Date.UTC(start.getUTCFullYear(), start.getUTCMonth() + 1, 0)).getUTCDate();
        start.setUTCDate(Math.min(end.getUTCDate(), lastDay));
        return start.toISOString().slice(0, 10);
      }

      function renderSPY(viewportOnly = false) {
        const history = spyHistory.candles;
        const range = $("#spy-range").value;
        const custom = chain.range || (range === "custom" ? spyCustomRange : null);
        const months = custom ? (Date.parse(custom.to) - Date.parse(custom.from)) / (86400000 * 30) : Number(range);
        const latest = history.at(-1)?.date;
        const start = custom?.from || (latest && spyRangeStart(latest, months));
        const candles = history.filter((candle) => candle.date >= start && (!custom || candle.date <= custom.to));
        const missing = spyHistory.missingSession;
        // A viewport redraw must retain the retry action for a missing trade date.
        if (!viewportOnly) $("#spy-retry").hidden = !spyHistory.stale && !missing;
        if (!candles.length) {
          chain.checkDates(candles);
          $("#spy-chart").replaceChildren();
          spyTimeAxis = undefined;
          updateSPYReview();
          $("#spy-price-readout").hidden = true;
          $("#spy-details").hidden = true;
          $("#spy-pan").hidden = true;
          $("#spy-visible-dates").textContent = "";
          $("#spy-status").textContent = missing ? `${spySymbol} 暂缺 ${missing} 的完整日 K，请稍后重试。` : spySymbol + " 在所选日期内暂无日 K。";
          return;
        }
        spyDays = spyTradeDays(agentFocus && !chain.active ? trades.filter(t => reviewTradeKey(t) === agentFocus.key) : trades, $("#spy-position").value);
        const visibleDays = chain.active?.byDay || spyDays;
        const tradeDates = candles.filter(candle => visibleDays.has(candle.date));
        const chart = $("#spy-chart");
        spyRenderedWidth = chart.clientWidth;
        const packed = chain.active ? months <= 6 : range === "6" || (custom && months <= 6);
        // Keep adjacent monthly ticks legible when the chain starts in December.
        const chartWidth = chain.active && packed ? Math.max(spyRenderedWidth, candles.length * 5 + 80) : spyRenderedWidth;
        const inset = chain.active ? spyBadgeWidth(chain.active.data.events.length) / 2 + 5 : 0;
        const layout = spyChartLayout(candles.length, chartWidth || 640, packed, inset);
        const { width, left, right, step } = layout;
        const localScale = !packed && spyRenderedWidth > 0 && width > spyRenderedWidth;
        if (viewportOnly && !localScale) return;
        const scrollLeft = localScale ? Math.min(chart.scrollLeft, width - spyRenderedWidth) : 0;
        const prices = spyVisiblePrices(candles, layout, scrollLeft, spyRenderedWidth, localScale);
        if (viewportOnly && spyPriceWindow === prices.key) return;
        spyPriceWindow = prices.key;
        const radius = 6.5;
        const top = 60, bottom = 380;
        const span = prices.high - prices.low || 1;
        const y = (price) => top + (prices.high - price) / span * (bottom - top);
        const tickCount = 7;
        const ticks = Array.from({ length: tickCount }, (_, index) => {
          const price = prices.high - index * span / (tickCount - 1);
          return { price, row: y(price) };
        });
        const grid = ticks.map(({ row }) =>
          `<line class="chart-gridline" x1="${left}" x2="${right}" y1="${row}" y2="${row}"/>`
        ).join("");
        const priceLabels = ticks.map(({ price, row }) =>
          `<text class="chart-label" x="${layout.axis - 6}" y="${row + 4}" text-anchor="end">${price.toFixed(2)}</text>`
        ).join("");
        const placed = [], markerLayer = [], leaders = [];
        let markerTop = top, markerBottom = bottom;
        const markers = (index, x, wick, fills, isBuy) => {
          const date = candles[index].date;
          if (localScale && (wick < top || wick > bottom)) return "";
          const focus = chain.active;
          const groups = spyMarkerGroups(!focus || !fills ? fills : new Map([...fills].filter(([key]) => !focus.keys.has(key))));
          const direction = isBuy ? 1 : -1;
          const action = isBuy ? "买入" : "卖出";
          // Keep the badge clear of adjacent wicks on a compressed date axis.
          function clearWicks(halfWidth) {
            const reach = Math.floor(halfWidth / step + 0.5);
            let edge = wick;
            for (let j = Math.max(0,index-reach); j <= Math.min(candles.length-1,index+reach); j++) {
              edge = isBuy ? Math.max(edge,y(candles[j].low)) : Math.min(edge,y(candles[j].high));
            }
            return localScale ? Math.max(top,Math.min(bottom,edge)) : edge;
          }
          let anchor = wick;
          const points = (focus?.byDay.get(date) || []).filter(({event}) => (event.action==="buy")===isBuy).map(({event,i}) => {
            const number = i + 1, width = spyBadgeWidth(number);
            const edge = clearWicks(width/2 + 4);
            const start = isBuy ? Math.max(anchor,edge) : Math.min(anchor,edge);
            const cy = placeSPYMarker(placed, x, start + direction * 19, direction, width/2 + 4, 14);
            markerTop = Math.min(markerTop, cy - 14);
            markerBottom = Math.max(markerBottom, cy + 14);
            leaders.push(`<line class="chain-leader ${isBuy ? "" : "spy-sell"}" x1="${x}" x2="${x}" y1="${anchor}" y2="${cy - direction * 10}"/>`);
            anchor = cy + direction * 10;
            const label = `第 ${number} 次操作 · ${date} · ${chain.action(event)} ${chain.quantity(event)}`;
            return `<g class="chain-point ${isBuy?"":"spy-sell"}" tabindex="0" role="button" aria-label="${escapeHTML(label)}" aria-pressed="${focus.index===i}" data-chain-point="${i}">
              <title>${escapeHTML(label)}</title>
              <rect class="chain-ring" x="${x-width/2-3}" y="${cy-13}" width="${width+6}" height="26" rx="8"/>
              <rect class="chain-badge" x="${x-width/2}" y="${cy-10}" width="${width}" height="20" rx="5"/>
              <text x="${x}" y="${cy}" text-anchor="middle" dominant-baseline="central">#${number}</text></g>`;
          }).join("");
          return points + ["long", "short"].map((position) => {
            const group = groups[position];
            if (!group.count) return "";
            const isShort = position === "short";
            const edge = clearWicks(10);
            const initialY = (isBuy ? Math.max(anchor,edge) : Math.min(anchor,edge)) + direction * (7 + radius);
            const markerY = placeSPYMarker(placed, x, initialY, direction, 10, 10);
            markerTop = Math.min(markerTop, markerY - 10);
            markerBottom = Math.max(markerBottom, markerY + 10);
            leaders.push(`<line class="spy-leader ${isBuy ? "" : "spy-sell"}" x1="${x}" x2="${x}" y1="${anchor}" y2="${markerY - direction * radius}"/>`);
            anchor = markerY + direction * radius;
            const quantity = String(group.quantity);
            const fontSize = Math.min(10, 19 / quantity.length);
            const number = `<text x="${x}" y="${markerY}" text-anchor="middle" dominant-baseline="central" font-size="${fontSize}">${quantity}</text>`;
            return `<g class="spy-marker ${isBuy ? "" : "spy-sell"} ${isShort ? "spy-short" : ""}" data-spy-day="${date}" data-position="${position}" data-side="${isBuy?"buy":"sell"}"
              ${focus?'aria-hidden="true"':`role="button" tabindex="0" aria-label="${date} ${position} ${action} ${quantity} 张，${agentFocus?"查看当日明细":"查看交易链路"}"`}>
              <title>${date} · ${isShort ? "Short" : "Long"} ${action} ${quantity} 张 · ${group.count} 笔</title>
              <circle class="spy-marker-ring" cx="${x}" cy="${markerY}" r="9"/>
              <circle class="spy-marker-shape" cx="${x}" cy="${markerY}" r="${radius}"/>
              ${number}
            </g>`;
          }).join("");
        };
        const candleHits = candles.map((candle, index) =>
          `<rect class="spy-candle-hit" data-spy-day="${candle.date}" x="${left + step * index}" y="${top}" width="${step}" height="${bottom - top}"/>`
        ).join("");
        const candleClip = localScale
          ? `<defs><clipPath id="spy-candle-clip"><rect x="${left}" y="${top}" width="${right - left}" height="${bottom - top}"/></clipPath></defs>`
          : "";
        const marks = candles.map((candle, index) => {
          const x = left + step * (index + 0.5);
          const candleWidth = Math.min(step * 0.85, 13);
          const body = Math.max(1, Math.abs(y(candle.open) - y(candle.close)));
          const group = spyDays.get(candle.date);
          if (group || chain.active?.byDay.has(candle.date)) {
            markerLayer.push(markers(index, x, y(candle.low), group?.buy, true),
              markers(index, x, y(candle.high), group?.sell, false));
          }
          return `<g class="spy-candle ${candle.close >= candle.open ? "spy-up" : "spy-down"}" data-spy-day="${candle.date}"${localScale ? ' clip-path="url(#spy-candle-clip)"' : ""}>
            <title>${candle.date} · 开 ${candle.open} · 高 ${candle.high} · 低 ${candle.low} · 收 ${candle.close}</title>
            <line x1="${x}" x2="${x}" y1="${y(candle.high)}" y2="${y(candle.low)}"/>
            <rect x="${x - candleWidth / 2}" y="${y(Math.max(candle.open, candle.close))}" width="${candleWidth}" height="${body}"/>
          </g>`;
        }).join("");
        const dailyNet = candles.map((candle) => spyDayNet(spyDays.get(candle.date)));
        const plotShift = Math.max(0, 6 - markerTop);
        const cashZero = Math.max(bottom + 122, markerBottom + 72) + plotShift;
        const chartHeight = cashZero + 110;
        const peakCash = Math.max(...dailyNet.map(Math.abs));
        const cashScale = peakCash ? 52 / peakCash : 0;
        const cashWidth = Math.min(step * 0.65, 13);
        const cashBars = dailyNet.map((value, index) => {
          const date = candles[index].date;
          if (!spyDays.has(date)) return "";
          const x = left + step * (index + 0.5);
          const height = Math.abs(value) * cashScale;
          const shape = value
            ? `<rect x="${x - cashWidth / 2}" y="${value > 0 ? cashZero - height : cashZero}" width="${cashWidth}" height="${height}" fill="${value > 0 ? "var(--green)" : "var(--red)"}"/>`
            : `<circle cx="${x}" cy="${cashZero}" r="2.5" fill="var(--muted)"/>`;
          return `<g class="spy-cash-bar" data-spy-day="${date}">
            <title>${date} · 权利金净额 ${signedCash(value)}</title>
            ${shape}
          </g>`;
        }).join("");
        const cashLimit = new Intl.NumberFormat("en-US", {
          style: "currency", currency: "USD", notation: "compact", maximumFractionDigits: 1
        }).format(peakCash);
        const cashAxis = `<text class="chart-label" x="${left}" y="${cashZero - 64}">每日权利金净额</text>
          <line class="chart-zero" x1="${left}" x2="${right}" y1="${cashZero}" y2="${cashZero}"/>
          <text class="chart-label" x="${left - 6}" y="${cashZero + 4}" text-anchor="end">$0</text>
          ${peakCash ? `<text class="chart-label" x="${left - 6}" y="${cashZero - 48}" text-anchor="end">${cashLimit}</text>
            <text class="chart-label" x="${left - 6}" y="${cashZero + 56}" text-anchor="end">−${cashLimit}</text>` : ""}`;

        const ticksByDate = spyDateTicks(candles, months >= 6 || !!chain.active);
        const tickX = (index) => left + step * (index + 0.5);
        const dateGrid = ticksByDate.map(({ index, priority }) => {
          const x = tickX(index);
          return `<line class="chart-date-tick${priority >= 2 ? " is-key-month" : ""}" x1="${x}" x2="${x}" y1="${top + plotShift}" y2="${cashZero + 57}"/>`;
        }).join("");
        const dateLabels = chartDateLabels(ticksByDate, tickX, width, cashZero + 75);
        const dayGuide = `<g id="spy-day-guide" visibility="hidden" pointer-events="none">
          <line class="spy-date-guide" x1="0" x2="0" y1="${top + plotShift}" y2="${cashZero + 79}"/>
          <text class="chart-label spy-date-selected" id="spy-day-guide-label" y="${cashZero + 98}" text-anchor="middle"></text>
        </g>`;
        const priceAxis = `<g id="spy-price-axis" pointer-events="none">
          ${width > spyRenderedWidth ? `<rect x="0" y="${top - 8}" width="${layout.axis}" height="${bottom - top + 16}" fill="var(--paper)"/>` : ""}
          ${priceLabels}
        </g>`;
        const targets = chain.active ? [] : spyTargets(tradeDates, spyDays, !!agentFocus);
        spyTimeAxis = { candles, layout, targets };
        // Replacing the SVG removes its focused child. Keep key input local to the chart.
        if (chart.contains(document.activeElement) && document.activeElement !== chart) {
          chart.focus({preventScroll:true});
        }
        chart.innerHTML = `<svg viewBox="0 0 ${width} ${chartHeight}" width="${width}" height="${chartHeight}" role="group" aria-label="${spySymbol} 日 K 线、期权买卖标记和${chain.active?"持仓变化":"每日权利金净额"}">${candleClip}${dateGrid}${dayGuide}<g transform="translate(0 ${plotShift})">${grid}${candleHits}${marks}${leaders.join("")}${markerLayer.join("")}${priceAxis}</g>${chain.active ? chain.stair(candles,tickX,cashZero,left,right) : cashAxis+cashBars}${dateLabels}</svg>`;
        if (localScale) chart.scrollLeft = scrollLeft;
        if (viewportOnly) {
          highlightSPYDay();
          syncSPYScroll();
          return;
        }
        if (!selectedSPYDay) chart.scrollLeft = chart.scrollWidth;
        $("#spy-status").textContent = (chain.active ? "交易链路 · " : agentFocus?.clipped ? "仅当前平仓 · 早期开仓超出 366 天范围 · " : agentFocus ? "仅当前平仓 · " : "") + `${spySymbol} · ${candles[0].date} 至 ${candles.at(-1).date} · ${candles.length} 根日 K · ${tradeDates.length} 个成交日${localScale ? " · 价格轴随可见日期缩放" : ""} · 行情来源 ${spyHistory.source || "Nasdaq"}${spyHistory.stale ? "（缓存）" : ""}${missing ? " · 暂缺 " + missing + " 的完整日 K" : ""}`;
        $("#spy-details").hidden = false;
        const options = candles.map(({ date }) => new Option(date, date));
        $("#spy-trade-day").replaceChildren(...options);
        const keepDay = chain.active || candles.some(c => c.date === selectedSPYDay);
        selectSPYDay(keepDay ? selectedSPYDay : candles.at(-1).date, true, selectedSPYSide);
        chain.checkDates(candles);
        syncSPYScroll();
        scheduleSPYScale();
      }

      $("#spy-scroll").addEventListener("input", (event) => {
        $("#spy-chart").scrollLeft = Number(event.target.value);
      });
      $("#spy-chart").addEventListener("scroll", () => {
        syncSPYScroll();
        scheduleSPYScale();
      });
      new ResizeObserver(() => {
        const width = $("#spy-chart").clientWidth;
        const fitWidth = !!chain.active || ["6", "custom"].includes($("#spy-range").value);
        if (spyHistory && width && width !== spyRenderedWidth && fitWidth) {
          renderSPY();
        } else {
          syncSPYScroll();
          scheduleSPYScale();
        }
      }).observe($("#spy-chart"));
      $("#spy-retry").addEventListener("click", () => loadSPY(true));
      $("#spy-range").addEventListener("change", (event) => {
        clearAgentFocus();
        const range = event.target.value;
        if (range === "custom") {
          const today = localDateString();
          setSPYCustomRange(spyCustomRange?.from || spyRangeStart(today, 6), spyCustomRange?.to || today);
        } else {
          $("#spy-custom-dates").hidden = true;
        }
        loadSPY();
      });
      $("#spy-custom-dates").addEventListener("submit", (event) => {
        event.preventDefault();
        const from = $("#spy-from").value;
        const to = $("#spy-to").value;
        if (from > to || to > localDateString() || Date.parse(to) - Date.parse(from) > 366 * 86400000) {
          $("#spy-status").textContent = "请选择有效日期，自定义区间最长 366 天。";
          return;
        }
        clearAgentFocus();
        setSPYCustomRange(from, to);
        loadSPY();
      });
      $("#spy-position").addEventListener("change", () => {
        clearAgentFocus();
        loadSPY();
      });
      function stepSPYDay(offset) {
        chain.reset();
        const dateSelect = $("#spy-trade-day");
        const option = dateSelect.options[dateSelect.selectedIndex + offset];
        if (option) selectSPYDay(option.value);
      }

      $("#spy-prev-day").addEventListener("click", () => stepSPYDay(-1));
      $("#spy-next-day").addEventListener("click", () => stepSPYDay(1));
      $("#spy-trade-day").addEventListener("change", (event) => {
        chain.reset();
        selectSPYDay(event.target.value);
      });
      function spyActivate(event) {
        const point=event.target.closest("[data-chain-point]");
        if (point && chain.active) return chain.jump(Number(point.dataset.chainPoint),"chart");
        const dot=event.target.closest(".spy-marker");
        if (dot && !chain.active && !agentFocus) {
          const fills=spyDays.get(dot.dataset.spyDay)?.[dot.dataset.side];
          if (fills) chain.choose([...fills.values()].filter(f=>f.side===dot.dataset.position),dot);
          return;
        }
        const marker = event.target.closest("[data-spy-day]");
        if (marker) {
          if (!chain.active) chain.reset();
          selectSPYDay(marker.dataset.spyDay, false, marker.dataset.side);
        }
      }
      $("#spy-chart").addEventListener("click",spyActivate);
      $("#spy-chart").addEventListener("keydown",event=>{
        if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey || event.isComposing) return;
        const marker = event.target.closest('[role="button"]');
        if (event.target !== event.currentTarget && !marker) return;
        if (event.key === "ArrowLeft" || event.key === "ArrowRight") {
          event.preventDefault();
          const moved = stepSPYReview(event.key === "ArrowLeft" ? -1 : 1);
          if (moved && marker && marker.isConnected) {
            const selected = chain.active ? '.chain-point[aria-pressed=true]' : '.spy-marker.is-selected';
            (event.currentTarget.querySelector(selected) || event.currentTarget).focus({preventScroll:true});
          }
        } else if (["Enter"," "].includes(event.key) && marker) {
          event.preventDefault();
          spyActivate(event);
        }
      });

      const openLEAPS = setupLEAPS({ $, apiRequest, escapeHTML, money, chartMonthTicks, chartDateRows, openRisk: () => navigateView("risk") });
      const openRisk = setupRiskWorkspace({ chartMonthTicks, chartDateLabels,
        $, apiRequest, escapeHTML,
        openImport: (kind, scope) => navigateView("import", "risk", {kind, scope}),
        openDrawdown: async (account) => {
          if (!account) return;
          navigateView("overview");
          const key = JSON.stringify([account.id, account.currency]);
          if (!navSeries.has(key)) await loadNAV();
          if (!navSeries.has(key) || currentView !== "overview") return;
          if ($("#nav-account").value !== key) {
            $("#nav-account").value = key;
            await loadAdjustedNAV();
          }
          if (currentView === "overview") $("#drawdown-panel").scrollIntoView({ block: "start" });
        }
      });

      if (member && !guest) {
        $("#switch-space").onclick = async event => {
          event.currentTarget.disabled = true;
          try {
            await apiRequest("/api/workspace/switch",{method:"POST"});
            window.authChanged();
          } catch (error) {
            $("#switch-space").disabled = false;
            showToast(error.message);
          }
        };
        $("#open-ibkr-sync").textContent = "导入报表";
        $("#risk-import").textContent = "导入报表";
        $("#ibkr-back-to-import").textContent = "返回报表导入";
        $("#ibkr-import-title").textContent = demo ? "示例空间不接收个人报表" : "导入个人 IBKR 报表";
        $(".import-hero .import-subtitle").textContent = demo ? "请在上方切换到个人空间后上传。" : "只写入你的个人空间。无需提供券商密码或 Flex Token。";
        $('[data-import-pane="history-sync"]').textContent = "上传 XML";
        for (const kind of ["nav","cash"]) {
          $("#member-"+kind).onchange = async event => {
            const input = event.target, file = input.files[0];
            if (!file) return;
            const status = $("#member-report-status");
            input.disabled = true;
            status.textContent = "正在核对报表…";
            try {
              const result = await apiRequest("/api/ibkr/"+(kind==="nav" ? "nav" : "cash-flow")+"/import", {
                method:"POST", headers:{"Content-Type":"application/xml"}, body:file
              });
              status.textContent = kind==="nav" ? `已保存 ${result.snapshots} 条净值。` : `已保存 ${result.periods} 个资金流水区间。`;
              await loadNAV();
            } catch (error) { status.textContent = error.message; }
            finally { input.value = ""; input.disabled = false; }
          };
        }
      }

      const positions = createPositionPanel(apiRequest, escapeHTML, account =>
        navigateView("import", "trades", {kind: "positions", scope: {id: account, currency: "USD"}}));

      const journal = setupJournal({
        $, apiRequest, escapeHTML, hasOptionDetails, holdingDays, calcPnl, money, localDateString,
        reviewTradeKey, saveJournalNote, saveRating, ratingOptions, savingRatings, openTagEditor,
        demo, openModal, navigateView, showToast, spySymbolPattern,
        getState: () => ({ loaded: tradesLoaded, error: serverError, trades }),
        groupClosedTrades,
        showChart: async key => {
          const message = await showClosingChart(key);
          if (currentView === "spy") agent?.refresh();
          if (currentView === "journal" || (agentFocus?.key === key && !agentFocus.shown)) showToast(message);
        }
      });
      const menu = $("#workspace-menu");
      document.addEventListener("click", event => {
        if (!menu.contains(event.target)) menu.open = false;
      });
      document.addEventListener("keydown", event => {
        if (event.key === "Escape" && menu.open) {
          menu.open = false;
          menu.querySelector("summary").focus();
        }
      });
      $(".brand").addEventListener("click", event => {
        if (event.ctrlKey || event.metaKey || event.shiftKey) return;
        event.preventDefault();
        navigateView("journal");
      });
      $("#find-trade").addEventListener("click", journal.search);

      // Only server-rendered navigation can activate a page, including via old history.
      const availableViews = new Set(Array.from(document.querySelectorAll("[data-view]"), item => item.dataset.view));
      function showView(view, scroll = true) {
        if (!availableViews.has(view)) view = "overview";
        currentView = view;
        menu.open = false;
        $(".main").dataset.page = view;
        window.guestUsage?.view(view);
        positions.enter(view);
        if (view !== "spy") clearAgentFocus();
        const calendar = view === "calendar";
        const importing = view === "import";
        const pmcc = view === "pmcc";
        const leaps = view === "leaps";
        const risk = view === "risk";
        $("#risk-view").hidden = !risk;
        if (risk) openRisk();
        else openRisk.close();
        $("#leaps-view").hidden = !leaps;
        if (leaps) openLEAPS();
        if (pmcc) pmccPage.open();
        else pmccPage?.close();
        $("#ibkr-import-page").hidden = !importing;
        $("#new-trade").hidden = demo || !["trades", "spy"].includes(view);
        $(".topbar").hidden = ["journal", "calendar", "risk", "leaps"].includes(view);
        $("#ibkr-batch-filter").hidden = view !== "trades" || !ibkrBatchClosings;
        $("#drawdown-back").hidden = Boolean(drawdownTradeRange?.keys);
        $("#drawdown-trade-filter").hidden = view !== "trades" || !drawdownTradeRange;
        if (importing) {
          const backLabel = { journal: "返回交易日志", trades: "返回交易记录", pmcc: pmccPage && "返回 PMCC", risk: "返回风险工作台" };
          $("#ibkr-import-back").textContent = backLabel[history.state?.returnView] || "返回复盘总览";
          prepareImportPage();
          if (!member) { checkNAVBackfill(); checkTradeBackfill(); }
        }
        if (!importing) {
          clearTimeout(backfillPoll);
          clearTimeout(tradeBackfillPoll);
          if (tradeBackfillWasRunning) checkTradeBackfill();
        }
        $("#journal-view").hidden = view !== "overview";
        $("#trades-section").hidden = view !== "trades";
        $("#spy-view").hidden = view !== "spy";
        if (view === "spy") {
          renderSPYSymbols();
          agentChartReady = loadSPY();
        }
        $("#calendar-view").hidden = !calendar;
        $("#log-view").hidden = view !== "journal";
        journal.enter(view);
        document.querySelectorAll("[data-view]").forEach((item) => {
          const active = item.dataset.view === view;
          item.classList.toggle("active", active);
          if (active) item.setAttribute("aria-current", "page");
          else item.removeAttribute("aria-current");
        });
        const titles = { journal: "交易日志", overview: "复盘总览", trades: "交易记录", calendar: "复盘日历", spy: "买卖点", import: member ? "导入报表" : "数据同步", pmcc: "PMCC 策略", leaps: "交易信号", risk: "风险工作台" };
        $("#page-title").textContent = titles[view];
        document.title = "回看 · " + titles[view] + (guest ? " · 游客模式" : "");
        if (view === "trades") renderTrades();
        if (scroll) window.scrollTo({ top: 0, behavior: "instant" });
      }

      function navigateView(view, returnView, sync = {}) {
        let hash = view === "journal" ? "" : "#" + view;
        if (view === "import") {
          const params = new URLSearchParams();
          if (sync.kind) params.set("kind", sync.kind);
          if (sync.upload) params.set("action", "positions-upload");
          if (sync.scope?.id) {
            params.set("account", sync.scope.id);
            if (sync.scope.currency) params.set("currency", sync.scope.currency);
          }
          if (params.size) hash += "?" + params;
          coverageAccount.value = "";
          activeImportPane = "status";
          focusSyncSource = Boolean(sync.kind);
        }
        if (location.hash !== hash || history.state?.view !== view || history.state?.returnView !== returnView) {
          history.pushState({ view, returnView }, "", location.pathname + location.search + hash);
        }
        showView(view);
        if (view === "import" && !sync.kind) $("#ibkr-import-back").focus({ preventScroll: true });
      }

      function viewFromLocation() {
        const view = location.hash.slice(1).split("?")[0];
        if (view) return availableViews.has(view) ? view : "overview";
        return history.state?.view || "journal";
      }

      window.addEventListener("popstate", () => {
        if (viewFromLocation() === "import") {
          activeImportPane = "status";
          coverageAccount.value = "";
          focusSyncSource = Boolean(viewScope().get("kind"));
        }
        showView(viewFromLocation());
      });
      document.querySelectorAll("[data-view]").forEach((button) => {
        button.addEventListener("click", () => {
          if (button.dataset.view === "trades" || button.dataset.view === "overview") {
            clearIBKRBatch();
            clearDrawdownTrades();
          }
          navigateView(button.dataset.view);
        });
      });
      focusSyncSource = Boolean(viewScope().get("kind"));
      showView(viewFromLocation(), false);
      let agentSelection = "";
      $("#trade-rows").addEventListener("click", event => {
        const row = event.target.closest("[data-review-row]");
        if (!row) return;
        agentSelection = row.dataset.reviewRow;
        for (const item of $("#trade-rows").querySelectorAll("[data-review-row]")) item.classList.toggle("ag-selected", item === row);
        agent.refresh();
      });
      function agentContext() {
        const viewingClosed = currentView === "trades" && !$("#closed-panel").hidden;
        const range = viewingClosed ? drawdownTradeRange : null;
        const [account, currency] = currentView === "overview" ? JSON.parse($("#nav-account").value || "[]") :
          currentView === "risk" ? JSON.parse($("#risk-account").value || "[]") :
          currentView === "trades" && !viewingClosed ? [$("#pos-account")?.value] : [range?.account];
        const selected = currentView==="spy" && !chain.active && agentFocus?.shown ? agentFocus.key :
          viewingClosed && $("#trade-rows .ag-selected") ? agentSelection : "";
        const page = {closed:currentView==="trades" && !$("#closed-panel").hidden,accountFiltered:Boolean(account),view:currentView, title:$("#page-title").textContent, selected:Boolean(selected)};
        if (viewingClosed) Object.assign(page, {
          from:range?.from, to:range?.to, asset:range?.asset, side:$("#side-filter").value,
          tagFiltered: Boolean($("#tag-filter").value), result:$("#result-filter").value, search:$("#trade-search").value, batch:Boolean(ibkrBatchClosings || range?.ids)
        });
        return {page,account:account || "",currency:currency || "",selected,today:localDateString()};
      }
      function agentLocate(key) {
        positions.locateClosed();
        let index = filteredTrades().findIndex(t => reviewTradeKey(t) === key);
        if (index < 0 || currentView !== "trades") {
          if (!trades.some(t => reviewTradeKey(t) === key)) throw Error("交易已不存在");
          clearIBKRBatch();
          clearDrawdownTrades();
          $("#trade-search").value = $("#tag-filter").value = "";
          $("#side-filter").value = $("#result-filter").value = "all";
          navigateView("trades");
          index = filteredTrades().findIndex(t => reviewTradeKey(t) === key);
        }
        if (index < 0) throw Error("未找到交易");
        tradePage = Math.floor(index / Number($("#trade-page-size").value)) + 1;
        renderTrades();
        const row = [...$("#trade-rows").querySelectorAll("[data-review-row]")].find(r => r.dataset.reviewRow === key);
        if (!row) throw Error("未找到交易行");
        agentSelection = key;
        row.classList.add("ag-selected");
        row.focus({preventScroll:true});
        row.scrollIntoView({block:"center",behavior:"instant"});
      }
      function agentChart(reply) {
        return showClosingChart(reply.Keys[0], reply);
      }

      async function showClosingChart(key, reply) {
        chain.reset();
        const lots = trades.filter(t => reviewTradeKey(t) === key);
        const points = spyEvidenceDates(lots, key);
        if (!points.length) return "无法展示日 K，交易已变化或标的不支持。";
        if (reply && (Math.abs(lots.reduce((n,t)=>n+calcPnl(t),0)-reply.PnL)>=0.005 ||
            lots.some(t=>t.asset!==reply.Asset))) return "交易数据已更新，请刷新后重试。";
        const dates = points.map(p=>p.date).sort();
        const first = dates[0], last = dates.at(-1);
        const span = (Date.parse(last)-Date.parse(first))/86400000;
        if (reply && span>366) return "开平仓跨度超过图表上限 366 天，无法同时显示。";
        const pad = span > 366 ? 14 : Math.min(14, Math.floor((366-span)/2));
        const shift = (date,days)=>new Date(Date.parse(date)+days*86400000).toISOString().slice(0,10);
        const end = [shift(last,pad), localDateString()].sort()[0];
        const start = span > 366 ? shift(end,-366) : shift(first,-pad);
        const focus = {key, clipped: span > 366, recheck:reply?.recheck};
        $("#chain-expand").hidden = false;
        agentFocus = focus;
        spySymbol = points[0].symbol;
        spySymbols.add(spySymbol);
        setSPYCustomRange(start, end);
        $("#spy-position").value = points[0].side;
        $("#spy-reset").hidden = false;
        if (agentReset) agentReset.hidden = false;
        navigateView("spy");
        await agentChartReady;
        if (currentView !== "spy" || focus !== agentFocus) return "页面已变化，未确认展示。";
        const labels = [], missing = [];
        if (lots.some(t=>!t.openDate || !(t.entry>0))) missing.push("部分开仓明细缺失");
        for (const point of points) {
          const open = point.kind==="open";
          const buy = (point.side==="long")===open;
          const text = point.date+" "+(buy?"买入":"卖出")+(open?"开仓":"平仓");
          const selector = buy ? ":not(.spy-sell)" : ".spy-sell";
          const shown = $("#spy-chart .spy-marker"+selector+'[data-spy-day="'+CSS.escape(point.date)+'"]');
          (shown ? labels : missing).push(text);
        }
        const result = [labels.length ? "已标记 "+labels.join("、") : "未能显示交易标记",
          missing.length ? "未展示："+missing.join("、") : "",
          !labels.length ? $("#spy-status").textContent : ""].filter(Boolean).join(" · ");
        focus.shown = labels.length>0;
        return spySymbol+" · "+result;
      }
      function agentApply(reply) {
        const item = reply.Charts?.[0];
        if (reply.ResultKind && (reply.Keys?.length !== reply.Charts?.length ||
            new Set(reply.Keys).size !== reply.Keys.length ||
            reply.Charts.some((card,i) => card.Key !== reply.Keys[i]))) {
          throw Error("交易排名与卡片不一致，请重新查询。");
        }
        for (const item of reply.Charts || []) {
          const lots = trades.filter(t=>reviewTradeKey(t)===item.Key);
          const dates = [...new Set(lots.map(t=>t.openDate).filter(Boolean))].sort();
          if (!lots.length || lots.some(t=>t.asset!==item.Asset || t.date!==item.Date ||
               t.optionType!==item.OptionType || t.side!==item.Side || t.strike!==item.Strike || t.expiration!==item.Expiration) ||
              JSON.stringify(dates)!==JSON.stringify(item.OpenDates||[]) ||
              Math.abs(lots.reduce((n,t)=>n+calcPnl(t),0)-item.PnL)>=0.005 ||
              Math.abs(lots.reduce((n,t)=>n+t.quantity,0)-item.Quantity)>1e-8) {
            throw Error("页面交易数据已变化，请刷新后重新查询。");
          }
        }
        if (reply.Action === "chart") return agentChart(item ? {Keys:[item.Key],Asset:item.Asset,PnL:item.PnL,recheck:reply.recheck} : reply);
        if (reply.Action === "locate") {
          agentLocate(reply.Keys[0]);
          return "已定位交易。";
        }
        if (reply.Action === "overview") {
          clearIBKRBatch(); clearDrawdownTrades(); navigateView("overview");
          if (currentView !== "overview") throw Error("无法打开总览");
          return "已打开复盘总览。";
        }
        if (reply.Action === "selected") { agentLocate(reply.Keys[0]); return "已定位选中的交易。"; }
        if (!["trades","check"].includes(reply.Action)) throw Error("不支持该操作");
        if (serverError) throw Error(serverError);
        const keys = new Set(reply.Keys);
        const side = reply.Scope?.Side;
        const right = reply.Scope?.OptionType;
        const label = [reply.Account || "全部账户", reply.Asset, side==="short"?"Short":side==="long"?"Long":"",
          right==="call"?"Call":right==="put"?"Put":"", "期权平仓", (reply.From==="0001-01-01"?"全部历史":reply.From) + " 至 " + reply.To].filter(Boolean).join(" · ");
        const matches = rows => rows.length === keys.size && Math.abs(rows.reduce((total,t)=>total+calcPnl(t),0)-reply.PnL)<0.005;
        if (!matches(groupClosedTrades(trades).filter(t=>keys.has(reviewTradeKey(t))))) throw Error("本地交易已变化，请刷新后重试");
        clearIBKRBatch();
        drawdownTradeRange = {from:reply.From,to:reply.To,account:reply.Account,asset:reply.Asset,keys};
        if (reply.ResultKind) {
          drawdownTradeRange.resultSort = reply.Sort;
          drawdownTradeRange.rank = new Map(reply.Keys.map((key,i) => [key,i]));
        }
        $("#drawdown-trade-range").textContent = reply.ResultKind ? label + " · 按对话结果筛选 " + keys.size + " 笔" : label;
        $("#trade-search").value = $("#tag-filter").value = "";
        $("#side-filter").value = "all";
        $("#result-filter").value = "all";
        tradePage = 1;
        if (["pnl_asc","pnl_desc","date_desc"].includes(reply.Order)) {
          const field = reply.Order==="date_desc" ? "date" : "pnl";
          const descending = reply.Order!=="pnl_asc";
          tradeSort = {field,descending};
          $("#trade-head th[aria-sort]")?.removeAttribute("aria-sort");
          $('#trade-head [data-sort="'+field+'"]').parentElement.setAttribute("aria-sort",descending?"descending":"ascending");
        }
        positions.locateClosed();
        navigateView("trades");
        const rows = filteredTrades();
        if (currentView !== "trades" || !matches(rows) || (reply.ResultKind && rows.some((t,i) => reviewTradeKey(t)!==reply.Keys[i]))) throw Error("页面筛选与查询不一致，请刷新后重试");
        return label + "\n" + (rows.length ? "已平仓 " + rows.length + " 笔 · 净盈亏 " + money(reply.PnL) : "无已平仓样本");
      }
      const agent = window.mountWorkbenchAgent(apiRequest,agentContext,agentApply,agentLocate);
      initialize();
      loadNAV();
      loadIBKRSourceStatus();
      if (!member) checkIBKRRefresh();
    })();
