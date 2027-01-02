const byId=id=>document.getElementById(id);
const fmt=n=>n.toLocaleString('en-US',{maximumFractionDigits:2});
const percent=n=>fmt(n*100)+'%';
const short=n=>n.toLocaleString('en-US',{maximumFractionDigits:1});
const labels={baseline:'Without discovery',candidate:'With discovery'};
// Name, what the build started with, and the longer explanation in the details.
const phases={
  first:['1. New code','Build code that nobody has compiled before','The project and local Gust cache start empty. Workers only have a few shared files from earlier rounds.','The client starts with an empty cache. Each trial uses programs that nobody has compiled before. Workers may still have shared files that stayed the same between trials.'],
  warm:['2. Same folder again','Build it again in the same folder','The client still has every file.','The client builds the same code again in the same folder. It can reuse everything it saved in build 1 without asking a worker. Workers still have their copies.'],
  fresh:['3. Fresh copy','Build it in a fresh copy of the project','The local Gust cache starts empty. Workers still have the files they compiled.','The client builds the same code in a second folder, with an empty cache. If a worker compiled a file in build 1, it can send that file back now. If only the client had it, Gust has to compile it again.'],
  edit:['4. Small edit','Change one value and build again','The client has everything except what the edit changed.','The client changes one embedded value in the second folder without changing its length. The client and the workers keep their files from build 3. Only jobs affected by the edit need a new result.']
};
const routes={
  natural:['Main test','160 Zig programs that parse JSON. Gust decides what to send to the four workers.','Automatic scheduling lets Gust decide where to compile and how many jobs to run at once.'],
  fleet:['8 programs, automatic','Eight programs that add numbers from shared inputs. Gust chooses where to compile.','Automatic scheduling kept all work on the client despite four available virtual machines. No worker returned a result.'],
  remote:['8 programs, workers forced','Eight programs that add numbers from shared inputs. Gust must send eligible work to the four workers.','Gust sent every suitable job to four real virtual machines. Jobs that need the client still ran there.'],
  control:['8 programs, simulated workers','Eight programs that add numbers from shared inputs. The workers are processes on the client.','The client and four worker processes all ran on the same X570 computer. No other machine took part.']
};
const requested=new URLSearchParams(location.search).get('route');
let route=Object.hasOwn(routes,requested)?requested:(requested===null&&data.naturalStatus!=='pilots'?'natural':'fleet');
byId('test-'+route).checked=true;
byId('test').onchange=({target})=>{route=target.value;render()};
let phase='fresh';
byId('build').onchange=({target})=>{phase=target.value;render()};
byId('scope').onchange=({target})=>compareRoutes(target.value);
const armNames=Object.keys(labels);
const commitURL=arm=>'https://github.com/ywy50/gust/commit/'+data.revisions[arm];
const revision=arm=>'Gust dev · '+data.revisions[arm].slice(0,12);
const link=arm=>'<a href="'+commitURL(arm)+'">'+labels[arm]+' · '+revision(arm)+'</a>';
byId('revisions').innerHTML=armNames.filter(arm=>data.revisions[arm]).map(link).join('');
byId('pilot-revisions').innerHTML=byId('revisions').innerHTML;
const pages={
  cache:['Does Gust reuse work from other machines?','Our main test builds 160 Zig programs. Each parses a JSON record with a seed and a program number. We timed rebuilding the same code to see how often four workers could send back a saved result.'],
  rebuilds:['What happens when you build the same code again?','Each Zig program parses JSON. We timed rebuilding the same programs with four workers available, first with an empty Gust cache on our computer and then with its saved results.'],
  architecture:['How Gust works','Your computer can share a build with other computers, called workers. It also keeps finished files, so it does not have to compile them twice.'],
  roadmap:['What comes next?','What you can use today, what we are working on and what comes after that.'],
  targets:['Which projects should Gust be able to build?','Huge projects that everybody knows are the real test.'],
  changelog:['What changed?','Everything new, changed and fixed in each version of Gust.'],
  languages:['How to use Gust','Put gust in front of your usual build command. Then see what to change so several computers can compile your project at the same time.'],
  caveats:['Costs and limits','What got worse, and what these tests cannot tell you.'],
  sustained:['Do workers speed up a Zig build?','One build creates many separate programs. Each parses JSON. We time compilation, then run the programs to check their answers.'],
  routing:['Does someone already have this file?','Gust looks for a finished copy before it compiles anything. This page follows one file, add.o.'],
  scheduling:['Who compiles each file?','If nobody has a finished copy, someone has to compile the file. This page follows a whole build and shows who gets which file.']
};
const query=new URLSearchParams(location.search), requestedPage=query.get('tab');
// Links from before the guides existed name a result without a tab.
const page=Object.hasOwn(pages,requestedPage)?requestedPage:query.has('route')||location.hash?'cache':'architecture';
for(const key of Object.keys(pages)){
  byId(key+'-view').hidden=key!==page;
  byId(key+'-link').ariaCurrent=key===page?'page':null;
}
document.title=pages[page][0]+' · Gust';
byId('page-title').textContent=pages[page][0];
byId('subtitle').textContent=pages[page][1];
byId('build-key').hidden=!['cache','sustained','rebuilds','caveats'].includes(page);
// Keep a short name such as -fincremental on one line, also on a phone.
for(const code of document.querySelectorAll('code'))
  if(code.textContent&&code.textContent.length<25) code.style.whiteSpace='nowrap';
