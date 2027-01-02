// Statistics shared by the offline page and its Node tests.
function quantile(values, p) {
  const sorted = [...values].sort((a,b)=>a-b);
  const x=(sorted.length-1)*p, i=Math.floor(x);
  return sorted[i]+(sorted[Math.ceil(x)]-sorted[i])*(x-i);
}
function rate(r) {
  return (r.ClientHits+r.WorkerHits)/((r.automatic?.Programs??8)+6-r.Passes);
}
function paired(before,after) {
  const deltas=after.map((r,i)=>100*(rate(r)-rate(before[i])));
  const wins=deltas.filter(x=>x>0).length, losses=deltas.filter(x=>x<0).length;
  const n=wins+losses;
  let part=2**-n, tail=part;
  for(let i=1;i<=Math.min(wins,losses);i++){
    part*=(n-i+1)/i;
    tail+=part;
  }
  return {deltas,wins,losses,ties:deltas.length-n,p:n?Math.min(1,2*tail):null};
}
function summary(rows) {
  const total=k=>rows.reduce((a,r)=>a+r[k],0);
  const client=total('ClientHits'), worker=total('WorkerHits');
  const local=total('LocalCompiles'), remote=total('RemoteCompiles');
  const eligible=client+worker+remote+local;
  return {client,worker,local,remote,eligible,total,
    hit:(client+worker)/eligible,contacts:rows.filter(r=>r.Workers>0).length,
    median:k=>quantile(rows.map(r=>r[k]),0.5),
    p95:k=>quantile(rows.map(r=>r[k]),0.95)};
}
// Aggregate trials have no action keys. Compare counts within each trial,
// without turning an equality into evidence of a particular file's identity.
function workerCounts(rows){
  const first=rows.filter(r=>r.Phase==='first'),again=rows.filter(r=>r.Phase==='fresh');
  if(first.length!==again.length||first.some((r,i)=>r.Trial!==again[i].Trial||r.Seed!==again[i].Seed))
    throw Error('Unmatched original and repeated builds');
  const original=summary(first),rebuilt=summary(again);
  return {
    supplied:original.worker+original.remote,compiled:original.remote,alreadyCached:original.worker,
    local:original.local,completed:rebuilt.worker+rebuilt.remote,hits:rebuilt.worker,
    reads:rebuilt.total('result_fetches'),accepted:rebuilt.total('result_hits'),
    ordinary:rebuilt.worker-rebuilt.total('result_hits'),
    matches:first.filter((r,i)=>r.RemoteCompiles+r.WorkerHits===again[i].result_hits).length,
    trials:first.length
  };
}

// A numbered program has a stable position on both builds of the same input.
// Count recoveries from any worker, independently of who won the first race.
function supplierGroups(origin,outcomes){
  if(!origin.length||origin.length!==outcomes.length||/[^L1-4]/.test(origin)||/[^L1-4a-dA-D]/.test(outcomes))
    throw Error('Expected matched original and empty-client program placements');
  const group=()=>({total:0,reused:0,local:0,remote:0});
  const client=group(),worker=group();
  for(let i=0;i<origin.length;i++){
    const g=origin[i]==='L'?client:worker;
    g.total++;
    const c=outcomes[i];
    if(c==='L')g.local++;
    else if(c<='4')g.remote++;
    else g.reused++;
  }
  return {client,worker};
}
if(typeof module!=='undefined') module.exports={paired,summary,quantile,rate,workerCounts,supplierGroups};
