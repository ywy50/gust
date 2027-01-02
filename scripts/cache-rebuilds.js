function rebuildPair(runs){
  const pair=armNames.map(arm=>runs.find(r=>r.side===arm));
  if(pair.some(run=>!run?.replay?.[2]?.verified))return [];
  return pair.map(({result,replay})=>{
    const r=replay[2].reuse;
    return {remote:result.remote,recovered:r.same+r.other,hits:r.allHits,misses:r.misses,
      seconds:replay[2].WallUS/1e6,bytes:r.action+r.directory};
  });
}

if(page==='caveats'){
  byId('rebuild-cost').textContent=data.loads.flatMap(({profile,runs})=>{
    const [a,b]=rebuildPair(runs);
    return a?['Rebuilding '+fmt(profile.size)+' programs with an empty local Gust cache used '+
      fmt(a.bytes)+' bytes without discovery and '+fmt(b.bytes)+' bytes with it'+(a.bytes?' ('+fmt(b.bytes/a.bytes)+'×)':'')+'.']:[];
  }).join(' ')+' These totals cover accepted worker jobs and directory messages. They exclude connection setup and losing races.';
}

if(page==='rebuilds'){
  const el=id=>byId('rebuild-'+id);
  const available=data.loads.filter(l=>l.runs.some(r=>r.replay));
  const query=new URLSearchParams(location.search);
  const phases=['Plain Zig','Gust, workers off','Automatic, empty local Gust cache','Automatic, local Gust cache retained'];
  const load=available.find(l=>l.profile.trial===Number(query.get('trial')))??available[0];
  let trial=load.profile.trial,version=query.get('version')==='baseline'?'baseline':'candidate';
  const duration=us=>us<1e6?fmt(Math.round(us/1000))+' ms':fmt(us/1e6)+' seconds';
  const title=parserTitle;

  function display(){
    const {profile,runs}=available.find(l=>l.profile.trial===trial);
    const {size}=profile;
    const {side,result,replay=[]}=runs.find(r=>r.side===version);
    const pair=rebuildPair(runs);
    el('pair').hidden=!pair.length;
    const compare=(name,show)=>[name,...pair.map(show)];
    if(pair.length)el('compare').innerHTML=table('Building the same code again when your computer starts empty.',
      ['',labels.baseline,labels.candidate],[
        compare('Original worker programs recovered',r=>r.remote?fmt(r.recovered)+' of '+fmt(r.remote)+' ('+percent(r.recovered/r.remote)+')':'None supplied'),
        compare('Jobs reused',r=>fmt(r.hits)+' of '+fmt(size+6)),
        compare('Jobs compiled',r=>fmt(r.misses)),
        compare('Build time',r=>fmt(r.seconds)+' seconds'),
        compare('Data exchanged',r=>fmt(r.bytes)+' bytes')
      ]);
    el('first').href='?tab=sustained&trial='+trial;
    el('permalink').href='?tab=rebuilds&trial='+trial+'&version='+side;
    const [,local,fresh,clean]=replay;
    // One scale for both versions, so the bars can be compared.
    const max=Math.max(1,...runs.flatMap(r=>(r.replay??[]).filter(row=>row.verified).map(row=>row.WallUS)));
    el('name').textContent=title(profile);
    el('task').textContent=parserTask(profile);
    el('source').innerHTML=parserSources(profile);
    el('bars').innerHTML=armNames.map(arm=>{
      const rows=runs.find(r=>r.side===arm)?.replay??[];
      return '<div><h3>'+labels[arm]+'</h3>'+phases.map((name,i)=>{
        const row=rows[i];
        const time=row?.verified?duration(row.WallUS):row?'Unverified':'Pending';
        return '<div class="rebuild-line"><span>'+name+'</span><strong>'+time+'</strong></div>'+
          '<div class="bar" aria-hidden="true"><span class="'+['','','worker','restore'][i]+'" style="width:'+(row?.verified?100*row.WallUS/max:0)+'%"></span></div>';
      }).join('')+'</div>';
    }).join('');
    showAnswer(runs,size);
    el('details').hidden=!fresh?.verified;
    if(!fresh?.verified) return;
    const r=fresh.reuse;
    const groups=supplierGroups(result.origin,r.outcomes);
    el('by-supplier').innerHTML=table('Each program appears once. The last three columns show the rebuild outcome.',
      ['First supplier','Programs','Worker cache hit','Compiled on client','Compiled on worker'],
      [['Any worker',groups.worker],['Your computer',groups.client]].map(([name,g])=>[name,...[g.total,g.reused,g.local,g.remote].map(fmt)]));
    const difference=fresh.WallUS-local.WallUS;
    const elapsed=difference===0?'the same time as':fmt(Math.abs(difference)/1e6)+(difference<0?' seconds less than':' seconds longer than');
    const recovered=result.remote?' That includes '+fmt(r.same+r.other)+' of the '+fmt(result.remote)+
      ' they supplied on the first build.':'';
    el('origin').textContent='With an empty local Gust cache, workers returned saved copies for '+fmt(r.hits)+' of '+fmt(size)+' programs.'+recovered+
      ' They compiled '+fmt(r.compiled)+' more. Your computer compiled '+fmt(r.local)+', including '+fmt(r.overtakes)+
      ' where it finished before a worker. The build took '+elapsed+' compiling everything on your computer.';
    el('machines').innerHTML=table('Numbered programs only. The last three columns describe the rebuild.',
      ['Machine','Supplied first time','Cached copy found by lookup','Cached when asked to compile','Compiled again'],
      r.workers.map((w,i)=>['Worker '+(i+1),fmt(result.places[i+1]),fmt(w.found),fmt(w.hits-w.found),fmt(w.compiled)]));
    el('stores').textContent='The build has '+fmt(size)+' numbered programs and six supporting jobs. A hit restores a result. A miss runs a compiler.';
    const counts=(name,hits,misses)=>[name,fmt(hits),fmt(misses),percent(hits/(size+6))];
    el('hits').innerHTML=table('Automatic scheduling with the same inputs on each build.',
      ['Build','Reused','Compiled','Share reused'],[
        counts('First build',result.hits,result.misses),
        counts('Empty local Gust cache',r.allHits,r.misses),
        ...(clean?.verified?[counts('Local Gust cache retained',clean.reuse.allHits,clean.reuse.misses)]:[])
      ]);
    el('sources').textContent='The original worker returned '+fmt(r.same)+' cached programs. A different worker returned '+
      fmt(r.other)+'. For '+fmt(r.client)+' cached programs, the client had supplied the original result. '+
      'We know whose result the build used. We cannot tell which other copies were still valid or faster to fetch at the time.';
    el('wire').textContent='The empty-client rebuild requested '+fmt(r.activity)+' workers. Gust looked up '+fmt(r.lookups)+
      ' keys, tried '+fmt(r.fetches)+' result reads and recorded '+fmt(r.stale)+' missing copies. It accepted '+
      fmt(r.reused)+' directory hits. Directory traffic was '+fmt(r.directory)+' bytes and accepted jobs transferred '+fmt(r.action)+' bytes.';
    el('cpu').innerHTML=table('Processor seconds across parallel tasks can exceed elapsed seconds.',
      ['Build','Client CPU seconds','Worker CPU seconds','Client peak memory (KiB)'],
      replay.flatMap((row,i)=>row.verified?[[phases[i],fmt(row.CPUUS/1e6),fmt(row.ticks.slice(1).reduce((n,v)=>n+v,0)/100),fmt(row.PeakKiB)]]:[]));
    el('evidence').innerHTML=link(side)+' · <a href="https://github.com/ywy50/gust/blob/main/docs/reports/cache-discovery/replay-'+trial+'-'+side+
      '.jsonl">Timing records</a> · <a href="https://github.com/ywy50/gust/blob/main/docs/designs/sustained-compilation.md#rebuilds-after-distributed-compilation">Measurement method</a>';
    el('download').onclick=()=>{
      const csv=['Revision,Seed,Program,FirstSupplier,RebuildSupplier,Outcome'];
      const supplier=c=>c==='L'?'Client':'Worker '+(c<='4'?c:1+'abcd'.indexOf(c.toLowerCase()));
      for(const [i,c] of Array.from(r.outcomes).entries()){
        const outcome='L1234'.includes(c)?'Compiled':c===c.toUpperCase()?'Directory hit':'Submission hit';
        csv.push([data.revisions[side],result.seed,'part'+i,supplier(result.origin[i]),supplier(c),outcome].join(','));
      }
      saveCsv(csv,'rebuild-'+trial+'-'+side);
    };
  }
  // Keep the headline and detail on the selected build, including partial batches.
  function showAnswer(runs,size){
    const run=runs.find(r=>r.side===version&&r.replay?.[3]?.verified);
    if(!run){
      el('answer').innerHTML=labels[version]+' · Waiting for this rebuild. Only verified times appear below.';
      return;
    }
    const [plain,,fresh,clean]=run.replay;
    const {worker}=supplierGroups(run.result.origin,fresh.reuse.outcomes);
    const recovery=worker.total?'Workers returned '+fmt(worker.reused)+' of the '+fmt(worker.total)+' programs they originally supplied.':
      'Workers supplied no programs on the first build.';
    el('answer').innerHTML='<b>'+labels[run.side]+' with an empty client cache. '+recovery+'</b> '+
      'Across the entire project, '+fmt(fresh.reuse.hits)+' of '+fmt(size)+' numbered programs came from worker caches. The build took '+
      duration(fresh.WallUS)+'. With local Gust results it took '+duration(clean.WallUS)+'. Plain Zig took '+duration(plain.WallUS)+'.';
  }
  el('project').hidden=available.length<2;
  pills('rebuild-project','Which project?',available.map(({profile})=>[profile.trial,title(profile)]),trial);
  pills('rebuild-version','Which version of Gust?',armNames.map(arm=>[arm,labels[arm]]),version);
  el('project').onchange=({target})=>{trial=Number(target.value);display()};
  el('version').onchange=({target})=>{version=target.value;display()};
  display();
}

