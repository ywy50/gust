// Both measured views use the same generated source counts and definitions.
function parserTitle(p){
  return fmt(p.size)+' programs · '+fmt(p.source.LinesPerFile)+' lines each';
}

function recordSize(p){
  return p.records===1?'1 record · '+fmt(p.extra+2)+' fields':fmt(p.records)+' records · '+fmt(p.extra+2)+' fields each';
}

function parserTask(p){
  const record=p.records===1?'one JSON record':'each of '+fmt(p.records)+' JSON records';
  const checks=p.extra?' and '+fmt(p.extra)+' measurements. It checks their weighted sum.':'.';
  return 'Each executable parses '+record+'. Each record has '+fmt(p.extra+2)+
    ' fields including a seed and a program number'+checks+
    ' Zig optimizes for '+(p.optimization==='fast'?'faster execution.':'smaller binaries.');
}

function parserSources(p){
  const s=p.source;
  const bytes=s.MinBytes===s.MaxBytes?fmt(s.MinBytes):fmt(s.MinBytes)+'–'+fmt(s.MaxBytes);
  return table('Source files before compilation, regenerated from both original inputs.',
    ['Source','Files','Lines','Bytes'],[
      ['One program','1',fmt(s.LinesPerFile),bytes],
      ['All numbered programs',fmt(p.size),fmt(s.LinesPerFile*p.size),fmt(s.ProgramBytes)],
      ['Project including shared code',fmt(s.SourceFiles),fmt(s.SourceLines),fmt(s.SourceBytes)]
    ]);
}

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
    'With the usual settings, workers supplied '+describe(old)+' programs without discovery and '+describe(current)+' with discovery.';
  byId('screen-answer').innerHTML='<b>'+answer+'</b> '+result+' The computer running the build, called the client, compiled the rest.';
  const comparison=[];
  for(let i=0;i<normal.length;i+=2){
    const n=normal[i].automatic.Programs;
    const counts=armNames.map(arm=>normal.slice(i,i+2).find(r=>r.automatic.Arm===arm).remote);
    comparison.push([fmt(n),fmt(n/4),...counts.map(fmt)]);
  }
  byId('screen-sizes').innerHTML=table('New programs the build accepted from workers. Each row is one build per version.',
    ['Programs','Required',labels.baseline,labels.candidate],comparison);
  byId('screen-diagnostic').hidden=!wider.length;
  if(wider.length){
    const shares=wider.map(r=>fmt(r.remote)+' of '+fmt(r.automatic.Programs)+' ('+percent(r.remote/r.automatic.Programs)+')');
    byId('screen-wide').textContent='Without discovery, Gust used '+shares[0]+' programs from workers. With discovery, Gust used '+shares[1]+'.';
  }
  const name=r=>[fmt(r.automatic.Programs)+(r.automatic.Mode==='j64'?' · -j64':''),labels[r.automatic.Arm]];
  byId('screen-machines').innerHTML=table('Accepted programs by machine in run order. Workers 1 to 4 are four different virtual machines.',
    ['Programs','Version','Client','Worker 1','Worker 2','Worker 3','Worker 4'],
    builds.map(r=>[...name(r),fmt(r.local),...r.vms]));
  byId('screen-work').innerHTML=table('Reused and compiled jobs include the six supporting jobs. Local wins count numbered programs only.',
    ['Programs','Version','Local wins','Reused','Compiled','Elapsed','Average client CPU'],
    builds.map(r=>[...name(r),fmt(r.LocalOvertakes),r.WorkerHits,fmt(r.RemoteCompiles+r.LocalCompiles),fmt(r.WallUS/1e6)+' seconds',percent(r.CPUUS/r.WallUS/32)]));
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
  const tools=['Plain Zig 0.17.1','Gust before workers · 03b9bdea','Gust, workers off','Gust, automatic'];
  const all=runs.flatMap(run=>run.rows.map((r,i)=>({...r,run,tool:tools[i],route:i})));
  const ready=runs.filter(run=>run.result);
  const timing=r=>r?(r.verified?fmt(r.WallUS/1e6)+' seconds':'Unverified'):'—';
  byId('load-answer').textContent=ready.length===0?
    'We are measuring the baselines. We do not have a verified automatic build to compare yet.':
    ready.length===1?'One version has a verified comparison. The second is pending.':
    ready.every(r=>!r.result.remote&&!r.result.hits&&!r.rows[3].seen.slice(1).some(Boolean))?
    'Both versions ran all '+fmt(ready[0].size)+' programs on the client. Workers supplied no results, so any timing difference cannot be attributed to worker compilation.':
    ready.every(r=>r.rows[3].WallUS<r.rows[2].WallUS)?'Both versions finished sooner with workers on. One build each cannot tell us why.':
    ready.every(r=>r.rows[3].WallUS>=r.rows[2].WallUS)?'Neither version finished sooner with workers on.':'One version finished sooner with workers on, and the other did not.';
  const against=(run,i)=>{
    const change=run.rows[3].WallUS/run.rows[i].WallUS-1;
    return percent(Math.abs(change))+(change>0?' longer':' less time');
  };
  const sum=list=>list.reduce((n,v)=>n+v,0);
  const outcome=(name,show)=>[name,...armNames.map(arm=>{
    const run=ready.find(r=>r.side===arm);
    return run?show(run):'—';
  })];
  byId('load-outcomes').innerHTML=table('What changed with workers on.',['',labels.baseline,labels.candidate],[
    outcome('Compared with workers off',run=>against(run,2)),
    outcome('Compared with plain Zig',run=>against(run,0)),
    outcome('Programs that came from workers',run=>fmt(run.result.remote)+' of '+fmt(run.size)),
    outcome('Programs we saw workers compiling',run=>fmt(sum(run.rows[3].seen.slice(1)))),
    outcome('Races the client won against a worker',run=>fmt(sum(run.result.wins))),
    outcome('Seconds meeting all five CPU targets',run=>fmt(run.rows[3].overlap)+' of '+fmt(run.rows[3].seconds))
  ]);
  byId('load-accounting').hidden=!ready.length;
  byId('busy-workers').hidden=!ready.length;
  byId('busy-count').innerHTML=table('Seconds with the client busy, grouped by how many workers qualified at once.',
    ['Version','Busy seconds','None','One','Two','Three','All four'],
    ready.map(r=>[labels[r.side],r.rows[3].clientBusy,...r.rows[3].whileBusy]));
  byId('busy-time').innerHTML=table('Seconds each worker met the requirement during those busy seconds. The same second can count for several workers.',
    ['Version','Worker 1','Worker 2','Worker 3','Worker 4'],ready.map(r=>[labels[r.side],...r.rows[3].busyByWorker]));
  byId('load-transfers').innerHTML=table('Whole automatic build, including the six supporting jobs.',
    ['Version','Hits','Misses','Worker traffic (bytes)','Lookup traffic (bytes)'],ready.map(({side,result:r})=>[labels[side],fmt(r.hits),fmt(r.misses),fmt(r.action),fmt(r.directory)]));
  byId('load-times').innerHTML=table('Elapsed time for one build. Each version uses the same code for all four rows.',
    ['How the project was built',labels.baseline,labels.candidate],tools.map((name,i)=>[name,...armNames.map(arm=>timing(runs.find(r=>r.side===arm)?.rows[i]))]));
  byId('load-resources').innerHTML=table('Client CPU includes child processes. Peak memory is the largest reported resident set.',
    ['Version','Route','CPU seconds','Peak memory (KiB)','Input blocks','Output blocks'],
    all.map(r=>[labels[r.run.side],r.tool,fmt(r.CPUUS/1e6),fmt(r.PeakKiB),fmt(r.InBlocks),fmt(r.OutBlocks)]));
  const names=['Client','Worker 1','Worker 2','Worker 3','Worker 4'];
  let {run:{side},route}=all.at(-1);
  function display(){
    const r=all.find(r=>r.run.side===side&&r.route===route);
    byId('load-download').disabled=!r;
    if(!r){
      byId('machine-lines').innerHTML='';
      byId('load-cpu').innerHTML='';
      byId('load-download').onclick=null;
      byId('load-busy').textContent='No measurements yet for this version and build setting.';
      return;
    }
    const result=r.Phase==='first'?r.run.result:null;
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
  pills('load-version','Which version of Gust?',runs.map(r=>[r.side,labels[r.side]]),side);
  pills('load-route','How was it built?',tools.slice(0,Math.max(...runs.map(r=>r.rows.length))).map((name,i)=>[i,name]),route);
  byId('load-version').onchange=({target})=>{side=target.value;display()};
  byId('load-route').onchange=({target})=>{route=Number(target.value);display()};
  display();
}
if(page==='sustained'){
  const available=data.loads.filter(load=>load.runs.length);
  const title=parserTitle,exact=recordSize;
  const verified=available.flatMap(({runs})=>runs.filter(r=>r.result));
  const faster=verified.filter(r=>r.rows[3].WallUS<r.rows[2].WallUS).length;
  const unused=verified.filter(r=>!r.result.remote).length;
  const best=verified.reduce((a,b)=>b.result.remote/b.size>a.result.remote/a.size?b:a,verified[0]);
  byId('load-verdict').innerHTML='<b>'+faster+' of '+verified.length+' builds took less time with workers enabled.</b> '+
    'Workers supplied no programs in '+unused+' of the '+verified.length+' builds. Their highest share was '+
    percent(best.result.remote/best.size)+' ('+fmt(best.result.remote)+' of '+fmt(best.size)+' programs).';
  function choose(trial,jump){
    const {profile,runs}=available.find(load=>load.profile.trial===trial);
    byId('load-name').textContent=title(profile);
    byId('workload-link').href='?tab=sustained&trial='+profile.trial;
    byId('load-rebuild').href='?tab=rebuilds&trial='+profile.trial;
    byId('load-rebuild').hidden=!runs.some(r=>r.replay?.[2]?.verified);
    byId('load-copies').hidden=!runs.some(r=>r.inventory?.recovery);
    byId('load-rebuild').textContent='Check how many of these same worker programs came back from cache';
    byId('workload-note').textContent=parserTask(profile);
    byId('load-source').innerHTML=parserSources(profile);
    const seconds=(run,index)=>(run.rows[index].WallUS/1e6).toFixed(2)+' seconds';
    const change=run=>{
      const delta=run.rows[3].WallUS/run.rows[2].WallUS-1;
      return Math.abs(delta)<.0005?'Under 0.05%':short(100*Math.abs(delta))+'% '+(delta>0?'longer':'less time');
    };
    byId('load-overview').innerHTML='<thead><tr>'+['Project','Measure',...armNames.map(arm=>labels[arm])]
      .map(name=>'<th scope="col">'+name+'</th>').join('')+'</tr></thead>'+available.map(load=>{
      const p=load.profile,chosen=p.trial===trial;
      const metric=(name,show)=>'<th scope="row">'+name+'</th>'+armNames.map(arm=>{
        const run=load.runs.find(r=>r.side===arm&&r.result);
        return '<td>'+(run?show(run):'Pending')+'</td>';
      }).join('')+'</tr>';
      return '<tbody'+(chosen?' class="key-row"':'')+'><tr><th scope="rowgroup" rowspan="4"><button class="project-button" value="'+p.trial+'" aria-pressed="'+chosen+'">'+title(p)+
        '</button><span>'+exact(p)+'</span></th>'+metric('Workers off',run=>seconds(run,2))+
        '<tr>'+metric('Automatic',run=>seconds(run,3))+
        '<tr class="delta">'+metric('Time change',change)+
        '<tr>'+metric('From workers',run=>fmt(run.result.remote)+' of '+fmt(run.size)+' programs')+'</tbody>';
    }).join('');
    showLiveLoad(runs);
    if(jump) byId('load-project').scrollIntoView();
  }
  byId('load-overview').onclick=({target})=>{
    const button=target.closest('button');
    if(button) choose(Number(button.value),true);
  };
  const queryTrial=Number(new URLSearchParams(location.search).get('trial'));
  choose((available.find(load=>load.profile.trial===queryTrial)??available[0]).profile.trial);
  const costRows=available.flatMap(({profile,runs})=>{
    const refs=runs.map(r=>r.rows[0]).filter(r=>r.verified);
    if(refs.length!==2)return [];
    const cpu=refs.reduce((total,r)=>total+r.CPUUS,0)/2e6;
    return [['<a href="?tab=sustained&trial='+profile.trial+'">'+title(profile)+'</a>',exact(profile),fmt(cpu),fmt(cpu/profile.size)]];
  });
  byId('load-costs').innerHTML=table('Mean of two verified plain Zig builds per project.',
    ['Project','Contents','CPU seconds in total','CPU seconds per program'],costRows);
  const matched=available.filter(({profile})=>[1,7].includes(profile.trial));
  if(matched.length===2&&matched.every(({runs})=>runs.length===2&&runs.every(r=>r.result))){
    const [small,big]=matched.map(({runs})=>runs.reduce((sum,r)=>sum+r.rows[0].CPUUS,0)/2e6);
    byId('similar-work').hidden=false;
    byId('cost-distance').textContent='Plain Zig used '+fmt(big)+' CPU seconds for 309 programs of 267 lines each and '+fmt(small)+
      ' for 8,192 programs of 9 lines each, a difference of '+percent(Math.abs(big/small-1))+'. One 267-line program used about '+
      short(big/309/(small/8192))+' times as much CPU on average.';
    byId('cost-split').innerHTML=table('One automatic build per version and project. CPU costs above are the mean of two plain builds per project.',
      ['Programs','Version','Supplied by workers','Worker share','Client won race'],
      matched.flatMap(({runs})=>runs.map(r=>['<a href="?tab=sustained&trial='+r.trial+'">'+fmt(r.size)+'</a>',
        labels[r.side],r.result.remote,percent(r.result.remote/r.size),r.result.wins.reduce((n,v)=>n+v,0)])));
  }
}
if(page==='caveats'){
  const wide=data.loads.find(l=>l.profile.trial===8);
  const [old,current]=armNames.map(side=>wide.runs.find(r=>r.side===side).result);
  const bytes=r=>r.action+r.directory;
  byId('parser-cost').textContent='Building 8,192 new Zig programs that each parse a 66-field JSON record used '+
    fmt(bytes(old))+' bytes before discovery and '+fmt(bytes(current))+' bytes with it ('+fmt(bytes(current)/bytes(old))+
    '×). Directory messages alone used '+fmt(current.directory)+' bytes. All '+fmt(current.hits)+
    ' hits were supporting jobs.';
  const defaults=data.sustained.builds.filter(r=>r.automatic.Mode==='default');
  const wins=defaults.reduce((n,r)=>n+r.LocalOvertakes,0);
  const [before,after]=armNames.map(arm=>summary(defaults.filter(r=>r.automatic.Arm===arm)));
  byId('screen-cost').textContent='Each version built 512, 1,024, 2,048 and 4,096 programs once with the usual settings. Across these '+defaults.length+' builds, the client finished first in '+
    fmt(wins)+' recorded races against workers. Only the winning result counts. We do not know how much CPU time the workers spent on discarded work.';
  byId('screen-directory').textContent='With discovery, Gust found '+after.worker+' cached results, all for supporting jobs. Looking up results through the gateway cost '+
    fmt(after.total('directory_sent_bytes')+after.total('directory_received_bytes'))+' bytes. Traffic for accepted jobs rose from '+
    fmt(before.total('WireSent')+before.total('WireReceived'))+' bytes to '+fmt(after.total('WireSent')+after.total('WireReceived'))+' bytes. These were first builds of new code, separate from the clean checkouts in the main test.';
}
