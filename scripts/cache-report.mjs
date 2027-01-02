import {copyFileSync, existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync} from 'node:fs';
import {resolve} from 'node:path';
import {fileURLToPath} from 'node:url';
import {guides,languageTab} from './cache-guides.mjs';
import {roadmapTab,targetsTab} from './cache-roadmap.mjs';
import {changelogTab} from './cache-changelog.mjs';
import {readShare,results as shareResults,costs as shareCosts,every as shareEvery} from './cache-share.mjs';

const read = path => readFileSync(path, 'utf8');
const root = 'docs/reports/cache-discovery';
const phases = ['first','warm','fresh','edit'];
const fields = ('Trial Seed Phase ClientHits WorkerHits RemoteCompiles LocalCompiles Passes Retries Workers Sent Received WireSent WireReceived ' +
  'directory_requests directory_sent_bytes directory_received_bytes result_lookups result_fetches result_misses result_hits workers_requested ' +
  'WallUS CPUUS PeakKiB InBlocks OutBlocks').split(' ');

const arms = ['baseline', 'candidate'];
const jsonSizes = [48, 96, 192, 384, 768, 1024];
const directSizes=[80,160,320,640,960];
const sizes = [64, 128, 256, 512, ...jsonSizes,...directSizes];
const automaticFields = ['Arm','Mode','Programs','Pilot','Compiles','Hits'];
const count = n => Number.isSafeInteger(n) && n >= 0;
const exactKeys = (obj, keys) => obj && typeof obj === 'object' &&
  Object.keys(obj).length === keys.length && keys.every(k => Object.hasOwn(obj,k));

function validPlacement(r,side,size,pilot,mode='default',workload) {
  const e=r.automatic;
  const json=workload||jsonSizes.includes(size)||directSizes.includes(size);
  if (!exactKeys(e,json?[...automaticFields,'Workload']:automaticFields) ||
      (json && e.Workload!==(workload??(directSizes.includes(size)?'json-direct':'json'))) || e.Arm!==side || e.Mode!==mode ||
      e.Programs!==size || e.Pilot!==pilot) return false;
  for (const list of [e.Compiles,e.Hits]) {
    if (!Array.isArray(list) || list.length!==4 || !list.every(count)) return false;
  }
  const total=list=>list.reduce((n,v)=>n+v,0);
  return total(e.Compiles)===r.RemoteCompiles && total(e.Hits)===r.WorkerHits &&
    e.Compiles.filter((c,i)=>c>0 || e.Hits[i]>0).length===r.Workers;
}

function invalidCounts(r,size,side){
  return fields.some(k => k!=='Phase' && !count(r[k])) ||
    r.ClientHits+r.WorkerHits+r.RemoteCompiles+r.LocalCompiles+r.Passes !== size+6 ||
    r.Passes===size+6 || !r.WallUS || r.workers_requested>4 || r.Workers>r.workers_requested ||
    r.Workers>r.WorkerHits+r.RemoteCompiles || (!r.Workers && (r.WorkerHits || r.RemoteCompiles)) ||
    (r.Workers ? !r.WireSent || !r.WireReceived : r.Sent || r.Received || r.WireSent || r.WireReceived) ||
    (['first','fresh'].includes(r.Phase) && r.ClientHits) ||
    (side==='baseline' && r.directory_requests) ||
    (!r.directory_requests && (r.directory_sent_bytes || r.directory_received_bytes || r.result_lookups)) ||
    (!r.result_lookups && r.result_fetches) || r.result_misses>r.result_fetches ||
    r.result_hits>r.WorkerHits || (r.result_hits && !r.result_fetches);
}

