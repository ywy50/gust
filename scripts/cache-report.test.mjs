import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {runInNewContext} from 'node:vm';
import {build,trialRows,placement,scaleTable,directoryTable,liveTimings,loadProfiles} from './cache-report.mjs';
import {guides} from './cache-guides.mjs';
import study from './cache-study.js';
import {publishTiming} from './cache-collect.mjs';

const sample=readFileSync('docs/reports/cache-discovery/fleet-baseline.jsonl','utf8')
  .trim().split('\n').slice(0,4).map(r=>JSON.parse(r));
const lines=rows=>rows.map(r=>JSON.stringify(r)).join('\n');
const parse=rows=>trialRows(lines(rows),'baseline','fleet');
test('compare matching trials without equating count matches with program identity',()=>{
  const actual=readFileSync('docs/reports/cache-discovery/natural-candidate.jsonl','utf8')
    .trim().split('\n').map(line=>JSON.parse(line));
  assert.deepEqual(study.workerCounts(actual),{supplied:547,compiled:229,alreadyCached:318,local:16053,
    completed:729,hits:551,reads:547,accepted:547,ordinary:4,matches:100,trials:100});
  const rebuild=actual.filter(r=>r.Phase==='fresh');
  rebuild[0].result_hits--;
  rebuild[1].result_hits++;
  assert.equal(study.workerCounts(actual).matches,98);
  rebuild[0].Seed++;
  assert.throws(()=>study.workerCounts(actual),/Unmatched/);
});
test('a worker may return another worker’s result or one whose original race the client won',()=>{
  assert.deepEqual(study.supplierGroups('1123LLL','Ab1LdL2'),{
    worker:{total:4,reused:2,local:1,remote:1},
    client:{total:3,reused:1,local:1,remote:1}
  });
  assert.equal(study.supplierGroups('LL','aL').worker.total,0);
  assert.throws(()=>study.supplierGroups('1','H'));
  assert.throws(()=>study.supplierGroups('1','AB'));
  assert.throws(()=>study.supplierGroups('9','A'));
});
test('accept only complete sanitized observations in trial order',()=>{
  assert.deepEqual(parse(sample),sample);
  assert.throws(()=>parse(sample.slice(1)));
  assert.throws(()=>parse([...sample,...sample]));
  for (const change of [{path:'x'},{Trial:2},{Seed:-1},{Phase:'warm'},{Workers:5},
    {ClientHits:15},{CPUUS:'0'},{WireSent:-1},{Passes:1.5},{WallUS:0}]) {
    assert.throws(()=>parse([{...sample[0],...change},...sample.slice(1)]));
  }
  assert.throws(()=>trialRows(lines(sample),'candidate','fleet'));
  assert.throws(()=>trialRows(lines(sample),'baseline','remote'));
});
test('sign test drops ties and uses both tails',()=>{
  const miss={ClientHits:0,WorkerHits:0,Passes:0};
  const hit={...miss,WorkerHits:1};
  const a=Array(100).fill(miss);
  const b=Array(100).fill(hit);
  assert.equal(study.paired(a,a).p,null);
  assert.equal(study.paired(a,[...b.slice(0,6),...a.slice(6)]).p,0.03125);
  const compare=n=>study.paired([...a.slice(0,n),...b.slice(n)],[...b.slice(0,n),...a.slice(n)]);
  assert.ok(compare(60).p>.05 && compare(61).p<.05);
  assert.equal(compare(39).p,compare(61).p);
  assert.equal(study.quantile([3,2,8,1],.5),2.5);
  assert.equal(study.rate({...hit,Passes:4}),.1);
  assert.equal(study.rate({...hit,automatic:{Programs:192}}),1/198);
});
test('only complete measured placements and consistent scale rows reach the page',()=>{
  const cases=JSON.parse(readFileSync('docs/reports/cache-discovery/after.json','utf8'));
  assert.deepEqual(placement(cases).scarce.map(o=>o.worker),['A','B']);
  assert.deepEqual(placement(cases)['only-B'].map(o=>o.worker),['B','B']);
  cases.find(c=>c.phase==='scarce').objects[0].worker='other';
  assert.throws(()=>placement(cases));
  const report=readFileSync('docs/reports/routing.md','utf8');
  assert.equal(scaleTable(report).length,7);
  assert.throws(()=>scaleTable(report.replace('427.9, 417.6, 411.6','1, 2, 3')));
  const csv=readFileSync('docs/reports/result-directory.csv','utf8');
  assert.equal(directoryTable(csv).copies[1025][2].pages,65);
  assert.throws(()=>directoryTable(csv.replace('copies,16,1,','copies,16,2,')));
  assert.throws(()=>directoryTable(csv.replace(',1025,65,',',1025,64,')));
});
test('declared workloads preserve the old cohort and alternate execution order',()=>{
  const text=readFileSync('docs/reports/cache-discovery/workloads.jsonl','utf8');
  const profiles=loadProfiles(text);
  assert.equal(loadProfiles(lines([{trial:1,size:4,extra:256,optimization:'fast',records:4}]))[0].workload,'json-256-fast-x4');
  assert.deepEqual(profiles.slice(0,3).map(p=>[p.trial,p.size,p.workload,p.order[0]]),
    [[1,8192,'json','baseline'],[2,16,'json-64-fast','candidate'],[3,16,'json-256-fast','baseline']]);
  for(const change of [{optimization:'fast -j64'},{extra:-1},{size:0},{trial:2},{host:'local'},{records:0},{records:2}]){
    const p=JSON.parse(text.split('\n')[0]);
    assert.throws(()=>loadProfiles(lines([{...p,...change}])));
  }
});
test('retain the timing before verification and never compare missing or mismatched baselines',()=>{
  const events=readFileSync('docs/reports/cache-discovery/observed-1-baseline.jsonl','utf8')
    .trim().split('\n').slice(0,2).map(line=>JSON.parse(line));
  const parse=ev=>liveTimings(lines(ev),'baseline',8192,1);
  assert.equal(parse(events.slice(0,1)).rows[0].verified,false);
  const run=parse(events);
  const collected=publishTiming(events,null,'baseline',8192,1);
  assert.equal(collected,lines(events)+'\n');
  assert.throws(()=>publishTiming(events.slice(0,1),null,'baseline',8192,1,collected),/replace/);
  assert.throws(()=>publishTiming(events,{Controls:[]},'baseline',8192,1),/disagrees/);
  assert.ok(!run.result);
  assert.equal(run.rows[0].WallUS,284173201);
  assert.deepEqual(run.rows[0].seen,[8192,0,0,0,0]);
  assert.equal(run.rows[0].overlap,0);
  assert.ok(run.rows[0].verified);
  for(const change of [
    a=>a.shift(),a=>delete a[0].WallUS,a=>a[0].WallUS=0,a=>a[0].Phase='local',
    a=>a[0].CPUUS=-1,a=>a[0].Exit=1,a=>a[1].Verified='first',a=>a[0].Windows.pop()&&a[0].Windows.pop(),
    a=>a[0].Windows[0].Machines.pop(),a=>a[0].Windows[0].Machines[0].path='private',
    a=>a[0].Windows[0].Machines[1].Peak=1,a=>a[0].Windows[0].Machines[0].Seen=[1,1]
  ]){
    const copy=structuredClone(events);
    change(copy);
    assert.throws(()=>parse(copy));
  }
});
test('the first automatic build ran work on four workers but used one of their results',()=>{
  const events=readFileSync('docs/reports/cache-discovery/observed-1-baseline.jsonl','utf8').trim().split('\n').map(line=>JSON.parse(line));
  const parse=ev=>liveTimings(lines(ev),'baseline',8192,1);
  const run=parse(events);
  assert.deepEqual(run.rows.map(r=>r.WallUS),[284173201,278005174,277258596,260225151]);
  const auto=run.rows[3];
  assert.deepEqual(auto.seen,[8192,36,24,16,14]);
  assert.deepEqual(run.result.wins,[36,23,16,14]);
  assert.deepEqual(run.result.places,[8191,0,1,0,0]);
  assert.equal(auto.allActive,3);
  assert.equal(auto.allSlots,60);
  assert.equal(auto.clientBusy,0);
  assert.equal(auto.overlap,0);
  assert.equal(run.result.passes,false);
  assert.equal(parse(events.slice(0,-1)).result,undefined);
  for(const change of [a=>a.splice(2,2),a=>a[8].Overtaken[0]++,a=>a[8].WallUS++,a=>a[8].automatic.Mode='remote']){
    const copy=structuredClone(events);
    change(copy);
    assert.throws(()=>parse(copy));
  }
});
test('candidate controls and local wins survive a build with no new worker result',()=>{
  const run=liveTimings(readFileSync('docs/reports/cache-discovery/observed-1-candidate.jsonl','utf8'),'candidate',8192,1);
  assert.deepEqual(run.rows.map(r=>r.WallUS),[288511867,274186422,268723337,257108526]);
  assert.deepEqual(run.rows[3].seen,[8192,35,26,11,8]);
  assert.deepEqual(run.result.wins,[35,26,11,8]);
  assert.deepEqual(run.result.places,[8192,0,0,0,0]);
  assert.equal(run.result.hits,4);
  assert.equal(run.rows[3].allActive,7);
  assert.equal(run.rows[3].clientBusy,0);
  assert.equal(run.rows[3].overlap,0);
  assert.equal(run.result.passes,false);
});
test('each fewer-program comparison agrees with the underlying timing records',()=>{
  const root='docs/reports/cache-discovery/';
  const profiles=loadProfiles(readFileSync(root+'workloads.jsonl','utf8'));
  const report=readFileSync('docs/reports/large-programs.md','utf8');
  const checked=new Set();
  for(const line of report.split('\n').filter(s=>s.includes('](cache-discovery/observed-'))){
    const [,size,fields,version,...values]=line.split('|').map(s=>s.trim());
    const [,file,trial,arm]=version.match(/(observed-(\d+)-(baseline|candidate)\.jsonl)/);
    const profile=profiles[Number(trial)-1];
    assert.equal(Number(size),profile.size);
    assert.equal(Number(fields.replaceAll(',','')),(profile.extra+2)*profile.records);
    const run=liveTimings(readFileSync(root+file,'utf8'),arm,profile.size,profile.trial,profile.workload);
    assert.deepEqual(values.slice(0,4),run.rows.map(r=>(r.WallUS/1e6).toFixed(3)));
    assert.equal(Number(values[4]),run.result.remote);
    checked.add(file);
  }
  assert.ok(checked.size>=12);
});
test('count only workers busy in the same bounded interval as a saturated client',()=>{
  const raw=readFileSync('docs/reports/cache-discovery/observed-5-baseline.jsonl','utf8');
  const parse=events=>liveTimings(lines(events),'baseline',64,5,'json-256-fast').rows[3];
  const events=raw.trim().split('\n').map(s=>JSON.parse(s));
  const r=parse(events);
  assert.equal(r.clientBusy,13);
  assert.deepEqual(r.whileBusy,[2,0,1,10,0]);
  assert.deepEqual(r.busyByWorker,[11,10,11,0]);
  assert.equal(r.overlap,0);
  const w=events[6].Windows[10];
  w.Machines[4].Ticks=50;
  assert.equal(parse(events).overlap,1);
  w.EndUS=11000001;
  assert.equal(parse(events).overlap,0);
});
test('size the expensive graph from the two controls and report its actual CPU difference',()=>{
  const root='docs/reports/cache-discovery/';
  const profiles=loadProfiles(readFileSync(root+'workloads.jsonl','utf8'));
  const mean=trial=>['baseline','candidate'].reduce((sum,arm)=>{
    const profile=profiles[trial-1];
    const run=liveTimings(readFileSync(root+'observed-'+trial+'-'+arm+'.jsonl','utf8'),arm,profile.size,trial,profile.workload);
    assert.ok(run.rows[0].verified);
    return sum+run.rows[0].CPUUS/2e6;
  },0);
  const target=mean(1);
  assert.equal(Math.ceil(target/(mean(5)/64)),profiles[6].size);
  assert.equal((100*(1-mean(7)/target)).toFixed(2),'0.96');
});
test('chat apps find a title, a description and a picture before any styles',()=>{
  const html=build();
  const head=html.slice(html.indexOf('<head>'),html.indexOf('<style>'));
  assert.ok(html.indexOf('<head>')>0&&html.indexOf('</style>\n</head>\n<body>')>0);
  assert.ok(head.length<4000);
  const meta=name=>head.match(new RegExp('<meta (?:property|name)="'+name+'" content="([^"]+)">'))?.[1];
  for(const name of ['description','og:title','og:description','og:url','og:image:alt']) assert.ok(meta(name)?.length>10,name);
  assert.equal(meta('og:image'),meta('og:url')+'preview.png');
  const png=readFileSync('docs/assets/preview.png');
  assert.equal(png.toString('latin1',1,4),'PNG');
  assert.deepEqual([png.readUInt32BE(16),png.readUInt32BE(20)].map(String),[meta('og:image:width'),meta('og:image:height')]);
  assert.ok(png.length<300_000,'WhatsApp ignores large pictures');
});
test('no tab shows a wall of text before the reader opens a section',()=>{
  const words=view=>{
    // A hidden guide is not on screen. Every guide is measured on its own below.
    let text=view.replace(/<(noscript|footer)[\s\S]*?<\/\1>|<article[^>]* hidden>[\s\S]*?<\/article>/g,'');
    // Remove closed sections from the inside out, because they can be nested.
    for(let before;before!==text;){
      before=text;
      text=text.replace(/<details(?:(?!<details)[\s\S])*?<\/details>/g,'');
    }
    return text.replace(/<[^>]+>/g,' ').split(/\s+/).filter(Boolean).length;
  };
  const tabs=[...build().matchAll(/<main id="(\w+)-view"[^>]*>([\s\S]*?)<\/main>/g)];
  assert.ok(tabs.length>=6);
  for(const [,name,view] of tabs){
    assert.ok(words(view)<=400,name+' shows '+words(view)+' words. Add results to its table and move explanations into closed sections.');
  }
  for(const {name,html} of guides()) assert.ok(words(html)<=400,'the '+name+' guide shows '+words(html)+' words. Move some into a section.');
  assert.equal(words('<p>one two</p><details><p>x</p><details>y</details></details>'),2);
});
test('offline report runs on all phases and routes without an external script',async()=>{
  const html=build();
  assert.doesNotMatch(html,/<script[^>]+src|\/\*observations\*\/|<!--gust-->/);
  const elements=Object.fromEntries([...html.matchAll(/id="([\w-]+)"/g)].map(m=>[m[1],{}]));
  const options=id=>[...html.matchAll(new RegExp('name="'+id+'" id="[^"]+" value="(\\w+)"','g'))].map(m=>m[1]);
  const pick=(id,value)=>elements[id].onchange({target:{value}});
  // Readers must see every option without opening anything. Use the pills helper,
  // a table with one row per option, or labeled radio buttons.
  assert.doesNotMatch(html,/<select|<option/,'dropdowns hide the options');
  const scenarios=['scarce','only-B'].map(name=>({dataset:{case:name},setAttribute(){}}));
  assert.deepEqual(options('test'),['natural','fleet','remote','control']);
  assert.deepEqual(options('build'),['first','warm','fresh','edit']);
  assert.match(html,/<a class="repo" href="https:\/\/github.com\/ywy50\/gust" aria-label="Gust on GitHub"/);
  assert.match(html,/We never emptied the workers' caches/);
  assert.ok(html.indexOf('id="answer"')<html.indexOf('<h2>What changed in Gust'),'the answer comes first');
  assert.doesNotMatch(html.replace(/<main id="languages-view"[\s\S]*?<\/main>/,''),/fresh[- ]client/i);
  let name,download;
  const document={getElementById:id=>elements[id],querySelectorAll:q=>({'[data-case]':scenarios})[q]??[],
    createElement:()=>({click(){name=this.download}})};
  const url={createObjectURL(blob){download=blob;return 'blob:study'},revokeObjectURL(){}};
  const execute=(search,hash='')=>runInNewContext(html.split('<script>')[1].split('</script>')[0],
    {document,location:{search,hash},URLSearchParams,URL:url,Blob,setTimeout:fn=>fn()},{timeout:3000});
  const partial=JSON.parse(html.match(/const data=(.*);/)[1]);
  const trial=partial.loads.find(l=>l.profile.trial===3);
  trial.runs[1].rows.length=2;
  delete trial.runs[1].result;
  delete trial.runs[1].replay;
  const sandbox={document,location:{search:'?tab=sustained&trial=3',hash:''},URLSearchParams,URL:url,Blob,setTimeout:fn=>fn()};
  runInNewContext(html.split('<script>')[1].split('</script>')[0].replace(/const data=.*;/,()=> 'const data='+JSON.stringify(partial)+';'),sandbox,{timeout:5000});
  pick('load-route','3');
  assert.equal(elements['load-download'].disabled,true);
  assert.equal(elements['load-download'].onclick,null);
  assert.equal(elements['machine-lines'].innerHTML,'');
  assert.match(elements['load-busy'].textContent,/No measurements yet/);
  pick('load-version','baseline');
  assert.equal(elements['load-download'].disabled,false);
  for(const tab of ['cache','caveats','sustained','rebuilds']){
    execute('?tab='+tab);
    assert.equal(elements['build-key'].hidden,false);
    for(const [arm,sha] of Object.entries(JSON.parse(html.match(/const data=(.*);/)[1]).revisions)){
      assert.equal(elements['build-'+arm].href,'https://github.com/ywy50/gust/commit/'+sha);
      assert.equal(elements['build-'+arm].textContent,'Gust dev · '+sha.slice(0,12));
    }
  }
  execute('?tab=sustained&trial=3');
  assert.equal(elements['load-name'].textContent,'16 programs · 267 lines each');
  assert.match(elements['load-answer'].textContent,/all 16 programs on the client/);
  assert.match(elements['workload-note'].textContent,/parses one JSON record.+258 fields.+256 measurements/);
  assert.match(elements['load-source'].innerHTML,/19,739–19,979.+322,951/);
  assert.match(elements['load-times'].innerHTML,/13.79 s/);
  assert.equal(elements['workload-link'].href,'?tab=sustained&trial=3');
  execute('?tab=sustained&trial=6');
  assert.match(elements['workload-note'].textContent,/4 JSON records.+258 fields/);
  assert.match(elements['load-source'].innerHTML,/84,505–85,738.+1,369,471/);
  assert.match(elements['load-times'].innerHTML,/47.21 s/);
  assert.match(elements['load-costs'].innerHTML,/702.71/);
  execute('?tab=sustained&trial=5');
  assert.match(elements['busy-count'].innerHTML,/Without discovery.*13.*10/);
  assert.match(elements['busy-count'].innerHTML,/With discovery.*13.*9/);
  assert.match(elements['load-outcomes'].innerHTML,/4 of 64/);
  const completed=JSON.parse(html.match(/const data=(.*);/)[1]).loads.flatMap(l=>l.runs).filter(r=>r.result);
  const quicker=completed.filter(r=>r.rows[3].WallUS<r.rows[2].WallUS).length;
  const noWorker=completed.filter(r=>r.result.remote===0).length;
  assert.ok(elements['load-verdict'].innerHTML.includes(quicker+' of '+completed.length+' builds took less time'));
  assert.ok(elements['load-verdict'].innerHTML.includes('in '+noWorker+' of the '+completed.length));
  execute('?tab=sustained&trial=unknown');
  assert.equal(elements['load-name'].textContent,'8,192 programs · 9 lines each');
  assert.match(elements.subtitle.textContent,/parses JSON.+time compilation/);
  assert.doesNotMatch(elements['load-overview'].innerHTML,/\b(tiny|medium|large|small) programs/i);
  assert.equal(elements['sustained-link'].ariaCurrent,'page');
  assert.equal(elements['cache-view'].hidden,true);
  assert.equal(elements['sustained-view'].hidden,false);
  assert.match(elements['load-times'].innerHTML,/284.17 s/);
  assert.match(elements['load-overview'].innerHTML,/277.26 seconds.+260.23 seconds.+6.1% less/);
  const overview=elements['load-overview'].innerHTML;
  assert.match(overview,/Without discovery<\/th><th scope="col">With discovery/);
  assert.match(overview,/Workers off<\/th><td>466.31 seconds<\/td><td>466.97 seconds<\/td>/);
  assert.match(overview,/Automatic<\/th><td>463.11 seconds<\/td><td>448.67 seconds<\/td>/);
  assert.match(overview,/77 of 8,192 programs.+70 of 8,192 programs/);
  assert.equal((overview.match(/\d+\.\d{2} seconds/g)??[]).length,2*completed.length);
  assert.doesNotMatch(overview,/\d → \d|old version|new version/i);
  // Every measured project is visible at once. Choosing one opens it below.
  const projects=()=>[...elements['load-overview'].innerHTML.matchAll(/<button [^>]*value="(\d+)" aria-pressed="(\w+)">([^<]+)/g)].map(m=>m.slice(1));
  assert.deepEqual(projects().slice(0,7).map(p=>p[0]),['1','2','3','4','5','6','7']);
  assert.equal(new Set(projects().map(p=>p[2])).size,projects().length,'project names must differ');
  let opened=0;
  elements['load-project'].scrollIntoView=()=>{opened++};
  elements['load-overview'].onclick({target:{closest:()=>({value:'7'})}});
  assert.equal(opened,1);
  assert.equal(elements['load-name'].textContent,'309 programs · 267 lines each');
  assert.match(elements['load-source'].innerHTML,/19,775–20,270.+6,243,166/);
  assert.deepEqual(projects().filter(p=>p[1]==='true').map(p=>p[0]),['7']);
  elements['load-overview'].onclick({target:{closest:()=>({value:'1'})}});
  assert.match(elements['load-costs'].innerHTML,/4,961.59/);
  assert.match(elements['load-costs'].innerHTML,/16.08/);
  pick('load-version','baseline');
  pick('load-route','0');
  assert.match(elements['load-cpu'].innerHTML,/Worker 4/);
  assert.match(elements['load-cpu'].innerHTML,/8,192/);
  assert.match(elements['machine-lines'].innerHTML,/compiler activity/);
  elements['load-download'].onclick();
  assert.equal(name,'gust-cpu-baseline-plain.csv');
  assert.equal((await download.text()).trim().split('\r\n').length,285*5+1);
  assert.match(html,/at least 25% of the programs/);
  assert.match(html,/4 of 4 workers/);
  assert.match(html,/at least 85% of its CPU/);
  assert.match(html,/every second from the first run/);
  assert.match(html,/There is no maximum size/);
  assert.doesNotMatch(html,/Once the first two checks pass/);
  assert.match(html,/before checking simultaneous CPU use or starting the 100 new pairs/);
  assert.match(elements['screen-answer'].innerHTML,/No build met the requirements/);
  assert.match(elements['screen-answer'].innerHTML,/1 of 7,680/);
  assert.match(elements['screen-wide'].textContent,/44 of 1,024 .*14 of 1,024/);
  assert.match(elements['screen-machines'].innerHTML,/Worker 4/);
  assert.match(elements['screen-work'].innerHTML,/Local wins/);
  assert.match(elements['screen-traffic'].innerHTML,/870,187/);
  assert.doesNotMatch(html,/<details id="pilot-[^"]+" open/);
  elements['screen-download'].onclick();
  assert.equal(name,'gust-sustained.csv');
  const csv=(await download.text()).trim().split('\r\n');
  assert.match(csv[0],/Client,VM1,VM2,VM3,VM4,LocalOvertakes,AllHits,AllMisses/);
  assert.match(csv[1],/512,600000000,512,0,0,0,0,9,0,518,/);
  assert.match(csv.at(-1),/^j64,candidate,.*1024,600000941,1010,3,7,2,2,334,4,1026,/);
  assert.equal(csv.length,11);
  execute('?tab=caveats');
  assert.match(elements['screen-cost'].textContent,/398 recorded races/);
  assert.match(elements['screen-directory'].textContent,/1,536,547 bytes/);
  assert.match(elements['parser-cost'].textContent,/66-field JSON.+391,852 bytes.+2,177,329 bytes.+5.56×.+1,808,522 bytes/);
  assert.match(elements['rebuild-cost'].textContent,/309 programs.+551,436 bytes.+603,816 bytes.+8,192 programs.+394,019 bytes.+2,387,163 bytes.+6.06×/);
  assert.equal(elements['caveats-link'].ariaCurrent,'page');
  assert.equal(elements['sustained-view'].hidden,true);
  assert.equal(elements['caveats-view'].hidden,false);
  for(const text of ['8.54×','991,239 bytes','8,463,239 bytes','14 of 100 builds','1.41%','3.32%','75.58%',
    '39 of 100 builds','108,342 bytes','26.15%','95 of 100 pairs','Trial 58']){
    assert.ok(elements['study-costs'].innerHTML.includes(text),text);
  }
  execute('?tab=unknown&route=control');
  assert.equal(elements['sustained-view'].hidden,true);
  assert.equal(elements['cache-view'].hidden,false);
  assert.match(elements.tag.textContent,/simulated workers/);
  assert.match(elements.experiment.textContent,/same X570 computer/);
  execute('?route=remote');
  assert.match(elements.tag.textContent,/workers forced/);
  assert.match(elements.experiment.textContent,/four real virtual machines/);
  const remote=JSON.parse(html.match(/const data=(.*);/)[1]).remote;
  if(!remote.candidate||remote.candidate.length===400) assert.match(elements.resources.innerHTML,/52.17%/);
  if(remote.candidate.length===400) {
    assert.match(elements.finding.innerHTML,/compiled 574 fewer jobs/);
    assert.match(elements.finding.innerHTML,/26.15% longer/);
    assert.match(elements.finding.innerHTML,/95 of 100 pairs got slower/);
  }
  execute('?route=__proto__');
  assert.match(elements.experiment.textContent,/Automatic scheduling/);
  assert.match(elements.experiment.textContent,/No worker returned a result/);
  assert.match(elements.resources.innerHTML,/No worker results/);
  assert.match(elements.finding.innerHTML,/compiled the same number of jobs/);
  const {natural,pilots,revisions}=JSON.parse(html.match(/const data=(.*);/)[1]);
  for(const rows of [natural.baseline,natural.candidate]){
    assert.equal(rows.length,400);
    assert.equal(rows[0].automatic.Programs,160);
    assert.equal(rows[0].automatic.Workload,'json-direct');
  }
  execute('?tab=cache');
  assert.match(elements.tag.textContent,/Main test. 100 pairs of trials/);
  for(const text of ['551 saved results across 16,600 jobs with discovery (3.3%)','23 without it','729 results','compiled 178','15,871 jobs','2.5% less time','8.5 times as much data']){
    assert.ok(elements.answer.innerHTML.includes(text),text);
  }
  assert.match(elements['count-match'].textContent,/229 new results.+318 cached.+1.4%.+16,400 keys.+100 of 100 trials/);
  assert.match(elements['recovery-table'].innerHTML,/309 programs.+2 of 38 \(5.26%\).+43 of 43 \(100%\)/);
  for(const text of ['23 of 16,600','551 of 16,600','23 of 300','551 of 729','547 of 547','7.96 seconds','7.76 seconds','0.99 MB','8.46 MB']){
    assert.ok(elements.summary.innerHTML.includes(text),text);
  }
  // The tables show every build and every test without choosing anything.
  const cells=id=>[...elements[id].innerHTML.matchAll(/<tr[^>]*><th scope="row">.*?<\/tr>/g)]
    .map(([row])=>[...row.matchAll(/<td>(.*?)<\/td>/g)].map(m=>m[1]));
  assert.deepEqual(cells('situations'),[['under 0.1%','1.9%'],['100%','100%'],['0.1%','3.3%'],['98.8%','98.8%']]);
  assert.deepEqual(cells('tests'),[['0.1%','3.3%','7.96 seconds','7.76 seconds'],['0%','0%','3.24 seconds','3.15 seconds'],
    ['44.7%','85.7%','4.04 seconds','5.10 seconds'],['16.4%','47.5%','2.77 seconds','1.01 seconds']]);
  assert.match(elements['tests-meaning'].innerHTML,/1.9 times as much, and the build still took 26.1% longer/);
  assert.match(elements.variation.textContent,/in 100 of 100 pairs.*3.01 percentage points.*p = 1.578e-30/);
  assert.match(elements.finding.innerHTML,/compiled 528 fewer jobs/);
  assert.match(elements.finding.innerHTML,/991,239 to 8,463,239 bytes/);
  assert.match(elements.participation.textContent,/At least two workers did so in 59/);
  assert.match(elements.participation.textContent,/At least two workers did so in 53/);
  execute('?route=natural');
  assert.match(elements.tag.textContent,/Main test/);
  assert.equal(elements.proof.hidden,natural.baseline.length===0);
  assert.equal(elements.download.disabled,natural.baseline.length===0);
  for(const {size} of pilots) assert.match(elements.attempts.innerHTML,new RegExp('>'+size+' (JSON parsers|arithmetic programs)<'));
  assert.match(elements.attempts.innerHTML,/7950X, gateway/);
  if(pilots.some(p=>p.baseline[0].automatic.Workload==='json-direct')){
    assert.match(elements.attempts.innerHTML,/5950X, direct/);
  }
  if(natural.baseline.length){
    if(natural.baseline[0].automatic.Workload==='json-direct') assert.match(elements.experiment.textContent,/four real virtual machines directly/);
    assert.match(elements.attempts.innerHTML,/Qualified/);
    assert.match(elements.machines.innerHTML,/Worker 4/);
    assert.match(elements.participation.textContent,/workers compiled new code/);
  }
  execute('?route=fleet');
  assert.match(elements.cards.innerHTML,/jobs reused/);
  assert.match(elements.routesTable.innerHTML,/Fresh copy/);
  assert.match(elements.setup.textContent,/worker compiled a file in build 1/);
  pick('scope','all');
  assert.match(elements.routesTable.innerHTML,/All four builds together/);
  assert.match(elements.routesTable.innerHTML,/46.43%/);
  assert.doesNotMatch(elements.routesTable.innerHTML,/X570/);
  pick('scope','fresh');
  const matched=JSON.parse(html.match(/const data=(.*);/)[1]).fleet.candidate.length/4;
  const control=JSON.parse(html.match(/const data=(.*);/)[1]).control.candidate.length/4;
  assert.equal(elements.cards.innerHTML.split(' of '+matched+' builds').length-1,2);
  assert.match(elements.variation.textContent,new RegExp('of '+matched+' pairs'));
  assert.match(elements.paths.innerHTML,/mul.o/);
  assert.match(elements.traffic.textContent,/2,772 more/);
  scenarios[1].onclick();
  assert.match(elements.traffic.textContent,/3,951 fewer/);
  assert.match(elements.scales.innerHTML,/1,000,000,000/);
  assert.match(elements.copies.innerHTML,/1,673,247/);
  assert.match(html,/href="index.html" download="gust-worker-cache.html"/);
  // Links from the handbook point at sections that start closed.
  for(const id of ['explore','proof','pilots','routes','placement','scale','method']){
    const section={};
    elements[id].closest=()=>section;
    elements[id].scrollIntoView=()=>{section.seen=true};
    execute('','#'+id);
    assert.deepEqual(section,{open:true,seen:true},id);
  }
  for(const key of options('test')){
    pick('test',key);
    if(elements.download.disabled){
      assert.equal(key,'natural');
      assert.match(elements.finding.innerHTML,/Only the tryouts/);
      continue;
    }
    elements.download.onclick();
    assert.equal(name,'gust-'+key+'.csv');
    const [header,...csv]=(await download.text()).trim().split('\r\n');
    const fields=header.split(',').slice(3);
    const expected=['baseline','candidate'].flatMap(arm=>{
      const path='docs/reports/cache-discovery/'+key+'-'+arm+'.jsonl';
      return readFileSync(path,'utf8').trim().split('\n').map(line=>{
        const row=JSON.parse(line);
        if(key==='natural'){
          const e=row.automatic;
          delete row.automatic;
          Object.assign(row,{Programs:e.Programs,Workload:e.Workload||'small',Mode:e.Mode});
          for(const k of ['Compiles','Hits']) e[k].forEach((n,i)=>row['VM'+(i+1)+k]=n);
        }
        assert.deepEqual(fields.toSorted(),Object.keys(row).sort());
        return [key,arm,revisions[arm],...fields.map(k=>row[k])].join(',');
      });
    });
    assert.deepEqual(csv,expected);
    assert.equal(elements.restart.hidden,key!=='control'||control<58);
    if(!elements.restart.hidden) assert.match(elements.restart.innerHTML,/Without pair 58/);
    for(const [i,step] of options('build').entries()){
      pick('build',step);
      assert.equal(elements.heading.textContent[0],String(i+1));
      assert.match(elements.setup.textContent,[/shared files/,/same folder/,/second folder/,/embedded value/][i]);
      for(const e of Object.values(elements)) assert.doesNotMatch(e.innerHTML||'',/NaN|undefined|Infinity/);
    }
  }
});
