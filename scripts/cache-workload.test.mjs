import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {runInNewContext} from 'node:vm';
import {loadProfiles,sourceProfiles} from './cache-report.mjs';

const read=name=>readFileSync('docs/reports/cache-discovery/'+name+'.jsonl','utf8');
const workloads=read('workloads'),sizes=read('source-sizes');
const profiles=sourceProfiles(workloads,sizes);

test('each project describes the computation before presenting the source inventory',()=>{
  const context={page:'',fmt:n=>n.toLocaleString('en-US'),table:(_caption,_keys,rows)=>rows};
  runInNewContext(readFileSync('scripts/cache-sustained.js','utf8'),context);
  const labels=new Set();
  for(const p of profiles){
    const title=context.parserTitle(p),task=context.parserTask(p);
    assert.match(title,/programs · [\d,]+ lines each/);
    assert.match(task,/parses .+JSON record/);
    assert.match(task,new RegExp((p.extra+2)+' fields'));
    assert.match(task,p.optimization==='fast'?/faster execution/:/smaller binaries/);
    assert.equal(task.includes('weighted sum'),p.extra>0);
    const rows=context.parserSources(p);
    assert.equal(rows[0][2],context.fmt(p.source.LinesPerFile));
    assert.equal(rows[1][2],context.fmt(p.size*p.source.LinesPerFile));
    assert.equal(rows[2][3],context.fmt(p.source.SourceBytes));
    labels.add(title+' '+context.recordSize(p));
  }
  assert.equal(labels.size,profiles.length);
  assert.match(context.parserTask(profiles[5]),/4 JSON records.+258 fields.+256 measurements/);
});

test('the source tables match the generator counts for both seeds',()=>{
  const rows=readFileSync('docs/reports/zig-workloads.md','utf8').split('\n')
    .filter(line=>/^\| \d+ \|/.test(line)).map(line=>line.split('|').slice(1,-1).map(s=>s.trim().replaceAll(',','')));
  assert.equal(rows.length,16);
  for(const [i,p] of profiles.slice(0,8).entries()){
    const s=p.source;
    assert.deepEqual(rows[i],[p.trial,p.size,p.records,p.extra+2,s.LinesPerFile,s.MinBytes+'–'+s.MaxBytes,
      p.optimization==='fast'?'Faster execution':'Smaller binaries'].map(String));
    assert.deepEqual(rows[8+i],[p.trial,s.ProgramBytes,s.SourceFiles,s.SourceLines,s.SourceBytes].map(String));
  }
  for(const invalid of [sizes.replace('"Programs":8192','"Programs":1'),sizes.replace('"Fields":2,','"Fields":3,'),
      sizes.replace('"MinBytes":449','"MinBytes":998'),sizes.trim().split('\n').slice(1).join('\n')])
    assert.throws(()=>sourceProfiles(workloads,invalid),/inventory/);
});

test('new trials need a testable plan before publication',()=>{
  const prefix=workloads.trim().split('\n').slice(0,8).join('\n')+'\n';
  const parse=plan=>loadProfiles(prefix+JSON.stringify({trial:9,size:64,extra:64,optimization:'fast',plan}));
  const plan={hypothesis:'More checks increase compiler work',alternative:'Cost stays flat',
    change:'Increase metrics',controls:'Same program count and optimization',metric:'CPU seconds per program',
    prediction:'Higher CPU cost',contrary:'Equal or lower CPU cost',analysis:'One descriptive pair in reverse order'};
  assert.equal(parse(plan).at(-1).size,64);
  assert.throws(()=>parse(),/experiment plan/);
  for(const key of Object.keys(plan)) assert.throws(()=>parse({...plan,[key]:' '}),/experiment plan/);
  assert.throws(()=>parse({...plan,contrary:plan.prediction}),/experiment plan/);
});