// A timing is durable before output verification. Neither a failed attempt
// nor a partial batch can be promoted to a speed comparison.
const loadRoutes=['plain','historical','local','first'];
const pulseFields=['Ticks','ExtraTicks','Peak','Full','Scans','ElapsedMS'];
const timingFields=['Exit','WallUS','CPUUS','PeakKiB','InBlocks','OutBlocks'];
function machineSummary(r,size){
  const seen=Array.from({length:5},()=>new Set());
  let overlap=0, late=0, first=-1, last=-1, allActive=0, clientBusy=0, allSlots=0;
  const ticks=[0,0,0,0,0], peaks=[0,0,0,0,0], samples=[];
  const whileBusy=[0,0,0,0,0],busyByWorker=[0,0,0,0];
  if(!Array.isArray(r.Windows)||!r.Windows.length) throw Error('Missing processor data');
  for(const [index,w] of r.Windows.entries()){
    const start=index*1e6,end=start+1e6;
    if(!exactKeys(w,['StartUS','EndUS','Machines'])||!count(w.StartUS)||!count(w.EndUS)||
       w.StartUS<start||w.EndUS<=w.StartUS||!Array.isArray(w.Machines)||w.Machines.length!==5)
      throw Error('Expected five machines for each second');
    const active=[],extra=[],peak=[];
    for(const [i,s] of w.Machines.entries()){
      if(!exactKeys(s,[...pulseFields,'Seen'])||pulseFields.some(k=>!count(s[k]))||
        !s.Scans||s.Full>s.Scans||s.ElapsedMS<(i?650:950)||1000*s.ElapsedMS>w.EndUS-w.StartUS+1000||
        (s.Seen!==null&&!Array.isArray(s.Seen))) throw Error('Invalid CPU measurement');
      for(const n of s.Seen??[]){
        if(!count(n)||n>=size||seen[i].has(n)) throw Error('Invalid numbered program on machine '+i);
        seen[i].add(n);
      }
      active.push(s.Ticks);
      extra.push(s.ExtraTicks);
      peak.push(s.Peak);
      ticks[i]+=s.Ticks+s.ExtraTicks;
      peaks[i]=Math.max(peaks[i],s.Peak);
    }
    if(!['first','fresh'].includes(r.Phase)&&peak.slice(1).some(Boolean)) throw Error('Unexpected worker in local control');
    if(peak.some(Boolean)){
      if(first<0) first=index;
      last=index;
    }
    const bounded=w.EndUS<=end && r.WallUS>=end;
    if(!bounded)late++;
    if(bounded&&active.every(n=>n>0))allActive++;
    if(w.Machines[0].Full) allSlots++;
    const saturated=bounded&&active[0]>=2720;
    if(saturated){
      clientBusy++;
      let workers=0;
      for(let i=1;i<5;i++){
        if(active[i]>=50){busyByWorker[i-1]++;workers++}
      }
      whileBusy[workers]++;
    }
    const busy=saturated&&active.slice(1).every(n=>n>=50);
    if(busy)overlap++;
    samples.push({active,extra,peak,bounded,busy});
  }
  if((!['fresh','clean'].includes(r.Phase)&&!seen[0].size)||r.Windows.length<Math.floor(r.WallUS/1e6)) throw Error('Incomplete compiler trace');
  if(r.Phase==='clean'&&(seen.some(s=>s.size)||ticks.some(Boolean)||peaks.some(Boolean))) throw Error('Unexpected compiler during client restore');
  const seconds=first<0?0:Math.max(0,Math.min(last+1,Math.floor(r.WallUS/1e6))-first);
  return {ticks,peaks,seen:seen.map(s=>s.size),seconds,overlap,allActive,late,clientBusy,allSlots,whileBusy,busyByWorker,samples};
}

function timingRow(r,phase,check,size){
  if(!exactKeys(r,['Phase','Verified','Windows',...timingFields])||r.Phase!==phase||r.Verified!==false||
    timingFields.some(k=>!count(r[k]))||!r.WallUS||!r.CPUUS||!r.PeakKiB) throw Error('Missing or invalid '+phase+' baseline');
  if(check!==undefined&&(!exactKeys(check,['Verified'])||check.Verified!==phase||r.Exit!==0))
    throw Error('Output verification is missing or out of order');
  const {Windows,...timing}=r;
  return {...timing,verified:!!check,...machineSummary(r,size)};
}