for(const arm of armNames){
  const a=byId('build-'+arm);
  a.href=commitURL(arm);
  a.textContent=revision(arm);
}
if(page==='caveats') byId('study-costs').innerHTML=studyCosts();
function traffic(s){
  return s.total('WireSent')+s.total('WireReceived');
}
function pair(key,step='fresh'){
  return armNames.map(a=>data[key][a]?.filter(r=>r.Phase===step));
}
function complete(key){
  return pair(key).every(rows=>rows?.length===100);
}
// The headline always describes build 3 of the main test, whatever is selected below it.
function showAnswer(){
  if(!complete('natural')){
    byId('answer').innerHTML='<p class="answer"><b>Not finished yet.</b> The answer appears here after 100 pairs of builds.</p>';
    return;
  }
  const [a,b]=pair('natural').map(summary);
  const counts=armNames.map(arm=>workerCounts(data.natural[arm]));
  const [,now]=counts;
  const faster=1-b.median('WallUS')/a.median('WallUS');
  byId('answer').innerHTML='<p class="answer"><b>Yes. Workers returned '+fmt(now.hits)+' saved results across '+fmt(b.eligible)+
    ' jobs with discovery ('+short(100*b.hit)+'%), up from '+fmt(a.worker)+' without it.</b></p>'+
    '<p>Workers supplied '+fmt(now.completed)+' results. They reused '+fmt(now.hits)+' and compiled '+fmt(b.remote)+
    '. Your computer compiled the other '+fmt(b.local)+' jobs.</p>'+
    '<p>The typical rebuild took '+short(100*Math.abs(faster))+'% '+(faster>0?'less':'more')+' time, and the machines exchanged '+short(traffic(b)/traffic(a))+' times as much data.</p>';
  const reused=s=>fmt(s.client+s.worker)+' of '+fmt(s.eligible)+' ('+short(100*s.hit)+'%)';
  byId('summary').innerHTML=table('',['',labels.baseline,labels.candidate],[
    ['Saved results across all jobs',reused(a),reused(b)],
    ['Compiled on your computer',fmt(a.local),fmt(b.local)],
    ['Compiled on workers',fmt(a.remote),fmt(b.remote)],
    ['Worker results supplied from cache',...counts.map(s=>s.completed?fmt(s.hits)+' of '+fmt(s.completed)+' ('+short(100*s.hits/s.completed)+'%)':'None returned')],
    ['Copies received after a lookup',...counts.map(s=>s.reads?fmt(s.accepted)+' of '+fmt(s.reads)+' requested':'No lookup')],
    ['Median time per rebuild',...[a,b].map(s=>fmt(s.median('WallUS')/1e6)+' seconds')],
    ['Worker traffic across 100 rebuilds',...[a,b].map(s=>fmt(traffic(s)/1e6)+' MB')]
  ]);
  byId('count-match').textContent='On the first builds, your computer supplied '+fmt(now.local)+' results and workers supplied '+fmt(now.supplied)+'. Workers originally compiled '+fmt(now.compiled)+' new results and supplied '+fmt(now.alreadyCached)+
    ' cached results. They did '+short(100*now.compiled/(now.local+now.compiled))+'% of the new compilation. On the rebuilds Gust checked '+
    fmt(b.total('result_lookups'))+' keys and fetched '+fmt(now.accepted)+' of '+fmt(now.reads)+' requested copies. Workers found '+fmt(now.ordinary)+' more cached results when asked to compile. In '+fmt(now.matches)+' of '+fmt(now.trials)+
    ' trials, the first worker total matched the number of successful directory fetches. These logs cannot tell us which individual jobs matched.';
  const tracked=data.loads.flatMap(({profile,runs})=>{
    const cells=armNames.map(side=>{
      const run=runs.find(r=>r.side===side),fresh=run?.replay?.[2];
      if(!fresh?.verified)return null;
      const {worker}=supplierGroups(run.result.origin,fresh.reuse.outcomes);
      return worker.total?fmt(worker.reused)+' of '+fmt(worker.total)+' ('+percent(worker.reused/worker.total)+')':'None supplied';
    });
    return cells.some(Boolean)?[['<a href="?tab=rebuilds&trial='+profile.trial+'">'+parserTitle(profile)+'</a>',...cells.map(v=>v??'Pending')]]:[];
  });
  byId('recovery-table').innerHTML=table('Numbered programs recovered from any worker cache on the same inputs.',
    ['Separate rebuild tests',labels.baseline,labels.candidate],tracked);
}
// Both tables stay put, so readers can compare without choosing anything.
function showOverview(){
  const share=s=>!s?'—':s.hit>0&&s.hit<.001?'under 0.1%':short(100*s.hit)+'%';
  const time=s=>!s?'—':(s.median('WallUS')/1e6).toFixed(2)+' seconds';
  const stats=(key,step)=>pair(key,step).map(rows=>rows?.length?summary(rows):null);
  const row=([,title,start],values,important)=>'<tr'+(important?' class="key-row"':'')+'><th scope="row"><b>'+title+'</b><span>'+start+'</span></th>'+
    values.map(v=>'<td>'+v+'</td>').join('')+'</tr>';
  const head=names=>'<thead><tr>'+names.map(n=>'<th scope="col">'+n+'</th>').join('')+'</tr></thead>';
  byId('situations').innerHTML=head(['What we did',labels.baseline,labels.candidate])+'<tbody>'+
    Object.entries(phases).map(([step,text],i)=>row([,(i+1)+'. '+text[1],text[2]],stats('natural',step).map(share),step==='fresh')).join('')+'</tbody>';
  byId('tests').innerHTML=head(['Test','Reuse<span>without discovery</span>','Reuse<span>with discovery</span>','Time<span>without discovery</span>','Time<span>with discovery</span>'])+'<tbody>'+
    Object.entries(routes).map(([key,[name,text]])=>{
      const s=stats(key,'fresh');
      return row([,name,text],[...s.map(share),...s.map(time)]);
    }).join('')+'</tbody>';
  const [a,b]=stats('remote','fresh');
  if(!a||!b) return;
  const change=b.median('WallUS')/a.median('WallUS')-1;
  byId('tests-meaning').innerHTML='<b>Fetching a file from another machine also takes time.</b> When Gust had to use the workers, Gust with discovery reused '+
    short(b.hit/a.hit)+' times as much, and the build still took '+short(100*Math.abs(change))+'% '+(change>0?'longer':'less time')+'.';
}
function studyCosts(){
  if(!['natural','fleet','remote','control'].every(complete)){
    return '<section><p>Waiting for complete pairs of builds.</p></section>';
  }
  const [a,b]=pair('natural').map(summary);
  const width=Math.max(traffic(a),traffic(b));
  const bar=(title,s)=>'<span>'+title+'<b>'+fmt(traffic(s))+' bytes</b></span><i style="width:'+100*traffic(s)/width+'%"></i>';
  const slower=key=>{
    const [before,after]=pair(key);
    return after.filter((r,i)=>r.WallUS>before[i].WallUS).length;
  };
  const item=(title,detail,url,source)=>'<article class="item"><h3>'+title+'</h3><div><p>'+detail+'</p><a href="'+url+'">'+source+'</a></div></article>';
  const first=pair('natural','first')[1], initial=summary(first);
  const [small,forced,control]=['fleet','remote','control'].map(key=>pair(key).map(summary));
  const [x,y]=forced;
  const seconds=n=>fmt(n/1e6)+' seconds';
  return '<section><p class="answer"><b>With discovery, Gust exchanged '+fmt(traffic(b)/traffic(a))+'× as much data with the workers.</b> This comparison covers the 160-program rebuilds.</p>'+
    '<div class="meter">'+bar(labels.baseline,a)+bar(labels.candidate,b)+'</div>'+
    '<p>Workers returned '+fmt(b.worker+b.remote)+' results, up from '+fmt(a.worker+a.remote)+'. Before compression, those results grew from '+fmt(a.total('Received')/1e6)+' MB to '+fmt(b.total('Received')/1e6)+' MB. The source code sent to workers shrank from '+fmt(a.total('Sent'))+' bytes to '+fmt(b.total('Sent'))+' bytes.</p>'+
    '<p class="note">Totals for 100 fresh copies with each version in the <a href="?route=natural#explore">main test</a>. They cover jobs the build accepted, without connection setup or discarded work. Lookups happened on the client and sent nothing. The counters cannot show whether the whole increase has one cause.</p></section>'+
    '<section><h2>What the reuse rate does not tell you</h2>'+
    item('Workers compiled '+percent(initial.remote/(initial.remote+initial.local))+' of jobs that needed compilation',
      'On the first builds, workers compiled '+fmt(initial.remote)+' jobs and your computer compiled '+fmt(initial.local)+'. Workers also returned '+fmt(initial.worker)+' cached results. All four workers took part in '+first.filter(r=>compilingVMs(r)===4).length+' of 100 builds. These counts cannot show whether the machines were busy at the same time.','?route=natural#proof','Main test, first build with discovery')+
    item('What '+percent(b.hit)+' leaves out',
      'Of the '+fmt(b.worker+b.remote)+' results workers returned, '+percent(b.worker/(b.worker+b.remote))+' were reused. That excludes the '+fmt(b.local)+' jobs compiled on the client. Across all '+fmt(b.eligible)+' jobs, worker hits rose from '+fmt(a.worker)+' to '+fmt(b.worker)+'. Neither rate tells us which other copies were available. Only later trials tracked individual programs.','?tab=cache#recovery','Compare programs with known suppliers')+
    item(slower('natural')+' of 100 builds got slower',
      'The median build time fell by '+percent(1-b.median('WallUS')/a.median('WallUS'))+'. The 95th percentile rose from '+seconds(a.p95('WallUS'))+' to '+seconds(b.p95('WallUS'))+'. CPU use was only measured on the client.','?route=natural#explore','Main test, build 3')+
    item('The eight-program project used a worker in '+fmt(small[1].contacts)+' of 100 builds',
      'Both versions compiled all '+fmt(small[1].local)+' jobs on the client. Gust with discovery still exchanged '+fmt(small[1].total('directory_sent_bytes')+small[1].total('directory_received_bytes'))+' bytes through the gateway to look for results. Reserving a worker does not mean it compiled anything.','?route=fleet#explore','Eight programs, build 3')+
    item('With workers forced, discovery was '+percent(y.median('WallUS')/x.median('WallUS')-1)+' slower',
      'Reuse from workers rose from '+fmt(x.worker)+' to '+fmt(y.worker)+' jobs, but '+slower('remote')+' of 100 pairs took longer. Forcing also changes which results the workers keep.','?route=remote#explore','Workers forced, build 3')+
    item('Simulated workers exchanged '+fmt(traffic(control[1])/traffic(control[0]))+'× as many bytes with discovery',
      'Reused jobs rose from '+fmt(control[0].worker)+' to '+fmt(control[1].worker)+'. The four workers ran on the client. These bytes stayed on that computer. Trial 58 timed out and started again with empty worker caches, so later trials had a different history.','?route=control#explore','Simulated workers, build 3')+
    '<p class="note">Trials ran one after another on shared machines, so they influence each other. Other projects may give a different spread of results.</p></section>';
}
function parts(s,dir){
  return [['client',s.client],['worker',s.worker],['miss',s.remote+s.local]].map(([k,n])=>
    '<i class="'+k+'" style="'+dir+':'+100*n/s.eligible+'%"></i>').join('');
}
function card(arm,rows,s){
  const start='<div class="result"><h3>'+labels[arm]+'</h3>';
  if(!s) return start+'<p>No results yet.</p></div>';
  return start+'<div class="bar" aria-hidden="true">'+parts(s,'width')+'</div>'+
    '<span class="amount">'+percent(s.hit)+'</span><span>of '+fmt(s.eligible)+' jobs reused'+(rows.length<100?', '+rows.length+' of 100 trials so far':'')+'</span>'+
    '<p class="note">Reused: '+fmt(s.client)+' from the client, '+fmt(s.worker)+' from workers. Compiled: '+fmt(s.local)+' on the client, '+fmt(s.remote)+' on workers. Workers returned results in '+s.contacts+' of '+rows.length+' builds.</p></div>';
}
function plot(arm,rows){
  return '<div>'+labels[arm]+', '+rows.length+' builds</div>'+
    '<div class="plot" aria-hidden="true">'+Array.from({length:100},(_,i)=>{
      const r=rows[i];
      if(!r) return '<span class="sample"></span>';
      return '<span class="sample" title="Trial '+r.Trial+': '+r.ClientHits+' reused from the client, '+r.WorkerHits+' from workers, '+(r.LocalCompiles+r.RemoteCompiles)+' compiled">'+parts(summary([r]),'height')+'</span>';
    }).join('')+'</div>';
}
function table(caption,head,rows){
  return (caption?'<caption>'+caption+'</caption>':'')+'<thead><tr>'+head.map(h=>'<th scope="col">'+h+'</th>').join('')+'</tr></thead><tbody>'+
    rows.map(([name,...values])=>!values.length?'<tr class="group"><th scope="rowgroup" colspan="'+head.length+'">'+name+'</th></tr>':'<tr><th scope="row">'+name+'</th>'+values.map(v=>'<td>'+v+'</td>').join('')+'</tr>').join('')+'</tbody>';
}
// Fill a fieldset with visible choices. Never use a dropdown on this site.
function pills(id,legend,options,current){
  byId(id).innerHTML='<legend>'+legend+'</legend>'+options.map(([value,name])=>
    '<label><input type="radio" name="'+id+'" value="'+value+'"'+(String(value)===String(current)?' checked':'')+'><b>'+name+'</b></label>').join('');
}
function compareRoutes(step='fresh'){
  const all=step==='all';
  const rows=[];
  for(const key of ['fleet','remote']){
    const cohort=data[key];
    const end=cohort.candidate?.length||cohort.baseline?.length;
    for(const arm of armNames){
      const actions=cohort[arm]?.slice(0,end).filter(r=>all||r.Phase===step);
      if(!actions?.length) continue;
      const s=summary(actions);
      const bytes=['WireSent','WireReceived','directory_sent_bytes','directory_received_bytes']
        .reduce((n,k)=>n+s.total(k),0);
      rows.push([key==='fleet'?'Gust decides':'Workers forced',labels[arm],actions.length,percent(s.hit),
        fmt(s.client),fmt(s.worker),fmt(s.local+s.remote),fmt(s.worker+s.remote),fmt(bytes),
        fmt(s.median('CPUUS')/1000),fmt(s.median('WallUS')/1000)]);
    }
  }
  byId('routesTable').innerHTML=table((all?'All four builds together':'Build '+phases[step][0])+'. Counts and traffic are totals. CPU and build time are medians.',
    ['Test','Version','Builds','Reused','By client','By workers','Compiled','From workers','Traffic, bytes','Client CPU, ms','Build time, ms'],rows);
}
function finding(a,b){
  if(!a.length) return '<p>Only the tryouts have been published. <a href="#pilots">See which projects reached the workers.</a></p>';
  if(!b.length) return '<p>Only the build without discovery has run so far. Comparing them needs both.</p>';
  const before=summary(a), after=summary(b);
  const saved=before.local+before.remote-after.local-after.remote;
  const elapsed=after.median('WallUS')/before.median('WallUS')-1;
  const slower=b.filter((r,i)=>r.WallUS>a[i].WallUS).length;
  const sent=traffic(before)||traffic(after)?' Traffic to and from workers went from '+fmt(traffic(before))+' to '+fmt(traffic(after))+' bytes.':'';
  return '<p><b>'+(saved===0?'Both versions compiled the same number of jobs.':
    'With discovery, Gust compiled '+fmt(Math.abs(saved))+(saved>0?' fewer':' more')+' jobs.')+'</b> '+
    'The typical (median) build '+(elapsed===0?'took the same time':'took '+percent(Math.abs(elapsed))+(elapsed>0?' longer':' less time'))+
    ', and '+slower+' of '+a.length+' pairs got slower.'+sent+'</p>';
}
function showVariation(a,b){
  const {wins,losses,ties,deltas,p}=paired(a,b);
  byId('variation').textContent=!deltas.length?'Comparing trials needs both versions.':
    'Gust with discovery reused a larger share of jobs in '+wins+' of '+deltas.length+' pairs, the same share in '+ties+' and a smaller share in '+losses+'. '+
    'The median change was '+fmt(quantile(deltas,.5))+' percentage points, ranging from '+fmt(Math.min(...deltas))+' to '+fmt(Math.max(...deltas))+'. '+
    (p===null?'All pairs tied, so there is no evidence of a change.':'Two-sided sign test: p = '+Number(p.toPrecision(4))+'.');
  const distribution=new Map();
  for(const delta of deltas){
    const value=Number(delta.toFixed(8));
    distribution.set(value,(distribution.get(value)||0)+1);
  }
  byId('distribution').innerHTML=table('',['Change in percentage points','Pairs of trials'],
    [...distribution].sort(([a],[b])=>a-b).map(([value,n])=>[fmt(value),n]));
}
function showRestart(before,after){
  const panel=byId('restart');
  panel.hidden=route!=='control'||after.length<58;
  if(panel.hidden) return;
  const report=(name,filter)=>{
    const a=before.filter(filter), b=after.filter(filter);
    const {wins,ties,losses}=paired(a,b);
    return '<p class="note"><b>'+name+':</b> reuse went from '+percent(summary(a).hit)+' to '+percent(summary(b).hit)+
      '. It was higher in '+wins+' pairs, the same in '+ties+' and lower in '+losses+'.</p>';
  };
  panel.innerHTML='<h3>Trial 58 had to be restarted</h3>'+
    '<p>The first attempt timed out while setting up the fresh copy for build 3, before contacting a worker. It started again with the same input numbers and empty worker caches. Its two finished builds are <a href="https://github.com/ywy50/gust/blob/main/docs/reports/cache-discovery/control-interrupted.jsonl">kept separately</a>.</p>'+
    report('Before the restart',r=>r.Trial<58)+report('Without pair 58',r=>r.Trial!==58);
}
const measures=[
  ['Where jobs ran'],
  ['Compiled on the client',s=>s.local],['Compiled on workers',s=>s.remote],
  ['Results returned by workers',s=>s.worker+s.remote],
  ['Of those, how many were cached?',s=>s.worker+s.remote?fmt(s.worker)+' of '+fmt(s.worker+s.remote)+' ('+percent(s.worker/(s.worker+s.remote))+')':'No worker results'],
  ['Workers reserved, used or not',s=>s.total('workers_requested')],
  ['Retries',s=>s.total('Retries')],['Passed straight to the compiler',s=>s.total('Passes')],
  ['Looking up results'],
  ['Directory requests',s=>s.total('directory_requests')],['Keys checked in the directory',s=>s.total('result_lookups')],
  ['Attempts to fetch a copy',s=>s.total('result_fetches')],['Copies that no longer existed',s=>s.total('result_misses')],
  ['Results reused through the lookup',s=>s.total('result_hits')],
  ['Data, in bytes'],
  ['Source code sent',s=>s.total('Sent')],['Results received',s=>s.total('Received')],
  ['Traffic to and from workers',s=>traffic(s)],
  ['Lookup traffic',s=>s.total('directory_sent_bytes')+s.total('directory_received_bytes')],
  ['Time and resources'],
  ['Median build time, ms',s=>s.median('WallUS')/1000],['95th percentile build time, ms',s=>s.p95('WallUS')/1000],
  ['Median client CPU time, ms',s=>s.median('CPUUS')/1000],['Median peak memory, MiB',s=>s.median('PeakKiB')/1024],
  ['Disk blocks read',s=>s.total('InBlocks')],['Disk blocks written',s=>s.total('OutBlocks')]
];
function compilingVMs(r){
  return r.automatic.Compiles.filter(n=>n>0).length;
}
function renderPilots(){
  const rows=data.pilots.map(p=>{
    const sample=armNames.map(arm=>{
      const first=p[arm].filter(r=>r.Phase==='first');
      return {max:Math.max(...first.map(compilingVMs)),repeat:p[arm].some(r=>r.Phase==='fresh'&&r.Workers>0)};
    });
    const workload=p.baseline[0].automatic.Workload;
    const name=workload?'JSON parsers':'arithmetic programs';
    const client=workload==='json-direct'?'5950X, direct':'7950X, gateway';
    return [p.size+' '+name,client,...sample.map(s=>s.max),...sample.map(s=>s.repeat?'Yes':'No'),
      sample.every(s=>s.max>=2&&s.repeat)?'Qualified':'Rejected'];
  });
  byId('attempts').innerHTML=table('',
    ['Project','Client','Compiling without discovery','Compiling with discovery','Build 3 without discovery','Build 3 with discovery','Decision'],rows);
}
function renderMachines(rows){
  const panel=byId('proof');
  panel.hidden=route!=='natural'||!rows[0].length;
  if(panel.hidden) return;
  byId('participation').textContent=armNames.map(arm=>{
    const builds=data.natural[arm].filter(r=>r.Phase==='first');
    const any=builds.filter(r=>r.RemoteCompiles>0).length;
    const several=builds.filter(r=>compilingVMs(r)>1).length;
    return labels[arm]+': workers compiled new code in '+any+' of '+builds.length+
      ' first builds. At least two workers did so in '+several+'.';
  }).join(' ');
  const counts=Array.from({length:4},(_,i)=>['Worker '+(i+1),...rows.flatMap(list=>
    ['Compiles','Hits'].map(k=>fmt(list.reduce((total,r)=>total+r.automatic[k][i],0))))]);
  byId('machines').innerHTML=table('Jobs each worker completed in build '+phases[phase][0],
    ['Worker','Compiled without discovery','Reused without discovery','Compiled with discovery','Reused with discovery'],counts);
}
function render(){
  const rows=armNames.map(k=>(data[route][k]||[]).filter(r=>r.Phase===phase));
  const published=rows[0].length;
  if(rows[1].length) rows[0]=rows[0].slice(0,rows[1].length);
  const stats=rows.map(r=>r.length?summary(r):null);
  const status=route==='natural'?({pilots:'Tryouts only',incomplete:'Not finished',complete:'100 pairs of trials'})[data.naturalStatus]:
    (route==='fleet'&&phase==='fresh'?'The comparison we planned first':'Additional comparison');
  byId('tag').textContent=routes[route][0]+'. '+status+'.';
  byId('heading').textContent=phases[phase][0];
  const graph=rows[0][0]?.automatic;
  const host=graph?.Workload==='json-direct'?' The client is the X570 computer, which reaches four real virtual machines directly.':'';
  byId('experiment').textContent=routes[route][2]+host+(graph?' Each build has '+(graph.Programs+6)+
    ' jobs, including '+graph.Programs+(graph.Workload?' generated Zig programs that parse JSON.':' generated Zig programs.'):'');
  byId('setup').textContent=phases[phase][3]+(rows[0].length<published?
    ' Showing the first '+rows[0].length+' pairs. The CSV has all '+published+' trials without discovery.':'');
  byId('cards').innerHTML=armNames.map((a,i)=>card(a,rows[i],stats[i])).join('');
  byId('finding').innerHTML=finding(...rows);
  renderMachines(rows);
  showRestart(...rows);
  showVariation(...rows);
  byId('measured').hidden=!rows[0].length;
  byId('download').disabled=!rows[0].length;
  byId('plots').innerHTML=armNames.map((a,i)=>rows[i].length?plot(a,rows[i]):'').join('');
  byId('resources').innerHTML=table('Totals over all trials shown, unless a row says median or percentile',
    ['',labels.baseline,labels.candidate],measures.map(([label,f])=>!f?[label]:[label,...stats.map(s=>{
      if(!s) return '—';
      const value=f(s);
      return typeof value==='number'?fmt(value):value;
    })]));
  byId('runs').innerHTML=table('',
    ['Version','Trial','Reused, client','Reused, workers','Compiled, client','Compiled, workers','Build time, ms','Client CPU, ms'],
    rows.flatMap((rs,i)=>rs.map(r=>[labels[armNames[i]],r.Trial,r.ClientHits,r.WorkerHits,r.LocalCompiles,r.RemoteCompiles,fmt(r.WallUS/1000),fmt(r.CPUUS/1000)])));
}
byId('download').onclick=()=>{
  const fields=Object.keys(data[route].baseline[0]).filter(k=>k!=='automatic');
  const detail=route==='natural'?['Programs','Workload','Mode',...['Compiles','Hits'].flatMap(k=>
    [1,2,3,4].map(i=>'VM'+i+k))]:[];
  const csv=[['Route','Arm','Revision',...fields,...detail].join(',')];
  for(const arm of armNames) for(const r of data[route][arm]||[]){
    const e=r.automatic;
    csv.push([route,arm,data.revisions[arm],...fields.map(k=>r[k]),
      ...(e?[e.Programs,e.Workload||'small',e.Mode,...e.Compiles,...e.Hits]:[])].join(','));
  }
  saveCsv(csv,route);
};
function saveCsv(csv,name){
  const a=document.createElement('a');
  a.href=URL.createObjectURL(new Blob([csv.join('\r\n')+'\r\n'],{type:'text/csv'}));
  a.download='gust-'+name+'.csv';
  a.click();
  setTimeout(()=>URL.revokeObjectURL(a.href),1000);
}
showAnswer();
showOverview();
compareRoutes();
renderPilots();
render();

