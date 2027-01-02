import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {runInNewContext} from 'node:vm';
import {build,liveTimings,rebuildTimings} from './cache-report.mjs';
import {publishRebuild} from './cache-collect.mjs';

const read=kind=>readFileSync('docs/reports/cache-discovery/'+kind+'-7-candidate.jsonl','utf8');
const workload='json-256-fast';
const original=liveTimings(read('observed'),'candidate',309,7,workload);
const journal=read('replay').trim().split('\n').map(line=>JSON.parse(line));
const complete=[journal[5],journal[8]];
const publish=events=>publishRebuild(events,undefined,original,workload);
const parse=rows=>rebuildTimings(publish(rows),original,workload);

test('a replay retains verified controls, per-worker origins and a compiler-free local restore',()=>{
  const rows=parse(journal);
  assert.deepEqual(rows.map(r=>r.WallUS),[225855357,216781131,173406422,338972]);
  assert.ok(rows.every(r=>r.verified));
  const {reuse:r}=rows[2];
  assert.deepEqual(r.workers.map(w=>[w.same,w.found,w.compiled]),[[14,14,5],[13,13,5],[9,9,2],[7,7,1]]);
  assert.deepEqual([r.local,r.compiled,r.hits,r.other,r.client,r.misses,r.overtakes],[253,13,43,0,0,272,4]);
  assert.equal(r.hits,original.result.remote);
  assert.deepEqual(rows[3].seen,[0,0,0,0,0]);
  assert.equal(rows[3].seconds,0);
  assert.equal(rows[3].reuse.allHits,315);
  assert.equal(rows[3].reuse.activity,0);
});

test('a private journal can only extend a verified prefix',()=>{
  let prior='';
  for(let n=1;n<=journal.length;n++){
    const rows=journal.slice(0,n);
    prior=publishRebuild(rows,n===10?complete:undefined,original,workload,prior);
    assert.equal(parse(rows).at(-1).verified,[2,4,7,10].includes(n));
  }
  assert.equal(prior,read('replay'));
  assert.throws(()=>publishRebuild(journal,complete,original,workload,'other'));
  assert.throws(()=>publishRebuild(journal,complete.toReversed(),original,workload));
  assert.throws(()=>rebuildTimings(prior,{},workload));
  assert.throws(()=>rebuildTimings(prior,original,'json'));
});

test('reject mismatched inputs, invalid observations and unverified local restorations',()=>{
  for(const change of [
    a=>a[5].Seed++,a=>a[5].automatic.Mode='remote',a=>a[5].Trial++,a=>a[5].WallUS++,
    a=>a[5].Placement=a[5].Placement.replace('A','a'),a=>a[5].Placement=a[5].Placement.replace('B','C'),
    a=>a[5].Placement=a[5].Placement.replace('L','H'),a=>a[5].LocalOvertakes=309,a=>a[5].Retries++,
    a=>a[5].path='private',a=>a[5].result_fetches--,a=>a[5].automatic.Hits[0]--,
    a=>a[7].Windows[0].Machines[0].Ticks++,a=>a[8].workers_requested++,a=>a[8].directory_requests++,
    a=>a[8].Placement='L'.repeat(309),a=>a[8].Phase='fresh',a=>a[9].Verified='fresh',a=>a.push(a[0])
  ]){
    const copy=structuredClone(journal);
    change(copy);
    assert.throws(()=>publish(copy),String(change));
  }
});