export function liveTimings(text,side,size,trial,workload='json'){
  if(!arms.includes(side)||!count(size)||size===0||!count(trial)||!trial) throw Error('Unknown live workload');
  const events=text.trim().split('\n').map(line=>JSON.parse(line));
  if(!events.length||events.length>9) throw Error('Unexpected timing records');
  const rows=[];
  for(let i=0;i<Math.min(8,events.length);i+=2){
    const r=events[i], phase=loadRoutes[i/2], check=events[i+1];
    rows.push(timingRow(r,phase,check,size));
  }
  const run={side,size,trial,rows};
  if(events.length<9) return run;
  const o=events[8],auto=rows[3];
  const keys=[...fields,'automatic','Placement','LocalOvertakes','Overtaken'];
  if(!exactKeys(o,keys)||invalidCounts(o,size,side)||o.Phase!=='first'||o.Trial!==trial||
    o.Seed!==800000000+211*(trial-1)+97*Number((trial%2===1)===(side==='candidate'))||
    o.Retries||o.Passes||!validPlacement(o,side,size,true,'default',workload)||
    timingFields.slice(1).some(k=>o[k]!==auto[k])||typeof o.Placement!=='string'||
    o.Placement.length!==size||/[^L1234]/.test(o.Placement)||!Array.isArray(o.Overtaken)||
    o.Overtaken.length!==4||!o.Overtaken.every(count)||!count(o.LocalOvertakes)||
    o.Overtaken.reduce((a,b)=>a+b,0)!==o.LocalOvertakes) throw Error('Invalid automatic result');
  const places=[0,0,0,0,0];
  for(const c of o.Placement) places[c==='L'?0:Number(c)]++;
  const vms=places.slice(1),remote=size-places[0];
  if(places[0]>o.LocalCompiles||places[0]<o.LocalOvertakes||
     vms.some((n,i)=>n>o.automatic.Compiles[i]||(n&&!auto.seen[i+1]))) throw Error('Inconsistent live placements');
  const passes=vms.every(n=>n>0)&&remote*4>=size&&auto.seconds>=30&&2*auto.overlap>=auto.seconds;
  run.result={places,remote,passes,seed:o.Seed,origin:o.Placement,wins:o.Overtaken,hits:o.WorkerHits,misses:o.LocalCompiles+o.RemoteCompiles,
    action:o.WireSent+o.WireReceived,directory:o.directory_sent_bytes+o.directory_received_bytes};
  return run;
}

// A rebuild starts from exactly the same graph and seed. Count remote hits
// independently of new compilations, including results that lost an earlier race.
function reuse(o,row,run,workload){
  const {size,side,trial,result}=run;
  const clean=row.Phase==='clean';
  if(!exactKeys(o,[...fields,'automatic','Placement','LocalOvertakes'])||invalidCounts(o,size,side)||
    o.Phase!==row.Phase||o.Trial!==trial||o.Seed!==result.seed||o.Retries||o.Passes||
    !validPlacement(o,side,size,true,'default',workload)||timingFields.slice(1).some(k=>o[k]!==row[k])||
    !count(o.LocalOvertakes)||typeof o.Placement!=='string'||o.Placement.length!==size||
    (clean ? o.ClientHits!==size+6||o.workers_requested||o.directory_requests||/[^H]/.test(o.Placement)
           : /[^L1234a-dA-D]/.test(o.Placement))) throw Error('Invalid rebuild placement');
  const workers=Array.from({length:4},()=>({compiled:0,hits:0,found:0,same:0,other:0,client:0}));
  let local=0;
  for(const [i,c] of Array.from(o.Placement).entries()){
    if(c==='L'){local++;continue}
    if(c==='H')continue;
    if(c<='4'){workers[Number(c)-1].compiled++;continue}
    const index='abcd'.indexOf(c.toLowerCase()),w=workers[index];
    w.hits++;
    if(c===c.toUpperCase()) w.found++;
    const from=result.origin[i];
    if(from==='L') w.client++;
    else if(Number(from)===index+1) w.same++;
    else w.other++;
  }
  const total=key=>workers.reduce((sum,w)=>sum+w[key],0);
  const found=total('found'),hits=total('hits');
  if(o.LocalOvertakes>local||local>o.LocalCompiles||local&&!row.seen[0]||found>o.result_hits||
    hits-found>o.WorkerHits-o.result_hits||o.result_hits+o.result_misses>o.result_fetches||
    workers.some((w,i)=>w.hits>o.automatic.Hits[i]||w.compiled>o.automatic.Compiles[i]||w.compiled&&!row.seen[i+1]))
    throw Error('Numbered rebuilds disagree with worker counters');
  return {outcomes:o.Placement,local,workers,hits,found,compiled:total('compiled'),same:total('same'),other:total('other'),
    client:total('client'),overtakes:o.LocalOvertakes,allHits:o.ClientHits+o.WorkerHits,misses:o.LocalCompiles+o.RemoteCompiles,
    activity:o.workers_requested,lookups:o.result_lookups,fetches:o.result_fetches,stale:o.result_misses,
    reused:o.result_hits,action:o.WireSent+o.WireReceived,directory:o.directory_sent_bytes+o.directory_received_bytes};
}

