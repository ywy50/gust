// Replay one build through the placement rules in internal/fleet/route.go and
// schedule.go. TestPagesScheduling runs the same builds through the real pool.
// Times are example units. Each worker has one place in this example.
const places=4;
const builds={
  big:{files:16,workers:[{connects:1.03,pace:1.3},{connects:1.61,pace:1.3}]},
  small:{files:4,workers:[{connects:1.03,pace:1.3},{connects:1.61,pace:1.3}]},
  slow:{files:16,workers:[{connects:1.03,pace:1.3},{connects:1.61,pace:4.1}]},
  offline:{files:16,workers:[{connects:1.03,pace:1.3},{connects:null,pace:1.3}]},
  more:{files:24,workers:[1.03,1.27,1.49,1.61].map(connects=>({connects,pace:1.3}))}
};
// Uneven lengths, so no two events fall on the same moment.
const length=file=>3+((file*7)%5)*.71+file*.013+file*file*.0017;
const name=w=>'ABCD'[w];

function replay({files,workers},mode){
  const remote=mode==='remote', useWorkers=mode!=='local';
  // Zig may start four files per place once workers are enrolled.
  const atOnce=useWorkers?Math.max(places+workers.length,4*places):places;
  const bars=[], events=[], agenda=[];
  const lanes=Array(places).fill(null), busy=workers.map(()=>null), online=workers.map(()=>false);
  // local: first attempts, then second attempts. queue: files any worker may take.
  let local=[], second=[], queue=[], next=1, done=0, now=0, usual=0, log;
  const finished=new Map(), holder=new Map(), overdue=new Set();
  const at=(time,run)=>agenda.push({time,run});
  const note=(rule,text)=>log.push({rule,text});
  const without=(list,file)=>list.filter(f=>f!==file);
  const bar=(file,lane,kind,end)=>{
    const b={file,lane,kind,start:now,end};
    bars.push(b);
    return b;
  };

  function startLocal(file,lane,copy){
    const b=bar(file,lane,copy?'copy':'client',now+length(file));
    lanes[lane]=b;
    queue=without(queue,file);
    if(copy) note('second','Your computer has a free place and nothing new to start. Worker '+holder.get(file)+' '+(overdue.has(file)?'takes unusually long for':'has')+' file '+file+', so your computer tries it too.');
    else note('client','Your computer takes file '+file+'.');
    at(b.end,()=>{
      if(b.stopped) return;
      freeLane(b);
      if(!finished.has(file)) finish(file,'client',copy);
    });
  }
  function freeLane(b){
    lanes[b.lane]=null;
    if(local.length) startLocal(local.shift(),b.lane,false);
    else if(second.length) startLocal(second.shift(),b.lane,true);
  }
  function startRemote(file,w){
    const b=bar(file,places+w,'worker',now+length(file)*workers[w].pace);
    busy[w]=b;
    holder.set(file,name(w));
    local=without(local,file);
    note('worker','Worker '+holder.get(file)+' takes file '+file+'.');
    // A second attempt starts at once until a worker has returned a file. Later
    // it waits until this worker takes twice the usual time.
    const again=late=>{
      if(finished.has(file)) return;
      if(late) overdue.add(file);
      const lane=lanes.indexOf(null);
      if(lane>=0) startLocal(file,lane,true);
      else second.push(file);
    };
    if(!remote){
      if(usual) at(now+2*usual,()=>again(true));
      else again(false);
    }
    at(b.end,()=>{
      usual=usual?usual+(b.end-b.start-usual)/8:b.end-b.start;
      busy[w]=null;
      if(finished.has(file)){
        note('worker','Worker '+holder.get(file)+' is free again. Its copy of file '+file+' is no longer needed.');
        dispatch();
        return;
      }
      second=without(second,file);
      dispatch();
      const copy=lanes.find(l=>l?.file===file);
      if(copy){
        copy.stopped=true;
        copy.end=now;
      }
      const freed=copy&&(()=>freeLane(copy));
      finish(file,holder.get(file),false,freed);
    });
  }
  function dispatch(){
    while(queue.length){
      const w=busy.findIndex((b,i)=>online[i]&&!b);
      if(w<0) return;
      startRemote(queue.shift(),w);
    }
  }
  function submit(file){
    if(mode==='local'||mode==='auto'){
      const lane=lanes.indexOf(null);
      if(lane>=0){startLocal(file,lane,false);return}
      local.push(file);
    }
    if(useWorkers) queue.push(file);
    dispatch();
  }
  function finish(file,who,overtook,freed){
    finished.set(file,{who,time:now});
    done++;
    log.unshift({rule:overtook?'second':null,text:who==='client'?
      overtook?'Your computer finishes file '+file+' before worker '+holder.get(file)+', so its result counts.':'Your computer finishes file '+file+'.':
      'Worker '+who+' sends back file '+file+'.'});
    // Mark what the other computer still does for this file as unneeded.
    for(const b of bars) if(b.file===file&&b.end>now) b.decided=now;
    freed?.();
    if(next<=files) submit(next++);
  }

  const moment=run=>{
    log=[];
    run();
    const waiting=[...new Set([...local,...queue])].sort((a,b)=>a-b);
    if(log.length) events.push({time:now,log,waiting,later:Math.max(0,files-next+1),done});
  };
  if(useWorkers) workers.forEach(({connects},w)=>{
    if(connects!==null) at(connects,()=>{online[w]=true;dispatch()});
    else if(remote) at(1.61,()=>{
      // Workers first hands out a file before it knows that the worker is gone.
      const file=w+1;
      note('worker','Worker '+name(w)+' cannot be reached. Your computer compiles file '+file+' itself.');
      startLocal(file,0,false);
      log.pop();
    });
  });
  moment(()=>{
    while(next<=Math.min(files,atOnce)) submit(next++);
    if(remote) workers.forEach(({connects},w)=>{if(connects===null) queue=without(queue,w+1)});
    const asked=Math.min(files,atOnce);
    log=[{rule:mode==='remote'?'worker':'client',text:'Zig asks for '+asked+' files at once. '+(mode==='remote'?'They wait until a worker is connected.':
      'Your computer takes '+Math.min(asked,places)+(asked>places?', and '+(asked-places)+' wait.':'.'))}];
  });
  while(done<files){
    agenda.sort((a,b)=>a.time-b.time);
    const {time,run}=agenda.shift();
    now=time;
    moment(run);
  }
  // Workers may still be busy with files nobody needs when the build ends.
  for(const b of bars) b.end=Math.min(b.end,now);
  return {bars,events,end:now,atOnce,needed:useWorkers&&(remote||files>places),finished:Object.fromEntries(finished)};
}

