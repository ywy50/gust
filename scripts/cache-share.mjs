// Builds the tables about job budgets from the published live builds.
import {readFileSync} from 'node:fs';

const path='docs/reports/worker-share/live-builds.jsonl';
// Pilots and the stopped block never join a comparison.
export const apart={0:'First pilot, disturbed by other work',30:'Second pilot',10:'Pilot with four workers',11:'Stopped after one route, disturbed by other work'};
const number=(v,digits=0)=>v.toLocaleString('en-US',{minimumFractionDigits:digits,maximumFractionDigits:digits});
const sum=list=>list.reduce((a,b)=>a+b,0);
const spread=(values,digits,unit='')=>{
  const [low,high]=[Math.min(...values),Math.max(...values)].map(v=>number(v,digits));
  return (low===high?low:low+' to '+high)+unit;
};

export function readShare(text=readFileSync(path,'utf8')){
  return text.trim().split('\n').map(line=>JSON.parse(line)).map(b=>({...b,
    jobs:b.Route==='auto'?b.Slots+b.Workers:/^j\d+$/.test(b.Route)?+b.Route.slice(1):null}));
}

// One entry per worker count, program count and route, in reading order.
export function groups(builds){
  const found=new Map();
  for(const b of builds){
    if(!b.Verified||apart[b.Block]||b.Route==='reference') continue;
    const key=[b.Workers,b.Programs,b.Route].join();
    if(!found.has(key)) found.set(key,[]);
    found.get(key).push(b);
  }
  const rank=b=>b.Route==='plain'?-2:b.Route==='off'?-1:b.jobs;
  return [...found.values()].sort(([a],[b])=>a.Workers-b.Workers||a.Programs-b.Programs||rank(a)-rank(b));
}

const route=b=>b.Route==='plain'?'Plain Zig':b.Route==='off'?'Workers off':b.jobs+' jobs'+(b.Route==='auto'?', the default':'');
const workers=n=>n+(n===1?' worker':' workers');
const size=b=>(b.jobs===null?'No workers':workers(b.Workers))+' <span>'+number(b.Programs)+' programs'+(b.jobs===null?', compared with '+workers(b.Workers):'')+'</span>';
const grid=(caption,head,rows)=>'<table class="plain"><caption>'+caption+'</caption><thead><tr>'+head.map(h=>'<th>'+h+'</th>').join('')+'</tr></thead><tbody>'+
  rows.map(r=>'<tr>'+r.map((c,i)=>i?'<td>'+c+'</td>':'<th>'+c+'</th>').join('')+'</tr>').join('')+'</tbody></table>';
const box=(label,table)=>'<div class="scroll" tabindex="0" role="region" aria-label="'+label+'">'+table+'</div>';

export const results=builds=>box('Worker share and time for each job limit',grid(
  'Each range covers every build of that row.',
  ['Workers','Jobs at once','From workers','Elapsed seconds','Builds'],
  groups(builds).map(g=>[size(g[0]),route(g[0]),g[0].jobs?spread(g.map(b=>b.SharePct),1,'%'):'none',spread(g.map(b=>b.WallUS/1e6),1),g.length])));

export const costs=builds=>box('Cost of each job limit',grid(
  'CPU time is in seconds. Lost copies are compilations that another machine finished first.',
  ['Workers','Jobs at once','Client CPU','Lost on client','Lost on workers','Peak memory','Worker traffic'],
  groups(builds).map(g=>{
    const on=b=>b.jobs!==null;
    return [size(g[0]),route(g[0]),spread(g.map(b=>b.CPUUS/1e6),0),
      on(g[0])?spread(g.map(b=>b.LostClientCPUMS/1e3),0):'none',on(g[0])?spread(g.map(b=>b.LostWorkerMS/1e3),0):'none',
      spread(g.map(b=>b.PeakMemoryMiB/1024),1,' GiB'),on(g[0])?spread(g.map(b=>(b.WireSent+b.WireReceived)/1e6),2,' MB'):'none'];
  })));

export const every=builds=>box('Every build',grid(
  'Load is the average number of busy processes on the client before and after the build. Elapsed time and CPU are in seconds.',
  ['Block','Workers','Jobs at once','From workers','Elapsed','Client CPU','Load','Checked'],
  builds.map(b=>['<span>'+b.Block+(apart[b.Block]?' · '+apart[b.Block]:'')+'</span>',size(b),b.Route==='reference'?'Plain Zig, same code as the row above':route(b),
    b.Results&&b.jobs?sum(b.Results)+' of '+number(b.Programs):'none',b.Shared?'not timed':number(b.WallUS/1e6,1),b.Shared?'not timed':number(b.CPUUS/1e6),b.LoadBefore[0]+' to '+(b.LoadAfter?.[0]??'unknown'),
    b.Verified?'Same files as plain Zig':'No, incomplete'])));