export function rebuildTimings(text,run,workload){
  if(!run?.result) throw Error('The original automatic build is required');
  return rebuildEvents(text.trim().split('\n').map(line=>JSON.parse(line)),run,workload);
}

function rebuildEvents(events,run,workload){
  const rows=[];
  if(events.length>10) throw Error('Extra rebuild evidence');
  for(const [i,phase] of [[0,'plain'],[2,'local'],[4,'fresh'],[7,'clean']]){
    if(i>=events.length) break;
    const row=timingRow(events[i],phase,events[i+(i<4?1:2)],run.size);
    if(i>=4&&i+1<events.length) row.reuse=reuse(events[i+1],row,run,workload);
    rows.push(row);
  }
  return rows;
}

// This experiment inspects worker files before automatic scheduling. Do not
// mix its observations with the timing runs that left the stores untouched.
export function inventoryTimings(text,run,workload){
  if(!run?.result) throw Error('Missing original build for worker inventory');
  const events=text.trim().split('\n').map(line=>JSON.parse(line));
  const [snapshot]=events.splice(4,1);
  const rows=rebuildEvents(events,run,workload);
  if(snapshot===undefined)return {rows};
  if(events.length===4&&exactKeys(snapshot,['Incomplete'])&&snapshot.Incomplete===run.side)
    return {rows,incomplete:true};
  if(!exactKeys(snapshot,['Trial','Seed','Arm','InventoryUS','Stores'])||
    snapshot.Trial!==run.trial||snapshot.Seed!==run.result.seed||snapshot.Arm!==run.side||
    !count(snapshot.InventoryUS)||!snapshot.InventoryUS||!Array.isArray(snapshot.Stores)||
    snapshot.Stores.length!==4||snapshot.Stores.some(s=>typeof s!=='string'||s.length!==run.size||/[^+!-]/.test(s)))
    throw Error('Invalid worker inventory');
  if(!rows[2]?.verified)return {rows,snapshot};
  return {rows,snapshot,recovery:copyRecovery(snapshot.Stores,run.result.origin,rows[2].reuse.outcomes)};
}

// A program can exist on several workers. Credit a recovery only when the
// worker that supplied the accepted hit was itself a verified holder.
export function copyRecovery(stores,origin,outcomes){
  const r={available:0,multiple:0,priorClient:0,served:0,local:0,remote:0,other:0,unseen:0,invalid:0,missing:0,copies:0};
  for(const [i,c] of Array.from(outcomes).entries()){
    const holder='abcd'.indexOf(c.toLowerCase());
    let copies=0;
    for(const store of stores){
      if(store[i]==='+')copies++;
      else if(store[i]==='!')r.invalid++;
      else r.missing++;
    }
    if(!copies){
      if(holder>=0)r.unseen++;
      continue;
    }
    r.copies+=copies;
    r.available++;
    if(copies>1)r.multiple++;
    if(origin[i]==='L')r.priorClient++;
    if(c==='L')r.local++;
    else if(holder<0)r.remote++;
    else if(stores[holder][i]==='+')r.served++;
    else r.other++;
  }
  return r;
}

