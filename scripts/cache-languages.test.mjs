import {test} from 'node:test';
import assert from 'node:assert/strict';
import {existsSync,readdirSync,readFileSync} from 'node:fs';
import {build} from './cache-report.mjs';
import {blocks,commands,guides} from './cache-guides.mjs';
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

test('links stay on the site where a page exists and reach a section that is there',()=>{
  const ids=new Set([...html.matchAll(/ id="([^"]+)"/g)].map(m=>m[1]));
  assert.equal(ids.size,[...html.matchAll(/ id="([^"]+)"/g)].length,'ids must be unique');
  for(const [,href] of view.matchAll(/href="([^"]+)"/g)){
    assert.doesNotMatch(href,/^(\.|docs|ywy50)|undefined/,href);
    const anchor=href.match(/^(?:\?[^#]*)?#(.+)$/)?.[1];
    if(anchor) assert.ok(ids.has(anchor),href);
    const path=href.match(/^https:\/\/github\.com\/ywy50\/gust\/blob\/main\/([^#]+)/)?.[1];
    if(path) assert.ok(existsSync(path),href);
  }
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
