// Turn the milestones in docs/roadmaps/plan.md and the projects in
// target-projects.md into the two Roadmap tabs when the site is built. These
// files and VERSION stay the only sources.
import {readFileSync} from 'node:fs';
import {blocks,inline,slug} from './cache-guides.mjs';

const newer=(a,b)=>{
  const [x,y]=[a,b].map(v=>v.split('.').map(Number));
  const i=x.findIndex((n,i)=>n!==y[i]);
  return i>=0&&x[i]>y[i];
};

export function roadmap(read=path=>readFileSync(path,'utf8')){
  const version=read('VERSION').trim();
  const plan=read('docs/roadmaps/plan.md');
  const done=new Map([...plan.matchAll(/^- \[([ x])\] \*\*\[?([^*\]]+)\]?(?:\([^)]*\))?\*\*/gm)].map(([,mark,name])=>[name,mark==='x']));
  const section=plan.split('\n## Milestones\n')[1]?.split(/\n#{2,3} /)[0];
  const table=section&&blocks(section).find(b=>b.kind==='table');
  if(table?.head.join()!=='Release,Scope,Tasks,Design,Done when') throw Error('The milestones table changed its columns');
  const releases=table.rows.map(([release,scope,tasks,design,goal])=>{
    const [,number,name]=release.match(/^\*\*(\d+\.\d+\.\d+)\*\* (.+)$/)??[];
    if(!number) throw Error('Unexpected release: '+release);
    const names=[...tasks.matchAll(/\*\*([^*]+)\*\*/g)].map(m=>m[1]);
    for(const task of names) if(!done.has(task)) throw Error(number+' names an unknown task: '+task);
    return {number,name,scope,design,goal,released:!newer(number,version),
      tasks:names.map(task=>({name:task,done:done.get(task)}))};
  });
  releases.forEach((r,i)=>{if(i&&!newer(r.number,releases[i-1].number)) throw Error('Releases are out of order at '+r.number)});
  return {version,releases};
}

// The well-known projects Gust should build. A project counts as started once
// the page lists partial evidence for it.
export function targets(read=path=>readFileSync(path,'utf8')){
  const list=blocks(read('docs/roadmaps/target-projects.md'));
  const from=text=>{
    const i=list.findIndex(b=>b.kind==='heading'&&b.text.startsWith(text));
    if(i<0) throw Error('The target projects lost the section '+text);
    return i;
  };
  const first=from('Flagship targets'), more=from('Additional targets'), system=from('Prerequisite: unmodified Linux From Scratch');
  from('Final challenge: a bootable BLFS workstation');
  const projects=table=>{
    if(table?.head.slice(0,3).join()!=='#,Project,Languages') throw Error('A table of target projects changed its columns');
    return table.rows.map(([,project,languages])=>({name:project.replace(/ \(.*\)$/,''),languages:languages.replace(/ \(.*\)$/,'')}));
  };
  const flagship=list.slice(first,more);
  const started=flagship.find(b=>b.kind==='ul').items.map(item=>item.match(/^\*\*([\w]+)/)?.[1]);
  const famous=projects(flagship.find(b=>b.kind==='table'));
  for(const word of started) if(famous.filter(p=>p.name.startsWith(word)).length!==1) throw Error('No single project matches the evidence for '+word);
  const groups=[];
  for(const block of list.slice(more+1,system)){
    if(block.kind==='heading') groups.push({title:block.text.replace(/ \(\d+\)$/,''),projects:[]});
    else if(block.kind==='table') groups.at(-1).projects.push(...projects(block));
  }
  return {famous:famous.map(p=>({...p,started:started.some(word=>p.name.startsWith(word))})),groups};
}

export function targetsTab(read){
  const {famous,groups}=targets(read), md=text=>inline(text,'roadmap');
  const count=famous.filter(p=>p.started).length, others=groups.reduce((n,g)=>n+g.projects.length,0);
  return '<section><p class="answer"><b>First parts of '+count+' of the '+famous.length+' most important projects work. None is finished yet.</b> A project is finished when Gust builds it with its normal command, other computers help, and the result is the same as without Gust.</p></section>'+
    '<section><h2>The first '+famous.length+'</h2><ul class="targets">'+
    famous.map(p=>'<li class="'+(p.started?'started':'planned')+'"><b>'+md(p.name)+'</b><span>'+md(p.languages)+'</span><small>'+(p.started?'First parts work':'Planned')+'</small></li>').join('')+'</ul>'+
    '</section><section><h2>After that</h2><details><summary>'+others+' more projects</summary><div class="inside">'+groups.map(g=>'<h3>'+md(g.title)+'</h3><p>'+g.projects.map(p=>md(p.name)).join(', ')+'</p>').join('')+'</div></details>'+
    '<details><summary>The final challenge: a whole Linux system</summary><div class="inside"><p>First, Gust builds <b>Linux From Scratch</b>, a small Linux system compiled entirely from source, without changing its instructions. Then it builds a complete desktop on top, with KDE Plasma, Firefox and LibreOffice. The desktop has to start, run its programs and rebuild one of its own packages.</p></div></details></section>';
}

export function roadmapTab(read){
  const {version,releases}=roadmap(read);
  const md=text=>inline(text,'roadmap');
  const [next,...later]=releases.filter(r=>!r.released);
  const count=r=>r.tasks.filter(t=>t.done).length;
  const entry=(r,kind)=>{
    const ready=count(r), all=r.tasks.length;
    return '<li class="release '+kind+'" id="roadmap-'+slug(r.number)+'"><h3><span>'+r.number+'</span> '+md(r.name)+'</h3><p>'+md(r.scope)+'</p>'+
      '<p class="progress"><span class="bar" aria-hidden="true"><i style="width:'+100*ready/all+'%"></i></span>'+ready+' of '+all+' tasks done</p>'+
      '<details><summary>Tasks and goal</summary><div class="inside"><ul class="tasks">'+r.tasks.map(t=>
        '<li class="'+(t.done?'done':'open')+'">'+md(t.name)+'<small>'+(t.done?'done':'open')+'</small></li>').join('')+'</ul><p><b>Finished when:</b> '+md(r.goal)+'</p>'+
      (r.design?'<p class="note">Designs: '+md(r.design)+'</p>':'')+'</div></details></li>';
  };
  const list=(items,kind)=>'<ol class="releases">'+items.map(r=>entry(r,kind)).join('')+'</ol>';
  return '<section><p class="answer"><b>You can use version '+version+' today.</b> '+(next?'Next comes '+next.number+', '+md(next.name)+'.':'Every planned release is out.')+
    ' A release goes out when its work is ready, so there are no dates.</p></section>'+
    (next?'<section><h2>Next</h2>'+list([next],'next')+'</section>':'')+
    (later.length?'<section><h2>Later</h2>'+list(later,'later')+'</section>':'')+
    '<p class="note">Earlier releases are in the <a href="?tab=changelog">changelog</a>.</p>';
}
