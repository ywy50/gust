// Import only complete journal entries. Validate the schema before writing
// public data, even when a command has finished but output checking has not.
import {readFileSync,existsSync,writeFileSync} from 'node:fs';
import {join,resolve} from 'node:path';
import {fileURLToPath} from 'node:url';
import {isDeepStrictEqual} from 'node:util';
import {liveTimings,loadProfiles,rebuildTimings,inventoryTimings} from './cache-report.mjs';

function readLines(path){
  const raw=readFileSync(path,'utf8');
  if(!raw.endsWith('\n')) throw Error('Wait for the current observation to finish writing');
  return raw.trimEnd().split('\n').map(line=>JSON.parse(line));
}

export function publishTiming(journal,complete,side,size,trial,prior='',workload='json'){
  const rows=journal.filter((_,i)=>i%2===0);
  const events=journal.slice();
  if(complete){
    const {Controls,Windows,...placement}=complete;
    if(Windows!==null||rows.length!==4||journal.length!==8||
      !isDeepStrictEqual(Controls,rows.map(r=>({...r,Verified:true}))))
      throw Error('The completed run disagrees with its timing records');
    events.push(placement);
  }
  const text=events.map(v=>JSON.stringify(v)+'\n').join('');
  liveTimings(text,side,size,trial,workload);
  if(!text.startsWith(prior)) throw Error('Refusing to replace earlier measurements');
  return text;
}

export function publishRebuild(journal,complete,original,workload,prior='',inventory=false){
  const text=journal.map(v=>JSON.stringify(v)+'\n').join('');
  const offset=inventory?1:0;
  (inventory?inventoryTimings:rebuildTimings)(text,original,workload);
  if(complete&&(journal.length!==10+offset||!isDeepStrictEqual(complete,[journal[5+offset],journal[8+offset]])))
    throw Error('Completed rebuild disagrees with the journal');
  if(!text.startsWith(prior)) throw Error('Refusing to replace earlier measurements');
  return text;
}

if(process.argv[1]&&resolve(process.argv[1])===fileURLToPath(import.meta.url)){
  const dir=process.argv[2];
  if(!dir) throw Error('Supply the private study directory');
  const trial=Number(process.argv[3]??1);
  const profile=loadProfiles(readFileSync('docs/reports/cache-discovery/workloads.jsonl','utf8'))[trial-1];
  if(!profile) throw Error('Declare the workload before measurement');
  const {size,order,workload}=profile;
  const inventory=process.argv[4]==='--inventory';
  const replay=inventory||process.argv[4]==='--replay';
  if(process.argv.length>(replay?5:4)) throw Error('Use directory, trial number and optional --replay or --inventory');
  if(inventory&&![5,7].includes(trial)) throw Error('No worker inventory registered for this trial');
  const arms=replay?[...order].reverse():order;
  const prefix=inventory?'inventory-':replay?'replay-':'observed-';
  const path=join(dir,prefix+trial+'.jsonl');
  const done=readFileSync(path,'utf8')?readLines(path):[];
  if(done.length>2||done.some((r,i)=>(replay?r[0]:r).automatic.Arm!==arms[i])) throw Error('Unexpected automatic results');
  for(const [index,side] of arms.entries()){
    const log=path+'.'+side+'.timings';
    if(!existsSync(log)||!readFileSync(log,'utf8')) continue;
    if(index>done.length) throw Error('Earlier arm incomplete');
    const destination=join('docs/reports/cache-discovery',prefix+trial+'-'+side+'.jsonl');
    const prior=existsSync(destination)?readFileSync(destination,'utf8'):'';
    const text=replay?publishRebuild(readLines(log),done[index],liveTimings(
      readFileSync('docs/reports/cache-discovery/observed-'+trial+'-'+side+'.jsonl','utf8'),side,size,trial,workload),workload,prior,inventory)
      :publishTiming(readLines(log),done[index],side,size,trial,prior,workload);
    if(text!==prior) writeFileSync(destination,text);
    console.log(side,text.split('\n').length-1,'validated records');
  }
}
