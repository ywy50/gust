import {test} from 'node:test';
import assert from 'node:assert/strict';
import {affected,generated,missing,views} from './cache-freshness.mjs';
import {readFileSync} from 'node:fs';

const original=readFileSync('docs/assets/cache-report.html','utf8');
test('the two navigation landmarks cover every page exactly once, guides first',()=>{
  const groups=[...original.matchAll(/<nav aria-labelledby="(\w+)-label">([\s\S]*?)<\/nav>/g)];
  assert.deepEqual(groups.map(m=>m[1]),['guides','experiments','project']);
  const [guides,experiments,project]=groups.map(([,key,html])=>{
    const label=key[0].toUpperCase()+key.slice(1);
    assert.ok(html.includes('<span id="'+key+'-label">'+label+'</span>'));
    const links=[...html.matchAll(/<a id="(\w+)-link" href="\?tab=(\w+)">/g)];
    assert.equal(links.length,(html.match(/<a /g)??[]).length);
    return links.map(([,id,tab])=>{
      assert.equal(id,tab);
      return id;
    });
  });
  // How it works, how to use it, then the details.
  assert.deepEqual(guides,['architecture','languages','routing','scheduling']);
  assert.deepEqual(project,['roadmap','targets','changelog']);
  assert.deepEqual([...guides,...project].sort(),[...views,...generated].sort());
  assert.equal(experiments[0],'cache');
  assert.equal(experiments.at(-1),'caveats');
  const tabs=[...guides,...experiments,...project];
  assert.equal(new Set(tabs).size,tabs.length);
  assert.deepEqual(tabs.sort(),[...original.matchAll(/<main id="(\w+)-view"/g)].map(m=>m[1]).sort());
});
const changed=view=>original.replace('id="'+view+'-view"','id="'+view+'-view" data-updated');

test('a new source file inherits the obligations of its package',()=>{
  for(const path of ['fleet/future.go','resultindex/shard.go','relay/request.go','app/trace.go','rustcompile/plan.go'])
    assert.deepEqual(affected('internal/'+path),['routing']);
  assert.deepEqual(affected('internal/worker/slots.go'),['routing','scheduling']);
  for(const path of ['examples/zig-objects/build.zig','internal/shim/shim.zig','internal/zig/plan.go','scripts/build.sh','docs/architecture/trust.md','docs/cookbook/reproducible-builds.md'])
    assert.deepEqual(affected(path),['architecture']);
  for(const path of ['internal/worker/server.go','internal/worker/wire.go','internal/worker/toolchain.go','internal/store/restore.go'])
    assert.deepEqual(affected(path),['architecture','routing']);
  for(const path of ['internal/app/app.go','internal/fleet/config.go','docs/contracts/configuration.md'])
    assert.deepEqual(affected(path),views);
  for(const path of ['internal/fleet/schedule.go','internal/fleet/gateway_queue.go','docs/designs/worker-slots.md'])
    assert.deepEqual(affected(path),['scheduling']);
  for(const path of ['internal/fleet/pool.go','internal/fleet/route.go','docs/designs/scheduling.md'])
    assert.deepEqual(affected(path),['routing','scheduling']);
  for(const path of ['docs/reports/cache-discovery/revisions.json','internal/worker/cache_test.go','internal/zig/testdata/fixture.zig'])
    assert.deepEqual(affected(path),[]);
});

test('editing a different view or a measurement cannot silently satisfy a change',()=>{
  const inputs=['internal/fleet/new.go','scripts/cache-architecture.js','scripts/cache-report.test.mjs'];
  assert.match(missing(inputs,original,changed('architecture'))[0],/routing covers internal\/fleet\/new.go/);
  assert.deepEqual(missing(inputs,original,changed('routing')),[]);
  assert.deepEqual(missing([...inputs,'scripts/cache-routing.test.mjs'],original,original),[]);
  assert.deepEqual(missing(['internal/fleet/config.go'],original,original).length,3);
  assert.deepEqual(missing(['internal/fleet/config.go','scripts/cache-routing.js','scripts/cache-scheduling.js'],original,changed('architecture')),[]);
  assert.deepEqual(missing(['internal/fleet/route.go'],original,original.replace(/\n/g,'\n ')).length,2);
});
