// This is a first-build pilot. None of its observations belong to the
// earlier four-phase study or the proposed 100 matched pairs.
function renderSustained({builds,confirm,rejected}){
  const normal=builds.filter(r=>r.automatic.Mode==='default');
  const wider=builds.filter(r=>r.automatic.Mode==='j64');
  const totals=arm=>normal.filter(r=>r.automatic.Arm===arm)
    .reduce((s,r)=>({programs:s.programs+r.automatic.Programs,remote:s.remote+r.remote}),{programs:0,remote:0});
  const [old,current]=armNames.map(totals);
  const describe=r=>fmt(r.remote)+' of '+fmt(r.programs);
  const answer=confirm?'Both versions passed the first two checks.':rejected?'No build met the requirements.':'The pilot is in progress.';
  const result=old.remote===current.remote?
    'With the usual settings, workers supplied only '+describe(old)+' programs across the four builds of each version.':
    'With the usual settings, workers supplied '+describe(old)+' programs on the old version and '+describe(current)+' on the new one.';
  byId('screen-answer').innerHTML='<b>'+answer+'</b> '+result+' The computer running the build, called the client, compiled the rest.';
  const comparison=[];
  for(let i=0;i<normal.length;i+=2){
    const n=normal[i].automatic.Programs;
    const counts=armNames.map(arm=>normal.slice(i,i+2).find(r=>r.automatic.Arm===arm).remote);
    comparison.push([fmt(n),fmt(n/4),...counts.map(fmt)]);
  }
  byId('screen-sizes').innerHTML=table('New programs the build accepted from workers. Each row is one build per version.',
    ['Programs','Required','Old version','New version'],comparison);
  byId('screen-diagnostic').hidden=!wider.length;
  if(wider.length){
    const shares=wider.map(r=>fmt(r.remote)+' of '+fmt(r.automatic.Programs)+' ('+percent(r.remote/r.automatic.Programs)+')');
    byId('screen-wide').textContent='The old version used '+shares[0]+' programs from workers. The new version used '+shares[1]+'.';
  }
  const name=r=>[fmt(r.automatic.Programs)+(r.automatic.Mode==='j64'?' · -j64':''),r.automatic.Arm==='baseline'?'Old':'New'];
  byId('screen-machines').innerHTML=table('Accepted programs by machine in run order. Workers 1 to 4 are four different virtual machines.',
    ['Programs','Version','Client','Worker 1','Worker 2','Worker 3','Worker 4'],
    builds.map(r=>[...name(r),fmt(r.local),...r.vms]));
  byId('screen-work').innerHTML=table('Reused and compiled jobs include the six supporting jobs. Local wins count numbered programs only.',
    ['Programs','Version','Local wins','Reused','Compiled','Elapsed','Average client CPU'],
    builds.map(r=>[...name(r),fmt(r.LocalOvertakes),r.WorkerHits,fmt(r.RemoteCompiles+r.LocalCompiles),fmt(r.WallUS/1e6)+' s',percent(r.CPUUS/r.WallUS/32)]));
  byId('screen-traffic').innerHTML=table('Gust counts bytes sent and received in both directions.',
    ['Programs','Version','Worker requests and replies','Directory lookups'],
    builds.map(r=>[...name(r),fmt(r.WireSent+r.WireReceived),fmt(r.directory_sent_bytes+r.directory_received_bytes)]));
  byId('screen-download').onclick=()=>{
    const csv=['Mode,Arm,Revision,Programs,Seed,Client,VM1,VM2,VM3,VM4,LocalOvertakes,AllHits,AllMisses,ActionBytes,DirectoryBytes,WallUS,ClientCPUUS,PeakKiB'];
    for(const r of builds){
      const {Mode,Arm,Programs}=r.automatic;
      csv.push([Mode,Arm,data.revisions[Arm],Programs,r.Seed,r.local,...r.vms,r.LocalOvertakes,r.WorkerHits,
        r.LocalCompiles+r.RemoteCompiles,r.WireSent+r.WireReceived,r.directory_sent_bytes+r.directory_received_bytes,
        r.WallUS,r.CPUUS,r.PeakKiB].join(','));
    }
    saveCsv(csv,'sustained');
  };
}

