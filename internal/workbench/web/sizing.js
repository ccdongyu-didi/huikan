// Snapshot quantities are signed. The editor only accepts absolute counts.
function sizingKey(scope, data) {
  return JSON.stringify([scope.id, scope.currency, data.symbol, data.date, data.spot, data.nav, data.unknown,
    data.contracts.map(c => [c.id,c.expiry,c.strike,c.right,c.quantity,c.multiplier,c.mark,c.reason])]);
}

// The quick comparison uses the same whole-contract targets as a manual edit.
function halfPositionTargets(actual) {
  const targets = new Map();
  for (const c of actual.contracts) {
    if (!c.changes || !Number.isSafeInteger(c.quantity) || !c.quantity) return null;
    targets.set(c.id, Math.floor(Math.abs(c.quantity) / 2));
  }
  return targets.size ? targets : null;
}

function sizingBands(points) {
  const bands = [];
  for (let i = 0; i < points.length; i++) {
    const p = points[i], prev = points[i-1];
    if (p.invalid) continue;
    if (p.change === 0) {
      while (points[i+1]?.change === 0 && !points[i+1].invalid) i++;
      bands.push({low:p.spot, high:points[i].spot});
    } else if (prev && !prev.invalid && prev.change * p.change < 0) {
      const cross = prev.spot - prev.change*(p.spot-prev.spot)/(p.change-prev.change);
      bands.push({low:cross, high:cross});
    }
  }
  return bands;
}

function sizePositions(actual, targets) {
  const simulated = {...actual, base:0, contracts:[], points:actual.points.map(p => ({
    ...p, change:0, settled:0, groups:{"Long Call":0,"Short Call":0,"Long Put":0,"Short Put":0}
  }))};
  const stats = {delta:[0,0], theta:[0,0], down:[0,0], up:[0,0]};
  let cash = 0;
  for (const c of actual.contracts) {
    if (!c.changes) {
      simulated.contracts.push(c);
      continue;
    }
    const quantity = targets.has(c.id) ? Math.sign(c.quantity)*targets.get(c.id) : c.quantity;
    const scale = quantity*c.multiplier;
    const group = (c.quantity > 0 ? "Long " : "Short ") + (c.right === "C" ? "Call" : "Put");
    cash -= (quantity-c.quantity)*c.mark*c.multiplier;
    simulated.base += c.mark*scale;
    for (const [key,pair] of Object.entries(stats)) {
      const unit = c.unit?.[key];
      pair[0] += unit*c.quantity*c.multiplier;
      pair[1] += unit*scale;
    }
    const changes = quantity === c.quantity ? c.changes : c.prices.map(v => (v-c.mark)*quantity*c.multiplier);
    simulated.contracts.push({...c,quantity,changes});
    changes.forEach((change,i) => {
      const p = simulated.points[i];
      p.change += change;
      p.groups[group] += change;
      if (actual.columns?.[Math.floor(i/21)].date >= c.expiry) p.settled += c.prices[i]*scale;
    });
  }
  let peak = .01;
  const impact = {...actual, contracts:simulated.contracts.map((c,i) => !c.changes ? c : ({
    ...c,changes:c.changes.map((v,j) => v-actual.contracts[i].changes[j])
  })), points:simulated.points.map((p,i) => {
    const original = actual.points[i];
    p.total = simulated.base+p.change;
    const change = p.change-original.change;
    if (!p.invalid) peak = Math.max(peak,Math.abs(original.change),Math.abs(p.change),Math.abs(change));
    const groups = {};
    for (const key in p.groups) groups[key] = p.groups[key]-original.groups[key];
    return {spot:p.spot, invalid:p.invalid, change, groups};
  })};
  simulated.columns = actual.columns?.map((col,i) => ({
    ...col,balance:sizingBands(simulated.points.slice(i*21,i*21+21))
  }));
  return {actual, simulated, impact, stats, cash, peak};
}

if (typeof module !== "undefined") module.exports = {sizePositions,sizingBands,sizingKey,halfPositionTargets};
