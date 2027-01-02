import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {build} from './cache-report.mjs';
import {roadmap,roadmapTab,targets,targetsTab} from './cache-roadmap.mjs';
import {openPage} from './cache-page.mjs';

const read=path=>readFileSync(path,'utf8');
const change=(from,to,version)=>path=>{
  const text=read(path);
  if(path==='VERSION') return version??text;
  assert.ok(text.includes(from),from);
  return text.replace(from,to);
};

test('the tab shows every milestone ahead with its real task status',()=>{
  const {version,releases}=roadmap();
  assert.equal(version,read('VERSION').trim());
  const plan=read('docs/roadmaps/plan.md');
  const rows=plan.split('## Milestones')[1].split('\n### ')[0].match(/^\| \*\*\d/gm);
  assert.equal(releases.length,rows.length);
  for(const {tasks} of releases) for(const {name,done} of tasks){
    assert.ok(new RegExp('^- \\['+(done?'x':' ')+'\\] \\*\\*\\[?'+name.replace(/[.+]/g,'\\$&'),'m').test(plan),name);
  }
  const html=build();
  openPage(html,'roadmap');
  const view=html.match(/<main id="roadmap-view"[\s\S]*?<\/main>/)[0];
  for(const {number,tasks,released} of releases){
    // Earlier releases are on the Changelog tab.
    assert.equal(view.includes('id="roadmap-'+number.replaceAll('.','')+'"'),!released,number);
    if(released) continue;
    const entry=view.split('id="roadmap-'+number.replaceAll('.','')+'"')[1].split('</details>')[0];
    for(const {name} of tasks) assert.ok(entry.includes('>'+name+'<small>'),number+' '+name);
  }
});

test('checking off a task or publishing a release moves the page along',()=>{
  const open=roadmap().releases.find(r=>!r.released);
  const task=open.tasks.find(t=>!t.done);
  const ready=open.tasks.filter(t=>t.done).length;
  const text=s=>s.replace(/<[^>]+>/g,' ');
  assert.ok(text(roadmapTab()).includes(ready+' of '+open.tasks.length+' tasks done'));
  assert.ok(text(roadmapTab(change('- [ ] **'+task.name,'- [x] **'+task.name))).includes(ready+1+' of '+open.tasks.length+' tasks done'));
  const after=roadmapTab(change('','',open.number));
  assert.ok(after.includes('You can use version '+open.number+' today.'));
  assert.ok(!after.includes('id="roadmap-'+open.number.replaceAll('.','')+'"'));
  assert.ok(roadmapTab(change('','',roadmap().releases.at(-1).number)).includes('Every planned release is out.'));
});

test('the well-known projects show which ones have evidence',()=>{
  const {famous,groups}=targets();
  const text=read('docs/roadmaps/target-projects.md');
  const rows=text.match(/^\| \d+ \|/gm).length;
  assert.equal(famous.length,10);
  assert.equal(famous.length+groups.reduce((n,g)=>n+g.projects.length,0),rows);
  assert.deepEqual(famous.filter(p=>p.started).map(p=>p.name.split(' ')[0]).sort(),['LLVM','Linux','Zig']);
  openPage(build(),'targets');
  const page=targetsTab();
  for(const name of ['Firefox','Chromium','LibreOffice','PyTorch','Blender']) assert.ok(page.includes(name),name);
  for(const [from,to] of [['- **Zig.**','- **Cobol.**'],['## Final challenge','## Another challenge'],['| # | Project | Languages |','| # | Name | Languages |']])
    assert.throws(()=>targets(change(from,to)),Error,to);
});

test('a plan the page cannot read stops the build',()=>{
  const first=roadmap().releases[0].tasks[0].name;
  for(const [from,to] of [['| Release | Scope |','| Version | Scope |'],['**'+first+'**','**A task nobody wrote down**'],['| **0.7.0**','| **0.5.0**']])
    assert.throws(()=>roadmap(change(from,to)),Error,to);
});
