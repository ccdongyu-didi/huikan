function reviewGroupTitle(g, assets) {
  if (g.name) return g.name;
  const symbols = [...new Set(assets.filter(Boolean))].sort();
  const short = symbols.length ? symbols.slice(0, 2).join(" / ") + (symbols.length > 2 ? " 等" : "") : "已解散组";
  return short + " · " + g.date.slice(5).replace("-", "/");
}

// Only verify write targets here. The server supplies complete membership.
function createTradeUnits({ keyOf, request, live }) {
  const byID = new Map(), byMember = new Map(), writes = new Map();
  const stale = () => Error("分组或原交易已变化，请刷新后核对。");
  const sameMembers = (a,b) => a.length === b.length && a.every((ref,i) => ref === b[i]);
  function replace(groups) {
    const previous = new Map(byID);
    byID.clear();
    byMember.clear();
    for (const g of groups) {
      if (g.status !== "active" || (g.automatic ? g.members.length !== 1 || !(g.lotIds?.length >= 2) : g.members.length < 2)) throw stale();
      const old = previous.get(g.id);
      const current = old && sameMembers(old.members,g.members) && sameMembers(old.lotIds || [],g.lotIds || []) && old.reviewVersion===g.reviewVersion ? old : g;
      byID.set(g.id, current);
      for (const ref of g.members) byMember.set(ref, current);
    }
  }
  function acceptDay(day, trades) {
    // A different window can change the ledger while the editor is open.
    // Never graft a new decision onto rows from a different incarnation.
    const today = trades.filter(t => t.date === day.date);
    const targets = new Map(today.map(t => [t.id,t]));
    const lots = day.items.flatMap(t => t.lots);
    if (lots.length !== today.length || !lots.every(l => {
      const row = targets.get(l.id);
      return row && keyOf(row) === l.closingKey && row.tradeTarget === l.tradeTarget;
    })) return false;
    return [...byID.values()].filter(g=>g.date===day.date).length===day.groups.length &&
      day.groups.every(g=> {
        const old = byID.get(g.id);
        return old && old.reviewVersion===g.reviewVersion && sameMembers(old.members,g.members);
      });
  }
  // The list snapshot deliberately has no per-day evidence or write token.
  // Resolve those on demand and reject a change of target before PATCH.
  async function save(t, patch) {
    const g = t.group;
    if (!live() || byID.get(g.id) !== g) throw stale();
    const {reviewVersion} = g;
    const day = await request("/api/review-groups?date=" + encodeURIComponent(g.date));
    const target = day.groups.find(x => x.id === g.id);
    const targets = new Map(t.lots.map(l => [l.id, l.tradeTarget]));
    const items = day.items.filter(i => i.groupId === g.id);
    const lots = items.flatMap(i => i.lots);
    if (!live() || byID.get(g.id) !== g || !target || target.reviewVersion !== reviewVersion ||
        !sameMembers(g.members,target.members) || targets.size !== lots.length ||
        !lots.every(l => targets.has(l.id) && targets.get(l.id) === l.tradeTarget)) throw stale();
    const saved = await request("/api/review-groups", {method:"PATCH", body:JSON.stringify({
      id:g.id, date:g.date, reviewVersion, membershipVersion:day.membershipVersion, ...patch
    })});
    if (!live() || saved.id !== g.id || saved.date !== g.date) throw stale();
    if (byID.get(g.id) === g && g.reviewVersion === reviewVersion) Object.assign(g,saved);
    return saved;
  }
  function edit(t, patch) {
    const id = t.group.id;
    const next = (writes.get(id) || Promise.resolve()).then(() => save(t, patch));
    writes.set(id,next);
    const done = () => { if (writes.get(id) === next) writes.delete(id); };
    next.then(done,done);
    return next;
  }
  function wait(date) {
    return Promise.allSettled([...writes].filter(([id]) => byID.get(id)?.date === date).map(([,job]) => job));
  }
  return { replace, acceptDay, edit, byMember, byID, wait };
}