// A new shape is declared before measurement. The journal itself can never
// change the expected number of programs or turn a diagnostic into a default.
export function loadProfiles(text){
  return text.trim().split('\n').map((line,index)=>{
    const profile=JSON.parse(line);
    const {trial,size,extra,optimization,records=1}=profile;
    const keys=['trial','size','extra','optimization'];
    if(trial>8||Object.hasOwn(profile,'plan')){
      const fields=['hypothesis','alternative','change','controls','metric','prediction','contrary','analysis'];
      const plan=profile.plan;
      if(!exactKeys(plan,fields)||fields.some(k=>typeof plan[k]!=='string'||!plan[k].trim())||
        plan.prediction.trim()===plan.contrary.trim()) throw Error('Invalid experiment plan for trial '+trial);
      keys.push('plan');
    }
    if(Object.hasOwn(profile,'records'))keys.push('records');
    if(!exactKeys(profile,keys)||!count(records)||!records||(records>1&&!extra)||
        trial!==index+1||!count(size)||!size||!count(extra)||!['small','fast'].includes(optimization))
      throw Error('Invalid live workload '+(index+1));
    return {trial,size,extra,optimization,records,workload:'json'+(extra?'-'+extra:'')+(optimization==='fast'?'-fast':'')+(records===1?'':'-x'+records),
      order:trial%2===1?arms:[...arms].reverse()};
  });
}

export function sourceProfiles(workloads,text){
  const profiles=loadProfiles(workloads);
  const rows=text.trim().split('\n').map(line=>JSON.parse(line));
  if(rows.length!==profiles.length) throw Error('Missing source inventory');
  const keys='Trial Programs Records Fields MinBytes MaxBytes LinesPerFile ProgramBytes SourceFiles SourceBytes SourceLines'.split(' ');
  return profiles.map((p,i)=>{
    const s=rows[i];
    if(!exactKeys(s,keys)||keys.some(k=>!count(s[k])||!s[k])||s.Trial!==p.trial||s.Programs!==p.size||
      s.Records!==p.records||s.Fields!==p.extra+2||s.ProgramBytes<s.MinBytes*p.size||s.ProgramBytes>s.MaxBytes*p.size||
      s.SourceFiles<p.size||s.SourceBytes<s.ProgramBytes||s.SourceLines<s.LinesPerFile*p.size)
      throw Error('Invalid source inventory for trial '+p.trial);
    return {...p,source:s};
  });
}

// Read only the public numeric counters and the explicitly enumerated fields.
// The four VM positions are anonymous and apply only within this experiment.
export function trialRows(source, side, route, size=8, pilot=false) {
  const natural=route==='natural';
  if (!arms.includes(side) || (natural ? !sizes.includes(size) :
      !['control','remote','fleet'].includes(route) || size!==8 || pilot)) {
    throw Error('Unknown study or workload');
  }
  const keys=natural ? [...fields,'automatic'] : fields;
  const rows = source.trim().split('\n').map(line => JSON.parse(line));
  if (rows.length % 4 || rows.length > 400 || (pilot && rows.length!==8)) {
    throw Error('Expected four phases per trial, two pilot trials or up to 100 measured trials');
  }
  rows.forEach((r,i) => {
    const trial = Math.floor(i/4)+1;
    const base = natural ? 130000000+size*100000+trial*211+(pilot?50000:0) :
      (route==='remote'?79700000:70000000)+trial*194;
    const seed = base+((trial%2===1) === (side==='candidate') ? 97 : 0);
    if (!exactKeys(r,keys) || invalidCounts(r,size,side) ||
        r.Trial !== trial || r.Seed !== seed || r.Phase !== phases[i%4] ||
        (natural && !validPlacement(r,side,size,pilot))) {
      throw Error(route+' '+side+' invalid observation at line '+(i+1));
    }
  });
  return rows;
}

