import {test} from 'node:test';
import assert from 'node:assert/strict';
import {existsSync,readFileSync} from 'node:fs';
import {build} from './cache-report.mjs';
import {changelog,changelogTab} from './cache-changelog.mjs';
import {openPage} from './cache-page.mjs';

const read=path=>readFileSync(path,'utf8');
const change=(from,to)=>path=>{
  const text=read(path);
  if(path!=='CHANGELOG.md') return text;
  assert.ok(text.includes(from),from);
  return text.replace(from,to);
};

test('the tab shows every release and every change, newest first',()=>{
  const text=read('CHANGELOG.md'), releases=changelog();
  assert.deepEqual(releases.map(r=>r.number).filter(Boolean),[...text.matchAll(/^## (\d\S*) - /gm)].map(m=>m[1]));
  const count=releases.reduce((n,r)=>n+Object.values(r.changes).flat().length,0);
  assert.equal(count,text.match(/^- /gm).length);
  const html=build();
  openPage(html,'changelog');
  const view=html.match(/<main id="changelog-view"[\s\S]*?<\/main>/)[0];
  assert.equal(view.match(/<li>/g).length,count);
  assert.ok(view.includes('The newest version is '+read('VERSION').trim()+','));
  for(const [,path] of view.matchAll(/href="https:\/\/github\.com\/ywy50\/gust\/blob\/main\/([^"#]+)/g)) assert.ok(existsSync(path),path);
});

test('nothing announces an empty next release',()=>{
  const text=read('CHANGELOG.md'), released='## '+read('VERSION').trim()+' - ';
  const tab=next=>changelogTab(path=>path==='CHANGELOG.md'?'# Changelog\n\n## Unreleased\n\n'+next+text.slice(text.indexOf(released)):read(path));
  assert.ok(tab('### Fixed\n\n- A bug.\n\n').includes('Coming in the next release'));
  assert.ok(!tab('').includes('Coming in the next release'));
});

test('a release without its changelog entry, or an unreadable entry, stops the build',()=>{
  const version=read('VERSION').trim();
  assert.throws(()=>changelogTab(change('## '+version+' - ','## 9.9.9 - ')),/VERSION is/);
  for(const [from,to] of [['### Added','### Surprises'],['## '+version+' - ','## '+version+' on '],['## Unreleased\n','## Unreleased\n\nSome loose text.\n']])
    assert.throws(()=>changelog(change(from,to)),Error,to);
});
