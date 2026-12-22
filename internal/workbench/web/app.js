    (() => {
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
        if (trade.lots) return trade.netPnL;
        if (!hasOptionDetails(trade)) return null;
        if (Number.isFinite(trade.ibkrRealized)) return trade.ibkrRealized;
        const premiumChange = trade.side === "long" ? trade.exit - trade.entry : trade.entry - trade.exit;
        return premiumChange * trade.quantity * trade.multiplier - trade.fees;
      };
      const localDateString = () => {
        const now = new Date();
        return new Date(now.getTime() - now.getTimezoneOffset() * 60000).toISOString().slice(0, 10);
      };
      let calendarMonth = new Date();
      let trades = [];
      let tradePage = 1;
      const expandedClosings = new Set();
      let tradeSort = { field: "date", descending: true };
      let editingTradeId = null;
      let serverError = "";
      let toastTimer;

      async function apiRequest(path, options = {}) {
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
        if (!response.ok) throw new Error(payload?.error || `服务端请求失败（${response.status}）`);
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
          if (legacyTrades.length) showToast(`已将 ${legacyTrades.length} 笔旧记录迁移到 SQLite。`);
        } catch (error) {
          console.error("迁移旧版本地记录失败：", error);
          showToast(`旧版记录未能全部迁移，原数据已保留：${error.message}`);
        }
      }

      async function initialize() {
        loadIBKRSyncStatus();
        try {
          await migrateLegacyRecords();
          trades = await apiRequest("/api/trades");
          serverError = "";
          render();
        } catch (error) {
          console.error("加载交易记录失败：", error);
          serverError = "无法连接 Go 服务端。请先在项目目录运行 go run .，然后刷新页面。";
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

      function chartMonthTicks(dates) {
        let previousMonth = "", previousYear = "";
        return dates.flatMap((date, index) => {
          const monthKey = date.slice(0, 7);
          if (monthKey === previousMonth) return [];
          const [year, month] = monthKey.split("-");
          const newYear = year !== previousYear;
          previousMonth = monthKey;
          previousYear = year;
          const priority = newYear ? 3 : [1, 4, 7, 10].includes(Number(month)) ? 2 : 1;
          return [{ index, priority, label: (newYear ? year + "年" : "") + Number(month) + "月" }];
        });
      }

      function chartDateLabels(ticks, x, width, y, scale = 1) {
        const visible = [];
        const labelWidth = (label) => Array.from(label).reduce((sum, char) => sum + (/^[0-9-]$/.test(char) ? 7 : 12), 8);
        for (const tick of [...ticks].sort((a, b) => b.priority - a.priority || a.index - b.index)) {
          const half = labelWidth(tick.label) / 2;
          const position = Math.min(width - half, Math.max(half, x(tick.index)));
          const separation = 8 / Math.max(.35, scale);
          if (visible.some((label) => Math.abs(label.position - position) < label.half + half + separation)) continue;
          visible.push({ ...tick, position, half });
        }
        return visible.sort((a, b) => a.index - b.index).map(({ label, position, priority }) =>
          `<text x="${position}" y="${y}" text-anchor="middle" class="chart-label chart-date-month${priority >= 2 ? " is-key-month" : ""}">${label}</text>`
        ).join("");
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
        note: (trade) => trade.note || null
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
          const openingPremium = lots.reduce((sum, lot) => sum + lot.entry * lot.quantity * lot.multiplier, 0);
          const weightedPrice = (field) => lots.reduce((sum, lot) => sum + lot[field] * lot.quantity, 0) / quantity;
          return {
            ...first, lots, quantity, openingPremium,
            openDate: lots.every((lot) => lot.openDate === first.openDate) ? first.openDate : "",
            entry: weightedPrice("entry"), exit: weightedPrice("exit"),
            netPnL: lots.reduce((sum, lot) => sum + calcPnl(lot), 0),
            note: [...new Set(lots.map((lot) => lot.note).filter(Boolean))].join(" / ")
          };
        });
      }

      let ibkrBatchClosings;
      let drawdownTradeRange;
      let currentView = "overview";

      function filteredTrades() {
        const query = $("#trade-search").value.trim().toLocaleLowerCase();
        const side = $("#side-filter").value;
        const result = $("#result-filter").value;
        const filtered = groupClosedTrades(trades)
          .filter((trade) => currentView !== "trades" || !ibkrBatchClosings || ibkrBatchClosings.has(trade.ibkrCloseId))
          .filter((trade) => currentView !== "trades" || !drawdownTradeRange ||
            (trade.date >= drawdownTradeRange.from && trade.date <= drawdownTradeRange.to &&
              (!drawdownTradeRange.keys || drawdownTradeRange.keys.has(reviewTradeKey(trade))) &&
              (!drawdownTradeRange.ids || drawdownTradeRange.ids.has(trade.ibkrCloseId))))
          .filter((trade) => side === "all" || trade.side === side)
          .filter((trade) => {
            const pnl = calcPnl(trade);
            return result === "all" || (pnl !== null && result === "win" && pnl > 0) ||
              (pnl !== null && result === "loss" && pnl < 0) || (pnl !== null && result === "flat" && pnl === 0);
          })
          .filter((trade) => !query || `${trade.asset} ${trade.market} ${trade.optionType} ${trade.strike} ${trade.expiration} ${trade.note}`.toLocaleLowerCase().includes(query));
        const rank = currentView === "trades" && drawdownTradeRange?.rank;
        if (rank) return filtered.sort((a,b) => rank.get(reviewTradeKey(a)) - rank.get(reviewTradeKey(b)));
        return sortTrades(filtered, tradeSort);
      }

      function renderTrades(resetScroll = false) {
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
        const evidenceKey = trade.ibkrCloseId ? "close:" + trade.ibkrCloseId : "trade:" + trade.id;
        return `<tr${rowAttributes}${isLot ? "" : ` data-review-row="${escapeHTML(evidenceKey)}" tabindex="-1"`}>
          <td><span class="asset-name">${isLot ? "开仓批次 · " : ""}${escapeHTML(trade.asset)}</span><span class="asset-market">${optionLabel ? `${optionLabel} · 行权 ${escapeHTML(formatUSD(trade.strike))} · 到期 ${escapeHTML(trade.expiration)}` : "旧版记录 · 缺少期权信息，币种未知"}</span></td>
          <td><span class="side-pill ${trade.side}">${directionLabel}</span></td>
          <td class="trade-number">${escapeHTML(openingLabel)}</td>
          <td class="trade-number">${escapeHTML(trade.date)}</td>
          <td class="trade-number">${days === null ? "—" : days.toLocaleString("zh-CN") + " 天"}</td>
          <td class="trade-number">${Number.isFinite(trade.ibkrRealized) ? `— → ${formatUSD(trade.exit)}` : optionLabel ? `${formatUSD(trade.entry)} → ${formatUSD(trade.exit)}` : `${Number(trade.entry).toLocaleString()} → ${Number(trade.exit).toLocaleString()}`}</td>
          <td class="trade-number">${Number(trade.quantity).toLocaleString("en-US")}</td>
          <td class="trade-number result-cell ${pnl > 0 ? "positive" : pnl < 0 ? "negative" : ""}">${pnl === null ? "—" : `${pnl > 0 ? "+" : ""}${money(pnl)}`}</td>
          <td class="trade-number ${ratio > 0 ? "positive" : ratio < 0 ? "negative" : ""}">${ratio === null ? "—" : pnlPercent.format(ratio)}</td>
          <td class="note-cell" title="${escapeHTML(trade.note || "")}">${escapeHTML(trade.note || "—")}</td>
          <td>${trade.lots ? `<button class="row-action trade-expand" type="button" aria-expanded="${Boolean(expanded)}">${expanded ? "收起" : "展开"} ${trade.lots.length} 个批次</button>` : `${Number.isFinite(trade.ibkrRealized) ? "" : `<button class="row-action" type="button" data-edit="${escapeHTML(trade.id)}" aria-label="编辑 ${escapeHTML(trade.asset)} 交易">${optionLabel ? "编辑" : "补全"}</button>`}<button class="row-action" type="button" data-delete="${escapeHTML(trade.id)}" aria-label="删除 ${escapeHTML(trade.asset)} 交易">删除</button>`}</td>
        </tr>`;
      }

      function renderCalendar() {
        const year = calendarMonth.getFullYear();
        const month = calendarMonth.getMonth();
        const today = localDateString();
        const monthKey = `${year}-${String(month + 1).padStart(2, "0")}`;
        const daily = new Map();
        for (const trade of trades) {
          if (!trade.date.startsWith(`${monthKey}-`)) continue;
          const pnl = calcPnl(trade);
          if (pnl === null) continue;
          const day = daily.get(trade.date) || { pnl: 0, count: 0 };
          day.pnl += pnl;
          day.count++;
          daily.set(trade.date, day);
        }

        const grid = $("#calendar-grid");
        const cells = document.createDocumentFragment();
        for (const weekday of ["周一", "周二", "周三", "周四", "周五", "周六", "周日"]) {
          const label = document.createElement("div");
          label.className = "calendar-weekday";
          label.textContent = weekday;
          cells.append(label);
        }
        const firstWeekday = (new Date(year, month, 1).getDay() + 6) % 7;
        const daysInMonth = new Date(year, month + 1, 0).getDate();
        for (let day = 1; day <= daysInMonth; day++) {
          const date = `${monthKey}-${String(day).padStart(2, "0")}`;
          const cell = document.createElement("div");
          cell.className = "calendar-day";
          if (day === 1) cell.style.gridColumnStart = String(firstWeekday + 1);
          if (date === today) cell.setAttribute("aria-current", "date");
          const dateLabel = document.createElement("time");
          dateLabel.dateTime = date;
          dateLabel.textContent = String(day);
          const total = document.createElement("strong");
          const summary = daily.get(date);
          const roundedPnL = Math.abs(summary?.pnl ?? 0) < 0.005 ? 0 : summary.pnl;
          total.textContent = summary ? `${roundedPnL > 0 ? "+" : ""}${money(roundedPnL)}` : "—";
          if (summary?.pnl >= 0.005) {
            cell.classList.add("is-profit");
            total.className = "positive";
          } else if (summary?.pnl <= -0.005) {
            cell.classList.add("is-loss");
            total.className = "negative";
          }
          cell.append(dateLabel, total);
          if (summary) {
            cell.classList.add("has-trades");
            const count = document.createElement("small");
            count.textContent = `${summary.count} 笔`;
            cell.append(count);
          }
          cells.append(cell);
        }
        const monthlyPnL = [...daily.values()].reduce((sum, day) => sum + day.pnl, 0);
        const roundedMonthlyPnL = Math.abs(monthlyPnL) < 0.005 ? 0 : monthlyPnL;
        const monthlyTotal = $("#calendar-total");
        monthlyTotal.textContent = daily.size ? (roundedMonthlyPnL > 0 ? "+" : "") + money(roundedMonthlyPnL) : "—";
        monthlyTotal.className = roundedMonthlyPnL > 0 ? "positive" : roundedMonthlyPnL < 0 ? "negative" : "";
        $("#calendar-month").textContent = `${year} 年 ${month + 1} 月`;
        $("#calendar-next").disabled = monthKey >= today.slice(0, 7);
        grid.replaceChildren(cells);
      }

      function changeCalendarMonth(offset) {
        calendarMonth = new Date(calendarMonth.getFullYear(), calendarMonth.getMonth() + offset, 1);
        renderCalendar();
      }

      function render() {
        renderStats();
        renderCalendar();
        renderTrades();
        if (!$("#spy-view").hidden) {
          renderSPYSymbols();
          if (spyHistory) renderSPY();
        }
      }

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
        $("#note").value = trade?.note || "";
        $("#form-error").style.display = "none";
        $("#modal-backdrop").classList.add("open");
        $("#asset").focus();
      }

      function closeModal() {
        $("#modal-backdrop").classList.remove("open");
        editingTradeId = null;
        $("#modal-title").textContent = "记录一笔期权交易";
        $("#trade-form button[type='submit']").textContent = "保存交易";
        $("#new-trade").focus();
      }

      function escapeCSV(value) {
        let text = String(value ?? "");
        if (/^[\s]*[=+\-@]/.test(text)) text = `'${text}`;
        return `"${text.replace(/"/g, '""')}"`;
      }

      function exportCSV() {
        const headers = ["标的", "记录类型", "期权类型", "行权价 USD", "到期日", "持仓方向", "开仓日期", "平仓日期", "持有天数", "入场权利金", "出场权利金", "合约张数", "合约乘数", "手续费", "净盈亏 USD", "复盘笔记"];
        const rows = [...trades].sort((a, b) => b.date.localeCompare(a.date)).map((trade) => [
          trade.asset, hasOptionDetails(trade) ? "单腿美股期权" : "旧版记录（币种未知）",
          trade.optionType === "put" ? "看跌 Put" : trade.optionType === "call" ? "看涨 Call" : "",
          trade.strike || "", trade.expiration || "",
          trade.side === "long" ? "买入期权" : "卖出期权",
          trade.openDate || "", trade.date, holdingDays(trade) ?? "", trade.entry, trade.exit, trade.quantity, trade.multiplier || "",
          trade.fees, calcPnl(trade) ?? "", trade.note || ""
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

      $("#journal-year").textContent = String(new Date().getFullYear());
      $("#today-chip").textContent = new Intl.DateTimeFormat("zh-CN", { year: "numeric", month: "long", day: "numeric", weekday: "short" }).format(new Date());
      $("#new-trade").addEventListener("click", openModal);
      $("#close-modal").addEventListener("click", closeModal);
      $("#cancel-modal").addEventListener("click", closeModal);
      $("#modal-backdrop").addEventListener("click", (event) => {
        if (event.target === $("#modal-backdrop")) closeModal();
      });
      document.addEventListener("keydown", (event) => {
        if (event.key === "Escape" && $("#modal-backdrop").classList.contains("open")) closeModal();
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
        submitButton.disabled = true;
        try {
          const savedTrade = await apiRequest(
            editingTradeId ? `/api/trades/${encodeURIComponent(editingTradeId)}` : "/api/trades",
            {
            method: editingTradeId ? "PUT" : "POST",
            body: JSON.stringify(trade)
          });
          if (editingTradeId) {
            trades = trades.map((item) => item.id === editingTradeId ? savedTrade : item);
          } else {
            trades.push(savedTrade);
          }
          render();
          closeModal();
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
      $("#trade-rows").addEventListener("click", async (event) => {
        const summaryRow = event.target.closest("tr[data-expand-close]");
        if (summaryRow) {
          const closeId = summaryRow.dataset.expandClose;
          const restoreFocus = summaryRow.contains(document.activeElement);
          if (expandedClosings.has(closeId)) expandedClosings.delete(closeId);
          else expandedClosings.add(closeId);
          renderTrades();
          if (restoreFocus) {
            $("#trade-rows").querySelector(`[data-expand-close="${closeId}"] .trade-expand`)?.focus();
          }
          return;
        }
        const editButton = event.target.closest("[data-edit]");
        if (editButton) {
          const trade = trades.find((item) => item.id === editButton.dataset.edit);
          if (trade) openModal(trade);
          return;
        }
        const button = event.target.closest("[data-delete]");
        if (!button) return;
        const tradeId = button.dataset.delete;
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
      ["trade-search", "side-filter", "result-filter", "trade-page-size"].forEach((selector) => {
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
        if (!$("#ibkr-sync-from").value) {
          const end = ibkrReportEndDate();
          const start = new Date(end + "T00:00:00Z");
          start.setUTCDate(start.getUTCDate() - 29);
          $("#ibkr-sync-from").value = start.toISOString().slice(0, 10);
          $("#ibkr-sync-to").value = end;
        }
        showImportPane(activeImportPane);
      }

      let activeImportPane = "status";
      const importPanes = [...$("#ibkr-import-tabs").querySelectorAll("[data-import-pane]")];
      const ibkrSourceNames = { trades: "成交", nav: "账户净值", cash: "资金流水" };

      function showImportPane(pane) {
        activeImportPane = pane;
        for (const button of importPanes) {
          const selected = button.dataset.importPane === pane;
          button.setAttribute("aria-pressed", String(selected));
          $("#" + button.getAttribute("aria-controls")).hidden = !selected;
        }
        if (pane === "status") loadIBKRSourceStatus();
        if (pane === "history") loadIBKRImportHistory();
      }

      function openScopedImport(kind) {
        importKind.value = kind;
        showImportPane("history-sync");
        $("#ibkr-sync-from").focus();
      }

      async function loadIBKRSourceStatus() {
        const hint = $("#import-coverage-hint");
        const grid = $("#import-source-grid");
        try {
          const sources = await apiRequest("/api/ibkr/sources");
          hint.textContent = "本次更新目标 " + sources.target + " · 以 IBKR 已生成的报表为准";
          const cards = Object.entries(ibkrSourceNames).map(([kind, name]) => {
            const source = sources[kind];
            const card = document.createElement("article");
            card.className = "import-source";
            const label = document.createElement("h3");
            label.textContent = name;
            const date = document.createElement("strong");
            date.textContent = source.through || "暂无记录";
            const meta = document.createElement("p");
            meta.className = "import-subtitle";
            const coverage = source.requested ? "最近同步请求的结束日"
              : source.through ? (source.through >= sources.target ? "已到达更新目标" : "可尝试同步最新数据")
              : "首次可补同步历史";
            meta.textContent = source.configured ? coverage : "待配置 IBKR 报表";
            card.append(label, date, meta);
            return card;
          });
          grid.replaceChildren(...cards);
          $("#ibkr-status").replaceChildren(...Object.entries(ibkrSourceNames).map(([kind, label]) => {
            const source = sources[kind];
            const item = document.createElement("span");
            item.textContent = `${label} ${source.through ? (source.requested ? "最近请求至 " : "至 ") + source.through : "暂无记录"}`;
            return item;
          }));
          if (Object.keys(ibkrSourceNames).some((kind) => !sources[kind].configured)) {
            $("#ibkr-config-help").open = true;
          }
        } catch {
          hint.textContent = "暂时无法读取数据截至日期。";
          $("#ibkr-status").textContent = hint.textContent;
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
        $("#trade-search").value = "";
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
        navigateView("import", "trades");
        showImportPane("status");
      });
      $("#ibkr-status-sync").addEventListener("click", () => {
        navigateView("import", "overview");
        showImportPane("status");
      });
      $("#ibkr-back-to-import").addEventListener("click", () => navigateView("import", "trades"));
      $("#ibkr-import-back").addEventListener("click", () => {
        const previous = history.state?.returnView;
        navigateView(["trades", "pmcc", "risk"].includes(previous) ? previous : "overview");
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
        const from = $("#ibkr-sync-from").value;
        const to = $("#ibkr-sync-to").value;
        retryYesterday.hidden = true;
        if (from > to || (Date.parse(to) - Date.parse(from)) / 86400000 > 364) {
          setImportFeedback("请选择有效起止日期，单次最多同步 365 天。", "error");
          return;
        }
        setImportBusy(true);
        setImportFeedback(cashFlow ? "正在核对 IBKR 资金流水…" :
          nav ? "正在同步 IBKR 日终净值…" : "正在请求 IBKR 生成成交报表并同步…");
        try {
          const endpoint = cashFlow ? "/api/ibkr/cash-flow/sync" : nav ? "/api/ibkr/nav/sync" : "/api/import/ibkr/sync";
          const result = await apiRequest(endpoint, {
            method: "POST",
            headers: { "X-IBKR-Import": "1" },
            body: JSON.stringify({ from, to })
          });
          if (cashFlow) {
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
        $("#nav-open-import").textContent = "前往同步账户净值";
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

      function accountSeriesPath(points, metric, x, y) {
        let path = "", connected = false;
        points.forEach((point, index) => {
          const value = point[metric.key];
          if (!Number.isFinite(value)) {
            connected = false;
            return;
          }
          const X = x(index), Y = y(value);
          path += !connected ? `M ${X} ${Y} ` : metric.stepped ? `H ${X} V ${Y} ` : `L ${X} ${Y} `;
          connected = true;
        });
        return path;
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
        $("#trade-search").value = "";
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
          showNAVEmpty("暂无 IBKR 日终净值，请先同步账户净值。");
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
        sync.textContent = "同步资金流水";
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

      $("#nav-open-import").addEventListener("click", () => {
        navigateView("import", "overview");
        const kind = $("#nav-open-import").dataset.sync === "funding" ? "cash" : "nav";
        openScopedImport(kind);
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
        if (pollAgain && currentView === "import") backfillPoll = setTimeout(checkNAVBackfill, 2500);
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
        if (pollAgain && (currentView === "import" || tradeBackfillWasRunning)) tradeBackfillPoll = setTimeout(checkTradeBackfill, 2500);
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
      let refreshTimer;
      let refreshSubmitting = false;
      let refreshWasRunning = false;

      function renderIBKRRefresh(job) {
        const running = job?.status === "running";
        for (const button of [refreshButton, workbenchRefresh]) {
          button.disabled = running;
          button.textContent = running ? "正在同步…" : "同步最新数据";
        }
        refreshRetry.hidden = job?.status !== "partial";
        refreshRetry.disabled = running;
        refreshResults.hidden = !job;
        const stages = job?.stages || [];
        const failed = stages.filter((stage) => stage.status === "failed");
        const completed = stages.filter((stage) => stage.status === "done");
        const skipped = stages.filter((stage) => stage.status === "skipped");
        let headline = !job ? "暂无增量同步记录。" : running ? `正在同步 · ${completed.length}/${stages.length - skipped.length} 项完成`
          : failed.length ? `${completed.length} 项完成 · ${failed.length} 项待重试` : "最新数据同步完成";
        if (skipped.some(({kind}) => kind === "positions")) headline += " · 日终持仓未配置";
        workbenchSummary.textContent = headline + (job?.target ? ` · 目标报表日 ${job.target}` : "");
        refreshResults.textContent = headline;
        const list = $("#ibkr-workbench-results");
        list.replaceChildren(...stages.map((stage) => {
          const row = document.createElement("li");
          const name = document.createElement("strong");
          name.textContent = stage.kind === "positions" ? "日终持仓" : ibkrSourceNames[stage.kind];
          const status = document.createElement("span");
          const state = { pending: "等待", running: "同步中", done: "已更新", failed: "未完成", skipped: "未配置" }[stage.status];
          const coverage = stage.through ? (stage.status === "failed" ? `已有数据至 ${stage.through}` : `截至 ${stage.through}`) : "";
          status.textContent = [state, coverage, stage.result && ibkrBatchSummary(stage.result), stage.error].filter(Boolean).join(" · ");
          row.append(name, status);
          status.classList.toggle("negative", stage.status === "failed");
          return row;
        }));
        const issues = $("#ibkr-workbench-issues");
        issues.replaceChildren();
        const result = stages.find(({kind}) => kind === "trades")?.result;
        if (result) appendIBKRIssues(issues, result.pending || [], result.conflicts || [], true);
        if (refreshWasRunning && !running && job) {
          refreshTradeBackfillResults();
          loadNAV();
          if (currentView === "pmcc" && stages.some(({kind}) => kind === "positions")) loadPMCC();
        }
        refreshWasRunning = running;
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
          if (!refreshSubmitting && renderIBKRRefresh(job)) refreshTimer = setTimeout(checkIBKRRefresh, 2200);
        } catch {
          showRefreshError("暂时无法读取同步进度。");
          if (refreshWasRunning) refreshTimer = setTimeout(checkIBKRRefresh, 3500);
        }
      }

      async function submitIBKRRefresh(retry = false) {
        if (refreshSubmitting || refreshWasRunning) return;
        refreshSubmitting = true;
        for (const button of [refreshButton, workbenchRefresh, refreshRetry]) button.disabled = true;
        showRefreshError("正在启动增量同步…");
        try {
          const job = await apiRequest("/api/ibkr/refresh" + (retry ? "?retry=failed" : ""), {
            method: "POST", headers: { "X-IBKR-Import": "1" }
          });
          if (renderIBKRRefresh(job)) refreshTimer = setTimeout(checkIBKRRefresh, 1000);
        } catch (error) {
          showRefreshError(error.message);
          for (const button of [refreshButton, workbenchRefresh, refreshRetry]) button.disabled = false;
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

      const pmccMoney = new Intl.NumberFormat("zh-CN", { style: "currency", currency: "USD" });
      let pmccData = { legs: [], strategies: [] };
      let pmccSelectedID = 0;
      let pmccEditing;
      let pmccPicked = new Set();
      let pmccCandidates = [];
      let pmccPageSize = 18;
      let pmccSaving = false;
      let pmccPositionBusy = false;
      const updatePMCCScenario = setupPMCCScenario({ $, apiRequest, money, accountSeriesPath });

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
        const status = $("#pmcc-status");
        $("#pmcc-new").disabled = true;
        status.hidden = false;
        status.textContent = "正在读取已归档的 Call 开仓和策略档案…";
        try {
          pmccData = await apiRequest("/api/pmcc");
          pmccSelectedID = pmccData.strategies.some(({id}) => id === selected) ? selected : pmccData.strategies[0]?.id || 0;
          const select = $("#pmcc-strategy");
          select.replaceChildren(...pmccData.strategies.map(({id, name}) => new Option(name, id)));
          select.value = String(pmccSelectedID);
          renderPMCC();
          return true;
        } catch {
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
        $("#pmcc-sync-positions").disabled = pmccPositionBusy;
        $("#pmcc-position-action").hidden = !strategy;
        const positionIssue = $("#pmcc-position-issue");
        positionIssue.textContent = pmccData.positionSyncIssue || "";
        positionIssue.hidden = !positionIssue.textContent;
        $("#pmcc-rolling").hidden = !strategy;
        $("#pmcc-timeline").hidden = !strategy;
        $("#pmcc-status").textContent = strategy ? "" : hasOpenings
          ? "新建档案后选择长期 Call，再确认属于这个组合的短腿。"
          : "暂无归档的 Long Call 开仓。可先回填 IBKR 成交历史。";
        $("#pmcc-status").hidden = Boolean(strategy);
        updatePMCCScenario(strategy?.id, pmccData.targetDate, pmccData.statuses?.[strategy?.id]);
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
        const reconciled = holdings.length > 0 && snapshot === target && Number.isFinite(status.total);
        const action = $("#pmcc-position-action");
        const requiresSync = holdings.length > 0 && snapshot !== target;
        const canSync = requiresSync && pmccData.positionSyncConfigured;
        action.hidden = !holdings.length && status.state !== "待核对";
        action.dataset.mode = reconciled ? "scenario" : canSync ? "sync" : "reconcile";
        action.disabled = canSync && pmccPositionBusy;
        action.textContent = reconciled ? "查看价格情景" : canSync ? "同步日终持仓" : "核对持仓";

        const asOf = $("#pmcc-asof");
        if (reconciled) asOf.textContent = `IBKR 已核对 · ${snapshot} 美东`;
        else if (snapshot) asOf.textContent = `IBKR 快照 · ${snapshot} 美东${snapshot !== target ? " · 待更新" : " · 待核对"}`;
        else if (holdings.length) asOf.textContent = "按成交归档推算 · 待同步 IBKR 快照";
        else asOf.textContent = status.latestTrade ? `最近成交 · ${status.latestTrade} 美东` : "";
        const dates = $("#pmcc-data-dates");
        const otherDates = [target !== snapshot && target ? "观察截至 " + target : "",
          status.latestTrade && status.latestTrade !== snapshot ? "最近成交或结算 " + status.latestTrade : ""].filter(Boolean);
        dates.hidden = otherDates.length === 0;
        dates.textContent = otherDates.length ? otherDates.join(" · ") + "（美东）" : "";

        $("#pmcc-nearest-expiry").textContent = earliest?.expiration || "—";
        $("#pmcc-expiry-note").textContent = earliest
          ? `${pmccSide(earliest)} · ${earliest.days > 0 ? "剩 " + earliest.days + " 个自然日" : "到期日已结束"}` : "";
        const validCoverage = shorts.length && status.state !== "待核对" && shorts.every((leg) => leg.days > 0);
        const covered = shorts.reduce((total, leg) => total + leg.covered, 0);
        const count = $("#pmcc-coverage-count");
        count.textContent = validCoverage ? `${covered} / ${status.shortQuantity} 张` : shorts.length ? "待核对" : "—";
        count.classList.toggle("negative", validCoverage && status.uncovered > 0);
        $("#pmcc-coverage-note").textContent = validCoverage
          ? status.uncovered ? status.uncovered + " 张未覆盖" : "按到期日与剩余张数匹配"
          : shorts.length ? "查看持仓待核对项" : status.state === "待核对" ? "持仓记录待核对" : "当前无短腿";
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
        const review = $("#pmcc-position-review");
        review.hidden = status.review.length === 0;
        review.replaceChildren(...status.review.map((message) => {
          const item = document.createElement("li");
          item.textContent = message;
          return item;
        }));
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
            row.append(contract, details, mark);
            list.append(row);
          }
          section.append(list);
          return section;
        });
        $("#pmcc-holdings").replaceChildren(...panels);
      }

      function renderPMCCRolls(strategy, legs) {
        const all = pmccRollCandidates(legs);
        const confirmed = strategy.rolls || [];
        pmccCandidates = all.filter(({roll}) => !confirmed.some((existing) =>
          existing.to === roll.to || (existing.from === roll.from && existing.close === roll.close)));
        $("#pmcc-roll-actions").hidden = !pmccCandidates.length;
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
          unlink.addEventListener("click", () => updatePMCCRolls(strategy, confirmed.filter((item) => item !== roll)));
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
            selectedLongs.some((long) => pmccEligible(long, leg))));
          container.replaceChildren(...rows.map((leg) => {
            const label = document.createElement("label");
            const checkbox = document.createElement("input");
            checkbox.type = "checkbox";
            checkbox.dataset.legId = leg.id;
            checkbox.checked = pmccPicked.has(leg.id);
            label.append(checkbox, `${leg.date} · ${pmccContract(leg)}`);
            return label;
          }));
          if (!rows.length) container.textContent = side === "short" && !selectedLongs.length ? "先选择长期 Call。" : "没有符合条件的开仓。";
        }
        $("#pmcc-editor-status").textContent = `已选择 ${pmccPicked.size} 笔开仓`;
      }

      function openPMCCEditor(strategy = { id: 0, name: "", legs: [], rolls: [] }) {
        pmccEditing = strategy;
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
      }

      async function savePMCC(strategy, status, closeEditor = false) {
        if (pmccSaving) return;
        pmccSaving = true;
        try {
          const saved = await apiRequest("/api/pmcc", {
            method: "POST", headers: { "X-PMCC": "1" }, body: JSON.stringify(strategy)
          });
          if (closeEditor) $("#pmcc-editor").close();
          await loadPMCC(saved.id);
        } catch (error) {
          status.textContent = error.message;
        } finally {
          pmccSaving = false;
        }
      }

      function updatePMCCRolls(strategy, rolls) {
        return savePMCC({ ...strategy, rolls }, $("#pmcc-roll-status"));
      }

      async function updatePMCCPositions(file) {
        if (pmccPositionBusy) return;
        const feedback = $("#pmcc-position-feedback");
        const input = $("#pmcc-position-file");
        const sync = $("#pmcc-sync-positions");
        pmccPositionBusy = sync.disabled = input.disabled = true;
        const action = $("#pmcc-position-action");
        if (action.dataset.mode === "sync") action.disabled = true;
        feedback.textContent = file ? "正在核对报表…" : "正在向 IBKR 请求日终持仓…";
        try {
          const result = await apiRequest(file ? "/api/pmcc/positions/import" : "/api/pmcc/positions/sync", {
            method: "POST",
            headers: file ? { "Content-Type": "application/xml", "X-PMCC": "1" } : { "X-IBKR-Import": "1" },
            body: file || "{}"
          });
          const loaded = await loadPMCC();
          const date = result.date ? `（美东 ${result.date}）` : "";
          const delay = result.date && result.target && result.date < result.target
            ? ` · IBKR 尚未提供 ${result.target} 的快照` : "";
          feedback.textContent = `已保存 ${result.snapshots} 份持仓快照${date}和 ${result.settlements} 条结算记录${delay}` +
            (loaded ? "。" : "。请重新打开 PMCC 查看。");
        } catch (error) {
          feedback.textContent = error.message;
        } finally {
          pmccPositionBusy = input.disabled = false;
          sync.disabled = false;
          action.disabled = false;
          input.value = "";
        }
      }

      $("#pmcc-position-action").addEventListener("click", (event) => {
        const mode = event.currentTarget.dataset.mode;
        const target = $(mode === "scenario" ? "#pmcc-scenario" : "#pmcc-position-tools");
        target.open = true;
        target.querySelector("summary").focus({ preventScroll: true });
        target.scrollIntoView({ block: "start" });
        if (mode === "sync") updatePMCCPositions();
      });
      $("#pmcc-sync-positions").addEventListener("click", () => updatePMCCPositions());
      $("#pmcc-position-file").addEventListener("change", (event) => {
        const file = event.target.files[0];
        if (file) updatePMCCPositions(file);
      });
      $("#pmcc-new").addEventListener("click", () => openPMCCEditor());
      $("#pmcc-edit").addEventListener("click", () => openPMCCEditor(pmccSelected()));
      $("#pmcc-editor-close").addEventListener("click", () => $("#pmcc-editor").close());
      $("#pmcc-open-import").addEventListener("click", () => {
        navigateView("import", "pmcc");
        showImportPane("history-sync");
      });
      $("#pmcc-strategy").addEventListener("change", (event) => {
        pmccSelectedID = Number(event.target.value);
        pmccPageSize = 18;
        renderPMCC();
      });
      $("#pmcc-scope").addEventListener("change", () => {
        pmccPicked.clear();
        renderPMCCChoices();
      });
      $("#pmcc-leg-search").addEventListener("input", renderPMCCChoices);
      $("#pmcc-form").addEventListener("change", (event) => {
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
      $("#pmcc-form").addEventListener("submit", (event) => {
        event.preventDefault();
        const legs = [...pmccPicked];
        const rolls = (pmccEditing.rolls || []).filter(({from, to}) => pmccPicked.has(from) && pmccPicked.has(to));
        savePMCC({ id: pmccEditing.id, name: $("#pmcc-name").value, legs, rolls }, $("#pmcc-editor-status"), true);
      });
      $("#pmcc-roll-confirm").addEventListener("click", () => {
        const candidate = pmccCandidates[Number($("#pmcc-roll-candidate").value)];
        if (!candidate) return;
        const strategy = pmccSelected();
        updatePMCCRolls(strategy, [...(strategy.rolls || []), candidate.roll]);
      });
      $("#pmcc-timeline-side").addEventListener("change", () => {
        pmccPageSize = 18;
        renderPMCC();
      });
      $("#pmcc-timeline-more").addEventListener("click", () => {
        pmccPageSize += 18;
        renderPMCC();
      });

      const reviewToday = localDateString();
      $("#review-from").value = `${reviewToday.slice(0, 4)}-01-01`;
      $("#review-to").value = reviewToday;
      let activeReview;
      let reviewSequence = 0;
      let reviewPreferencesLoaded = false;
      let reviewDatesEdited = false;
      let savedReviewPreferences = { datePreset: "ytd", watchSymbols: [], compareSides: true };
      const pendingReviewPreferences = new Map();
      const reviewPreferenceSignals = new Map();
      let editingReviewRule;
      let reviewRuleSaving = false;
      let reviewBusy = false;

      function appendReviewInline(element, text) {
        const parts = text.split(/(\*\*[^*]+\*\*|__[^_]+__)/g);
        parts.forEach((part, index) => {
          if (index % 2 === 0) {
            element.append(part);
          } else {
            const bold = document.createElement("strong");
            bold.textContent = part.slice(2, -2);
            element.append(bold);
          }
        });
      }

      function reviewTableCells(line) {
        return line.trim().replace(/^\||(?<!\\)\|$/g, "").split(/(?<!\\)\|/)
          .map((cell) => cell.trim().replace(/\\\|/g, "|"));
      }

      function renderReviewMarkdown(text) {
        const fragment = document.createDocumentFragment();
        const lines = text.replace(/\r\n?/g, "\n").split("\n");
        const headline = /^\s*(#{1,6})\s+(.+)$/;
        const listItem = /^\s*([-+*]|\d+[.)])\s+(.+)$/;
        const isTable = (i) => {
          if (!lines[i]?.includes("|") || !lines[i + 1]?.includes("|")) return false;
          const cells = reviewTableCells(lines[i]);
          const separators = reviewTableCells(lines[i + 1]);
          return cells.length === separators.length && separators.every((cell) => /^:?-{3,}:?$/.test(cell));
        };
        for (let i = 0; i < lines.length;) {
          const line = lines[i];
          const heading = line.match(headline);
          const item = line.match(listItem);
          if (!line.trim()) {
            i++;
          } else if (heading) {
            const element = document.createElement(heading[1].length <= 2 ? "h3" : "h4");
            appendReviewInline(element, heading[2]);
            fragment.append(element);
            i++;
          } else if (isTable(i)) {
            const wrapper = document.createElement("div");
            wrapper.className = "review-table";
            const table = document.createElement("table");
            const head = table.createTHead().insertRow();
            const headers = reviewTableCells(line);
            for (const value of headers) {
              const cell = document.createElement("th");
              cell.scope = "col";
              appendReviewInline(cell, value);
              head.append(cell);
            }
            const body = table.createTBody();
            i += 2;
            while (i < lines.length && lines[i].includes("|")) {
              const cells = reviewTableCells(lines[i]);
              const row = body.insertRow();
              headers.forEach((_, column) => appendReviewInline(row.insertCell(), cells[column] || ""));
              i++;
            }
            wrapper.append(table);
            fragment.append(wrapper);
          } else if (item) {
            const ordered = /^\d/.test(item[1]);
            const list = document.createElement(ordered ? "ol" : "ul");
            if (ordered) list.start = parseInt(item[1], 10);
            for (; i < lines.length; i++) {
              const next = lines[i].match(listItem);
              if (!next || /^\d/.test(next[1]) !== ordered) break;
              const li = document.createElement("li");
              appendReviewInline(li, next[2]);
              list.append(li);
            }
            fragment.append(list);
          } else {
            const paragraph = document.createElement("p");
            const content = [line];
            for (i++; i < lines.length && lines[i].trim() && !headline.test(lines[i]) &&
                !listItem.test(lines[i]) && !isTable(i); i++) {
              content.push(lines[i]);
            }
            appendReviewInline(paragraph, content.join("\n"));
            fragment.append(paragraph);
          }
        }
        return fragment;
      }

      function reviewTradeKey(trade) {
        return trade.ibkrCloseId ? "close:" + trade.ibkrCloseId : "trade:" + trade.id;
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

      function appendReviewSPYBatch(parent, evidence) {
        const batches = new Map();
        for (const key of new Set(Object.values(evidence))) {
          for (const point of spyEvidenceDates(trades, key)) {
            if (point.kind !== "open") continue;
            if (!batches.has(point.symbol)) batches.set(point.symbol, { dates: new Set(), sides: new Set() });
            const batch = batches.get(point.symbol);
            batch.dates.add(point.date);
            batch.sides.add(point.side);
          }
        }
        for (const [symbol, { dates, sides }] of batches) {
          if (dates.size < 2) continue;
          const button = document.createElement("button");
          button.type = "button";
          button.className = "button-secondary";
          button.dataset.reviewSpyBatch = [...dates].sort().join(",");
          button.dataset.reviewSpySide = sides.size === 1 ? [...sides][0] : "all";
          button.dataset.reviewSpySymbol = symbol;
          button.textContent = "批量查看 " + symbol + " 开仓日 K · " + dates.size + " 天";
          parent.append(button);
        }
      }

      function linkReviewEvidence(body, evidence) {
        const walker = document.createTreeWalker(body, NodeFilter.SHOW_TEXT);
        const textNodes = [];
        while (walker.nextNode()) textNodes.push(walker.currentNode);
        for (const node of textNodes) {
          const text = node.textContent;
          const matches = [...text.matchAll(/\[(T[a-f0-9]{16})\]/g)].filter((match) => Object.hasOwn(evidence, match[1]));
          if (!matches.length) continue;
          const fragment = document.createDocumentFragment();
          let start = 0;
          for (const match of matches) {
            fragment.append(text.slice(start, match.index));
            const link = document.createElement("button");
            link.type = "button";
            link.className = "review-evidence";
            link.dataset.reviewTrade = evidence[match[1]];
            link.textContent = "查看交易";
            link.title = "交易引用 " + match[1];
            fragment.append(link);
            for (const point of spyEvidenceDates(trades, link.dataset.reviewTrade)) {
              const chartLink = document.createElement("button");
              chartLink.type = "button";
              chartLink.className = "review-evidence";
              chartLink.dataset.reviewSpyDate = point.date;
              chartLink.dataset.reviewSpySide = point.side;
              chartLink.dataset.reviewSpySymbol = point.symbol;
              chartLink.textContent = point.label;
              chartLink.title = "查看 " + point.symbol + " 日 K · " + point.date;
              fragment.append(" ", chartLink);
            }
            start = match.index + match[0].length;
          }
          fragment.append(text.slice(start));
          node.replaceWith(fragment);
        }
      }

      $("#review-chat").addEventListener("click", (event) => {
        const chartLink = event.target.closest("[data-review-spy-date], [data-review-spy-batch]");
        if (chartLink) {
          const batch = chartLink.dataset.reviewSpyBatch;
          spySymbol = chartLink.dataset.reviewSpySymbol;
          spySymbols.add(spySymbol);
          pendingSPYReview = {
            dates: batch ? batch.split(",") : [chartLink.dataset.reviewSpyDate],
            side: chartLink.dataset.reviewSpySide,
            batch: Boolean(batch)
          };
          returnToReview = { link: chartLink, top: window.scrollY };
          $("#spy-back-review").hidden = false;
          showView("spy");
          return;
        }
        const link = event.target.closest("[data-review-trade]");
        if (!link) return;
        const key = link.dataset.reviewTrade;
        const exists = trades.some((trade) => key === reviewTradeKey(trade));
        if (!exists) {
          showToast("这笔交易已不在交易记录中");
          return;
        }
        $("#trade-search").value = "";
        $("#side-filter").value = "all";
        $("#result-filter").value = "all";
        clearIBKRBatch();
        clearDrawdownTrades();
        const index = filteredTrades().findIndex((trade) =>
          key === reviewTradeKey(trade));
        tradePage = Math.floor(index / Number($("#trade-page-size").value)) + 1;
        if (key.startsWith("close:")) expandedClosings.add(key.slice(6));
        renderTrades();
        positions.locateClosed();
        showView("trades");
        const row = [...$("#trade-rows").querySelectorAll("[data-review-row]")]
          .find((item) => item.dataset.reviewRow === key);
        row?.focus({ preventScroll: true });
        row?.scrollIntoView({ block: "center", behavior: "instant" });
      });

      function applyReviewPreferences(prefs) {
        savedReviewPreferences = prefs;
        renderReviewRules();
        renderReviewPreferenceTags();
        $("#review-default-range").value = prefs.datePreset;
        $("#review-watch-symbols").value = (prefs.watchSymbols || []).join(", ");
        const skip = $("#review-skip-preferences").checked;
        if (!reviewDatesEdited) setReviewDefaultDates(skip ? "ytd" : prefs.datePreset);
      }

      function setReviewDefaultDates(preset) {
        const today = localDateString();
        $("#review-from").value = reviewDefaultStart(preset, today);
        $("#review-to").value = today;
      }

      function reviewDefaultStart(preset, today) {
        if (preset !== "ytd") {
          const date = new Date(today + "T00:00:00Z");
          date.setUTCDate(date.getUTCDate() - Number(preset) + 1);
          return date.toISOString().slice(0, 10);
        }
        return today.slice(0, 4) + "-01-01";
      }

      for (const field of ["#review-from", "#review-to"]) {
        $(field).addEventListener("input", () => { reviewDatesEdited = true; });
      }

      $("#review-skip-preferences").addEventListener("change", (event) => {
        const skip = event.target.checked;
        $("#review-preference-mode").hidden = !skip;
        if (!reviewDatesEdited) setReviewDefaultDates(skip ? "ytd" : savedReviewPreferences.datePreset);
      });

      function showReviewScope(scope, summary) {
        const label = $("#review-scope");
        label.textContent = `${scope.from} 至 ${scope.to} · ${summary.count} 笔 · 净盈亏 ${money(summary.netPnLUSD)} · ${summary.model}` +
          (summary.preferenceUsage?.skipped ? " · 已关闭保存的偏好" : "");
        label.hidden = false;
        $("#review-chat").hidden = false;
        $("#review-followup").hidden = false;
        $("#review-form button").textContent = "开始新复盘";
      }

      function setReviewBusy(busy) {
        reviewBusy = busy;
        document.querySelectorAll("#review-form button, #review-question-form button").forEach((button) => {
          button.disabled = busy;
        });
      }

      async function loadReviewPreferences() {
        if (reviewPreferencesLoaded) return;
        reviewPreferencesLoaded = true;
        try {
          applyReviewPreferences(await apiRequest("/api/review/preferences"));
        } catch (error) {
          reviewPreferencesLoaded = false;
          $("#review-feedback").textContent = error.message;
        }
      }

      const reviewPreferenceLabels = {
        datePreset: "默认日期范围",
        watchSymbols: "关注标的",
        compareSides: "首轮多空对照"
      };

      function reviewPreferenceValue(key, value) {
        if (key === "datePreset") return value === "ytd" ? "今年以来" : "近 " + value + " 天";
        if (key === "watchSymbols") return (value || []).join("、") || "未设置";
        return value ? "开启" : "关闭";
      }

      function suggestReviewPreferences(text) {
        const explicit = text.match(/^(?:请\s*)?(?:以后|今后|从现在起|每次(?:复盘)?|下次起)\s*[:：,，]?\s*(?:都\s*)?(.+)$/);
        if (!explicit) return null;
        const clauses = explicit[1].split(/[,，；;。]+/).map((item) => item.trim()).filter(Boolean);
        const patch = {};
        let readingSymbols = false;
        for (const clause of clauses) {
          const date = clause.match(/^(?:默认\s*)?(?:复盘|看|用)?\s*(今年以来|年初至今|近\s*(30|90)\s*天)$/);
          const watch = clause.match(/^(?:默认\s*)?(?:关注|看)\s*([A-Za-z0-9][A-Za-z0-9.-]{0,14}(?:\s*[、/]\s*[A-Za-z0-9][A-Za-z0-9.-]{0,14})*)$/);
          const extra = readingSymbols && /^[A-Z0-9][A-Z0-9.-]{0,14}$/.test(clause);
          if (watch || extra) {
            patch.watchSymbols ??= [];
            patch.watchSymbols.push(...(watch ? watch[1].split(/[、/]/) : [clause]).map((value) => value.trim().toUpperCase()));
            readingSymbols = true;
            continue;
          }
          readingSymbols = false;
          if (date) patch.datePreset = date[2] || "ytd";
          else if (/^(?:默认\s*)?(?:清空|取消)关注标的$/.test(clause)) patch.watchSymbols = [];
          else if (/^(?:默认\s*)?(?:不做|不用|关闭|取消)\s*(?:首轮)?(?:多空对照|Long\s*和\s*Short\s*对照)$/i.test(clause)) patch.compareSides = false;
          else if (/^(?:默认\s*)?(?:(?:开启|做|按)?\s*(?:首轮)?多空对照|Long\s*和\s*Short\s*分开|多空分开)$/i.test(clause)) patch.compareSides = true;
          else return null;
        }
        if (patch.watchSymbols) patch.watchSymbols = [...new Set(patch.watchSymbols)];
        return Object.keys(patch).length ? patch : null;
      }

      function addReviewPreferenceTags(patch, rule) {
        const previousSize = pendingReviewPreferences.size;
        for (const [key, value] of Object.entries(patch || {})) {
          pendingReviewPreferences.set(key, { key, value });
        }
        if (rule) pendingReviewPreferences.set("rule:" + rule.text, { rule });
        renderReviewPreferenceTags();
        if (pendingReviewPreferences.size > previousSize) {
          const status = $("#review-tags-status");
          status.hidden = false;
          status.textContent = "已发现偏好，点击待启用标签即可保存";
        }
      }

      function renderReviewPreferenceTags() {
        const strip = $("#review-preference-tags");
        strip.replaceChildren();
        const status = $("#review-tags-status");
        function tag(label, title, active, pending, action) {
          const button = document.createElement("button");
          button.type = "button";
          button.className = "review-tag";
          button.textContent = label;
          button.title = title;
          if (active !== undefined) button.setAttribute("aria-pressed", String(active));
          if (pending) button.dataset.pending = "";
          button.addEventListener("click", async () => {
            status.hidden = false;
            if (reviewRuleSaving) {
              status.textContent = "正在保存另一项偏好，请稍候";
              return;
            }
            reviewRuleSaving = button.disabled = true;
            button.textContent = "正在保存 · " + label;
            status.textContent = "正在保存偏好…";
            try {
              status.textContent = await action();
            } catch (error) {
              status.textContent = "偏好保存失败：" + error.message;
            } finally {
              button.textContent = label;
              reviewRuleSaving = button.disabled = false;
            }
          });
          strip.append(button);
        }

        const compareSides = savedReviewPreferences.compareSides;
        tag("首轮多空对照", "点击切换首轮多空对照", compareSides, false, async () => {
          const latest = await apiRequest("/api/review/preferences");
          await saveReviewPreferences({ ...latest, compareSides: !compareSides });
          return compareSides ? "已关闭首轮多空对照" : "已启用首轮多空对照";
        });
        const rules = savedReviewPreferences.rules || [];
        for (const rule of rules.filter((item) => item.kind === "style")) {
          tag(rule.text, rule.scope || "点击切换启用状态", rule.enabled, false, async () => {
            await changeReviewRule("PUT", { ...rule, enabled: !rule.enabled });
            return rule.enabled ? "偏好已停用" : "偏好已启用，适用于后续复盘";
          });
        }
        for (const [id, candidate] of pendingReviewPreferences) {
          const { key, value, rule } = candidate;
          const alreadySaved = rule ? rules.some((item) => item.text === rule.text && item.kind === rule.kind) :
            reviewPreferenceValue(key, value) === reviewPreferenceValue(key, savedReviewPreferences[key]);
          if (alreadySaved) {
            pendingReviewPreferences.delete(id);
            continue;
          }
          const label = rule ? rule.text : reviewPreferenceLabels[key] + " · " + reviewPreferenceValue(key, value);
          const recordsOnly = rule?.kind === "data";
          tag((recordsOnly ? "启用（仅记录）" : "启用") + " · " + label,
            recordsOnly ? "启用后保存为数据规则，暂不自动筛选交易" : "点击保存并启用", false, true, async () => {
              if (rule) {
                await changeReviewRule("POST", rule);
              } else {
                const latest = await apiRequest("/api/review/preferences");
                await saveReviewPreferences({ ...latest, [key]: value });
              }
              return recordsOnly ? "数据规则已保存，暂不自动筛选交易" : "偏好已启用，适用于后续复盘";
            });
        }
      }

      function observeReviewPreference(question, sessionId) {
        if (!sessionId) return;
        const text = question.replace(/[。！!，,]$/, "").trim();
        const conclusionsFirst = /^(?:(?:这次|本次)\s*)?(?:请\s*)?(?:先给结论|先说结论|结论放在最前面)$/.test(text);
        const brief = /^(?:(?:这次|本次)\s*)?(?:请\s*)?(?:回答简短一点|回答简洁一点|简短一点|简洁一点)$/.test(text);
        const compare = /^(?:(?:这次|本次)\s*)?(?:请\s*)?(?:把)?(?:Long\s*(?:和|与|\/|、)\s*Short|多空)\s*(?:分开看|分开比较|分别统计)$/i.test(text);
        const signal = conclusionsFirst ? "先给结论" : brief ? "回答简短一点" : compare ? "首轮多空对照" : "";
        if (!signal) return;
        const sessions = reviewPreferenceSignals.get(signal) || new Set();
        sessions.add(sessionId);
        reviewPreferenceSignals.set(signal, sessions);
        if (sessions.size < 2) return;
        if (compare) addReviewPreferenceTags({ compareSides: true });
        else addReviewPreferenceTags(null, { text: signal, kind: "style", enabled: true });
      }

      async function saveReviewPreferences(prefs) {
        const saved = await apiRequest("/api/review/preferences", {
          method: "PUT", headers: { "X-Trade-Review": "1" }, body: JSON.stringify(prefs)
        });
        applyReviewPreferences(saved);
        return saved;
      }

      $("#review-manage-preferences").addEventListener("click", () => $("#review-preferences").showModal());
      $("#review-close-preferences").addEventListener("click", () => $("#review-preferences").close());
      $("#review-preferences").addEventListener("close", () => {
        $("#review-rule-editor").hidden = true;
      });

      $("#review-preferences-form").addEventListener("submit", async (event) => {
        event.preventDefault();
        const button = event.currentTarget.querySelector("button");
        const feedback = $("#review-preferences-status");
        button.disabled = true;
        try {
          await saveReviewPreferences({
            datePreset: $("#review-default-range").value,
            watchSymbols: $("#review-watch-symbols").value.split(/[,，\s]+/).filter(Boolean),
            compareSides: savedReviewPreferences.compareSides
          });
          feedback.textContent = "已保存，适用于后续复盘";
        } catch (error) {
          feedback.textContent = error.message;
        } finally {
          button.disabled = false;
        }
      });

      function renderReviewRules() {
        const list = $("#review-rules");
        list.replaceChildren();
        for (const rule of savedReviewPreferences.rules || []) {
          const row = document.createElement("li");
          row.className = "review-rule-row";
          const content = document.createElement("div");
          const title = document.createElement("strong");
          title.textContent = rule.text;
          content.append(title);
          const labels = [rule.kind === "data" ? "仅记录" : "", rule.scope, rule.enabled ? "" : "已停用"].filter(Boolean);
          if (labels.length) {
            const detail = document.createElement("p");
            detail.className = "panel-subtitle";
            detail.textContent = labels.join(" · ");
            content.append(detail);
          }
          const actions = document.createElement("div");
          actions.className = "review-rule-actions";
          const choices = [["edit", "编辑"], ["delete", "删除"]];
          if (rule.kind === "data") choices.unshift(["toggle", rule.enabled ? "停用" : "启用"]);
          for (const [action, text] of choices) {
            const button = document.createElement("button");
            button.type = "button";
            button.className = "button-secondary";
            button.dataset.ruleAction = action;
            button.dataset.ruleId = rule.id;
            button.textContent = text;
            button.setAttribute("aria-label", text + " " + rule.text);
            actions.append(button);
          }
          row.append(content, actions);
          list.append(row);
        }
      }

      function openReviewRuleEditor(rule = {}) {
        editingReviewRule = rule.id;
        $("#review-rule-title").textContent = rule.id ? "编辑偏好" : "新增偏好";
        $("#review-rule-text").value = rule.text || "";
        $("#review-rule-kind").value = rule.kind || "style";
        $("#review-rule-scope").value = rule.scope || "";
        $("#review-rule-options").open = Boolean(rule.scope || rule.kind === "data");
        $("#review-rule-editor").hidden = false;
        $("#review-rules-status").textContent = "";
        $("#review-rule-text").focus();
      }

      function proposeReviewRule(question) {
        const match = question.match(/^(?:请\s*)?(?:以后|今后|从现在起|每次(?:复盘)?|下次起)\s*[:：,，]?\s*(?:都\s*)?(.+)$/);
        if (!match || /(?:这次|本次)[^，。；]*[?？]/.test(match[1]) || Array.from(match[1]).length > 500) return null;
        const text = match[1].trim();
        if (!text) return null;
        const likelyStyle = /简短|简洁|术语|排版|语气|结论.{0,6}(?:先|最前)|报告.{0,6}(?:表格|分段)|先给结论/.test(text);
        return { text, kind: likelyStyle ? "style" : "data", enabled: true };
      }

      async function changeReviewRule(method, rule) {
        const endpoint = "/api/review/rules" + (rule.id ? "?id=" + encodeURIComponent(rule.id) : "");
        const options = { method, headers: { "X-Trade-Review": "1" } };
        if (method !== "DELETE") options.body = JSON.stringify(rule);
        const saved = await apiRequest(endpoint, options);
        const rules = savedReviewPreferences.rules || [];
        savedReviewPreferences = {
          ...savedReviewPreferences,
          rules: method === "POST" ? [...rules, saved] : rules.flatMap((item) =>
            item.id === rule.id ? (method === "DELETE" ? [] : [saved]) : [item])
        };
        renderReviewRules();
        renderReviewPreferenceTags();
      }

      $("#review-add-rule").addEventListener("click", () => {
        if (!reviewRuleSaving) openReviewRuleEditor();
      });
      $("#review-cancel-rule").addEventListener("click", () => {
        if (!reviewRuleSaving) $("#review-rule-editor").hidden = true;
      });
      $("#review-rule-editor").addEventListener("submit", async (event) => {
        event.preventDefault();
        if (reviewRuleSaving) return;
        const button = event.currentTarget.querySelector("button[type='submit']");
        const status = $("#review-rules-status");
        const rule = {
          id: editingReviewRule, kind: $("#review-rule-kind").value, text: $("#review-rule-text").value.trim(),
          scope: $("#review-rule-scope").value.trim(),
          enabled: savedReviewPreferences.rules?.find((item) => item.id === editingReviewRule)?.enabled ?? true
        };
        reviewRuleSaving = button.disabled = true;
        try {
          await changeReviewRule(rule.id ? "PUT" : "POST", rule);
          $("#review-rule-editor").hidden = true;
          status.textContent = rule.kind === "data" ? "已保存数据规则，当前查询不会自动应用" : "已保存表达偏好";
        } catch (error) {
          status.textContent = error.message;
        } finally {
          reviewRuleSaving = button.disabled = false;
        }
      });
      $("#review-rules").addEventListener("click", async (event) => {
        const button = event.target.closest("[data-rule-action]");
        if (!button || reviewRuleSaving) return;
        const rule = (savedReviewPreferences.rules || []).find((item) => item.id === button.dataset.ruleId);
        if (!rule) return;
        const action = button.dataset.ruleAction;
        if (action === "edit") {
          openReviewRuleEditor(rule);
          return;
        }
        if (action === "delete" && !window.confirm("删除这条偏好？")) return;
        reviewRuleSaving = button.disabled = true;
        const status = $("#review-rules-status");
        try {
          await changeReviewRule(action === "delete" ? "DELETE" : "PUT",
            action === "toggle" ? { ...rule, enabled: !rule.enabled } : rule);
          if (editingReviewRule === rule.id) $("#review-rule-editor").hidden = true;
          status.textContent = action === "delete" ? "已删除偏好" : rule.enabled ? "已停用偏好" : "已启用偏好";
        } catch (error) {
          status.textContent = error.message;
        } finally {
          reviewRuleSaving = button.disabled = false;
        }
      });

      function reviewQueryLabel(query) {
        const filter = query.filter;
        if (query.tool === "get_trade") return "查看单笔平仓 · " + filter.ref;
        const direction = { long: "Long", short: "Short" };
        const types = { call: "Call", put: "Put" };
        const groups = { asset: "标的", side: "多空", optionType: "期权类型", month: "月份", expiration: "合约到期日",
          assetSide: "标的 × 多空", sideOptionType: "多空 × 期权类型", assetSideOptionType: "标的 × 多空 × 期权类型" };
        const dates = filter.from > filter.to ? "超出复盘区间" : [filter.from, filter.to].filter(Boolean).join(" 至 ");
        const sorted = { largest_loss: "按净盈亏升序", largest_gain: "按净盈亏降序", recent: "按平仓日期倒序" };
        return [query.tool === "group_trades" ? "按" + groups[filter.groupBy] + "汇总" : "筛选交易",
          filter.asset || "全部标的", direction[filter.side] || "全部方向", types[filter.optionType] || "Call／Put",
          dates, sorted[filter.sort], filter.offset ? "从第 " + (filter.offset + 1) + " 笔读取" : "", query.count + " 笔平仓"].filter(Boolean).join(" · ");
      }

      function appendReviewQueryDetails(message, queries, usage) {
        if (!queries?.length && !usage) return;
        const details = document.createElement("details");
        details.className = "review-query-details";
        const title = document.createElement("summary");
        title.textContent = queries?.length ? "本次实际查询 · " + queries.length + " 项" : "查询与偏好";
        details.append(title);
        if (usage) {
          const note = document.createElement("p");
          note.textContent = usage.skipped ? "本次未使用已保存偏好" :
            "查询规划参考：关注 " + reviewPreferenceValue("watchSymbols", usage.watchSymbols || []) +
            " · 首轮多空对照 " + reviewPreferenceValue("compareSides", usage.compareSides);
          details.append(note);
          if (usage.styleCount || usage.dataCount) {
            const rules = document.createElement("p");
            rules.textContent = [
              usage.styleCount && usage.styleCount + " 条表达偏好已提供给模型按场景参考",
              usage.dataCount && usage.dataCount + " 条数据规则暂不支持自动执行"
            ].filter(Boolean).join(" · ");
            details.append(rules);
          }
        }
        if (queries?.length) {
          const list = document.createElement("ul");
          for (const query of queries) {
            const item = document.createElement("li");
            item.textContent = reviewQueryLabel(query);
            list.append(item);
          }
          details.append(list);
        }
        message.append(details);
      }

      function appendReviewDebug(parent, traces) {
        if (!traces.length) return;
        const container = document.createElement("details");
        container.className = "review-debug";
        const title = document.createElement("summary");
        title.textContent = "模型调试 · " + traces.length + " 次调用";
        container.append(title);
        const addPayload = (call, label, text) => {
          const section = document.createElement("details");
          const heading = document.createElement("summary");
          heading.textContent = label;
          const pre = document.createElement("pre");
          try {
            pre.textContent = JSON.stringify(JSON.parse(text), null, 2);
          } catch {
            pre.textContent = text || "未收到响应正文";
          }
          section.append(heading, pre);
          call.append(section);
        };
        for (const [index, trace] of traces.entries()) {
          const call = document.createElement("details");
          const heading = document.createElement("summary");
          heading.textContent = "第 " + (index + 1) + " 轮 · " + (trace.stage === "answer" ? "汇总回答" : "模型调用") +
            (trace.status ? " · HTTP " + trace.status : " · 未收到 HTTP 响应");
          call.append(heading);
          addPayload(call, "模型输入", trace.input);
          addPayload(call, "模型输出（SSE）" +
            (trace.truncated ? " · 已截断" : ""), trace.output);
          container.append(call);
        }
        parent.append(container);
      }

      function appendReviewMessage(role, content, evidence, queries, usage, traces = []) {
        const message = document.createElement("article");
        message.className = "review-message";
        message.dataset.role = role;
        const author = document.createElement("strong");
        author.textContent = role === "user" ? "你" : "DeepSeek";
        const body = document.createElement("div");
        body.className = "review-report";
        if (role === "assistant") {
          body.classList.add("review-markdown");
          body.append(renderReviewMarkdown(content));
          if (evidence) linkReviewEvidence(body, evidence);
        } else {
          body.textContent = content;
        }
        message.append(author, body);
        if (role === "assistant") {
          if (evidence) appendReviewSPYBatch(message, evidence);
          appendReviewQueryDetails(message, queries, usage);
          appendReviewDebug(message, traces);
        }
        $("#review-chat").append(message);
      }

      async function readReviewStream(input, onDelta, onTrace, onTools) {
        let response;
        try {
          response = await fetch("/api/review", {
            method: "POST",
            headers: { Accept: "application/x-ndjson", "Content-Type": "application/json", "X-Trade-Review": "1" },
            body: JSON.stringify(input)
          });
        } catch {
          throw new Error("无法连接 Go 服务端，请确认服务已启动");
        }
        if (!response.ok) {
          const error = await response.json().catch(() => ({}));
          throw new Error(error.error || "复盘请求失败（HTTP " + response.status + "）");
        }
        if (!response.body || !response.headers.get("Content-Type")?.includes("application/x-ndjson")) {
          throw new Error("服务未返回流式回复，请刷新后重试");
        }
        const reader = response.body.getReader();
        const decoder = new TextDecoder();
        let remaining = "";
        try {
          while (true) {
            const { value, done } = await reader.read();
            remaining += decoder.decode(value, { stream: !done });
            const lines = remaining.split("\n");
            remaining = lines.pop();
            for (const line of lines) {
              if (!line.trim()) continue;
              const event = JSON.parse(line);
              if (event.type === "delta") onDelta(event.text);
              if (event.type === "trace") onTrace(event.trace);
              if (event.type === "tools") onTools(event.text);
              if (event.type === "error") throw new Error(event.text);
              if (event.type === "done") return event.summary;
            }
            if (done) throw new Error("回复未完成，请重试");
          }
        } finally {
          await reader.cancel().catch(() => {});
        }
      }

      async function sendReview(input) {
        const feedback = $("#review-feedback");
        setReviewBusy(true);
        feedback.textContent = "正在查询交易并计算指标…";
        const chat = $("#review-chat");
        if (!input.question) {
          activeReview = undefined;
          chat.replaceChildren();
          chat.hidden = true;
          $("#review-scope").hidden = true;
          $("#review-question").value = "";
          $("#review-form button").textContent = "开始复盘";
        }
        const wasHidden = chat.hidden;
        const draft = document.createElement("article");
        draft.className = "review-message";
        const author = document.createElement("strong");
        author.textContent = "DeepSeek";
        const preview = document.createElement("div");
        preview.className = "review-report review-markdown";
        preview.setAttribute("aria-live", "off");
        draft.append(author, preview);
        let report = "";
        const traces = [];
        let frame;
        const paint = () => {
          frame = undefined;
          preview.replaceChildren(renderReviewMarkdown(report));
        };
        try {
          const { from, to, skipPreferences, question, history = [] } = input;
          const debug = $("#review-debug").checked;
          const result = await readReviewStream({ from, to, skipPreferences, question, history, debug }, (delta) => {
            if (!report) {
              chat.append(draft);
              chat.hidden = false;
              feedback.textContent = "正在生成回复…";
            }
            report += delta;
            if (frame === undefined) frame = setTimeout(paint, 80);
          }, (trace) => traces.push(trace), (status) => {
            clearTimeout(frame);
            frame = undefined;
            report = "";
            preview.replaceChildren();
            draft.remove();
            feedback.textContent = status;
          });
          draft.remove();
          if (input.question) appendReviewMessage("user", input.question);
          $("#review-question").value = "";
          if (question) history.push({ role: "user", content: question });
          history.push({ role: "assistant", content: report.trim() });
          while (history.length > 9 || new TextEncoder().encode(JSON.stringify(history)).length > 180 * 1024) {
            if (history.length === 1) break;
            history.splice(0, 2);
          }
          const sessionId = question ? activeReview.sessionId : ++reviewSequence;
          activeReview = { from, to, skipPreferences, sessionId, history };
          showReviewScope(activeReview, result);
          appendReviewMessage("assistant", report.trim(), result.evidence, result.queries, result.preferenceUsage, traces);
          feedback.textContent = "";
          return true;
        } catch (error) {
          draft.remove();
          chat.hidden = wasHidden;
          if (traces.length) {
            const debugFailure = document.createElement("article");
            debugFailure.className = "review-message";
            appendReviewDebug(debugFailure, traces);
            chat.append(debugFailure);
            chat.hidden = false;
          }
          feedback.textContent = error.message;
        } finally {
          clearTimeout(frame);
          setReviewBusy(false);
        }
      }

      $("#review-debug").addEventListener("change", (event) => {
        $("#review-debug-note").hidden = !event.target.checked;
      });

      $("#review-form").addEventListener("submit", (event) => {
        event.preventDefault();
        if (reviewBusy) return;
        const from = $("#review-from").value;
        const to = $("#review-to").value;
        if (from > to) {
          $("#review-feedback").textContent = "结束日期应等于或晚于开始日期。";
          return;
        }
        sendReview({ from, to, skipPreferences: $("#review-skip-preferences").checked });
      });

      $("#review-question-form").addEventListener("submit", async (event) => {
        event.preventDefault();
        const question = $("#review-question").value.trim();
        if (reviewBusy || !question) return;
        const mixed = question.match(/^(.*?)[，,。；;\n]+\s*((?:这次|本次|今天这次).+)$/s);
        const preferenceText = mixed ? mixed[1].trim() : question;
        const proposal = suggestReviewPreferences(preferenceText);
        const freeRule = proposal ? null : proposeReviewRule(preferenceText);
        const draft = proposal || freeRule;
        if ((!draft || mixed) && !activeReview) {
          $("#review-feedback").textContent = "请先选择日期范围并开始复盘，再发送交易问题";
          return;
        }
        if (!draft) {
          if (await sendReview({ ...activeReview, question })) observeReviewPreference(question, activeReview.sessionId);
          return;
        }
        if (mixed && !await sendReview({ ...activeReview, question: mixed[2].trim() })) return;
        addReviewPreferenceTags(proposal, freeRule);
        if (!mixed) $("#review-question").value = "";
      });
      $("#calendar-prev").addEventListener("click", () => changeCalendarMonth(-1));
      $("#calendar-next").addEventListener("click", () => changeCalendarMonth(1));
      $("#calendar-today").addEventListener("click", () => {
        calendarMonth = new Date();
        renderCalendar();
      });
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
      let pendingSPYReview;
      let spyReviewBatch;
      let returnToReview;

      function spyTradeDays(records, position, symbol = spySymbol) {
        const days = new Map();
        const add = (date, side, key, trade, isOpen) => {
          if (!days.has(date)) days.set(date, { buy: new Map(), sell: new Map() });
          const fills = days.get(date)[side];
          const prior = fills.get(key);
          const price = isOpen ? trade.entry : trade.exit;
          const premium = price * trade.quantity * trade.multiplier;
          if (prior) {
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
          if (trade.openDate && trade.entry > 0) {
            add(trade.openDate, isLong ? "buy" : "sell", trade.ibkrOpenId || "open:" + trade.id, trade, true);
          }
          if (trade.date) add(trade.date, isLong ? "sell" : "buy", trade.ibkrCloseId || "close:" + trade.id, trade, false);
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
      function clearAgentFocus() {
        agentFocus = undefined;
        $("#ag-reset").hidden = true;
      }
      $("#ag-reset").onclick = () => {
        clearAgentFocus();
        $("#spy-position").value = "all";
        if (spyHistory) renderSPY();
        agent.refresh();
      };
      function switchSPYSymbol(symbol) {
        clearAgentFocus();
        if (spySymbol !== symbol) {
          spySymbol = symbol;
          pendingSPYReview = undefined;
          spyReviewBatch = undefined;
          $("#spy-batch-status").hidden = true;
        }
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

      function prepareSPYReviewRange() {
        if (!pendingSPYReview) return;
        const dates = pendingSPYReview.dates;
        const from = dates[0], to = dates.at(-1);
        const today = localDateString();
        const inCustom = $("#spy-range").value === "custom" && spyCustomRange &&
          from >= spyCustomRange.from && to <= spyCustomRange.to;
        if (!inCustom && ($("#spy-range").value === "custom" || from < spyRangeStart(today, 12))) {
          const firstAllowed = spyRangeStart(to, 12);
          setSPYCustomRange(from < firstAllowed ? firstAllowed : from, to);
          if (pendingSPYReview.batch) $("#spy-scale").value = "fit";
        }
      }

      function clearSPYChart() {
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
        prepareSPYReviewRange();
        const params = new URLSearchParams({ symbol: spySymbol });
        if ($("#spy-range").value === "custom" && spyCustomRange) {
          params.set("from", spyCustomRange.from);
          params.set("to", spyCustomRange.to);
        }
        const key = params.toString();
        if (!force && spyHistoryKey === key && !spyHistory.stale && Date.now() - spyHistoryFetched < 5 * 60000) {
          renderSPY();
          return;
        }
        if (spyRequestKey === key && !agentFocus) return;
        const request = ++spyRequestNumber;
        spyRequestKey = key;
        if (spyHistoryKey !== key) clearSPYChart();
        $("#spy-status").textContent = "正在读取 " + spySymbol + " 日线…";
        $("#spy-retry").hidden = true;
        try {
          const history = await apiRequest("/api/market/candles?" + key);
          if (request !== spyRequestNumber) return;
          spyHistory = history;
          spyHistoryKey = key;
          spyHistoryFetched = Date.now();
          renderSPY();
        } catch (error) {
          if (request !== spyRequestNumber) return;
          $("#spy-status").textContent = error.message;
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

      function selectSPYDay(date, reveal = true) {
        selectedSPYDay = date;
        const dateSelect = $("#spy-trade-day");
        dateSelect.value = date;
        $("#spy-prev-day").disabled = dateSelect.selectedIndex <= 0;
        $("#spy-next-day").disabled = dateSelect.selectedIndex < 0 || dateSelect.selectedIndex >= dateSelect.options.length - 1;
        const quote = spyDailyQuote(spyHistory.candles, date);
        $("#spy-price-readout").hidden = !quote;
        if (quote) {
          const closeText = spyHistory.source === "Cboe"
            ? quote.close.toLocaleString("en-US", { maximumFractionDigits: spySymbol === "XSP" ? 3 : 2 }) + " 点"
            : formatUSD(quote.close);
          $("#spy-price-close").textContent = date + " · 收盘 " + closeText + " · 较前收";
          const change = $("#spy-price-change");
          change.textContent = quote.change === null ? "—（无上一交易日收盘价）" : pnlPercent.format(quote.change);
          change.className = quote.change > 0 ? "positive" : quote.change < 0 ? "negative" : "";
        }
        const chart = $("#spy-chart");
        if (reveal && spyTimeAxis) {
          const { candles, layout } = spyTimeAxis;
          const index = candles.findIndex((candle) => candle.date === date);
          const x = layout.left + layout.step * (index + 0.5);
          if (index >= 0 && (x < chart.scrollLeft + layout.left || x >= chart.scrollLeft + chart.clientWidth)) {
            chart.scrollLeft = x - chart.clientWidth / 2;
          }
        }
        syncSPYDateGuide();
        chart.querySelectorAll("[data-spy-day]").forEach((marker) => {
          marker.classList.toggle("is-selected", marker.dataset.spyDay === date);
        });
        const day = spyDays.get(date);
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
        const first = Math.min(count - 1, Math.max(0, Math.floor(scrollLeft / layout.step)));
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

      function spyChartLayout(candleCount, viewportWidth, fit) {
        const left = viewportWidth < 440 && fit ? 46 : 59;
        const width = fit ? viewportWidth : candleCount * 14 + 80;
        const right = width - 16;
        return { width, left, right, step: (right - left) / candleCount };
      }

      function placeSPYMarker(placed, x, initialY, direction, radius) {
        const spacing = 2 * radius + 2;
        const nearby = [];
        for (let i = placed.length - 1; i >= 0 && x - placed[i].x < spacing; i--) {
          nearby.push(placed[i]);
        }
        let y = initialY;
        for (const point of nearby.sort((a, b) => direction * (a.y - b.y))) {
          const clearance = Math.sqrt(spacing ** 2 - (x - point.x) ** 2);
          if (Math.abs(y - point.y) < clearance) y = point.y + direction * clearance;
        }
        placed.push({ x, y });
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
            $("#spy-scale").value === "detail" && $("#spy-range").value !== "6") {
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

      function applySPYReviewDates(history) {
        const request = pendingSPYReview;
        if (!request) return;
        pendingSPYReview = undefined;
        spyReviewBatch = undefined;
        const latest = history.at(-1)?.date;
        const range = $("#spy-range");
        const custom = range.value === "custom" ? spyCustomRange : null;
        const available = new Set(history.map((candle) => candle.date));
        const earliest = custom ? custom.from : latest && spyRangeStart(latest, 12);
        const dates = request.dates.filter((date) => available.has(date) && date >= earliest && (!custom || date <= custom.to));
        if (request.batch) spyReviewBatch = { dates: new Set(dates), total: request.dates.length };
        if (!dates.length) {
          if (!request.batch) showToast(request.dates[0] + " 暂无可显示的 " + spySymbol + " 日 K");
          return;
        }
        if (!custom) {
          const months = [1, 3, 6, 12].find((value) =>
            value >= Number(range.value) && dates[0] >= spyRangeStart(latest, value));
          if (months === 12 && range.value !== "12") $("#spy-scale").value = "fit";
          range.value = String(months);
        }
        if (request.batch) $("#spy-scale").value = "fit";
        $("#spy-position").value = request.side === "long" || request.side === "short" ? request.side : "all";
        selectedSPYDay = dates.at(-1);
      }

      function renderSPYReviewBatch(candles, layout, top, bottom) {
        if (!spyReviewBatch) return "";
        return candles.map((candle, index) => {
          if (!spyReviewBatch.dates.has(candle.date)) return "";
          const x = layout.left + layout.step * index;
          const middle = x + layout.step / 2;
          return `<rect class="spy-review-open-band" x="${x}" y="${top}" width="${layout.step}" height="${bottom - top}"/>
            <line class="spy-review-open-line" x1="${middle}" x2="${middle}" y1="${top}" y2="${bottom}"/>`;
        }).join("");
      }

      function updateSPYReviewBatchStatus(candles) {
        const status = $("#spy-batch-status");
        status.hidden = !spyReviewBatch;
        if (!spyReviewBatch) return;
        const visible = candles.filter((candle) => spyReviewBatch.dates.has(candle.date)).length;
        const missing = spyReviewBatch.total - spyReviewBatch.dates.size;
        status.textContent = "金色标记为本批开仓日 · 当前范围显示 " + visible + "/" + spyReviewBatch.total + " 天" +
          (missing ? " · " + missing + " 天无可用日 K 或超出所查日期" : "");
      }

      function renderSPY(viewportOnly = false) {
        const history = spyHistory.candles;
        if (!viewportOnly) applySPYReviewDates(history);
        const range = $("#spy-range").value;
        const custom = range === "custom" ? spyCustomRange : null;
        const months = custom ? (Date.parse(custom.to) - Date.parse(custom.from)) / (86400000 * 30) : Number(range);
        const latest = history.at(-1)?.date;
        const start = custom?.from || (latest && spyRangeStart(latest, months));
        const candles = history.filter((candle) => candle.date >= start && (!custom || candle.date <= custom.to));
        if (!candles.length) {
          $("#spy-chart").replaceChildren();
          spyTimeAxis = undefined;
          $("#spy-price-readout").hidden = true;
          $("#spy-details").hidden = true;
          $("#spy-pan").hidden = true;
          $("#spy-visible-dates").textContent = "";
          $("#spy-status").textContent = spySymbol + " 在所选日期内暂无日 K。";
          updateSPYReviewBatchStatus(candles);
          return;
        }
        spyDays = spyTradeDays(agentFocus ? trades.filter(t => reviewTradeKey(t) === agentFocus.key) : trades, $("#spy-position").value);
        const tradeDates = candles.filter((candle) => spyDays.has(candle.date)).map((candle) => candle.date);
        const chart = $("#spy-chart");
        const fit = $("#spy-scale").value === "fit";
        spyRenderedWidth = chart.clientWidth;
        const packed = (range === "6" || (custom && months <= 6)) && !fit;
        const layout = spyChartLayout(candles.length, spyRenderedWidth || 640, fit || packed);
        const { width, left, right, step } = layout;
        const localScale = !fit && !packed && spyRenderedWidth > 0 && width > spyRenderedWidth;
        if (viewportOnly && !localScale) return;
        const scrollLeft = localScale ? Math.min(chart.scrollLeft, width - spyRenderedWidth) : 0;
        const prices = spyVisiblePrices(candles, layout, scrollLeft, spyRenderedWidth, localScale);
        if (viewportOnly && spyPriceWindow === prices.key) return;
        spyPriceWindow = prices.key;
        const radius = fit ? Math.min(3, Math.max(1.6, step / 2)) : 6.5;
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
          `<text class="chart-label" x="${left - 6}" y="${row + 4}" text-anchor="end">${price.toFixed(2)}</text>`
        ).join("");
        const plottedBuys = [], plottedSells = [];
        let markerTop = top, markerBottom = bottom;
        const markers = (date, x, wick, fills, isBuy) => {
          if (localScale && (wick < top || wick > bottom)) return "";
          const groups = spyMarkerGroups(fills);
          const direction = isBuy ? 1 : -1;
          const action = isBuy ? "买入" : "卖出";
          let anchor = wick;
          return ["long", "short"].map((position) => {
            const group = groups[position];
            if (!group.count) return "";
            const isShort = position === "short";
            const initialY = anchor + direction * (7 + radius);
            const markerY = packed
              ? placeSPYMarker(isBuy ? plottedBuys : plottedSells, x, initialY, direction, radius)
              : initialY;
            markerTop = Math.min(markerTop, markerY - radius);
            markerBottom = Math.max(markerBottom, markerY + radius);
            const lineStart = anchor;
            anchor = markerY + direction * radius;
            const quantity = String(group.quantity);
            const fontSize = Math.min(10, 19 / quantity.length);
            const number = fit ? "" : `<text x="${x}" y="${markerY}" text-anchor="middle" dominant-baseline="central" font-size="${fontSize}">${quantity}</text>`;
            return `<g class="spy-marker ${isBuy ? "" : "spy-sell"} ${isShort ? "spy-short" : ""}" data-spy-day="${date}">
              <title>${date} · ${isShort ? "Short" : "Long"} ${action} ${quantity} 张 · ${group.count} 笔</title>
              <line x1="${x}" x2="${x}" y1="${lineStart}" y2="${markerY - direction * radius}"/>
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
          return `<g class="spy-candle ${candle.close >= candle.open ? "spy-up" : "spy-down"}" data-spy-day="${candle.date}"${localScale ? ' clip-path="url(#spy-candle-clip)"' : ""}>
            <title>${candle.date} · 开 ${candle.open} · 高 ${candle.high} · 低 ${candle.low} · 收 ${candle.close}</title>
            <line x1="${x}" x2="${x}" y1="${y(candle.high)}" y2="${y(candle.low)}"/>
            <rect x="${x - candleWidth / 2}" y="${y(Math.max(candle.open, candle.close))}" width="${candleWidth}" height="${body}"/>
          </g>${markers(candle.date, x, y(candle.low), group?.buy, true)}${markers(candle.date, x, y(candle.high), group?.sell, false)}`;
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

        const ticksByDate = spyDateTicks(candles, months >= 6);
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
          ${localScale ? `<rect x="0" y="${top - 8}" width="${left}" height="${bottom - top + 16}" fill="var(--paper)"/>` : ""}
          ${priceLabels}
        </g>`;
        const reviewBatchMarks = renderSPYReviewBatch(candles, layout, top + plotShift, cashZero + 57);
        spyTimeAxis = { candles, layout };
        chart.innerHTML = `<svg viewBox="0 0 ${width} ${chartHeight}" width="${width}" height="${chartHeight}" role="img" aria-label="${spySymbol} 日 K 线、期权买卖标记和每日权利金净额">${candleClip}${reviewBatchMarks}${dateGrid}${dayGuide}<g transform="translate(0 ${plotShift})">${grid}${candleHits}${marks}${priceAxis}</g>${cashAxis}${cashBars}${dateLabels}</svg>`;
        if (localScale) chart.scrollLeft = scrollLeft;
        if (viewportOnly) {
          chart.querySelectorAll("[data-spy-day]").forEach((marker) => {
            marker.classList.toggle("is-selected", marker.dataset.spyDay === selectedSPYDay);
          });
          syncSPYScroll();
          return;
        }
        updateSPYReviewBatchStatus(candles);
        if (!selectedSPYDay) chart.scrollLeft = chart.scrollWidth;
        $("#spy-status").textContent = (agentFocus ? "仅当前平仓 · " : "") + `${spySymbol} · ${candles[0].date} 至 ${candles.at(-1).date} · ${candles.length} 根日 K · ${tradeDates.length} 个成交日${fit ? " · 全景可点选查看张数" : localScale ? " · 价格轴随可见日期缩放" : ""} · 行情来源 ${spyHistory.source || "Nasdaq"}${spyHistory.stale ? "（缓存）" : ""}`;
        $("#spy-retry").hidden = !spyHistory.stale;
        $("#spy-details").hidden = false;
        const options = candles.map(({ date }) => new Option(date, date));
        $("#spy-trade-day").replaceChildren(...options);
        selectSPYDay(candles.some((candle) => candle.date === selectedSPYDay) ? selectedSPYDay : candles.at(-1).date);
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
        const fitWidth = $("#spy-scale").value === "fit" || ["6", "custom"].includes($("#spy-range").value);
        if (spyHistory && width && width !== spyRenderedWidth && fitWidth) {
          renderSPY();
        } else {
          syncSPYScroll();
          scheduleSPYScale();
        }
      }).observe($("#spy-chart"));
      $("#spy-back-review").addEventListener("click", () => {
        if (!returnToReview) return;
        const { link, top } = returnToReview;
        showView("review", false);
        window.scrollTo({ top, behavior: "instant" });
        link.focus({ preventScroll: true });
      });
      $("#spy-retry").addEventListener("click", () => loadSPY(true));
      $("#spy-range").addEventListener("change", (event) => {
        clearAgentFocus();
        const range = event.target.value;
        if (range === "custom") {
          const today = localDateString();
          setSPYCustomRange(spyCustomRange?.from || spyRangeStart(today, 6), spyCustomRange?.to || today);
          $("#spy-scale").value = "fit";
        } else {
          $("#spy-custom-dates").hidden = true;
          $("#spy-scale").value = range === "12" ? "fit" : "detail";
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
      for (const selector of ["#spy-scale", "#spy-position"]) {
        $(selector).addEventListener("change", () => {
          if (selector === "#spy-position") clearAgentFocus();
          if (spyHistory) renderSPY();
        });
      }
      function stepSPYDay(offset) {
        const dateSelect = $("#spy-trade-day");
        const option = dateSelect.options[dateSelect.selectedIndex + offset];
        if (option) selectSPYDay(option.value);
      }

      $("#spy-prev-day").addEventListener("click", () => stepSPYDay(-1));
      $("#spy-next-day").addEventListener("click", () => stepSPYDay(1));
      $("#spy-trade-day").addEventListener("change", (event) => selectSPYDay(event.target.value));
      $("#spy-chart").addEventListener("click", (event) => {
        const marker = event.target.closest("[data-spy-day]");
        if (marker) selectSPYDay(marker.dataset.spyDay, false);
      });

      async function loadMarketEvents() {
        const status = $("#market-events-status");
        const list = $("#market-events-list");
        status.textContent = "正在读取近期事件…";
        try {
          const { events, partial } = await apiRequest("/api/market/events");
          const topics = { rates: "央行与利率", companies: "科技与公司", macro: "经济与政策" };
          const kinds = { official: "官方公告", reported: "媒体报道", unconfirmed: "报道提及传闻" };
          const displayTime = new Intl.DateTimeFormat("zh-CN", {
            timeZone: "Asia/Shanghai", month: "2-digit", day: "2-digit",
            hour: "2-digit", minute: "2-digit", hourCycle: "h23"
          });
          const cards = events.map((event) => {
            const card = document.createElement("article");
            card.className = "market-card";
            const type = document.createElement("p");
            type.className = "panel-subtitle market-event-type";
            type.dataset.kind = event.kind;
            type.textContent = topics[event.topic] + " · " + kinds[event.kind];
            const title = document.createElement("h4");
            title.className = "market-event-heading";
            const link = document.createElement("a");
            link.href = event.url;
            link.target = "_blank";
            link.rel = "noopener noreferrer";
            link.textContent = event.title;
            title.append(link);
            const meta = document.createElement("p");
            meta.className = "panel-subtitle";
            const published = document.createElement("time");
            published.dateTime = event.publishedAt;
            published.textContent = displayTime.format(new Date(event.publishedAt)) + "（北京时间）";
            meta.append(event.source + " · ", published);
            card.append(type, title, meta);
            return card;
          });
          list.replaceChildren(...cards);
          status.textContent = cards.length
            ? "近 7 天 · 按发布时间排序" + (partial ? " · 部分来源更新失败" : "")
            : partial ? "部分来源暂时无法连接，暂无近期事件可展示。" : "近 7 天暂无匹配的事件。";
        } catch {
          status.textContent = "暂时无法读取事件，可稍后点击「更新数据」。";
        }
      }

      function renderMarketSignals(signals) {
        const { price, panic, stability, recentStress, bottomWatch } = signals || {};
        const reportDates = [
          price && `SPY ${price.asOf}${price.stale ? "（历史读数）" : ""}`,
          panic && `VIX ${panic.asOf}${panic.stale ? "（历史读数）" : ""}`
        ].filter(Boolean);
        $("#market-signals-status").textContent = reportDates.length
          ? reportDates.join(" · ") + " · 美东收盘" : "暂无可用的 SPY 或 VIX 日线数据。";

        const setState = (card, label, state = "") => {
          $("#market-signal-" + card).dataset.state = state;
          $("#market-signal-" + card + "-state").textContent = label;
        };
        $("#market-signal-rsi").textContent = price ? price.rsi.toFixed(1) : "—";
        $("#market-signal-drawdown").textContent = price ? `较近 20 日最高收盘 ${price.drawdown20Pct.toFixed(2)}%` : "";
        setState("oversold", !price ? "数据暂不可用" : price.stale ? "历史读数" : price.oversold ? "处于超卖" : "未达超卖",
          price?.oversold && !price.stale ? "stress" : "");

        $("#market-signal-vix").textContent = panic ? panic.value.toFixed(2) : "—";
        const delta = panic?.previous == null ? null : panic.value - panic.previous;
        $("#market-signal-vix-change").textContent = delta === null ? "" : `较前收 ${delta > 0 ? "+" : ""}${delta.toFixed(2)} 点`;
        setState("panic", !panic ? "数据暂不可用" : panic.stale ? "历史读数" : panic.elevated ? "波动偏高" : "未达高波动",
          panic?.elevated && !panic.stale ? "stress" : "");

        const checks = [
          ["收盘站上 5 日均线", stability?.aboveAverage],
          ["RSI 较前日回升", stability?.rsiRising],
          ["同期 VIX 回落", stability?.vixEasing]
        ];
        const known = checks.filter(([, met]) => typeof met === "boolean").length;
        const met = checks.filter(([, value]) => value === true).length;
        setState("stability", !known ? "数据待确认" : known < checks.length ? "等待同期数据"
          : stability.confirmed ? "企稳条件满足" : `满足 ${met} / ${checks.length} 项`, stability?.confirmed ? "met" : "");
        $("#market-signal-checks").replaceChildren(...checks.map(([label, met]) => {
          const item = document.createElement("li");
          const name = document.createElement("span");
          const value = document.createElement("span");
          name.textContent = label;
          value.textContent = met === true ? "满足" : met === false ? "未满足" : "待确认";
          item.dataset.state = met === true ? "met" : "";
          item.append(name, value);
          return item;
        }));

        if (bottomWatch === true) {
          setState("bottom", "进入观察", "met");
          $("#market-signal-bottom-detail").textContent = "近 10 个交易日出现过超卖或高波动，当前企稳条件均满足。";
        } else if (recentStress === true && bottomWatch === false) {
          setState("bottom", "等待企稳");
          $("#market-signal-bottom-detail").textContent = "近期已有超卖或高波动，企稳条件尚未全部满足。";
        } else if (recentStress === false && bottomWatch === false) {
          setState("bottom", "未触发");
          $("#market-signal-bottom-detail").textContent = "近 10 个交易日未见超卖或高波动。";
        } else if (bottomWatch === false) {
          setState("bottom", "未触发");
          $("#market-signal-bottom-detail").textContent = "企稳条件尚未全部满足，近期压力数据不完整。";
        } else {
          setState("bottom", "数据待确认");
          $("#market-signal-bottom-detail").textContent = "等待同期 SPY 和 VIX 收盘数据核对。";
        }
      }

      const marketHistoryModes = {
        oversold: { title: "SPY 超卖历史", name: "RSI(14)", min: 0, max: 100, reference: 30, value: (point) => point.rsi },
        panic: { title: "VIX 恐慌历史", name: "VIX 收盘值", reference: 30, value: (point) => point.value },
        stability: { title: "SPY 企稳历史", name: "满足条件数", min: 0, max: 3, stepped: true, value: (point) => {
          const { aboveAverage, rsiRising, vixEasing } = point.stability;
          return typeof vixEasing === "boolean" ? Number(aboveAverage) + Number(rsiRising) + Number(vixEasing) : null;
        } },
        bottom: { title: "SPY 抄底观察历史", name: "观察状态", min: 0, max: 1, stepped: true, value: (point) =>
          typeof point.bottomWatch === "boolean" ? Number(point.bottomWatch) : null }
      };
      const marketHistoryPanel = $("#market-history-panel");
      const marketHistoryChart = $("#market-history-chart");
      const marketHistoryStatus = $("#market-history-status");
      const marketHistoryBody = $("#market-history-body");
      let marketHistoryKind;
      let marketHistoryRange = "3m";
      let marketHistoryDate = "";
      let marketHistoryData;
      let marketHistoryRequest;

      function showMarketHistory(kind) {
        marketHistoryKind = kind;
        marketHistoryPanel.hidden = !kind;
        document.querySelectorAll("[data-signal-history]").forEach((button) => {
          button.setAttribute("aria-expanded", String(button.dataset.signalHistory === kind));
        });
        if (!kind) return;
        const title = $("#market-history-title");
        title.textContent = marketHistoryModes[kind].title;
        title.focus({ preventScroll: true });
        marketHistoryPanel.scrollIntoView({ block: "nearest" });
        loadMarketHistory();
      }

      async function loadMarketHistory() {
        if (!marketHistoryKind) return;
        if (marketHistoryData) {
          renderMarketHistory();
          return;
        }
        marketHistoryBody.hidden = true;
        marketHistoryStatus.textContent = "正在读取历史走势…";
        if (!marketHistoryRequest) {
          marketHistoryRequest = apiRequest("/api/market/signals/history")
            .finally(() => { marketHistoryRequest = undefined; });
        }
        try {
          marketHistoryData = await marketHistoryRequest;
          if (marketHistoryKind) renderMarketHistory();
        } catch {
          if (marketHistoryKind) marketHistoryStatus.textContent = "历史走势暂不可读。点击「更新数据」重试。";
        }
      }

      function marketHistoryPlot(points, metric, x, left, right, top, bottom) {
        const values = points.map((point) => point[metric.key]).filter(Number.isFinite);
        if (Number.isFinite(metric.reference)) values.push(metric.reference);
        const min = metric.min ?? Math.min(...values);
        const max = metric.max ?? Math.max(...values);
        const span = max - min;
        const pad = metric.min === undefined ? (span * .1 || 1) : 0;
        const y = (value) => bottom - (value - min + pad) / (span + 2 * pad || 1) * (bottom - top);
        const ticks = metric.name === "满足条件数" ? [0, 1, 2, 3] : [...new Set([min, max, metric.reference])].filter(Number.isFinite);
        const axisLabel = (value) => metric.name === "观察状态"
          ? (value ? "观察" : "未触发") : value.toLocaleString("zh-CN", { maximumFractionDigits: 1 });
        const grid = ticks.filter((value) => !Number.isFinite(metric.reference) || value === metric.reference ||
          Math.abs(y(value) - y(metric.reference)) >= 13).map((value) => {
          const lineClass = value === metric.reference ? "market-history-reference" : "chart-gridline";
          return `<line x1="${left}" x2="${right}" y1="${y(value)}" y2="${y(value)}" class="${lineClass}"/><text x="${left - 6}" y="${y(value) + 4}" text-anchor="end" class="chart-label">${axisLabel(value)}</text>`;
        }).join("");
        const markup = `<text x="${left}" y="${top - 9}" class="chart-label market-history-series-name">${metric.name}</text>
          ${grid}<path class="market-history-line" data-series="${metric.key}" d="${accountSeriesPath(points, metric, x, y)}"/>
          <circle r="3.5" class="market-history-marker" data-series="${metric.key}"/>`;
        return { metric, markup, y };
      }

      function marketHistoryReading(kind, point) {
        switch (kind) {
          case "panic": {
            const delta = point.previous == null ? null : point.value - point.previous;
            return [`VIX ${point.value.toFixed(2)}`, delta === null ? "" : `较前收 ${delta > 0 ? "+" : ""}${delta.toFixed(2)} 点`, point.elevated ? "高波动" : "未达高波动"].filter(Boolean);
          }
          case "oversold":
            return [`SPY 收盘 $${point.close.toFixed(2)}`, `RSI ${point.rsi.toFixed(1)}`, point.oversold ? "处于超卖" : "未达超卖",
              `较 20 日高点 ${point.drawdown20Pct.toFixed(2)}%`];
          case "stability": {
            const { aboveAverage, rsiRising, vixEasing } = point.stability;
            return [`SPY 收盘 $${point.close.toFixed(2)}`, aboveAverage ? "站上 5 日线" : "未站上 5 日线",
              rsiRising ? "RSI 回升" : "RSI 未回升", typeof vixEasing !== "boolean" ? "VIX 待确认" : vixEasing ? "VIX 回落" : "VIX 未回落"];
          }
          default:
            return [`SPY 收盘 $${point.close.toFixed(2)}`, point.bottomWatch === true ? "进入观察" : point.bottomWatch === false ? "未触发" : "待确认",
              point.recentStress === true ? "近期有超卖或高波动" : point.recentStress === false ? "近期未见压力条件" : "近期压力数据不完整"];
        }
      }

      function renderMarketHistory() {
        const kind = marketHistoryKind;
        const mode = marketHistoryModes[kind];
        const source = kind === "panic" ? marketHistoryData.vix : marketHistoryData.spy;
        const last = source.at(-1);
        marketHistoryBody.hidden = !last;
        if (!last) {
          marketHistoryStatus.textContent = "暂无对应标的的历史收盘数据。";
          return;
        }
        const cutoff = navPeriodStart(last.asOf, marketHistoryRange);
        const points = source.filter(({asOf}) => asOf >= cutoff)
          .map((point) => ({ ...point, signal: mode.value(point), spy: point.close }));
        const showSPY = kind !== "panic";
        const stale = showSPY ? marketHistoryData.spyStale : marketHistoryData.vixStale;
        const missing = points.filter(({signal}) => !Number.isFinite(signal)).length;
        marketHistoryStatus.textContent = [
          `${points[0].asOf} 至 ${last.asOf} · 美东收盘`,
          `${points.length} 个交易日`,
          missing ? `${missing} 日缺少同期数据` : "",
          stale ? "历史数据截至上述日期" : ""
        ].filter(Boolean).join(" · ");

        const width = Math.max(220, marketHistoryChart.clientWidth || 600);
        const left = 43, right = width - 11;
        const top = 30, bottom = showSPY ? 219 : 160, height = bottom + 25;
        const x = (index) => left + (points.length > 1 ? index / (points.length - 1) : .5) * (right - left);
        const plots = [marketHistoryPlot(points, { ...mode, key: "signal" }, x, left, right, top, showSPY ? 124 : bottom)];
        if (showSPY) plots.push(marketHistoryPlot(points, { name: "SPY 收盘价（USD）", key: "spy" }, x, left, right, 156, bottom));
        const ticks = chartMonthTicks(points.map(({asOf}) => asOf));
        const monthLines = ticks.map(({index, priority}) => `<line x1="${x(index)}" x2="${x(index)}" y1="${top}" y2="${bottom}" class="chart-date-tick${priority >= 2 ? " is-key-month" : ""}"/>`).join("");
        marketHistoryChart.innerHTML = `<svg viewBox="0 0 ${width} ${height}" role="img" aria-label="${mode.title}">
          ${monthLines}${plots.map(({markup}) => markup).join("")}
          <line y1="${top}" y2="${bottom}" class="nav-selection-guide"/>
          ${chartDateLabels(ticks, x, width, height - 5)}</svg>`;

        const picker = $("#market-history-day");
        const reading = $("#market-history-reading");
        const guide = marketHistoryChart.querySelector(".nav-selection-guide");
        function selectDate(index) {
          const point = points[index];
          if (!point) return;
          marketHistoryDate = point.asOf;
          const details = [point.asOf, ...marketHistoryReading(kind, point)].join(" · ");
          reading.textContent = details;
          picker.value = String(index);
          picker.setAttribute("aria-valuetext", details);
          guide.setAttribute("x1", x(index));
          guide.setAttribute("x2", x(index));
          for (const {metric, y} of plots) {
            const value = point[metric.key];
            const marker = marketHistoryChart.querySelector(`.market-history-marker[data-series="${metric.key}"]`);
            marker.setAttribute("visibility", Number.isFinite(value) ? "visible" : "hidden");
            if (Number.isFinite(value)) {
              marker.setAttribute("cx", x(index));
              marker.setAttribute("cy", y(value));
            }
          }
        }
        picker.max = String(points.length - 1);
        picker.hidden = points.length === 1;
        picker.oninput = () => selectDate(Number(picker.value));
        const svg = marketHistoryChart.querySelector("svg");
        svg.addEventListener("click", (event) => {
          const rect = svg.getBoundingClientRect();
          const position = (event.clientX - rect.left) * width / rect.width;
          const index = Math.round((position - left) / (right - left) * (points.length - 1));
          selectDate(Math.max(0, Math.min(points.length - 1, index)));
        });
        const selectedIndex = points.findIndex(({asOf}) => asOf === marketHistoryDate);
        selectDate(selectedIndex === -1 ? points.length - 1 : selectedIndex);
      }

      document.querySelectorAll("[data-signal-history]").forEach((button) => {
        button.addEventListener("click", () => {
          const kind = button.dataset.signalHistory;
          showMarketHistory(kind === marketHistoryKind ? undefined : kind);
        });
      });
      $("#market-history-close").addEventListener("click", () => {
        const kind = marketHistoryKind;
        showMarketHistory();
        document.querySelector(`[data-signal-history="${kind}"]`)?.focus();
      });
      $("#market-history-ranges").addEventListener("click", (event) => {
        const button = event.target.closest("[data-market-range]");
        if (!button) return;
        marketHistoryRange = button.dataset.marketRange;
        $("#market-history-ranges").querySelectorAll("[data-market-range]").forEach((control) => {
          control.setAttribute("aria-pressed", String(control === button));
        });
        if (marketHistoryData) renderMarketHistory();
      });
      let marketHistoryWidth = 0;
      new ResizeObserver(([entry]) => {
        const width = Math.round(entry.contentRect.width);
        if (width && width !== marketHistoryWidth && marketHistoryKind && marketHistoryData) {
          marketHistoryWidth = width;
          renderMarketHistory();
        }
      }).observe(marketHistoryChart);

      async function loadMarketSnapshot() {
        const button = $("#market-refresh");
        if (button.disabled) return;
        button.disabled = true;
        const events = loadMarketEvents();
        const status = $("#market-status");
        status.textContent = "正在读取市场指标…";
        const keys = ["fearGreed", "vix", "effr"];
        let snapshot = {};
        try {
          snapshot = await apiRequest("/api/market/snapshot") || {};
          marketHistoryData = undefined;
          if (marketHistoryKind) loadMarketHistory();
          const complete = keys.every((key) => snapshot[key] && !snapshot[key].stale);
          status.textContent = complete ? "观测日期见各卡片，数据最多缓存 10 分钟。" : "部分指标暂未更新，可打开原始来源查看。";
        } catch {
          status.textContent = "暂时无法读取市场指标，可打开原始来源查看。";
        } finally {
          events.finally(() => { button.disabled = false; });
        }
        renderMarketSignals(snapshot.signals);
        const ratings = {
          "extreme fear": "极度恐惧", fear: "恐惧", neutral: "中性", greed: "贪婪", "extreme greed": "极度贪婪"
        };
        const percent = (value) => value.toFixed(2) + "%";
        for (const key of keys) {
          const reading = snapshot[key];
          const value = $("#market-" + key);
          const detail = $("#market-" + key + "-detail");
          const date = $("#market-" + key + "-date");
          if (!reading) {
            value.textContent = "—";
            detail.textContent = "数据暂不可用";
            date.textContent = "";
            continue;
          }
          value.textContent = key === "effr" ? percent(reading.value) : reading.value.toFixed(key === "fearGreed" ? 1 : 2);
          const delta = reading.previous == null ? null : reading.value - reading.previous;
          const comparison = delta === null ? "" : "较前收 " + (delta > 0 ? "+" : "") + delta.toFixed(2) + " 点";
          detail.textContent = key === "fearGreed"
            ? [ratings[reading.rating] || "情绪得分（0–100）", comparison].filter(Boolean).join(" · ")
            : key === "vix" ? comparison || "日收盘值"
            : reading.target?.length === 2 ? "目标区间 " + reading.target.map(percent).join("–") : "日利率";
          const asOf = reading.asOf.includes("T")
            ? new Intl.DateTimeFormat("zh-CN", {
                timeZone: "Asia/Shanghai", year: "numeric", month: "2-digit", day: "2-digit",
                hour: "2-digit", minute: "2-digit", hourCycle: "h23"
              }).format(new Date(reading.asOf)) + "（北京时间）"
            : reading.asOf + "（美东日期）";
          date.textContent = asOf + (reading.stale ? " · 上次成功读取" : "");
        }
      }

      $("#market-refresh").addEventListener("click", loadMarketSnapshot);

      const openLEAPS = setupLEAPS({ $, apiRequest, escapeHTML, money, chartMonthTicks, chartDateLabels });
      const openRisk = setupRiskWorkspace({ chartMonthTicks, chartDateLabels,
        $, apiRequest, escapeHTML, accountDrawdowns,
        openImport: () => navigateView("import", "risk"),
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

      const positions = createPositionPanel(apiRequest, escapeHTML, account =>
        navigateView("import", "trades", {kind: "positions", scope: {id: account, currency: "USD"}}));

      function showView(view, scroll = true) {
        currentView = view;
        positions.enter(view);
        if (view !== "spy") {
          clearAgentFocus();
          pendingSPYReview = undefined;
          spyReviewBatch = undefined;
          $("#spy-batch-status").hidden = true;
          returnToReview = undefined;
          $("#spy-back-review").hidden = true;
        }
        const calendar = view === "calendar";
        const review = view === "review";
        const importing = view === "import";
        const pmcc = view === "pmcc";
        const leaps = view === "leaps";
        const risk = view === "risk";
        $("#risk-view").hidden = !risk;
        if (risk) openRisk();
        else openRisk.close();
        $("#leaps-view").hidden = !leaps;
        if (leaps) openLEAPS();
        $("#pmcc-view").hidden = !pmcc;
        if (pmcc) {
          loadPMCC();
        }
        $("#ibkr-import-page").hidden = !importing;
        $("#new-trade").hidden = importing || pmcc || leaps || risk;
        $("#ibkr-batch-filter").hidden = view !== "trades" || !ibkrBatchClosings;
        $("#drawdown-back").hidden = Boolean(drawdownTradeRange?.keys);
        $("#drawdown-trade-filter").hidden = view !== "trades" || !drawdownTradeRange;
        if (importing) {
          const backLabel = { trades: "返回交易记录", pmcc: "返回 PMCC", risk: "返回风险工作台" };
          $("#ibkr-import-back").textContent = backLabel[history.state?.returnView] || "返回复盘总览";
          prepareImportPage();
          checkNAVBackfill();
          checkTradeBackfill();
        }
        if (!importing) {
          clearTimeout(backfillPoll);
          clearTimeout(tradeBackfillPoll);
          if (tradeBackfillWasRunning) checkTradeBackfill();
        }
        $("#journal-view").hidden = calendar || view === "spy" || view === "market" || review || importing || pmcc || leaps || risk;
        $("#review-view").hidden = !review;
        if (review) loadReviewPreferences();
        $("#market-view").hidden = view !== "market";
        if (view === "market") loadMarketSnapshot();
        $("#spy-view").hidden = view !== "spy";
        if (view === "spy") {
          renderSPYSymbols();
          agentChartReady = loadSPY();
        }
        $("#calendar-view").hidden = !calendar;
        document.querySelectorAll("[data-view]").forEach((item) => {
          const active = item.dataset.view === view;
          item.classList.toggle("active", active);
          if (active) item.setAttribute("aria-current", "true");
          else item.removeAttribute("aria-current");
        });
        const titles = { overview: "复盘总览", trades: "交易记录", calendar: "盈亏日历", spy: "买卖点", market: "市场温度", review: "复盘助手", import: "数据导入", pmcc: "PMCC 策略", leaps: "抄底信号", risk: "风险工作台" };
        $("#page-title").textContent = titles[view];
        if (view === "trades" || view === "overview") renderTrades();
        if (!scroll) return;
        if (view === "trades") $("#trades-section").scrollIntoView({ behavior: "smooth", block: "start" });
        else window.scrollTo({ top: 0, behavior: "instant" });
      }

      function navigateView(view, returnView) {
        const hash = ["import", "trades", "pmcc", "leaps", "risk"].includes(view) ? "#" + view : "";
        if (location.hash !== hash || history.state?.view !== view) {
          history.pushState({ view, returnView }, "", location.pathname + location.search + hash);
        }
        showView(view);
        if (view === "import") $("#ibkr-import-back").focus({ preventScroll: true });
      }

      function viewFromLocation() {
        if (location.hash === "#import") return "import";
        if (location.hash === "#trades") return "trades";
        if (location.hash === "#pmcc") return "pmcc";
        if (location.hash === "#leaps") return "leaps";
        if (location.hash === "#risk") return "risk";
        return history.state?.view || "overview";
      }

      window.addEventListener("popstate", () => showView(viewFromLocation()));
      document.querySelectorAll("[data-view]").forEach((button) => {
        button.addEventListener("click", () => {
          if (button.dataset.view === "trades" || button.dataset.view === "overview") {
            clearIBKRBatch();
            clearDrawdownTrades();
          }
          navigateView(button.dataset.view);
        });
      });
      if (["#import", "#trades", "#pmcc", "#leaps", "#risk"].includes(location.hash)) showView(viewFromLocation());
      renderReviewRules();
      let agentSelection = "";
      $("#trade-rows").addEventListener("click", event => {
        const row = event.target.closest("[data-review-row]");
        if (!row) return;
        agentSelection = row.dataset.reviewRow;
        for (const item of $("#trade-rows").querySelectorAll("[data-review-row]")) item.classList.toggle("ag-selected", item === row);
        agent.refresh();
      });
      function agentContext() {
        const range = currentView === "trades" ? drawdownTradeRange : null;
        const account = currentView === "overview" ? JSON.parse($("#nav-account").value || "[]")[0] :
          currentView === "review" ? $("#review-account")?.value : range?.account;
        const selected = currentView==="spy" && agentFocus?.shown ? agentFocus.key :
          ["overview","trades"].includes(currentView) && $("#trade-rows .ag-selected") ? agentSelection : "";
        const page = {closed:currentView==="trades" && !$("#closed-panel").hidden,accountFiltered:Boolean(account),view:currentView, title:$("#page-title").textContent, selected:Boolean(selected)};
        if (["trades","overview"].includes(currentView)) Object.assign(page, {
          from:range?.from, to:range?.to, asset:range?.asset, side:$("#side-filter").value,
          result:$("#result-filter").value, search:$("#trade-search").value, batch:Boolean(ibkrBatchClosings || range?.ids)
        });
        if (currentView === "review") Object.assign(page, {from:$("#review-from").value,to:$("#review-to").value,asset:$("#review-asset")?.value});
        return {page,account:account || "",selected,today:localDateString()};
      }
      function agentLocate(key) {
        positions.locateClosed();
        let index = filteredTrades().findIndex(t => reviewTradeKey(t) === key);
        if (index < 0 || currentView !== "trades") {
          if (!trades.some(t => reviewTradeKey(t) === key)) throw Error("交易已不存在");
          clearIBKRBatch();
          clearDrawdownTrades();
          $("#trade-search").value = "";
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
      async function agentChart(reply) {
        const key = reply.Keys[0];
        const lots = trades.filter(t => reviewTradeKey(t) === key);
        const points = spyEvidenceDates(lots, key);
        if (!points.length) return "无法展示日 K，交易已变化或标的不支持。";
        if (Math.abs(lots.reduce((n,t)=>n+calcPnl(t),0)-reply.PnL)>=0.005 ||
            lots.some(t=>t.asset!==reply.Asset)) return "交易数据已更新，请刷新后重试。";
        const dates = points.map(p=>p.date).sort();
        const first = dates[0], last = dates.at(-1);
        const span = (Date.parse(last)-Date.parse(first))/86400000;
        if (span>366) return "开平仓跨度超过图表上限 366 天，无法同时显示。";
        const pad = Math.min(14,Math.floor((366-span)/2));
        const shift = (date,days)=>new Date(Date.parse(date)+days*86400000).toISOString().slice(0,10);
        const end = shift(last,pad);
        const focus = {key};
        agentFocus = focus;
        pendingSPYReview = spyReviewBatch = returnToReview = undefined;
        $("#spy-back-review").hidden = true;
        $("#spy-batch-status").hidden = true;
        spySymbol = points[0].symbol;
        spySymbols.add(spySymbol);
        setSPYCustomRange(shift(first,-pad),end>localDateString()?localDateString():end);
        $("#spy-scale").value = reply.Mode==="detail" ? "detail" : "fit";
        $("#spy-position").value = points[0].side;
        $("#ag-reset").hidden = false;
        navigateView("spy");
        await agentChartReady;
        if (currentView !== "spy" || focus !== agentFocus) return "页面已变化，未确认展示。";
        if ($("#spy-scale").value !== reply.Mode) return "图表模式已变化，请重新确认。";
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
        if (reply.Action === "chart") return agentChart(item ? {Keys:[item.Key],Asset:item.Asset,PnL:item.PnL,Mode:reply.Mode} : reply);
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
        $("#trade-search").value = "";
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
      checkIBKRRefresh();
    })();
