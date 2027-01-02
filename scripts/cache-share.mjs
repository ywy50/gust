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

const route=b=>b.Route==='plain'?'Plain Zig':b.Route==='reference'?'Plain Zig, same code as above':b.Route==='off'?'Workers off':b.jobs+' jobs'+(b.Route==='auto'?', the default':'');
const workers=b=>(b.jobs===null?'compared with ':'')+b.Workers+(b.Workers===1?' worker':' workers');
// One label per row keeps the results on a phone screen.
const label=(b,...more)=>route(b)+'<span>'+[workers(b),number(b.Programs)+' programs',...more].join(' · ')+'</span>';
const grid=(name,note,head,rows)=>'<p class="note">'+note+'</p>\n<div class="scroll" tabindex="0" role="region" aria-label="'+name+'"><table class="plain"><thead><tr>'+head.map(h=>'<th>'+h+'</th>').join('')+'</tr></thead><tbody>'+
  rows.map(r=>'<tr>'+r.map((c,i)=>i?'<td>'+c+'</td>':'<th>'+c+'</th>').join('')+'</tr>').join('')+'</tbody></table></div>';

export const results=builds=>grid('Worker share and time for each job limit',
  'A range covers every build of its row.',
  ['Jobs at once','From workers','Elapsed seconds'],
  groups(builds).map(g=>[label(g[0],g.length+(g.length===1?' build':' builds')),g[0].jobs?spread(g.map(b=>b.SharePct),1,'%'):'none',spread(g.map(b=>b.WallUS/1e6),1)]));

export const costs=builds=>grid('Cost of each job limit',
  'CPU time is in seconds. A lost copy is a compilation that another machine finished first.',
  ['Jobs at once','Client CPU','Lost on client','Lost on workers','Peak memory','Worker traffic'],
  groups(builds).map(g=>{
    const on=(value,digits,unit)=>g[0].jobs===null?'none':spread(g.map(value),digits,unit);
    return [label(g[0]),spread(g.map(b=>b.CPUUS/1e6),0),on(b=>b.LostClientCPUMS/1e3,0),on(b=>b.LostWorkerMS/1e3,0),
      spread(g.map(b=>b.PeakMemoryMiB/1024),1,' GiB'),on(b=>(b.WireSent+b.WireReceived)/1e6,2,' MB')];
  }));

export const every=builds=>grid('Every build',
  'Elapsed time and CPU are in seconds. Load is the average number of busy processes on the client before and after the build. Checked means that all files match plain Zig.',
  ['Jobs at once','From workers','Elapsed','Client CPU','Load','Checked'],
  builds.map(b=>[label(b,'block '+b.Block,...(apart[b.Block]?[apart[b.Block]]:[])),b.Results&&b.jobs?number(sum(b.Results)):'none',
    b.Shared?'not timed':number(b.WallUS/1e6,1),b.Shared?'not timed':number(b.CPUUS/1e6),b.LoadBefore[0]+' to '+(b.LoadAfter?.[0]??'unknown'),b.Verified?'Yes':'No, incomplete']));