if(page==='sustained') renderSustained(data.sustained);
function showLiveLoad(runs){
  const tools=['Plain Zig','Before worker support','Gust · workers off','Gust · automatic'];
  const all=runs.flatMap(run=>run.rows.map((r,i)=>({...r,run,tool:tools[i]})));
  const ready=runs.filter(run=>run.result);
  const timing=r=>r?(r.verified?fmt(r.WallUS/1e6)+' s':'Unverified'):'—';
  const compare=run=>{
    const [plain,,local,auto]=run.rows;
    const difference=(ref)=>percent(Math.abs(auto.WallUS/ref.WallUS-1))+(auto.WallUS>ref.WallUS?' longer':' less time');
    return '<p><b>'+labels[run.side]+'</b> took '+difference(local)+' than the same version with workers off and '+difference(plain)+' than plain Zig. Workers supplied '+fmt(run.result.remote)+' of '+fmt(run.size)+' new programs.</p>';
  };
  byId('load-answer').textContent=ready.length===0?
    'We are measuring the baselines. We do not have a verified automatic build to compare yet.':
    ready.length===1?'One version has a verified comparison. The second is pending.':
    ready.every(r=>!r.result.remote&&!r.result.hits&&!r.rows[3].seen.slice(1).some(Boolean))?
    'Both versions ran all '+fmt(ready[0].size)+' programs on the client. Workers supplied no results, so any timing difference cannot be attributed to worker compilation.':
    ready.every(r=>r.rows[3].WallUS<r.rows[2].WallUS)?'Both builds finished sooner with workers in this pair. One observation per version cannot establish why.':
    ready.every(r=>r.rows[3].WallUS>=r.rows[2].WallUS)?'Neither build finished sooner with workers in this pair.':'The two versions gave different results in this pair.';
  byId('load-outcomes').innerHTML=ready.map(run=>{
    const r=run.result,a=run.rows[3];
    const compiles=a.seen.slice(1).reduce((n,v)=>n+v,0);
    const races=r.wins.reduce((n,v)=>n+v,0);
    return compare(run)+'<p>We saw workers compiling '+fmt(compiles)+' programs across the four machines. The client finished first in '+fmt(races)+' recorded races. All five machines met the CPU requirement together for '+fmt(a.overlap)+' of '+fmt(a.seconds)+' full seconds.</p>';
  }).join('');
  byId('load-accounting').hidden=!ready.length;
  byId('busy-workers').hidden=!ready.length;
  byId('busy-count').innerHTML=table('Seconds with the client busy, grouped by how many workers qualified at once.',
    ['Version','Busy seconds','None','One','Two','Three','All four'],
    ready.map(r=>[labels[r.side],r.rows[3].clientBusy,...r.rows[3].whileBusy]));
  byId('busy-time').innerHTML=table('Seconds each worker met the requirement during those busy seconds. The same second can count for several workers.',
    ['Version','Worker 1','Worker 2','Worker 3','Worker 4'],ready.map(r=>[labels[r.side],...r.rows[3].busyByWorker]));
  byId('load-transfers').innerHTML=table('Whole automatic build, including the six supporting jobs.',
    ['Version','Hits','Misses','Worker bytes','Directory bytes'],ready.map(({side,result:r})=>[labels[side],fmt(r.hits),fmt(r.misses),fmt(r.action),fmt(r.directory)]));
  byId('load-times').innerHTML=table('Elapsed time for one build. Each version uses the same code for all four rows.',
    ['How the project was built','Old version','New version'],tools.map((name,i)=>[name,...armNames.map(arm=>timing(runs.find(r=>r.side===arm)?.rows[i]))]));
  byId('load-resources').innerHTML=table('Client CPU includes child processes. Peak memory is the largest reported resident set.',
    ['Version','Route','CPU seconds','Peak KiB','Input blocks','Output blocks'],
    all.map(r=>[labels[r.run.side],r.tool,fmt(r.CPUUS/1e6),fmt(r.PeakKiB),fmt(r.InBlocks),fmt(r.OutBlocks)]));
  const select=byId('load-select');
  select.innerHTML=all.map((r,i)=>'<option value="'+i+'">'+labels[r.run.side]+' · '+r.tool+'</option>').join('');
  const names=['Client','Worker 1','Worker 2','Worker 3','Worker 4'];
  function display(){
    const r=all[Number(select.value)], result=r.Phase==='first'?r.run.result:null;
    byId('machine-lines').innerHTML=names.map((name,i)=>{
      const values=r.samples.map((p,j)=>j+','+(40-Math.min(40,40*(p.active[i]+p.extra[i])/(i?400:3200)))).join(' ');
      return '<div class="load-line"><span>'+name+'</span><svg role="img" aria-label="'+name+' compiler activity over '+r.samples.length+' seconds" viewBox="0 0 '+r.samples.length+' 41" preserveAspectRatio="none"><polyline fill="none" stroke="var(--'+(i?'worker':'client')+')" stroke-width="1.7" vector-effect="non-scaling-stroke" points="'+values+'"/></svg></div>';
    }).join('');
    byId('load-cpu').innerHTML=table('A program can run on more than one machine. Only one result is used.',
      ['Machine','Programs seen','Peak compilers','Sampled CPU seconds','Results used','Client won'],
      names.map((name,i)=>[name,fmt(r.seen[i]),fmt(r.peaks[i]),fmt(r.ticks[i]/100),
        result?fmt(result.places[i]):r.Phase==='first'||!r.verified?'—':fmt(i?0:r.run.size),result&&i?fmt(result.wins[i-1]):'—']));
    byId('load-busy').textContent='We saw 32 client compilers in '+fmt(r.allSlots)+' sampling intervals. The client met the 85% CPU requirement in '+fmt(r.clientBusy)+' full seconds. '+
      'All five machines registered compiler CPU use in '+fmt(r.allActive)+' full seconds. '+
      fmt(r.overlap)+' of '+fmt(r.seconds)+' full seconds met the simultaneous CPU requirement. '+fmt(r.late)+' late or partial samples.';
    byId('load-download').onclick=()=>{
      const csv=['Version,Route,Second,Machine,BoundedTicks,OtherTicks,PeakCompilers,OnTime,MeetsCPUThreshold'];
      r.samples.forEach((s,j)=>names.forEach((name,i)=>csv.push([r.run.side,r.Phase,j,name,s.active[i],s.extra[i],s.peak[i],s.bounded,s.busy].join(','))));
      saveCsv(csv,'cpu-'+(r.run.trial===1?'':'project-'+r.run.trial+'-')+r.run.side+'-'+r.Phase);
    };
  }
  select.value=String(all.length-1);
  select.onchange=display;
  display();
}
if(page==='sustained'){
  const available=data.loads.filter(load=>load.runs.length);
  const choice=byId('workload');
  const description=p=>fmt(p.size)+' programs · '+(p.records>1?p.records+' × ':'')+fmt(p.extra+2)+' fields · '+(p.optimization==='fast'?'speed':'size');
  choice.innerHTML=available.map(({profile:p})=>'<option value="'+p.trial+'">'+description(p)+'</option>').join('');
  choice.onchange=()=>{
    const {profile,runs}=available.find(load=>load.profile.trial===Number(choice.value));
    byId('workload-link').href='?tab=sustained&trial='+profile.trial;
    byId('load-rebuild').href='?tab=rebuilds&trial='+profile.trial;
    byId('load-rebuild').hidden=!runs.some(r=>r.replay);
    byId('workload-note').textContent='Each program parses '+(profile.records>1?fmt(profile.records)+' records, each with ':'')+fmt(profile.extra+2)+' typed fields. Zig optimizes for '+
      (profile.optimization==='fast'?'execution speed.':'small output files.');
    showLiveLoad(runs);
  };
  const queryTrial=Number(new URLSearchParams(location.search).get('trial'));
  choice.value=String(available.find(load=>load.profile.trial===queryTrial)?.profile.trial??available[0].profile.trial);
  choice.onchange();
  const costRows=available.flatMap(({profile,runs})=>{
    const refs=runs.map(r=>r.rows[0]).filter(r=>r.verified);
    if(refs.length!==2)return [];
    const cpu=refs.reduce((total,r)=>total+r.CPUUS,0)/2e6;
    return [['<a href="?tab=sustained&trial='+profile.trial+'">'+description(profile)+'</a>',fmt(cpu),fmt(cpu/profile.size)]];
  });
  byId('load-costs').innerHTML=table('Mean of two verified plain Zig builds per project.',
    ['Programs · fields · optimization','CPU seconds in total','CPU seconds per program'],costRows);
  const matched=available.filter(({profile})=>[1,7].includes(profile.trial));
  if(matched.length===2&&matched.every(({runs})=>runs.length===2&&runs.every(r=>r.result))){
    const [small,big]=matched.map(({runs})=>runs.reduce((sum,r)=>sum+r.rows[0].CPUUS,0)/2e6);
    byId('similar-work').hidden=false;
    byId('cost-distance').textContent='Plain Zig used '+fmt(big)+' CPU seconds for 309 large programs and '+fmt(small)+
      ' for 8,192 small ones, a difference of '+percent(Math.abs(big/small-1))+'. An individual large program used about '+
      short(big/309/(small/8192))+' times as much CPU on average.';
    byId('cost-split').innerHTML=table('One automatic build per version and project. CPU costs above are the mean of two plain builds per project.',
      ['Programs','Version','Supplied by workers','Worker share','Client won race'],
      matched.flatMap(({runs})=>runs.map(r=>['<a href="?tab=sustained&trial='+r.trial+'">'+fmt(r.size)+'</a>',
        labels[r.side],r.result.remote,percent(r.result.remote/r.size),r.result.wins.reduce((n,v)=>n+v,0)])));
  }
  byId('load-overview').innerHTML=table('Elapsed seconds and newly compiled programs accepted from workers.',
    ['Project','Version','Workers off','Automatic','Worker share'],available.flatMap(({profile,runs})=>
      runs.filter(r=>r.result).map(r=>[description(profile),labels[r.side],fmt(r.rows[2].WallUS/1e6),fmt(r.rows[3].WallUS/1e6),percent(r.result.remote/r.size)])));
}
if(page==='caveats'){
  const defaults=data.sustained.builds.filter(r=>r.automatic.Mode==='default');
  const wins=defaults.reduce((n,r)=>n+r.LocalOvertakes,0);
  const [before,after]=armNames.map(arm=>summary(defaults.filter(r=>r.automatic.Arm===arm)));
  byId('screen-cost').textContent='Across '+defaults.length+' builds with the usual settings, the client finished first in '+
    fmt(wins)+' recorded races against workers. Only the winning result counts. We do not know how much CPU time the workers spent on discarded work.';
  byId('screen-directory').textContent='The new version found '+after.worker+' cached results, all for supporting jobs. Looking up results through the gateway cost '+
    fmt(after.total('directory_sent_bytes')+after.total('directory_received_bytes'))+' bytes. Traffic for accepted jobs rose from '+
    fmt(before.total('WireSent')+before.total('WireReceived'))+' to '+fmt(after.total('WireSent')+after.total('WireReceived'))+' bytes. These were first builds of new code, separate from the clean checkouts in the main test.';
}
