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

// Load the same sizing helpers as the embedded page.
const {sizingBands, sizingKey} = require("./web/sizing.js");
const {budgetColumn, heatBudget} = require("./web/budget.js");
global.sizingKey = sizingKey;
global.sizingBands = sizingBands;
const scope = {id:"A",currency:"USD"};
const configured = {...report,account:"A"};
assert.equal(heatBudget(configured,scope,stress).room,5000000);
assert.equal(heatBudget({...configured,floor:0},scope,stress).room,23000000);
for (const update of [{nav:0},{spot:200},{target:"2026-12-17"},{unknown:["missing"]},{covered:0}])
  assert.ok(heatBudget(configured,scope,{...stress,...update}).reason);
assert.ok(heatBudget(report,scope,stress).reason);
assert.ok(heatBudget(configured,{...scope,currency:"EUR"},stress).reason);
assert.ok(heatBudget({...configured,floor:null},scope,stress).reason);
const column = (...changes) => budgetColumn(changes.map((change,i)=>({spot:510+i*30,change,invalid:change==null})),5000000);
assert.deepEqual(column(-55000,-40000).bands,[{low:520,high:520}]);
assert.deepEqual(column(-55000,null,-40000).bands,[]);
assert.deepEqual(column(-50000,-50000,-40000).bands,[{low:510,high:540}]);
assert.equal(column(-55000,-40000,-55000).bands.length,2);
assert.equal(column(-55000,-40000,-55000).single,false);
assert.equal(column(-55000,-40000,null).single,false);
assert.equal(column(-50000,-40000).single,true);
assert.match(column(-55000,-52000).note,/超限/);
assert.match(column(0,10000).note,/余量/);
