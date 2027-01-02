import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {build} from './cache-report.mjs';
import {checkPlayback,openPage} from './cache-page.mjs';
import routing from './cache-routing.js';

const example={mode:'auto',...routing.ordinary};
const path=changes=>routing.zigPath({...example,...changes});
const labels=changes=>path(changes).steps.map(s=>s.label);
const choices={
  mode:['auto','local','remote','flag','off'],client:['miss','hit'],connection:['direct','open','cold'],
  capacity:['busy','free','late'],copy:['listed','empty','stale','unlisted'],worker:['ready','offline','reject']
};

test('commands use the CLI settings and trace fields of this checkout',()=>{
  const source=file=>readFileSync('internal/'+file,'utf8');
  const config=source('fleet/config.go'), app=source('app/app.go'), trace=source('app/trace.go');
  const modes=config.match(/switch c.Route = os.Getenv\("GUST_ROUTE"\); c.Route \{\s*case (.*):/)[1];
  assert.deepEqual([...modes.matchAll(/"(\w+)"/g)].map(m=>m[1]).sort(),choices.mode.slice(0,3));
  assert.match(source('fleet/route.go'),/defaultRoute\s+= "auto"/);
  assert.match(config,/os.Getenv\("GUST_WORKERS"\)/);
  assert.match(config,/names != "off"/);
  for(const flag of ['--local','--trace=json']) assert.ok(app.includes('case "'+flag+'":'));
  const prefixes=['GUST_ROUTE=auto gust','GUST_ROUTE=local gust','GUST_ROUTE=remote gust','gust --local','GUST_WORKERS=off gust'];
  for(const [i,mode] of choices.mode.entries()) assert.equal(path({mode}).command,prefixes[i]+' --trace=json zig build');
  for(const key of ['event','cached','discovered']) assert.ok(trace.includes('json:"'+key));
  for(const event of ['hit','remote','local']) assert.ok(trace.includes('case "'+event+'"'));
  // The reason in the Rust paragraph is the one the coordinator reports.
  assert.ok(source('app/cargo.go').includes('errors.New("local incremental state")'));
  assert.match(build(),/<code>local<\/code> with the reason <code>local incremental state<\/code>/);
  // A cancelled build starts nothing more on a worker, so the page shows no such step.
  const open=source('relay/client.go').match(/func \(c \*Client\) OpenWithHello[\s\S]*?\n}/)[0];
  assert.ok(open.indexOf('ctx.Err() != nil')>0&&open.indexOf('ctx.Err() != nil')<open.indexOf('sendJSON('));
});

test('trace and placement invariants hold for every combination of example conditions',()=>{
  function check(settings,keys){
    if(keys.length){
      const [k,...rest]=keys;
      for(const value of choices[k]) check({...settings,[k]:value},rest);
      return;
    }
    const {mode,client,connection,capacity,copy,worker}=settings;
    const {steps,trace}=path(settings);
    const places=steps.map(s=>s.who);
    const job=JSON.stringify(settings);
    assert.equal(places[0],'Client',job);
    assert.equal(places.at(-1),'Client',job);
    assert.equal(trace.event==='hit',client==='hit',job);
    if(client==='hit'||['local','flag','off'].includes(mode)){
      assert.ok(places.every(p=>p==='Client'),job);
    }
    if(client==='miss'&&mode==='remote') assert.ok(places.includes('Worker A'),job);
    if(client==='miss'&&mode==='auto'){
      assert.equal(places.includes('Directory'),connection!=='cold'||capacity!=='free',job);
      if(capacity==='free'||capacity==='late') assert.ok(trace.event==='local'||trace.discovered,job);
    }
    if(worker!=='ready') assert.notEqual(trace.event,'remote',job);
    if(trace.event==='remote'){
      assert.equal(trace.cached,copy==='listed'||copy==='unlisted',job);
      assert.equal(Boolean(trace.discovered),copy==='listed',job);
      assert.equal(steps.at(-1).label,'Check add.o',job);
    }
    if(trace.event==='local'){
      assert.deepEqual(steps.slice(-2).map(s=>s.label),['Compile add.zig','Use add.o'],job);
      assert.equal(trace.cached,false,job);
    }
  }
  check({},Object.keys(choices));
});

test('a directory read can avoid a compile, decline it, or fail before normal placement',()=>{
  assert.deepEqual(labels({capacity:'free'}),['No copy here','Points to worker A','Send add.o','Check add.o']);
  assert.deepEqual(labels({capacity:'free',connection:'cold'}),['No copy here','Compile add.zig','Use add.o']);
  assert.deepEqual(labels({mode:'remote',capacity:'free',connection:'cold'}),labels({}));
  assert.deepEqual(labels({copy:'stale'}),['No copy here','Points to worker A','Copy gone','Compile add.zig','Check add.o']);
  assert.deepEqual(labels({copy:'unlisted'}),['No copy here','No entry','Copy found','Check add.o']);
  assert.deepEqual(labels({worker:'offline'}),['No copy here','Points to worker A','No answer','Compile add.zig','Use add.o']);
  assert.deepEqual(labels({mode:'remote',worker:'reject'}),['No copy here','Points to worker A','Send add.o','File rejected','Compile add.zig','Use add.o']);
  assert.deepEqual(path({copy:'empty',capacity:'late'}).steps.slice(-3).map(s=>s.who),['Worker A','Client','Client']);
  assert.deepEqual(path({mode:'remote',copy:'empty',capacity:'late'}).trace,{event:'remote',cached:false});
});