const cases=[...document.querySelectorAll('[data-case]')];
function renderPlacement(which) {
  for(const b of cases) b.setAttribute('aria-pressed',b.dataset.case===which);
  const totals=data.placement.map(d=>d[which].reduce((counts,o)=>({
    hits:counts.hits+Number(o.hit),source:counts.source+o.source,wire:counts.wire+o.wire
  }),{hits:0,source:0,wire:0}));
  byId('paths').innerHTML=data.placement.map((d,i)=>{
    const t=totals[i];
    return '<div><h3>'+labels[armNames[i]]+': '+t.hits+' of 2 reused</h3><ul>'+
      d[which].map(o=>'<li><code>'+o.name+'.o</code> '+(o.hit?'reused from':'<b class="compiled">compiled</b> on')+' worker '+o.worker+'</li>').join('')+
      '</ul><p class="note">Source sent: '+fmt(t.source)+' bytes. Traffic: '+fmt(t.wire)+' bytes. The client links both files into <code>calc</code>.</p></div>';
  }).join('');
  const diff=totals[1].wire-totals[0].wire;
  byId('traffic').textContent='With discovery, Gust sent '+fmt(totals[0].source-totals[1].source)+' fewer bytes of source code. '+
    'In total it exchanged '+fmt(Math.abs(diff))+(diff>0?' more':' fewer')+' bytes with the workers.';
}
for(const b of cases) b.onclick=()=>renderPlacement(b.dataset.case);
renderPlacement('scarce');
const maxBytes=Math.max(...data.scale.map(r=>r.bytes));
const midpoint=(list,key)=>quantile(list.map(row=>row[key]),.5);
byId('scales').innerHTML=table('Cost of matching two requests, median of three samples. Lookups were timed separately on the X570 computer.',
  ['Workers in the list','Memory, bytes','Memory compared','Allocations','Matching, ns','Lookup, µs'],
  data.scale.map(r=>[fmt(r.count),fmt(r.bytes),'<div class="proportions"><i aria-hidden="true" class="stripe" style="width:'+100*r.bytes/maxBytes+'%"></i></div>',r.allocations,fmt(r.median),fmt(midpoint(data.lookup.range[r.count],'ns')/1000)]));
byId('copies').innerHTML=table('One file in a simulated list of 100 million workers. Median of three samples with 200 repeated reads each.',
  ['Copies','Requests','Memory, bytes','Listing all copies, µs'],
  Object.entries(data.lookup.copies).map(([count,rows])=>[fmt(Number(count)),rows[0].pages,fmt(midpoint(rows,'bytes')),fmt(midpoint(rows,'ns')/1000)]));
// Open the closed section a link points to. Also runs when the hash changes.
function reveal(){
  const target=location.hash&&byId(location.hash.slice(1));
  if(!target) return;
  for(let section=target.closest('details');section;section=section.parentElement?.closest('details')) section.open=true;
  target.scrollIntoView();
}
onhashchange=reveal;