// A passing screen only authorizes CPU confirmation. This format cannot
// represent a confirmed cohort or a single measured pair.
export function sustainedScreen(source) {
  const sizes=[512,1024,2048,4096,1024];
  const rows=source.trim().split('\n').map(line=>JSON.parse(line));
  if(rows.length%2 || rows.length>2*sizes.length) throw Error('Expected complete sustained pilot pairs');
  const keys=[...fields,'automatic','Placement','LocalOvertakes'];
  let confirm=false;
  const builds=rows.map((r,i)=>{
    const k=Math.floor(i/2), j=i%2, size=sizes[k], side=arms[(k+j)%2];
    const mode=k===4?'j64':'default';
    if(!exactKeys(r,keys) || invalidCounts(r,size,side) || r.Phase!=='first' ||
       r.Trial!==k+1 || r.Seed!==600000000+211*k+97*j || r.Passes || r.Retries ||
       !validPlacement(r,side,size,true,mode,'json') || !count(r.LocalOvertakes) ||
       typeof r.Placement!=='string' || r.Placement.length!==size || /[^L1234]/.test(r.Placement))
      throw Error('Invalid sustained pilot at line '+(i+1));
    const places=[0,0,0,0,0];
    for(const c of r.Placement) places[c==='L'?0:Number(c)]++;
    const [local,...vms]=places, remote=size-local;
    if(local>r.LocalCompiles || r.LocalOvertakes>local || vms.some((n,p)=>n>r.automatic.Compiles[p]))
      throw Error('Inconsistent numbered program counts');
    const passes=mode==='default' && vms.every(n=>n>0) && remote*4>=size;
    return {...r,local,vms,remote,passes};
  });
  for(let i=0;i<builds.length;i+=2){
    if(confirm) throw Error('Unexpected pilot after a joint pass');
    confirm=builds[i].passes && builds[i+1].passes;
  }
  return {builds,confirm,rejected:!confirm && builds.length>=8};
}

// Reservations and cache hits alone are insufficient. Both workers must
// compile in the same first build, even if the other trial stayed local.
function distributed(rows) {
  const first=rows.filter(r=>r.Phase==='first');
  return first.some(r=>r.automatic.Compiles.filter(n=>n>0).length>=2) &&
    first.filter(r=>r.RemoteCompiles>0).length*2>=first.length &&
    rows.some(r=>r.Phase==='fresh' && r.Workers>0);
}

// Retain every failed pilot and choose the first qualifying size. Reject a
// mismatched pair, a skipped attempt or a subsequent change of workload.
export function naturalStudy(files) {
  const pilots=[];
  const natural={baseline:[],candidate:[]};
  const pending=new Set(files.keys());
  function pair(prefix,size,pilot) {
    const result={};
    for(const arm of arms) {
      const name=prefix+'-'+arm+'.jsonl';
      if (!pending.delete(name)) throw Error('Missing '+name);
      result[arm]=trialRows(files.get(name),arm,'natural',size,pilot);
    }
    return result;
  }
  let selected;
  for(const size of sizes) {
    const prefix='pilot-'+size;
    if(!arms.some(arm=>pending.has(prefix+'-'+arm+'.jsonl'))) break;
    const sample=pair(prefix,size,true);
    pilots.push({size,...sample});
    if(arms.every(arm=>distributed(sample[arm]))) {
      selected=size;
      break;
    }
  }
  let naturalStatus='pilots';
  if(arms.some(arm=>pending.has('natural-'+arm+'.jsonl'))) {
    if(!selected) throw Error('Both pilot arms must demonstrate automatic distribution');
    Object.assign(natural,pair('natural',selected,false));
    const n=natural.baseline.length;
    if(n!==natural.candidate.length || n%40) throw Error('Publish complete matching blocks of ten trials');
    for(const arm of arms) {
      const rows=natural[arm];
      if(!rows.some(r=>r.Trial<=5 && r.Phase==='first' && r.RemoteCompiles>0)) {
        throw Error(arm+' failed the first five trials');
      }
      if(!distributed(rows)) throw Error(arm+' did not demonstrate automatic distribution');
    }
    naturalStatus=n===400?'complete':'incomplete';
  }
  if(pending.size) throw Error('Unexpected or out-of-order pilot or cohort file');
  return {pilots,natural,naturalStatus};
}

