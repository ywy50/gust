import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {build} from './cache-report.mjs';
import {checkPlayback,openPage} from './cache-page.mjs';

const html=build();
const view=html.match(/<main id="architecture-view"[\s\S]*?<\/main>/)[0];
const read=path=>readFileSync(path,'utf8');
const open=options=>{
  const page=openPage(html,'architecture',options);
  return {...page,el:id=>page.elements['calc-'+id]};
};

test('the build diagram agrees with the calculator sources and the two-worker check',()=>{
  const fixture=file=>read('examples/zig-objects/'+file);
  const graph=fixture('build.zig');
  assert.match(graph,/inline for .*"add", "mul"/);
  assert.match(graph,/b\.addObject\([\s\S]+app\.addObjectFile\(obj\.getEmittedBin\(\)\)/);
  assert.match(graph,/b\.addExecutable\(.+\.name = "calc"/);
  assert.match(fixture('main.zig'),/mul\(add\(1, 5\), 7\)/);
  assert.match(fixture('add.zig'),/return a \+ b;/);
  assert.match(fixture('mul.zig'),/return a \* b;/);
  assert.match(fixture('placement.jq'),/\.cached == false[\s\S]+unique \| length\) == 2[\s\S]+\.name == "calc" and \.event == "local"/);
  assert.match(view,/add\.zig[\s\S]+add\.o[\s\S]+mul\.zig[\s\S]+mul\.o[\s\S]+checks both files[\s\S]+main\.zig[\s\S]+calc<\/code> prints/);
  const {el,elements}=open();
  assert.equal(elements['page-title'].textContent,'How Gust works');
  const guide=read('docs/guides/zig.md');
  assert.ok(guide.includes(el('command').textContent));
  assert.match(guide,/a \+ b \+ 1.+printed .49./);
  assert.match(html,/href="\?tab=architecture">How Gust works/);
  // The logo and the plain address open this page.
  assert.match(html,/<a href="\?tab=architecture" aria-label="Gust, main page"><svg/);
  assert.match(html,/<title>How Gust works<\/title>/);
  for(const search of ['','?tab=unknown']) openPage(html,'architecture',{search});
  assert.match(html,/@media\(prefers-reduced-motion:no-preference\)/);
  assert.doesNotMatch(view,/<details[^>]+ open/);
});

test('builds that stay with Zig match the command line contract',()=>{
  const section=view.match(/<details id="calc-pass">[\s\S]*?<\/details>/)[0];
  const flags=[...section.matchAll(/<code>(-[\w-]+)<\/code>/g)].map(m=>m[1]);
  const contract=read('docs/contracts/cli.md').match(/### Zig builds without the cache[\s\S]*?\n\n[^|]/)[0];
  assert.ok(flags.length>0);
  for(const flag of flags) assert.ok(contract.includes(flag),flag);
});

test('both machines store an ordinary object, and only Rust state is kept apart',()=>{
  assert.match(view,/After a worker compiles an object, both machines can keep a copy/);
  assert.match(read('internal/worker/server.go'),/withCompileSlot[\s\S]+s\.Save\(key, result\)/);
  assert.match(read('internal/worker/rust_state.go'),/if !report\.Reused \{\s+if err := s\.Save\(key, result\)/);
});

test('every option is visible with an explanation, and choosing one updates the whole picture',()=>{
  assert.doesNotMatch(view,/<select/);
  assert.equal([...view.matchAll(/<input type="radio"[^>]+><b>[^<]+<\/b><span>/g)].length,5);
  const {el,choose}=open();
  const config=read('docs/contracts/configuration.md');
  const you='Your computer';
  for(const [route,add,mul] of [['remote','Worker A','Worker B'],['auto',you,'Worker A'],['local',you,you]]){
    choose('calc-route',route);
    for(const code of ['original','edit']){
      choose('calc-code',code);
      const edited=code==='edit';
      assert.equal(el('add-place').textContent,add);
      assert.equal(el('mul-place').textContent,edited?you:mul);
      assert.equal(el('mul-site').dataset.kind,edited?'cache':route==='local'?'client':'worker');
      assert.equal(el('mul-action').textContent,edited?'already has this file':'compiles multiplication');
      assert.equal(el('add-file').textContent,route==='remote'?'sent back to you':'made on your computer');
      assert.equal(el('mul-file').textContent,edited?'kept from the last build':route==='local'?'made on your computer':'sent back to you');
      assert.equal(el('result').textContent,edited?'49':'42');
      const flags=el('command').textContent.split(' gust ')[0].split(' ');
      assert.equal(flags[0],'GUST_ROUTE='+route);
      assert.equal(flags.includes('GUST_LOCAL_JOBS=1'),route==='auto');
      assert.equal(flags.includes('GUST_WORKER_SLOTS=1'),route==='remote');
      for(const flag of flags)assert.ok(config.includes('| `'+flag.split('=')[0]+'` |'));
      const steps=el('list').innerHTML.split('<li>').slice(1);
      assert.equal(steps.length,5);
      assert.equal(steps[2].includes('returns'),route==='remote'||route==='auto'&&!edited);
      assert.ok(steps[4].includes('= '+el('result').textContent));
      el('reset').onclick();
      for(let i=1;i<=5;i++){
        el('step').onclick();
        assert.equal(el('flow').dataset.step,i);
      }
    }
  }
});

test('playback starts on demand, and a new choice plays its own result',()=>{
  const page=open();
  const {el,choose,timers,tick}=page;
  assert.equal(timers.size,0);
  assert.equal(el('flow').dataset.step,0);
  checkPlayback(page,'calc');
  el('play').onclick();
  for(const [group,value] of [['calc-route','auto'],['calc-code','edit']]){
    tick();
    choose(group,value);
    assert.equal(timers.size,1);
    assert.equal(el('flow').dataset.step,1);
  }
  const still=open({reducedMotion:true});
  still.choose('calc-route','local');
  assert.equal(still.timers.size,0);
  assert.equal(still.el('flow').dataset.step,0);
});