test('files move only between the computers a step involves',()=>{
  const moves=changes=>{
    const {steps}=path(changes);
    return steps.map((_,i)=>{
      const m=routing.movement(steps,i);
      return m?[m.lane,m.way,m.text].join(' '):'';
    });
  };
  assert.deepEqual(moves({}),['','directory round add.o?','worker out add.o?','worker back add.o']);
  assert.deepEqual(moves({copy:'empty'}),['','directory round add.o?','worker out job','worker back add.o']);
  assert.deepEqual(moves({copy:'stale'}),['','directory round add.o?','worker out add.o?','worker out job','worker back add.o']);
  assert.deepEqual(moves({copy:'empty',capacity:'late'}),['','directory round add.o?','worker out job','','']);
  assert.deepEqual(moves({worker:'offline'}),['','directory round add.o?','worker out add.o?','','']);
  assert.deepEqual(moves({client:'hit'}),['','']);
});

test('each situation is one visible choice that updates the command, picture and steps',()=>{
  const html=build();
  const view=html.match(/<main id="routing-view"[\s\S]*?<\/main>/)[0];
  assert.match(html,/id="routing-link" href="\?tab=routing">Caching/);
  assert.doesNotMatch(view,/<select/);
  assert.doesNotMatch(view,/<details[^>]+ open/);
  const values=group=>[...view.matchAll(new RegExp('name="routing-'+group+'" id="[^"]+" value="(\\w+)"','g'))].map(m=>m[1]);
  assert.deepEqual(values('situation'),Object.keys(routing.situations));
  // Text that tells readers what to choose uses the names of the choices.
  const names=[...view.matchAll(/value="\w+"(?: checked)?><b>([^<]+)<\/b>/g)].map(m=>m[1]);
  const named=[...view.matchAll(/(?:Try|with|choose) <b>([^<]+)<\/b>/g)].map(m=>m[1]);
  assert.ok(named.length>=3);
  for(const name of named) assert.ok(names.includes(name),name);
  for(const key of Object.keys(routing.ordinary)) assert.deepEqual(values(key).sort(),choices[key].slice().sort());
  // The other two spellings behave like this setting, so they are named in the text.
  assert.deepEqual(values('mode'),['auto','remote','local']);
  assert.deepEqual(path({mode:'flag'}).steps,path({mode:'local'}).steps);
  assert.deepEqual(path({mode:'off'}).steps,path({mode:'local'}).steps);

  const page=openPage(html,'routing');
  const ui=key=>page.elements['routing-'+key];
  const shows=settings=>{
    const expected=path(settings);
    assert.equal(ui('command').textContent,expected.command);
    assert.deepEqual(JSON.parse(ui('trace').textContent),expected.trace);
    assert.equal(ui('outcome').textContent,expected.title);
    assert.equal(ui('list').children.length,expected.steps.length);
    for(const {label,why} of expected.steps){
      assert.ok(ui('list').innerHTML.includes(label));
      assert.ok(ui('list').innerHTML.includes(why));
    }
    const workers=expected.steps.some(s=>s.who==='Worker A');
    assert.equal(ui('at-worker').className.includes('unused'),!workers);
  };
  shows({});
  assert.equal(page.timers.size,0);
  checkPlayback(page,'routing');
  for(const mode of values('mode')){
    page.choose('routing-mode',mode);
    assert.equal(ui('alias').hidden,mode!=='local');
    for(const [name,change] of Object.entries(routing.situations)){
      page.choose('routing-situation',name);
      shows({mode,...change});
      assert.equal(page.timers.size,1,'a choice plays its result');
      assert.ok(ui('situation-'+name).checked);
      for(const [key,value] of Object.entries({...routing.ordinary,...change})) assert.ok(ui(key+'-'+value).checked);
    }
  }

  page.choose('routing-mode','auto');
  page.choose('routing-situation','nobody');
  page.choose('routing-capacity','free');
  page.choose('routing-connection','cold');
  shows({copy:'empty',capacity:'free',connection:'cold'});
  for(const name of Object.keys(routing.situations)) assert.equal(ui('situation-'+name).checked,false);
  assert.equal(ui('copy').disabled,true);
  page.choose('routing-mode','remote');
  assert.equal(ui('copy').disabled,false);
  assert.equal(ui('capacity').disabled,true);
  page.choose('routing-situation','own');
  assert.equal(ui('connection').disabled,true);

  page.choose('routing-situation','shared');
  ui('reset').onclick();
  assert.equal(ui('lane-worker').innerHTML,'');
  for(let i=0;i<3;i++) ui('step').onclick();
  assert.equal(ui('lane-worker').className,'lane out');
  assert.match(ui('at-worker').className,/ now/);
  assert.equal(ui('state-worker').textContent,'Send add.o');
  ui('step').onclick();
  assert.equal(ui('lane-worker').className,'lane back');

  const still=openPage(html,'routing',{reducedMotion:true});
  still.choose('routing-situation','nobody');
  assert.equal(still.timers.size,0);

  const phone=openPage(html,'routing',{narrow:true});
  let seen=0;
  phone.elements['routing-run'].scrollIntoView=()=>{seen++};
  phone.choose('routing-situation','nobody');
  assert.equal(seen,1);
});
