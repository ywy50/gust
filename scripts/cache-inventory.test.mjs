import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {copyRecovery,inventoryTimings,liveTimings} from './cache-report.mjs';
import {publishRebuild} from './cache-collect.mjs';

const read=kind=>readFileSync('docs/reports/cache-discovery/'+kind+'-7-candidate.jsonl','utf8');
const workload='json-256-fast';
const original=liveTimings(read('observed'),'candidate',309,7,workload);
const journal=read('replay').trim().split('\n').map(line=>JSON.parse(line));
const snapshot={Trial:7,Seed:original.result.seed,Arm:'candidate',InventoryUS:12000,
  Stores:Array.from('1234',id=>Array.from(original.result.origin,c=>c===id?'+':'-').join(''))};
// Tests use a constructed inventory to exercise the existing rebuild journal.
// The published experiment requires independent observations on all four VMs.
journal.splice(4,0,snapshot);
const publish=(events,prior='',done)=>publishRebuild(events,done,original,workload,prior,true);
const parse=text=>inventoryTimings(text,original,workload);

test('only a verified supplier gets credit, with one opportunity per numbered program',()=>{
  const stores=['+++++--','+-----!','-------','-------'];
  const r=copyRecovery(stores,'112LL3L','BaL3CdL');
  assert.deepEqual(r,{available:5,multiple:1,priorClient:2,served:2,local:1,remote:1,other:1,
    unseen:1,invalid:1,missing:21,copies:6});
  assert.equal(r.served+r.other+r.local+r.remote,r.available);
  assert.equal(r.copies+r.missing+r.invalid,4*7);
  assert.equal(copyRecovery(['!','-','-','-'],'1','a').available,0);
});

test('inventory follows the matching controls and needs verified output before reporting reuse',()=>{
  let prior='';
  for(let i=1;i<=11;i++){
    const done=i===11?[journal[6],journal[9]]:undefined;
    prior=publish(journal.slice(0,i),prior,done);
    const r=parse(prior);
    assert.equal(!!r.snapshot,i>=5);
    assert.equal(!!r.recovery,i>=8);
    if(r.recovery)assert.equal(r.recovery.served,43);
  }
  assert.equal(parse(prior).rows[3].reuse.allHits,315);
  assert.throws(()=>publish(journal,'different'));
  assert.throws(()=>publish(journal,'',[journal[9],journal[6]]));
  const failed=[...journal.slice(0,4),{Incomplete:'candidate'}];
  assert.equal(parse(publish(failed)).incomplete,true);
  assert.equal(parse(publish(failed)).recovery,undefined);
  assert.throws(()=>publish([...failed,...journal.slice(5)]));
});

test('a different store count, graph, side or private fields invalidate the whole inventory',()=>{
  for(const change of [
    x=>x.Stores.pop(), x=>x.Stores.push(x.Stores[0]), x=>x.Stores[1]+='+',
    x=>x.Stores[0]=x.Stores[0].replace('-','?'), x=>x.Stores[2]=null, x=>x.Trial++,
    x=>x.Seed++, x=>x.Arm='baseline', x=>x.worker='private', x=>x.InventoryUS=0,
    x=>x.InventoryUS=1.5, x=>x.Stores=null
  ]){
    const copy=structuredClone(journal);
    change(copy[4]);
    assert.throws(()=>publish(copy),/Invalid worker inventory/);
  }
  assert.throws(()=>publish(journal.toSpliced(4,1)));
  assert.throws(()=>publish(journal.toSpliced(4,0,snapshot)));
  assert.throws(()=>publish(journal.toSpliced(4,1,{Incomplete:'baseline'})));
  assert.throws(()=>inventoryTimings(publish(journal),{},workload));
});
