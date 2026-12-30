const assert = require("node:assert/strict");
const {sizePositions,sizingBands,sizingKey,halfPositionTargets} = require("./web/sizing.js");
function leg(id,quantity,mark,right="C",multiplier=100) {
  return {id,quantity,mark,right,multiplier,expiry:"2027-01-08",unit:{delta:.4,theta:-.05,up:2,down:-1},
    prices:[mark,0,50],changes:[0,-mark*quantity*multiplier,(50-mark)*quantity*multiplier]};
}
function book(...contracts) {
  return {contracts,columns:[{date:"2027-01-31"}],points:[0,1,2].map(i=>({
    spot:700+i,change:contracts.reduce((v,c)=>v+c.changes[i],0),groups:{"Short Call":contracts[0].changes[i]}
  }))};
}
const short=leg("S",-2,3), long=leg("L",2,10);
{
  const sample = book(short, leg("odd",-5,2), leg("one",1,1), long);
  const targets = halfPositionTargets(sample);
  assert.deepEqual([...targets.values()], [1,2,0,1]);
  const projection = sizePositions(sample,targets);
  assert.deepEqual(projection.simulated.contracts.map(c=>c.quantity), [-1,-2,0,1]);
  assert.deepEqual(sample.contracts.map(c=>c.quantity), [-2,-5,1,2]);
  assert.equal(halfPositionTargets({contracts:[]}),null);
  assert.equal(halfPositionTargets(book(leg("fractional",1.5,1))),null);
  assert.equal(halfPositionTargets({contracts:[short,{id:"no-quote",quantity:3}]}),null);
}
const actual=book(short,long,leg("P",1,5,"P",10),leg("Q",-1,5,"P",10));
const baseline=JSON.stringify(actual);
const edited=sizePositions(actual,new Map([["S",1],["L",4]]));
assert.equal(edited.cash,-2300);
assert.equal(edited.simulated.base+edited.cash,1400);
assert.equal(edited.simulated.points[0].change,0);
assert.equal(edited.simulated.points[1].groups["Long Put"],-50);
assert.equal(edited.simulated.points[1].groups["Short Put"],50);
const reduced=sizePositions(book(short),new Map([["S",1]]));
assert.deepEqual(reduced.stats.delta,[-80,-40]);
assert.deepEqual(reduced.stats.theta,[10,5]);
assert.deepEqual(reduced.impact.points.map(p=>p.groups["Short Call"]),[0,-300,4700]);
assert.equal(reduced.simulated.points[2].settled,-5000);
const flat=sizePositions(actual,new Map(actual.contracts.map(c=>[c.id,0])));
assert.equal(flat.cash,1400);
assert(flat.simulated.points.every(p=>p.change===0));
assert.equal(JSON.stringify(actual),baseline);
assert.notEqual(sizingKey({id:"a"},actual),sizingKey({id:"b"},actual));
assert.notEqual(sizingKey({},actual),sizingKey({},edited.simulated));
const bands=values=>sizingBands(values.map((change,spot)=>({change,spot,invalid:change===null})));
assert.deepEqual(bands([1,-1,1]),[{low:.5,high:.5},{low:1.5,high:1.5}]);
assert.deepEqual(bands([1,0,0,-1]),[{low:1,high:2}]);
assert.deepEqual(bands([1,null,-1]),[]);
assert.deepEqual(bands([-1,3]),[{low:.25,high:.25}]);
