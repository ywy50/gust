import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {runInNewContext} from 'node:vm';
import {build,copyRecovery,inventoryTimings,liveTimings} from './cache-report.mjs';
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

test('the reader can distinguish a pending check, no copies, and a matched hit in the download',async()=>{
  const html=build();
  const data=JSON.parse(html.match(/const data=(.*);/)[1]);
  for(const load of data.loads)for(const run of load.runs)delete run.inventory;
  const [baseline,candidate]=data.loads[6].runs;
  const elements=Object.fromEntries([...html.matchAll(/id="([\w-]+)"/g)].map(m=>[m[1],{}]));
  let csv,file;
  const render=tab=>runInNewContext(html.split('<script>')[1].split('</script>')[0].replace(
    /const data=.*;/,()=>'const data='+JSON.stringify(data)+';'),{
    document:{getElementById:id=>elements[id],querySelectorAll:()=>[],createElement:()=>({click(){file=this.download}})},
    location:{search:'?tab='+tab,hash:''},URLSearchParams,Blob,
    URL:{createObjectURL(blob){csv=blob;return 'blob:test'},revokeObjectURL(){}},setTimeout:fn=>fn()
  },{timeout:6000});
  candidate.inventory=parse(publish(journal.slice(0,7)));
  render('rebuilds');
  assert.match(elements['copies-table'].innerHTML,/Pending.+Pending/);
  assert.equal(elements['copies-download'].disabled,true);
  candidate.inventory=parse(publish(journal));
  baseline.inventory={incomplete:true};
  render('rebuilds');
  assert.match(elements['copies-table'].innerHTML,/Check failed.+43 of 43 \(100%\)/);
  assert.match(elements['copies-times'].innerHTML,/12 ms.+173.41 seconds.+338.97 ms/);
  elements['copies-download'].onclick();
  assert.equal(file,'gust-worker-copies.csv');
  const lines=(await csv.text()).trim().split('\r\n');
  assert.equal(lines.length,310);
  assert.equal(lines.filter(l=>l.endsWith(',Yes')).length,43);
  for(const line of lines.slice(1)){
    const [,,,name,...fields]=line.split(',');
    const h='abcd'.indexOf(journal[6].Placement[Number(name.slice(4))].toLowerCase());
    assert.equal(fields.at(-1)==='Yes',fields[h]==='Verified');
  }
  const none=structuredClone(journal);
  none[4].Stores=none[4].Stores.map(s=>s.replaceAll('+','-'));
  candidate.inventory=parse(publish(none));
  render('cache');
  assert.match(elements['available-table'].innerHTML,/No verified copies/);
  assert.doesNotMatch(elements['available-table'].innerHTML,/NaN|0%/);
});
