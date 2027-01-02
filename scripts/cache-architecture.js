// Playback shared by both guides. Movement fills each step, so nothing waits.
// Position -1 shows the whole picture at rest.
function player(id,draw,{list=true}={}){
  const el=name=>byId(id+'-'+name);
  const stepTime=1500;
  let steps=[],at=-1,timer;
  function go(next,playing=false){
    clearTimeout(timer);
    timer=undefined;
    at=next;
    const last=steps.length-1;
    if(playing&&at<last) timer=setTimeout(()=>go(at+1,true),steps[at].ms??stepTime);
    draw(at);
    if(list){
      [...el('list').children].forEach((item,i)=>{
        item.className=at<0?'':i<at?'done':i===at?'now':'next';
        item.ariaCurrent=i===at?'step':null;
      });
      el('list').className='run-list'+(at<0?'':' started');
    }
    el('play').textContent=timer!==undefined?'Pause':at<0?'Play':at===last?'Play again':'Continue';
    el('back').disabled=el('reset').disabled=at<0;
    el('step').disabled=at===last;
  }
  el('play').onclick=()=>{
    if(timer!==undefined) go(at);
    else go(at===steps.length-1?0:at+1,true);
  };
  el('step').onclick=()=>go(at+1);
  el('back').onclick=()=>go(at-1);
  el('reset').onclick=()=>go(-1);
  if(list) el('list').onclick=({target})=>{
    const button=target.closest('button');
    if(button) go(Number(button.value));
  };
  // Choosing an option plays its result, unless the reader prefers no motion.
  return (next,play)=>{
    steps=next;
    if(list) el('list').innerHTML=steps.map(({title,text},i)=>
      '<li><button value="'+i+'" data-number="'+(i+1)+'"><b>'+title+'</b><span>'+text+'</span></button></li>').join('');
    const start=play&&!matchMedia('(prefers-reduced-motion: reduce)').matches;
    go(start?0:-1,start);
  };
}

// Illustrate the two independent compiler calls in examples/zig-objects.
if(page==='architecture'){
  const el=id=>byId('calc-'+id);
  const load=player('calc',at=>{el('flow').dataset.step=at+1});
  const here='Your computer';
  const choice={route:'remote',code:'original'};

  function path(part,kind,place,action){
    el(part+'-site').dataset.kind=kind;
    el(part+'-place').textContent=place;
    el(part+'-action').textContent=action;
    el(part+'-file').textContent={
      worker:'sent back to you',client:'made on your computer',cache:'kept from the last build'
    }[kind];
  }

  function configure(play){
    const {route}=choice, edit=choice.code==='edit';
    const remote=route==='remote',auto=route==='auto';
    const add=remote?'Worker A':here;
    const mul=edit?here:remote?'Worker B':auto?'Worker A':here;
    path('add',remote?'worker':'client',add,'compiles addition');
    path('mul',edit?'cache':route==='local'?'client':'worker',mul,edit?'already has this file':'compiles multiplication');
    el('result').textContent=edit?'49':'42';
    el('command').textContent='GUST_ROUTE='+route+(remote?' GUST_WORKER_SLOTS=1':auto?' GUST_LOCAL_JOBS=1':'')+
      ' gust --trace=json zig build -j2 -Doptimize=small';
    el('change').textContent=edit?
      'After the first build, change add.zig to return a + b + 1. Keep Gust’s cache and rebuild. Run ./zig-out/bin/calc to see 49.':
      'Start with no copies of either result. After the build, run ./zig-out/bin/calc to see 42.';

    load([
      edit?{title:'Zig asks for two files',text:'Only add.zig changed. Your computer still has a matching copy of mul.o.'}:
        {title:'Zig asks for two files',text:'The calculator needs add.o and mul.o. Neither has to wait for the other.'},
      edit?{title:'Only addition is compiled',text:add+' compiles the new add.zig. Nobody compiles multiplication again.'}:
        route==='local'?{title:'Your computer compiles both',text:'No other computer is involved.'}:
        {title:'Two computers work at once',text:auto?
          'In this example your computer has room for one file. It compiles addition, and worker A takes multiplication.':
          'Worker A compiles addition while worker B compiles multiplication.'},
      remote?{title:'Results come back',text:edit?'Worker A returns add.o. mul.o is already on your computer.':
          'Worker A returns add.o, and worker B returns mul.o.'}:
        auto&&!edit?{title:'The result comes back',text:'Worker A returns mul.o. Your computer made add.o itself.'}:
        {title:'Both files are ready',text:'Both are already on your computer.'},
      {title:'Your computer makes the program',text:'Gust checks both files. Zig joins them with main.zig into one program, calc.'},
      {title:'You run it',text:edit?'The new addition adds 1 to the sum: (1 + 5 + 1) × 7 = 49.':'(1 + 5) × 7 = 42.'}
    ],play);
  }

  for(const name of ['route','code']) el(name).onchange=({target})=>{
    choice[name]=target.value;
    configure(true);
  };
  configure(false);
}