test('the rebuild view shows two distinct cache states and exports every supplier',async()=>{
  const html=build();
  const elements=Object.fromEntries([...html.matchAll(/id="([\w-]+)"/g)].map(m=>[m[1],{}]));
  const el=name=>elements['rebuild-'+name];
  let csv,file;
  runInNewContext(html.split('<script>')[1].split('</script>')[0],{
    document:{getElementById:id=>elements[id],querySelectorAll:()=>[],createElement:()=>({click(){file=this.download}})},
    location:{search:'?tab=rebuilds&trial=7&version=candidate',hash:''},URLSearchParams,Blob,
    URL:{createObjectURL(blob){csv=blob;return 'blob:test'},revokeObjectURL(){}},setTimeout:fn=>fn()
  },{timeout:6000});
  assert.equal(elements['rebuilds-view'].hidden,false);
  assert.match(el('name').textContent,/309 programs · 267 lines each/);
  assert.match(el('task').textContent,/parses one JSON record.+258 fields/);
  assert.match(el('source').innerHTML,/19,775–20,270.+6,243,166/);
  // The answer and both sets of bars are visible without choosing a version.
  assert.match(el('answer').innerHTML,/43 of the 43.+43 of 309 numbered programs.+173.41 s.+339 ms.+225.86 s/);
  assert.match(el('by-supplier').innerHTML,/Any worker.+43.+43.+0.+0.+Your computer.+266.+0.+253.+13/);
  assert.match(el('bars').innerHTML,/Without discovery.+204.35 s.+356 ms.+With discovery.+173.41 s.+339 ms/);
  assert.match(el('origin').textContent,/43 of 309.+43 of the 43.+43.37 seconds less/);
  assert.match(el('hits').innerHTML,/Empty local Gust cache.+43.+272.+13.65%.+Local Gust cache retained.+315.+100%/);
  assert.match(el('machines').innerHTML,/Worker 1.+Worker 4/);
  assert.equal(el('pair').hidden,false);
  assert.match(el('compare').innerHTML,/2 of 38.+43 of 43.+551,436 bytes.+603,816 bytes/);
  el('download').onclick();
  assert.equal(file,'gust-rebuild-7-candidate.csv');
  const rows=(await csv.text()).trim().split('\r\n').slice(1);
  assert.equal(rows.length,309);
  assert.equal(rows.filter(line=>line.endsWith('Directory hit')).length,43);
  for(const [i,line] of rows.entries()){
    const [,seed,name,first,again,how]=line.split(',');
    assert.equal(seed,String(original.result.seed));
    assert.equal(name,'part'+i);
    if(how==='Directory hit') assert.equal(first,again);
  }
  el('version').onchange({target:{value:'baseline'}});
  assert.match(el('answer').innerHTML,/Without discovery.+2 of the 38/);
  assert.doesNotMatch(el('answer').innerHTML,/43 of the 43/);
  assert.match(el('permalink').href,/version=baseline/);
  assert.match(el('origin').textContent,/2 of 309.+2 of the 38/);
  assert.match(el('by-supplier').innerHTML,/Any worker.+38.+2/);
  assert.match(el('hits').innerHTML,/Empty local Gust cache.+2.+313.+0.63%/);
});

test('switching to the 8192-program study cannot show another version while verification is pending',()=>{
  const html=build();
  const data=JSON.parse(html.match(/const data=(.*);/)[1]);
  const trial=data.loads.find(l=>l.profile.trial===8);
  const candidate=trial.runs.find(r=>r.side==='candidate');
  candidate.replay.length=1;
  const elements=Object.fromEntries([...html.matchAll(/id="([\w-]+)"/g)].map(m=>[m[1],{}]));
  const el=name=>elements['rebuild-'+name];
  runInNewContext(html.split('<script>')[1].split('</script>')[0].replace(
    /const data=.*;/,()=>'const data='+JSON.stringify(data)+';'),{
    document:{getElementById:id=>elements[id],querySelectorAll:()=>[]},
    location:{search:'?tab=rebuilds&trial=7',hash:''},URLSearchParams
  },{timeout:6000});
  assert.equal(el('project').hidden,false);
  assert.match(el('answer').innerHTML,/43 of the 43/);
  el('project').onchange({target:{value:'8'}});
  assert.match(el('answer').innerHTML,/With discovery.+Waiting for this rebuild/);
  assert.equal(el('details').hidden,true);
  assert.equal(el('pair').hidden,true);
  assert.match(el('name').textContent,/8,192 programs · 75 lines each/);
  assert.match(el('permalink').href,/trial=8&version=candidate/);
  el('version').onchange({target:{value:'baseline'}});
  assert.equal(el('details').hidden,false);
  assert.match(el('answer').innerHTML,/Without discovery.+1 of the 77.+2 of 8,192 numbered programs.+446.6 seconds/);
  assert.match(el('by-supplier').innerHTML,/Any worker.+77.+1.+Your computer.+8,115.+1/);
  assert.match(el('hits').innerHTML,/Empty local Gust cache.+2.+8,196.+Local Gust cache retained.+8,198/);
  assert.match(el('evidence').innerHTML,/replay-8-baseline/);
  el('project').onchange({target:{value:'7'}});
  assert.match(el('answer').innerHTML,/Without discovery.+2 of the 38/);
});
