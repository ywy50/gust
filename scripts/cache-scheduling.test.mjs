import {test} from 'node:test';
import assert from 'node:assert/strict';
import {build} from './cache-report.mjs';
import {openPage} from './cache-page.mjs';
import scheduling from './cache-scheduling.js';

// TestPagesScheduling compares these builds with the real scheduler. The checks
// below cover what a reader sees.
const {builds,places,replay}=scheduling;
const html=build();
const view=html.match(/<main id="scheduling-view"[\s\S]*?<\/main>/)[0];
const modes=['auto','remote','local'];
const values=group=>[...view.matchAll(new RegExp('name="scheduling-'+group+'" id="[^"]+" value="(\\w+)"','g'))].map(m=>m[1]);

test('every place holds one file at a time and every file is finished once',()=>{
  for(const mode of modes) for(const [name,b] of Object.entries(builds)){
    const run=replay(b,mode), job=mode+' '+name;
    assert.equal(Object.keys(run.finished).length,b.files,job);
    for(let lane=0;lane<places+b.workers.length;lane++){
      const bars=run.bars.filter(x=>x.lane===lane).sort((a,b)=>a.start-b.start);
      bars.forEach((x,i)=>assert.ok(x.end>=x.start&&(!i||x.start>=bars[i-1].end-1e-9),job+' lane '+lane));
      if(lane>=places&&bars.length) assert.ok(bars[0].start>=b.workers[lane-places].connects,job);
    }
    assert.ok(run.events.every((e,i)=>e.log.length&&(!i||e.time>run.events[i-1].time)),job);
    assert.equal(run.events.at(-1).done,b.files,job);
    if(mode==='local') assert.ok(run.bars.every(x=>x.kind==='client'),job);
    if(mode!=='auto') assert.ok(run.bars.every(x=>x.kind!=='copy'),job);
  }
});

test('the examples show what their names promise',()=>{
  const by=(name,mode,who)=>Object.values(replay(builds[name],mode).finished).filter(f=>f.who===who).length;
  assert.equal(replay(builds.small,'auto').needed,false);
  assert.equal(by('small','auto','client'),4);
  for(const worker of 'AB') assert.ok(by('big','auto',worker)>0);
  for(const worker of 'ABCD') assert.ok(by('more','auto',worker)>0);
  assert.equal(by('offline','auto','B'),0);
  assert.equal(by('offline','remote','client'),1);
  assert.equal(by('big','remote','client'),0);
  const slow=replay(builds.slow,'auto');
  assert.ok(slow.bars.some(x=>x.kind==='copy'&&slow.finished[x.file].who==='client'),'your computer must overtake the slow worker');
  // Every rule appears in the first example.
  const rules=new Set(replay(builds.big,'auto').events.flatMap(e=>e.log.map(l=>l.rule)));
  for(const rule of ['client','worker','second']) assert.ok(rules.has(rule),rule);
});

test('each choice redraws the whole build and plays it on the example clock',()=>{
  assert.match(html,/id="scheduling-link" href="\?tab=scheduling">Scheduling/);
  assert.deepEqual(values('build'),Object.keys(builds));
  assert.deepEqual(values('mode'),modes);
  const page=openPage(html,'scheduling');
  const ui=key=>page.elements['scheduling-'+key];
  assert.equal(page.timers.size,0);
  for(const mode of modes){
    page.choose('scheduling-mode',mode);
    for(const [name,b] of Object.entries(builds)){
      page.choose('scheduling-build',name);
      const run=replay(b,mode);
      assert.equal(page.timers.size,1,'a choice plays its result');
      assert.ok(ui('command').textContent.startsWith('GUST_ROUTE='+mode+' '));
      assert.equal([...ui('blocks').innerHTML.matchAll(/class="block (client|worker|copy)[ "]/g)].length,run.bars.length);
      assert.equal(ui('blocks').innerHTML.includes('cannot connect'),name==='offline'&&run.needed);
      const mine=Object.values(run.finished).filter(f=>f.who==='client').length;
      for(const n of [mine,b.files-mine]) if(n) assert.match(ui('outcome').textContent,new RegExp('\\b'+n+'\\b'));
      assert.equal(ui('rules').hidden,mode!=='auto');
      assert.equal(ui('simple').hidden,mode==='auto');
      for(const key of ['blocks','labels','waiting','later','now']) assert.doesNotMatch((ui(key).innerHTML||'')+(ui(key).textContent??''),/NaN|undefined/);
    }
  }
  page.choose('scheduling-mode','auto');
  page.choose('scheduling-build','big');
  const run=replay(builds.big,'auto');
  ui('reset').onclick();
  assert.equal(page.timers.size,0);
  assert.equal(ui('cover').className,'cover done');
  for(const [i,event] of run.events.entries()){
    ui('step').onclick();
    assert.equal(ui('now').textContent,event.log.map(l=>l.text).join(' '));
    const next=run.events[i+1]?.time??run.end;
    assert.ok(Math.abs(parseFloat(ui('cover').style.left)-100*next/run.end)<1e-9);
    for(const rule of ['client','worker','second']) assert.equal(ui('rule-'+rule).className==='now',event.log.some(l=>l.rule===rule));
  }
  assert.equal(ui('step').disabled,true);
  ui('play').onclick();
  let ticks=0;
  while(page.timers.size){
    for(const {delay} of page.timers.values()) assert.ok(delay>=450&&delay<=1500);
    page.tick();
    ticks++;
  }
  assert.equal(ticks,run.events.length-1);
  const still=openPage(html,'scheduling',{reducedMotion:true});
  still.choose('scheduling-build','slow');
  assert.equal(still.timers.size,0);
});

test('the page names the trace field for C code that only the client can compile',()=>{
  assert.match(view,/C code that needs the headers of your computer[\s\S]+<code>client_only<\/code>/);
});
