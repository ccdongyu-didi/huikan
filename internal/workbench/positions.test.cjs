const assert = require("node:assert/strict");
const {positionMatches,positionSummary} = require("./web/positions.js");
const rows = [{symbol:"A",quantity:-2,putCall:"P",dte:0,net:-240,pnl:260},
  {symbol:"B",dte:7,net:0,issue:"缺成本"}, {symbol:"C",dte:-1}, {symbol:"D"}];
assert.deepEqual(positionSummary(rows),{count:4,soon:2,net:{value:-240,count:2},pnl:{value:260,count:1}});
assert.equal(positionSummary(rows.slice(2)).net.value,null);
assert.equal(rows.filter(r=>positionMatches(r,{search:"a",side:"-1",right:"P",result:"win",days:"7"})).length,1);
assert.equal(rows.filter(r=>positionMatches(r,{search:"",check:true})).length,1);
for (const days of [7,30]) {
  for (const dte of [-1,0,3,4,7,8,30,31,undefined]) {
    assert.equal(Boolean(positionMatches({symbol:"A",dte},{search:"",days})),dte>=0&&dte<=days);
  }
}
