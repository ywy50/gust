// Turn CHANGELOG.md into the Changelog tab when the site is built.
import {readFileSync} from 'node:fs';
import {blocks,inline,slug} from './cache-guides.mjs';
import {roadmap} from './cache-roadmap.mjs';

// What a reader looks for first comes first.
const kinds=[['Added','New',' new'],['Changed','Changed',' changed'],['Fixed','Fixed',' fixed'],['Upgrade','When you update','']];
const months='January February March April May June July August September October November December'.split(' ');

export function changelog(read=path=>readFileSync(path,'utf8')){
  const releases=[];
  for(const block of blocks(read('CHANGELOG.md')).slice(1)){
    const release=releases.at(-1);
    if(block.kind==='heading'&&block.level===2){
      const [,number,year,month,day]=block.text.match(/^(\d+\.\d+\.\d+) - (\d{4})-(\d\d)-(\d\d)$/)??[];
      if(!number&&(block.text!=='Unreleased'||release)) throw Error('Unexpected release in the changelog: '+block.text);
      releases.push({number,date:number&&Number(day)+' '+months[month-1]+' '+year,changes:{}});
    }else if(block.kind==='heading'&&release&&kinds.some(([name])=>name===block.text)) release.changes[release.open=block.text]??=[];
    else if(block.kind==='ul'&&release?.open) release.changes[release.open].push(...block.items);
    else throw Error('The changelog has something the page cannot show: '+(block.text??block.items?.[0]??block.kind));
  }
  return releases.map(({open,...release})=>release);
}

export function changelogTab(read){
  const releases=changelog(read), {version,releases:planned}=roadmap(read);
  const latest=releases.find(r=>r.number);
  if(latest?.number!==version) throw Error('VERSION is '+version+', but the changelog starts with '+latest?.number);
  const md=text=>inline(text,'changelog','');
  const entry=r=>{
    const plan=planned.find(p=>p.number===r.number);
    const shown=kinds.filter(([name])=>r.changes[name]?.length);
    return '<li class="release '+(r.number?'released':'later')+'" id="changelog-'+slug(r.number??'next')+'"><h3>'+
      (r.number?'<span>'+r.number+'</span> '+(plan?md(plan.name):'Improvements and fixes'):'Coming in the next release')+'</h3>'+
      '<p class="note">'+(r.date?r.date+' · ':'')+shown.filter(([,,unit])=>unit).map(([name,,unit])=>r.changes[name].length+unit).join(', ')+'</p>'+
      '<details><summary>See every change</summary><div class="inside">'+shown.map(([name,title])=>
        '<h4>'+title+'</h4><ul>'+r.changes[name].map(text=>'<li>'+md(text)+'</li>').join('')+'</ul>').join('')+'</div></details></li>';
  };
  return '<section><p class="answer"><b>The newest version is '+version+', from '+latest.date+'.</b> If you have Gust already, run <code>gust update</code> to get it. Otherwise, <a href="https://github.com/ywy50/gust#quick-start">install it</a>.</p></section>'+
    // The unreleased entry is empty right after a release.
    '<section><ol class="releases">'+releases.filter(r=>Object.values(r.changes).flat().length).map(entry).join('')+'</ol></section>';
}