// Only materialize the two fresh-client diagnostics and their numeric metrics.
export function placement(rows) {
  return Object.fromEntries(['scarce','only-B'].map(phase=>{
    const matches=rows.filter(r=>r.phase===phase);
    const objects=matches[0]?.objects;
    if(matches.length!==1 || objects?.length!==2) throw Error('Missing placement for '+phase);
    const caseRows=['add','mul'].map(name=>{
      const obj=objects.find(o=>o.name===name);
      if(obj?.event!=='remote' || !['A','B'].includes(obj.worker) || typeof obj.cached!=='boolean' ||
         ![obj.sent_bytes,obj.wire_sent_bytes,obj.wire_received_bytes].every(v=>Number.isSafeInteger(v)&&v>=0))
        throw Error('Invalid placement for '+name);
      return {name,worker:obj.worker,hit:obj.cached,source:obj.sent_bytes,wire:obj.wire_sent_bytes+obj.wire_received_bytes};
    });
    return [phase,caseRows];
  }));
}

export function scaleTable(report) {
  const section=report.split('### Matching with simulated enrollment\n')[1]?.split('\n### ')[0];
  if(!section) throw Error('Missing simulated enrollment section');
  const results=section.split('\n').filter(s=>/^\| \d/.test(s)).map(s=>{
    const [positions,samples,median,bytes,allocations]=s.split('|').slice(1,-1).map(x=>x.trim());
    const ns=samples.split(', ').map(Number);
    const count=Number(positions.replaceAll(',',''));
    if(ns.length!==3 || ns.some(n=>!Number.isFinite(n)||n<=0) || ns.sort((a,b)=>a-b)[1]!==Number(median) ||
       ![count,Number(bytes),Number(allocations)].every(x=>Number.isSafeInteger(x)&&x>0)) throw Error('Bad simulated measurement');
    return {count,ns,median:Number(median),bytes:Number(bytes),allocations:Number(allocations)};
  });
  if(results.map(r=>r.count).join(',')!=='2,10000,100000,1000000,10000000,100000000,1000000000')
    throw Error('Unexpected simulated enrollment sizes');
  return results;
}

export function directoryTable(csv) {
  const [header,...rows]=csv.trim().split('\n');
  if(header!=='experiment,range_or_copies,run,iterations,ns_per_lookup,records,requests,heap_bytes,allocations')
    throw Error('Unknown directory measurements');
  const samples={range:{},copies:{}};
  for(const row of rows){
    const [type,...fields]=row.split(',');
    const [size,run,iterations,ns,records,pages,bytes,allocs]=fields.map(Number);
    if(!Object.hasOwn(samples,type)||fields.length!==8||!fields.every(n=>Number.isSafeInteger(+n)&&+n>0)||
      iterations!==200||records!==(type==='range'?3:size)||pages!==1+Math.floor(records/16))
      throw Error('Invalid directory sample');
    const group=samples[type][size]??=[];
    if(group.length+1!==run) throw Error('Missing or duplicate directory run');
    group.push({ns,records,pages,bytes,allocs});
  }
  for(const group of Object.values(samples)) {
    if(!Object.keys(group).length||Object.values(group).some(list=>list.length!==3)) throw Error('Incomplete directory samples');
  }
  return samples;
}

