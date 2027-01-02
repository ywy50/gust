import {test} from 'node:test';
import assert from 'node:assert/strict';
import {existsSync,readdirSync,readFileSync} from 'node:fs';
import {build} from './cache-report.mjs';
import {blocks,commands,guides,slug} from './cache-guides.mjs';
import {openPage} from './cache-page.mjs';

const read=path=>readFileSync(path,'utf8');
const html=build();
const view=html.match(/<main id="languages-view"[\s\S]*?<\/main>/)[0];
const all=guides();
const plain=s=>s.replace(/<[^>]+>/g,' ').replace(/&lt;/g,'<').replace(/&gt;/g,'>').replace(/&quot;/g,'"').replace(/&amp;/g,'&');
const words=s=>s.split(/\s+/).filter(Boolean);

test('every guide file is offered, with a command the language contract lists',()=>{
  const files=readdirSync('docs/guides').filter(f=>f!=='README.md').map(f=>f.replace('.md','')).sort();
  assert.deepEqual(all.map(g=>g.name).sort(),files);
  assert.equal(all[0].name,'zig');
  // Every guide shows work on workers and work on the reader's machine.
  for(const {name,html} of all) for(const kind of ['remote','home']) assert.ok(html.includes('class="machine '+kind+'"'),name+' '+kind);
  const contract=read('docs/contracts/languages.md');
  for(const command of Object.values(commands)) assert.ok(contract.includes('`'+command+'`'),command);
  for(const {name,command} of all){
    assert.ok(view.includes('id="language-'+name+'" value="'+name+'"'));
    assert.ok(view.includes('<code>'+command+'</code>'));
  }
});

test('a guide loses no words or commands on the way to the page',()=>{
  // Link targets and Markdown marks are the only difference.
  const text=block=>block.kind==='table'?[block.head,...block.rows].flat():block.items??[block.text];
  for(const {name,html:page} of all){
    const shown=words(plain(page)).join(' ');
    for(const block of blocks(read('docs/guides/'+name+'.md'))){
      const parts=text(block);
      // The picture of the machines replaces the header row of the first table.
      for(const part of block.kind==='table'&&/^(Machine|Where|Step)$/.test(block.head[0])?parts.slice(block.head.length):parts){
        const wanted=block.kind==='code'?part:part.replace(/\[([^\]]+)\]\([^)]+\)/g,'$1').replace(/\*\*|`/g,'');
        const squash=s=>s.replace(/\s+/g,'');
        assert.ok(squash(shown).includes(squash(wanted)),name+': '+wanted.slice(0,80));
      }
    }
  }
});

// The anchors GitHub gives a Markdown file, plus the ones it declares itself.
const anchors=file=>{
  const text=read(file), seen=new Map(), ids=new Set([...text.matchAll(/<a name="([^"]+)"/g)].map(m=>m[1]));
  for(const [,title] of text.replace(/^ *```[\s\S]*?^ *```/gm,'').matchAll(/^#{1,6} (.+)/gm)){
    const id=slug(title.replace(/\[([^\]]+)\]\([^)]+\)/g,'$1').replace(/\*\*/g,'')), n=seen.get(id)??0;
    seen.set(id,n+1);
    ids.add(n?id+'-'+n:id);
  }
  return ids;
};

test('every link on every tab reaches a section that is there',()=>{
  const ids=[...html.matchAll(/ id="([^"]+)"/g)].map(m=>m[1]);
  assert.equal(new Set(ids).size,ids.length,'ids must be unique');
  const views=Object.fromEntries([...html.matchAll(/<main id="(\w+)-view"[\s\S]*?<\/main>/g)].map(([text,tab])=>[tab,text]));
  let checked=0;
  // Links that a script completes at run time are not literal here.
  for(const [,tag] of html.matchAll(/href="([^"']+)"/g)){
    const href=tag.replace(/&amp;/g,'&');
    assert.doesNotMatch(href,/^(\.|docs|ywy50)|undefined/,href);
    const [address,anchor]=href.split('#');
    const file=address.match(/^https:\/\/github\.com\/ywy50\/gust\/(?:blob|tree)\/main\/(.+)$/)?.[1];
    if(file){
      assert.ok(existsSync(file),href);
      if(anchor&&file.endsWith('.md')) assert.ok(anchors(file).has(anchor),href);
    }else if(address==='https://github.com/ywy50/gust'&&anchor) assert.ok(anchors('README.md').has(anchor),href);
    else if(address.startsWith('?')){
      // An address without a tab opens Results.
      const tab=new URLSearchParams(address).get('tab')??'cache';
      assert.ok(views[tab],href);
      if(anchor) assert.ok(views[tab].includes(' id="'+anchor+'"'),href);
    }else if(!address) assert.ok(ids.includes(anchor),href);
    checked++;
  }
  assert.ok(checked>100);
});

test('unsupported Markdown stops the build instead of looking broken',()=>{
  for(const text of ['> quote','![image](x.png)','<div>','#### deep','  - nested','```sh\nopen','| a | b |\n| --- | --- |\n| one |'])
    assert.throws(()=>blocks(text),Error,text);
});

test('choosing a language shows its guide, and the address can be shared',()=>{
  const shown=page=>all.map(g=>g.name).filter(name=>!page.elements['guide-in-'+name].hidden);
  const page=openPage(html,'languages');
  assert.deepEqual(shown(page),['zig']);
  for(const {name} of all){
    page.choose('language',name);
    assert.deepEqual(shown(page),[name]);
    assert.equal(page.address(),'?tab=languages&language='+name);
    assert.deepEqual(shown(openPage(html,'languages',{search:'?tab=languages&language='+name})),[name]);
  }
  assert.deepEqual(shown(openPage(html,'languages',{search:'?tab=languages&language=cobol'})),['zig']);
});
