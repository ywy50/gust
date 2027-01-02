// Run the built page against a minimal document, for tests of the guides.
import assert from 'node:assert/strict';
import {runInNewContext} from 'node:vm';

export function openPage(html,tab,{search='?tab='+tab,reducedMotion=false,narrow=false}={}){
  const elements=Object.fromEntries([...html.matchAll(/id="([\w-]+)"/g)].map(([,id])=>{
    let markup='';
    return [id,{
      dataset:{},children:[],style:{},
      get innerHTML(){return markup},
      set innerHTML(value){
        markup=value;
        this.children=[...value.matchAll(/<li>/g)].map(()=>({}));
      }
    }];
  }));
  const timers=new Map();
  let serial=0,address=search;
  runInNewContext(html.split('<script>')[1].split('</script>')[0],{
    document:{getElementById:id=>elements[id],querySelectorAll:()=>[]},
    location:{search,hash:''},URLSearchParams,
    history:{replaceState(_,__,url){address=url}},
    matchMedia:query=>({matches:query.includes('reduced-motion')?reducedMotion:narrow}),
    setTimeout(run,delay){timers.set(++serial,{run,delay});return serial},
    clearTimeout:id=>timers.delete(id)
  },{timeout:3000});
  for(const [id,item] of Object.entries(elements)){
    if(id.endsWith('-view')) assert.equal(item.hidden,id!==tab+'-view',id);
  }
  assert.equal(elements[tab+'-link'].ariaCurrent,'page');
  return {
    elements,timers,address:()=>address,
    choose(group,value){
      assert.ok(html.includes('name="'+group+'" id="'+group+'-'+value+'" value="'+value+'"'),group+' '+value);
      elements[group].onchange({target:{value}});
    },
    tick(){
      assert.equal(timers.size,1);
      const [[id,{run}]]=timers;
      timers.delete(id);
      run();
    }
  };
}

// The guides with a list of steps share these playback rules.
export function checkPlayback({elements,timers,tick},id){
  const ui=name=>elements[id+'-'+name];
  const current=()=>ui('list').children.findIndex(item=>item.ariaCurrent==='step');
  const last=ui('list').children.length-1;
  ui('reset').onclick();
  assert.equal(timers.size,0);
  assert.equal(current(),-1);
  assert.equal(ui('back').disabled,true);
  ui('play').onclick();
  assert.equal(current(),0);
  assert.equal(ui('play').textContent,'Pause');
  for(const {delay} of timers.values()) assert.ok(delay<=2000,'a step must not wait');
  tick();
  ui('play').onclick();
  assert.equal(timers.size,0);
  assert.equal(current(),1);
  assert.equal(ui('play').textContent,'Continue');
  ui('back').onclick();
  assert.equal(current(),0);
  ui('step').onclick();
  assert.equal(current(),1);
  ui('list').onclick({target:{closest:()=>({value:'0'})}});
  assert.equal(current(),0);
  ui('play').onclick();
  while(timers.size) tick();
  assert.equal(current(),last);
  assert.equal(ui('play').textContent,'Play again');
  assert.equal(ui('step').disabled,true);
  ui('play').onclick();
  assert.equal(current(),0);
  ui('step').onclick();
  assert.equal(timers.size,0);
  ui('reset').onclick();
}