function showScheduling(){
  const ui=key=>byId('scheduling-'+key);
  const choice={mode:'auto',build:'big'};
  const row=34, still=()=>matchMedia('(prefers-reduced-motion: reduce)').matches;
  let run;
  const percentOf=time=>100*time/run.end+'%';
  const load=player('scheduling',at=>{
    const event=run.events[at], until=at<0?run.end:run.events[at+1]?.time??run.end;
    const cover=ui('cover').style;
    // The cover hides the future. It slides to the next event during each step.
    cover.transition='none';
    cover.left=percentOf(at<0||still()?until:event.time);
    if(at>=0&&!still()){
      void ui('cover').offsetWidth;
      cover.transition='left '+wait(at)+'ms linear';
      cover.left=percentOf(until);
    }
    ui('cover').className='cover'+(at<0?' done':'');
    const waiting=event?.waiting??[], later=event?.later??0;
    const chips=list=>list.map(f=>'<b>'+f+'</b>').join('')||'none';
    ui('waiting').innerHTML=chips(waiting);
    ui('later').innerHTML=chips(Array.from({length:later},(_,i)=>run.files-later+i+1));
    ui('queue').hidden=at<0;
    ui('now').textContent=at<0?'Each block is one file. Time runs from left to right.':event.log.map(l=>l.text).join(' ');
    const rules=at<0?[]:event.log.map(l=>l.rule);
    for(const rule of ['client','worker','second']) ui('rule-'+rule).className=rules.includes(rule)?'now':'';
  },{list:false});
  // Playback follows the example's clock, within limits that stay readable.
  function wait(i){
    const gap=(run.events[i+1]?.time??run.end)-run.events[i].time;
    return Math.round(Math.min(1500,Math.max(450,gap*700)));
  }
  function picture({workers}){
    const block=b=>{
      const width=time=>100*(time-b.start)/(b.end-b.start)+'%';
      const lost=b.stopped||b.decided!==undefined;
      return '<div class="block '+b.kind+(lost?' lost':'')+'" style="left:'+percentOf(b.start)+';width:'+percentOf(b.end-b.start)+';top:'+(b.lane*row+3)+'px">'+b.file+
        (b.decided!==undefined?'<i style="left:'+width(b.decided)+'"></i>':'')+(lost?'<em>✕</em>':'')+'</div>';
    };
    const connecting=workers.map(({connects},w)=>{
      const text=!run.needed?'not needed':connects===null?'cannot connect':'';
      const end=text?run.end:connects;
      return '<div class="block idle" style="left:0;width:'+percentOf(end)+';top:'+((places+w)*row+3)+'px">'+text+'</div>';
    });
    ui('board').style.gridTemplateRows='repeat('+(places+workers.length)+','+row+'px)';
    ui('labels').innerHTML='<div style="height:'+places*row+'px"><b>Your computer</b><small>'+places+' places</small></div>'+
      workers.map((_,w)=>'<div style="height:'+row+'px"><b>Worker '+name(w)+'</b></div>').join('');
    ui('blocks').style.height=(places+workers.length)*row+'px';
    ui('blocks').innerHTML=connecting.join('')+run.bars.map(block).join('');
  }
  function update(play){
    const build=builds[choice.build];
    run={...replay(build,choice.mode),files:build.files};
    const mine=Object.values(run.finished).filter(f=>f.who==='client').length, theirs=build.files-mine;
    ui('outcome').textContent=!theirs?'Your computer compiles all '+mine+' files':!mine?'The workers compile all '+theirs+' files':
      'Your computer compiles '+mine+(mine===1?' file':' files')+', the workers '+theirs;
    ui('rules').hidden=choice.mode!=='auto';
    ui('simple').hidden=choice.mode==='auto';
    ui('simple').textContent=choice.mode==='remote'?
      'With this setting, every file goes to the next free worker. Your computer only compiles a file if its worker fails.':
      'With this setting, every file waits for a free place on your computer.';
    ui('command').textContent='GUST_ROUTE='+choice.mode+' gust zig build';
    picture(build);
    load(run.events.map((_,i)=>({ms:wait(i)})),play);
    if(play&&matchMedia('(max-width:900px)').matches) ui('run').scrollIntoView();
  }
  for(const key of Object.keys(choice)) ui(key).onchange=({target})=>{
    choice[key]=target.value;
    update(true);
  };
  update(false);
}

if(typeof module!=='undefined') module.exports={replay,builds,places,length};
else if(page==='scheduling') showScheduling();
