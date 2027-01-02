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
    return a?['With '+fmt(profile.size)+' programs and empty client stores, accepted worker jobs and directory messages used '+
      fmt(a.bytes)+' bytes before discovery and '+fmt(b.bytes)+' bytes with it.']:[];
  }).join(' ')+' The network counts exclude connection setup and losing races.';
}

if(page==='rebuilds'){
  const el=id=>byId('rebuild-'+id);
  const available=data.loads.filter(l=>l.runs.some(r=>r.replay));
  const query=new URLSearchParams(location.search);
  const project=el('project'),version=el('version');
  const phases=['Plain Zig','Gust with workers off','Empty client Gust store','Retained client Gust store'];
  const duration=us=>us<1e6?fmt(Math.round(us/1000))+' ms':fmt(us/1e6)+' s';
  project.innerHTML=available.map(({profile:p})=>'<option value="'+p.trial+'">'+fmt(p.size)+' programs · '+
    fmt((p.extra+2)*p.records)+' fields each</option>').join('');
  project.value=String((available.find(l=>l.profile.trial===Number(query.get('trial')))??available[0]).profile.trial);
  version.value=query.get('version')==='baseline'?'baseline':'candidate';

  function display(){
    const {profile:{trial,size},runs}=available.find(l=>l.profile.trial===Number(project.value));
    const {side,result,replay=[]}=runs.find(r=>r.side===version.value);
    const pair=rebuildPair(runs);
    el('pair').hidden=!pair.length;
    const compare=(name,show)=>[name,...pair.map(show)];
    if(pair.length)el('compare').innerHTML=table('Automatic rebuild with an empty client Gust store.',
      ['','Before discovery','With discovery'],[
        compare('Original worker programs recovered',r=>fmt(r.recovered)+' of '+fmt(r.remote)),
        compare('Cache hits across all jobs',r=>fmt(r.hits)+' of '+fmt(size+6)),
        compare('Cache misses across all jobs',r=>fmt(r.misses)),
        compare('Elapsed time',r=>fmt(r.seconds)+' s'),
        compare('Accepted jobs and directory traffic',r=>fmt(r.bytes)+' B')
      ]);
    el('first').href='?tab=sustained&trial='+trial;
    el('permalink').href='?tab=rebuilds&trial='+trial+'&version='+side;
    const [,local,fresh,clean]=replay;
    const max=Math.max(1,...replay.filter(r=>r.verified).map(r=>r.WallUS));
    el('bars').innerHTML=phases.map((name,i)=>{
      const row=replay[i];
      const time=row?.verified?duration(row.WallUS):row?'Unverified':'Pending';
      const width=row?.verified?100*row.WallUS/max:0;
      return '<div class="rebuild-line"><span>'+name+'</span><strong>'+time+'</strong></div>'+
        '<div class="bar" aria-hidden="true"><span class="'+['','','worker','restore'][i]+'" style="width:'+width+'%"></span></div>';
    }).join('');
    el('details').hidden=!fresh?.verified;
    if(!fresh?.verified){
      el('answer').textContent='The same-code comparison for this version is still in progress. Only verified times appear below.';
      return;
    }
    const r=fresh.reuse;
    const difference=fresh.WallUS-local.WallUS;
    const elapsed=difference===0?'the same time as':fmt(Math.abs(difference)/1e6)+(difference<0?' s less than':' s longer than');
    const recovered=result.remote?' That includes '+fmt(r.same+r.other)+' of the '+fmt(result.remote)+
      ' that workers supplied on the first build.':'';
    el('answer').textContent='Workers returned '+fmt(r.hits)+' of '+fmt(size)+' programs from cache.'+recovered+
      ' The build took '+elapsed+' local compilation.'+
      (clean?.verified?' Keeping Gust’s local results restored every job in '+duration(clean.WallUS)+'.':'');
    el('origin').textContent='On the first build, workers supplied '+fmt(result.remote)+' programs. On the rebuild with an empty client store, '+
      'workers reused '+fmt(r.hits)+' and compiled '+fmt(r.compiled)+' more. The client compiled '+fmt(r.local)+
      ', including '+fmt(r.overtakes)+' where it finished before a worker.';
    el('machines').innerHTML=table('Numbered programs only. The last three columns describe the rebuild.',
      ['Machine','First build','Hit through directory','Hit on submission','Compiled again'],
      r.workers.map((w,i)=>['Worker '+(i+1),fmt(result.places[i+1]),fmt(w.found),fmt(w.hits-w.found),fmt(w.compiled)]));
    el('stores').textContent='The build has '+fmt(size)+' numbered programs and six supporting jobs. A hit restores a result. A miss runs a compiler.';
    const counts=(name,hits,misses)=>[name,fmt(hits),fmt(misses),percent(hits/(size+6))];
    el('hits').innerHTML=table('Automatic scheduling with the same inputs on each build.',
      ['Build','Hits','Misses','Hit rate'],[
        counts('First build',result.hits,result.misses),
        counts('Empty client',r.allHits,r.misses),
        ...(clean?.verified?[counts('Retained client',clean.reuse.allHits,clean.reuse.misses)]:[])
      ]);
    el('sources').textContent='Workers returned '+fmt(r.same)+' cached programs they had supplied on the first build. '+
      fmt(r.other)+' came from a different worker. For '+fmt(r.client)+' worker hits, the client had supplied the original program. '+
      'The first build records the accepted supplier, so it cannot tell us every machine that kept a copy.';
    el('wire').textContent='The empty-client rebuild requested '+fmt(r.activity)+' workers. Gust looked up '+fmt(r.lookups)+
      ' keys, tried '+fmt(r.fetches)+' result reads and recorded '+fmt(r.stale)+' missing copies. It accepted '+
      fmt(r.reused)+' directory hits. Directory traffic was '+fmt(r.directory)+' bytes and accepted jobs transferred '+fmt(r.action)+' bytes.';
    el('cpu').innerHTML=table('Processor seconds across parallel tasks can exceed elapsed seconds.',
      ['Build','Client CPU','Worker CPU','Client peak KiB'],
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
  project.onchange=version.onchange=display;
  display();
}
