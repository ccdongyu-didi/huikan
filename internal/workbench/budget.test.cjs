const assert = require("node:assert/strict");
const {budgetResults} = require("./web/budget.js");
const date = "2026-12-18", nav = 230000;
const changes = [-30000, -52000, -46000];
const stress = {
  date, target:date, nav, spot:100, covered:1, unknown:[],
  columns:[0,30,90].map(days => ({days})), points:changes.map(change => ({change})),
  contracts:[{id:"1",quantity:-2,changes}]
};
const report = {date,target:date,nav,floor:18000000,stress};
const actual = budgetResults(report);
assert.equal(actual.room,5000000);
assert.equal(actual.worst,-200000);
assert.equal(actual.periods,"30 天");
assert.deepEqual(actual.rows.map(r=>r.left),[2000000,-200000,400000]);
assert.equal(budgetResults({...report,floor:17800000}).worst,0);
assert.equal(budgetResults({...report,floor:nav*100}).room,0);
assert.equal(budgetResults({...report,floor:nav*100+1}).room,-1);
const close = budgetResults(report,new Map([["1",0]]));
assert.equal(close.periods,"即时、30 天、90 天");
assert.equal(close.worst,actual.room);
assert.equal(budgetResults(report,new Map([["1",1]])).worst,2400000);
assert.deepEqual(budgetResults(report),actual);
for (const change of [{unknown:["2"]},{covered:0},{date:"2026-12-17"},{nav:1},{spot:0}]) {
  const result = budgetResults({...report,stress:{...stress,...change}});
  assert.equal(result.worst,null);
  assert.ok(result.rows.every(r=>r.left==null));
}
const invalid = budgetResults({...report,stress:{...stress,points:[{invalid:"missing"},...stress.points.slice(1)]}});
assert.equal(invalid.worst,null);
assert.equal(invalid.rows[1].left,-200000);
assert.equal(budgetResults({...report,date:"2026-12-17"}).room,null);
