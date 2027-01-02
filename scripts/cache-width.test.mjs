import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {liveTimings,loadProfiles,rebuildTimings} from './cache-report.mjs';

const read=name=>readFileSync('docs/reports/cache-discovery/'+name+'.jsonl','utf8');
const profiles=loadProfiles(read('workloads'));
function comparison(trial){
  const p=profiles[trial-1];
  return ['baseline','candidate'].map(arm=>liveTimings(read('observed-'+trial+'-'+arm),arm,p.size,trial,p.workload));
}
const [old,current]=comparison(8);
const report=readFileSync('docs/reports/json-66.md','utf8');

test('the 66-field comparison holds program count, records and optimization constant',()=>{
  const [a,b]=[profiles[0],profiles[7]];
  for(const field of ['size','records','optimization']) assert.equal(a[field],b[field]);
  assert.deepEqual([a.extra,b.extra],[0,64]);
  const mean=trial=>comparison(trial).reduce((sum,run)=>{
    assert.ok(run.rows[0].verified);
    return sum+run.rows[0].CPUUS/2e6;
  },0);
  assert.equal((100*(mean(8)/mean(1)-1)).toFixed(2),'93.23');
  assert.match(report,/93\.23%/);
  for(const seconds of [mean(1),mean(8)])assert.ok(report.includes(seconds.toLocaleString('en-US',{maximumFractionDigits:2})));
});

test('every reported build duration has a verified command on the correct input',()=>{
  const times=report.split('\n').filter(s=>/^\| (Plain Zig|Gust before|Same version)/.test(s));
  assert.equal(times.length,4);
  times.forEach((line,i)=>{
    const recorded=line.split('|').slice(2,4).map(s=>s.trim());
    assert.deepEqual(recorded,[old,current].map(r=>{
      assert.ok(r.rows[i].verified);
      return (r.rows[i].WallUS/1e6).toFixed(3);
    }));
  });
});

test('a program running on both sides contributes one accepted result',()=>{
  assert.deepEqual(old.rows[3].seen,[8192,77,57,43,20]);
  assert.deepEqual(old.result.places,[8115,32,20,18,7]);
  assert.deepEqual(old.result.wins,[45,37,25,13]);
  assert.equal(old.result.remote,77);
  assert.equal(old.result.passes,false);
  assert.equal(old.rows[3].overlap,0);
  assert.equal(old.rows[3].seconds,463);
  const auto=current.rows[3],result=current.result;
  assert.deepEqual(auto.seen,[8192,86,60,43,27]);
  assert.deepEqual(result.places,[8122,26,19,15,10]);
  assert.deepEqual(result.wins,[60,41,28,17]);
  assert.deepEqual([result.remote,result.hits,result.misses,result.action,result.directory],[70,4,8194,368807,1808522]);
  assert.deepEqual([auto.overlap,auto.seconds,auto.clientBusy,auto.allActive,auto.late],[1,448,17,33,25]);
  assert.equal(result.passes,false);
  for(const run of [old,current]){
    for(let i=1;i<=4;i++)assert.equal(run.result.places[i]+run.result.wins[i-1],run.rows[3].seen[i]);
  }
  assert.equal(((result.action+result.directory)/(old.result.action+old.result.directory)).toFixed(2),'5.56');
});

test('same inputs recover previous worker and client programs separately on a wide rebuild',()=>{
  const repeats=[old,current].map(run=>rebuildTimings(read('replay-8-'+run.side),run,profiles[7].workload));
  for(const rows of repeats){
    assert.equal(rows.length,4);
    assert.ok(rows.every(r=>r.verified));
    assert.deepEqual(rows[3].seen,[0,0,0,0,0]);
    assert.equal(rows[3].reuse.allHits,8198);
    assert.equal(rows[3].reuse.activity,0);
  }
  const [a,b]=repeats.map(r=>r[2].reuse);
  assert.deepEqual([a.same,a.other,a.client,a.local,a.compiled,a.allHits,a.misses],[1,0,1,8112,78,2,8196]);
  assert.deepEqual([b.same,b.other,b.client,b.local,b.compiled,b.allHits,b.misses],[70,0,2,8053,67,76,8122]);
  assert.deepEqual([b.lookups,b.fetches,b.reused,b.found,b.hits],[8164,74,74,70,72]);
  assert.deepEqual([a.action,a.directory,b.action,b.directory],[394019,0,561810,1825353]);
  assert.equal(((b.action+b.directory)/a.action).toFixed(2),'6.06');
  const section=report.split('## Rebuilding the same 8192 programs')[1];
  for(const rows of repeats)for(const r of rows)
    assert.ok(section.includes((r.WallUS/1e6).toFixed(3)+' seconds'),r.Phase);
});
