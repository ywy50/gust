import {test} from 'node:test';
import assert from 'node:assert/strict';
import {build} from './cache-report.mjs';
import {readShare,groups,results,costs,every,apart} from './cache-share.mjs';

const builds=readShare();
const html=build();

test('job limit tables cover every published build and keep attempts apart',()=>{
  const grouped=groups(builds).flat();
  for(const b of builds){
    const compared=grouped.includes(b);
    assert.equal(compared,b.Verified&&!apart[b.Block]&&b.Route!=='reference',b.Block+' '+b.Route);
  }
  assert.equal((every(builds).match(/<tr>/g)||[]).length,builds.length+1);
  for(const text of [results(builds),costs(builds),every(builds)]) assert.ok(html.includes(text),'table missing from the page');
});

test('the four-worker rows show the recorded ranges',()=>{
  const four=groups(builds).filter(([b])=>b.Workers===4&&b.Programs===1024&&b.jobs===128).flat().filter(b=>b.Block<4);
  assert.deepEqual(four.map(b=>b.SharePct.toFixed(1)),['35.1','28.4','32.8']);
  assert.deepEqual(four.map(b=>(b.WallUS/1e6).toFixed(1)),['37.9','40.1','38.7']);
});

test('a failed build stays visible and never enters a range',()=>{
  const failed={...builds.find(b=>b.Route==='j64'),Verified:false,LoadAfter:null,WallUS:1};
  assert.ok(every([failed]).includes('No, incomplete'));
  assert.equal(groups([failed]).length,0);
});
