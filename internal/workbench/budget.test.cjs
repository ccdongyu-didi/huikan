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
for (const missing of [undefined, {change:null}, {change:NaN}]) {
  const gap = budgetResults({...report,stress:{...stress,points:[missing,...stress.points.slice(1)]}});
  assert.equal(gap.worst,null);
  assert.equal(gap.rows[0].left,null);
  assert.equal(gap.rows[1].left,-200000);
}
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
const msft = {...stress,symbol:"MSFT",spot:420};
assert.notEqual(sizingKey(scope,msft),sizingKey(scope,{...msft,symbol:"SPY"}));
assert.equal(heatBudget(configured,scope,msft).room,5000000);
assert.ok(heatBudget(configured,scope,{...msft,nav:1}).reason);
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

assert.match(column(-55000,-40000,null).note,/不可估值/);
assert.deepEqual(column(-50000,-40000).bands,[{low:510,high:510}]);
assert.match(column(-55000,-52000).note,/超限/);
assert.match(column(0,10000).note,/余量/);

async function checkBudgetDates() {
  const {setupRiskBudget} = require("./web/budget.js");
  const elements = new Map();
  const el = id => {
    if (!elements.has(id)) elements.set(id, {classList:{toggle(){}}});
    return elements.get(id);
  };
  const target = "2026-12-21";
  let result = {...configured, target, date:target, nav:175000, stress:undefined, fallback:stress};
  const panel = setupRiskBudget({el, apiRequest:async()=>result, escapeHTML:String, onChange(){}});
  await panel.load(scope);
  assert.match(el("budget-asof").textContent,/滞后.*2026-12-18.*2026-12-21/);
  assert.match(el("budget-result").textContent,/跌破.*5,000/);
  assert.match(el("budget-table").innerHTML,/2,000\.00/);
  assert.match(el("budget-meta").textContent,/历史情景.*30 天未通过/);
  assert.match(el("lead").innerHTML,/实际净值已低于底线/);
  assert.equal(el("budget-nav").textContent,"$175,000");
  assert.match(el("ruler").innerHTML,/历史基准/);
  assert.match(el("ruler").innerHTML,/\$230,000/);
  panel.compare({key:sizingKey(scope,stress), targets:new Map()});
  assert.equal(el("budget-compare").textContent,"");
  result = {...configured, target, stress:undefined, fallback:stress};
  await panel.load(scope);
  assert.match(el("budget-result").textContent,/历史情景.*30 天未通过/);
  result = {...configured, target, stress:undefined};
  await panel.load(scope);
  assert.match(el("budget-result").textContent,/数据不足/);
  result = configured;
  await panel.load(scope);
  assert.doesNotMatch(el("budget-asof").textContent,/滞后/);
  assert.doesNotMatch(el("budget-result").textContent,/历史情景/);
  assert.match(el("lead").innerHTML,/30 天情景低于底线/);
  assert.match(el("reading").innerHTML,/30 天.*52,000/);
  panel.compare({key:sizingKey(scope,stress),targets:new Map([["1",1]]),half:true});
  assert.equal((el("ruler").innerHTML.match(/class="halfmark"/g)||[]).length,3);
  assert.match(el("reading").innerHTML,/模拟净值.*204,000.*余量变化.*26,000/);
  panel.compare();
  assert.doesNotMatch(el("ruler").innerHTML,/halfmark/);
}
checkBudgetDates().catch(error => { console.error(error); process.exitCode = 1; });