// An inventory is a separate, instrumented rebuild. Never infer file
// availability from the result of an earlier build or the lookup counters.
function renderInventory(loads){
  const projects=loads.filter(p=>p.runs.some(r=>r.inventory));
  if(!projects.length)return;
  const records=projects.flatMap(p=>p.runs.filter(r=>r.inventory?.recovery));
  const head=['Project',labels.baseline,labels.candidate];
  const pair=(project,show)=>armNames.map(side=>{
    const inv=project.runs.find(r=>r.side===side)?.inventory;
    if(inv?.incomplete)return 'Check failed';
    return inv?.recovery?show(inv.recovery,inv):'Pending';
  });
  const recovered=r=>r.available?fmt(r.served)+' of '+fmt(r.available)+' ('+percent(r.served/r.available)+')':'No verified copies';
  const counts=table('Programs reused from a verified copy out of all available programs.',head,
    projects.map(p=>[fmt(p.profile.size)+' programs',...pair(p,recovered)]));
  // Trial 7 had already been rebuilt once. Only this later inspection knew
  // the number of verified copies. Keep the two histories distinct.
  const repeat=records.find(run=>run.trial===7&&run.side==='candidate');
  if(repeat&&['cache','rebuilds'].includes(page)){
    const {recovery:r,rows}=repeat.inventory;
    const {reuse}=rows[2];
    const example=byId(page==='cache'?'available-example':'copies-example');
    example.hidden=false;
    example.textContent='The '+fmt(repeat.size)+' programs had already been rebuilt once. With discovery, '+
      fmt(reuse.reused)+' of '+fmt(reuse.fetches)+' requests for saved files succeeded. The client still compiled '+
      fmt(r.local)+' programs that had verified copies. Counting only requests would miss those local compilations.';
  }
  if(page==='cache'){
    byId('availability').hidden=false;
    byId('available-table').innerHTML=counts;
  }
  if(page==='caveats'&&records.length){
    byId('copies-cost').hidden=false;
    byId('copies-cost').innerHTML='The <a href="?tab=rebuilds#copy-times">separate checks of worker files</a> ran before timing. They can warm the operating system’s file cache. Their traffic is excluded from build totals.';
  }
  if(page!=='rebuilds')return;
  byId('verified-copies').hidden=false;
  byId('copies-table').innerHTML=counts;
  const breakdown=items=>table('',['Measure',...head.slice(1)],projects.flatMap(p=>[
    [fmt(p.profile.size)+' programs'],...items.map(([label,show])=>[label,...pair(p,show)])
  ]));
  byId('copies-outcomes').innerHTML=breakdown([
    ['Reused from a verified worker',r=>fmt(r.served)],
    ['Compiled on the client',r=>fmt(r.local)],
    ['Compiled on a worker',r=>fmt(r.remote)],
    ['Reused from another worker',r=>fmt(r.other)],
    ['Reused with no copy seen',r=>fmt(r.unseen)]
  ]);
  const time=us=>us<1e6?fmt(us/1000)+' ms':fmt(us/1e6)+' seconds';
  const phase=i=>(r,inv)=>inv.rows[i]?.verified?time(inv.rows[i].WallUS):'Pending';
  byId('copies-times').innerHTML=breakdown([
    ['Plain Zig',phase(0)],['Workers off',phase(1)],['Checking files',(r,inv)=>time(inv.snapshot.InventoryUS)],
    ['Automatic, local cache empty',phase(2)],['Automatic, local cache kept',phase(3)]
  ]);
  byId('copies-records').innerHTML=records.map(run=>
    '<a href="https://github.com/ywy50/gust/blob/main/docs/reports/cache-discovery/inventory-'+run.trial+'-'+run.side+
    '.jsonl">'+fmt(run.size)+' programs · '+labels[run.side]+'</a>').join(' · ');
  byId('copies-download').disabled=!records.length;
  byId('copies-download').onclick=()=>{
    const csv=['Revision,Programs,Seed,Program,Worker1,Worker2,Worker3,Worker4,FirstSupplier,RebuildSupplier,Outcome,VerifiedSupplierHit'];
    const state={'+':'Verified','!':'Invalid','-':'Missing'};
    const supplier=c=>c==='L'?'Client':'Worker '+c;
    for(const {side,result,size,inventory:{snapshot,rows}} of records){
      for(const [i,c] of Array.from(rows[2].reuse.outcomes).entries()){
        const holder='abcd'.indexOf(c.toLowerCase());
        const outcome=holder<0?'Compiled':c===c.toUpperCase()?'Directory hit':'Submission hit';
        const checks=snapshot.Stores.map(s=>state[s[i]]);
        csv.push([data.revisions[side],size,result.seed,'part'+i,...checks,supplier(result.origin[i]),
          supplier(holder<0?c:holder+1),outcome,checks[holder]==='Verified'?'Yes':'No'].join(','));
      }
    }
    saveCsv(csv,'worker-copies');
  };
}
renderInventory(data.loads);