export function build() {
  const revisions=JSON.parse(read(root+'/revisions.json'));
  if (Object.entries(revisions).some(([k,v])=>!['baseline','candidate'].includes(k)||typeof v!=='string'||!/^\w{40}$/.test(v)||/[^a-f0-9]/.test(v))) throw Error('Invalid revisions');
  const files=new Map(readdirSync(root).filter(name=>/^(pilot|natural)-/.test(name))
    .map(name=>[name,read(root+'/'+name)]));
  const data={revisions,...naturalStudy(files),placement:['before','after'].map(arm=>placement(JSON.parse(read(root+'/'+arm+'.json')))),
    scale:scaleTable(read('docs/reports/routing.md')),lookup:directoryTable(read('docs/reports/result-directory.csv'))};
  if(data.scale.some(r=>!data.lookup.range[r.count])) throw Error('Missing directory range');
  for(const route of ['fleet','control','remote']) {
    data[route]={};
    for(const arm of arms) {
      const path=root+'/'+route+'-'+arm+'.jsonl';
      if (!existsSync(path)) continue;
      if (!revisions[arm]) throw Error('Missing revision for '+path);
      data[route][arm]=trialRows(read(path),arm,route);
    }
    if ((data[route].candidate?.length||0) > (data[route].baseline?.length||0)) throw Error('Unpaired candidate data');
  }
  if (!data.fleet.baseline) throw Error('No primary results');
  const pilot=root+'/sustained.jsonl';
  data.sustained=sustainedScreen(read(pilot));
  const pending=new Set(readdirSync(root).filter(p=>/^(observed|replay|inventory)-.*\.jsonl$/.test(p)));
  data.loads=sourceProfiles(read(root+'/workloads.jsonl'),read(root+'/source-sizes.jsonl')).map(profile=>{
    const {trial,size,workload,order}=profile;
    const runs=[];
    for(const side of order){
      const name='observed-'+trial+'-'+side+'.jsonl';
      if(!pending.delete(name))continue;
      if(side!==order[0]&&!runs[0]?.result) throw Error('Missing earlier automatic build');
      runs.push(liveTimings(read(root+'/'+name),side,size,trial,workload));
    }
    for(const side of [...order].reverse()){
      const name='replay-'+trial+'-'+side+'.jsonl';
      if(!pending.delete(name)) continue;
      if(!runs[1]?.result||side===order[0]&&!runs[1].replay?.[3]?.verified)
        throw Error('Earlier comparison is incomplete');
      const run=runs.find(r=>r.side===side);
      run.replay=rebuildTimings(read(root+'/'+name),run,workload);
    }
    for(const side of [...order].reverse()){
      const name='inventory-'+trial+'-'+side+'.jsonl';
      if(!pending.delete(name))continue;
      if(![5,7].includes(trial)||!runs[1]?.result||side===order[0]&&!runs[1].inventory?.rows[3]?.verified)
        throw Error('Unregistered or out-of-order worker inventory');
      const run=runs.find(r=>r.side===side);
      run.inventory=inventoryTimings(read(root+'/'+name),run,workload);
    }
    return {profile,runs};
  });
  if(!data.loads[0]?.runs[0]?.result||pending.size) throw Error('Missing baseline or unknown workload');
  const share=readShare();
  return read('docs/assets/cache-report.html')
    .replace('<!--gust-->',()=>read('docs/assets/logo-dark.svg'))
    .replace('<!--languages-->',()=>languageTab())
    .replace('<!--roadmap-->',()=>roadmapTab())
    .replace('<!--targets-->',()=>targetsTab())
    .replace('<!--changelog-->',()=>changelogTab())
    .replace('<!--share-results-->',()=>shareResults(share))
    .replace('<!--share-costs-->',()=>shareCosts(share))
    .replace('<!--share-every-->',()=>shareEvery(share))
    .replace('/*study*/',()=>read('scripts/cache-study.js'))
    .replace('/*routing*/',()=>read('scripts/cache-routing.js'))
    .replace('/*render*/',()=>['render','sustained','architecture','scheduling','rebuilds','languages'].map(name=>read('scripts/cache-'+name+'.js')).join('\n'))
    .replace('/*observations*/',()=>JSON.stringify({...data,languages:guides().map(g=>g.name)}));
}

if (process.argv[1] && resolve(process.argv[1])===fileURLToPath(import.meta.url)) {
  const output=process.argv[2];
  if(!output) throw Error('Supply an output directory');
  const html=build();
  mkdirSync(output,{recursive:true});
  writeFileSync(resolve(output,'index.html'),html);
  copyFileSync('docs/assets/preview.png',resolve(output,'preview.png'));
}
