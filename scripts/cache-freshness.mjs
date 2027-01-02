// Check the live explanations separately from the immutable study records.
import {execFileSync} from 'node:child_process';
import {readFileSync} from 'node:fs';
import {pathToFileURL} from 'node:url';

export const views=['architecture','routing','scheduling'];
// Built from docs/guides, docs/roadmaps and CHANGELOG.md, so these tabs cannot
// fall behind.
export const generated=['languages','roadmap','targets','changelog'];
const template='docs/assets/cache-report.html';

// Return every view affected by a source change, including deletions.
export function affected(file){
  if(/(_test\.go$|\/testdata\/)/.test(file)) return [];
  if(/^(examples\/zig-objects\/|docs\/(guides\/zig|architecture\/(build|trust)|cookbook\/reproducible-builds)\.md$|scripts\/build\.sh$)/.test(file)) return ['architecture'];
  if(/^(internal\/fleet\/(schedule|gateway_queue)\.go|docs\/designs\/(worker-slots|large-fleets)\.md)$/.test(file)) return ['scheduling'];
  if(/^(internal\/fleet\/(pool|route)\.go|internal\/worker\/slots\.go|docs\/designs\/scheduling\.md)$/.test(file)) return ['routing','scheduling'];
  if(/^docs\/designs\/(result-index|worker-cache|providers|sessions)\.md$/.test(file)) return ['routing'];
  if(/^docs\/(designs\/zig-workers|contracts\/(configuration|cli))\.md$/.test(file)) return views;
  if(!/\.(go|zig)$/.test(file)) return [];
  if(/^internal\/(shim|zig|compiler)\//.test(file)) return ['architecture'];
  if(/^internal\/(fleet\/config|app\/app)\.go$/.test(file)) return views;
  if(/^internal\/(app\/shim|worker\/(result|server|cache|wire|toolchain))\.go$/.test(file)
     ||/^(cmd\/gust|internal\/store)\//.test(file)) return ['architecture','routing'];
  if(/^internal\/(fleet|worker|relay|resultindex|rustcompile)\//.test(file)
     ||/^internal\/app\/(trace|workers|cache|commands|schema|execution_client)\.go$/.test(file)) return ['routing'];
  return [];
}

export function missing(files,before,after){
  const issues=[];
  for(const view of views){
    const sources=files.filter(file=>affected(file).includes(view));
    if(!sources.length) continue;
    const section=html=>html.match(new RegExp('<main id="'+view+'-view"[^>]*>[\\s\\S]*?</main>'))?.[0]?.replace(/\s+/g,' ');
    const updated=section(after)&&section(after)!==section(before);
    const script='scripts/cache-'+view;
    if(!updated&&![script+'.js',script+'.test.mjs'].some(file=>files.includes(file))){
      issues.push(view+' covers '+sources.join(', ')+'. Update its explanation or diagram. For unchanged behavior add a regression case in '+script+'.test.mjs.');
    }
  }
  return issues;
}

export function check(base){
  const git=(...args)=>execFileSync('git',args,{encoding:'utf8',maxBuffer:32*1024*1024});
  const start=git('merge-base','--',base,'HEAD').trim();
  const files=[...new Set([
    ...git('diff','--no-ext-diff','--no-renames','--name-only','-z',start,'--').split('\0'),
    ...git('ls-files','--others','--exclude-standard','-z').split('\0')
  ].filter(Boolean))];
  const issues=missing(files,git('show',start+':'+template),readFileSync(template,'utf8'));
  if(issues.length) throw new Error(issues.join('\n')+'\nSee docs/cookbook/documentation.md#keep-github-pages-current');
  const covered=files.filter(file=>affected(file).length);
  const skipped=files.filter(file=>!affected(file).length);
  console.log('Pages checked against '+start.slice(0,12)+' ('+covered.length+' covered source changes)');
  if(skipped.length) console.log('Pages skipped '+skipped.length+' paths with no view obligation: '+skipped.join(', '));
}

if(process.argv[1]&&import.meta.url===pathToFileURL(process.argv[1]).href) check(process.argv[2]||'origin/main');
