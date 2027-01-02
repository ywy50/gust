// One eligible Zig call, one enrolled worker. The order follows build.compile,
// Pool.DoZig, Pool.take and Pool.do. Timing choices are example inputs.
function zigPath({mode,client,connection,capacity,copy,worker}){
  const auto=mode==='auto';
  const command=({
    local:'GUST_ROUTE=local gust',remote:'GUST_ROUTE=remote gust',auto:'GUST_ROUTE=auto gust',
    flag:'gust --local',off:'GUST_WORKERS=off gust'
  })[mode]+' --trace=json zig build';
  const steps=[];
  const step=(who,label,why)=>steps.push({who,label,why});
  const finish=(title,event,cached=false,discovered=false)=>({
    title,steps,command,trace:{event,cached,...(discovered?{discovered:true}:{})}
  });
  const local=(why,title='Your computer compiles the file')=>{
    step('Client','Compile add.zig',why);
    step('Client','Use add.o','Gust checks that the code has not changed meanwhile, keeps a copy for next time and gives the file to Zig.');
    return finish(title,'local');
  };
  if(client==='hit'){
    step('Client','Copy found','The compiler, the options and the code all match a file Gust kept here.');
    step('Client','Use add.o','Gust checks the copy and gives it to Zig. It asks no worker, even if you chose workers first.');
    return finish('Your computer reuses its own copy','hit',true);
  }
  step('Client','No copy here','Zig needs add.o, and Gust has no matching copy on your computer.');
  if(!auto&&mode!=='remote') return local('You told Gust to stay on this computer, so it does not ask any worker.');
  if(auto&&connection==='cold'&&capacity==='free')
    return local('Your computer has room. Gust starts here before opening the gateway, even if a worker has a copy.');

  const listed=copy==='listed'||copy==='stale';
  const directory=connection==='direct'?'The list is on your computer.':
    connection==='open'?'The list is on the gateway, which is already connected.':
    auto?'Your computer stays busy, so Gust connects to the gateway to read its list.':
    'You chose workers first, so Gust connects to the gateway right away to read its list.';
  step('Directory',listed?'Points to worker A':'No entry',directory+(listed?
    ' It says that worker A has returned this file before.':
    ' It names no worker for this file, so Gust looks for a computer to do the job.'));
  if(listed&&worker==='offline'){
    step('Worker A','No answer','The connection fails. The entry stays on the list, because worker A may still have the file.');
    return local('Worker A cannot be reached. Your computer compiles the file as soon as it has room.');
  }
  if(copy==='stale')
    step('Worker A','Copy gone','Worker A no longer has the file. Gust asks to remove the outdated entry from the list.');

  const discovered=copy==='listed';
  const cached=discovered||copy==='unlisted';
  if(discovered){
    step('Worker A','Send add.o','Worker A checks its copy and sends it. You send no code, and nobody compiles anything.');
  }else{
    if(auto&&capacity==='free')
      return local('Gust knows of no usable copy, and your computer has room. It gets the job before any worker.');
    if(worker==='offline'){
      step('Worker A','No answer','Worker A is the only worker, and it cannot be reached.');
      return local('No worker can take the job. Your computer compiles the file as soon as it has room, even if you chose workers first.');
    }
    const placement=auto?'Your computer is busy, so worker A gets the job. ':'You chose workers first, so worker A gets the job even if your computer has room. ';
    step('Worker A',cached?'Copy found':'Compile add.zig',placement+(cached?
      'It already has the file, although the list did not say so.':
      'It has no copy, so it asks for the code it is missing and runs Zig.'));
    if(auto&&capacity==='late')
      return local('Your computer gets room while worker A is still busy. In this example it compiles the file too, finishes first and uses its own result.',
        'Your computer overtakes worker A');
  }
  if(worker==='reject'){
    step('Client','File rejected','Your computer cannot restore the file from the reply. Gust does not use it.');
    return local('Your computer compiles the file itself, even if you chose workers first. In this example that works.',
      'Your computer compiles it after all');
  }
  step('Client','Check add.o','Gust checks the file and that your code has not changed meanwhile. It keeps a copy here and notes that worker A has one.');
  return finish(cached?'Worker A sends its copy':'Worker A compiles the file','remote',cached,discovered);
}

// Each situation lists what differs from the first one.
const ordinary={client:'miss',connection:'direct',capacity:'busy',copy:'listed',worker:'ready'};
const situations={
  shared:{},own:{client:'hit'},busy:{copy:'empty'},free:{copy:'empty',capacity:'free'},
  race:{copy:'empty',capacity:'late'},gone:{copy:'stale'},offline:{worker:'offline'},damaged:{worker:'reject'}
};

// What travels between the computers during one step.
function movement(steps,i){
  const {who,label}=steps[i], before=steps[i-1];
  if(who==='Directory') return {lane:'directory',way:'round',text:'add.o?'};
  if(who==='Worker A') return {lane:'worker',way:'out',text:before.label==='Points to worker A'?'add.o?':'job'};
  if(['Check add.o','File rejected'].includes(label)) return {lane:'worker',way:'back',text:'add.o'};
  return null;
}

function showZigPath(){
  const ui=name=>byId('routing-'+name);
  const places={Client:'client',Directory:'directory','Worker A':'worker'};
  const names={Client:'Your computer',Directory:'The list','Worker A':'Worker A'};
  const settings={mode:'auto',...ordinary};
  let steps;
  const load=player('routing',at=>{
    for(const [who,place] of Object.entries(places)){
      const used=steps.some(s=>s.who===who);
      const latest=steps.findLast((s,i)=>s.who===who&&(at<0||i<=at));
      const now=at>=0&&steps[at].who===who;
      ui('at-'+place).className='station '+place+(!used?' unused':now?' now':!latest?' waiting':'')+
        (now&&latest.label==='Compile add.zig'?' working':'');
      ui('state-'+place).textContent=latest?latest.label:used?'…':'Not needed';
    }
    const move=at<0?null:movement(steps,at);
    for(const lane of ['directory','worker']){
      const active=move?.lane===lane;
      ui('lane-'+lane).className='lane'+(active?' '+move.way:'')+(steps.some(s=>places[s.who]===lane)?'':' unused');
      // A new element restarts the movement when two steps use one lane.
      ui('lane-'+lane).innerHTML=active?'<i>'+move.text+'</i>':'';
    }
  });
  function update(play){
    const result=zigPath(settings);
    const pool=settings.client==='miss'&&settings.mode!=='local';
    const asks=result.steps.some(s=>s.who==='Directory');
    ui('capacity').disabled=!pool||settings.mode!=='auto';
    ui('connection').disabled=!pool;
    ui('copy').disabled=ui('worker').disabled=!asks;
    for(const key of Object.keys(ordinary)) ui(key+'-'+settings[key]).checked=true;
    for(const [name,change] of Object.entries(situations)){
      const same=Object.entries({...ordinary,...change}).every(([key,value])=>settings[key]===value);
      ui('situation-'+name).checked=same;
    }
    steps=result.steps;
    ui('command').textContent=result.command;
    ui('alias').hidden=settings.mode!=='local';
    ui('trace').textContent=JSON.stringify(result.trace);
    ui('outcome').textContent=result.title;
    load(steps.map(({who,label,why})=>({title:names[who]+': '+label,text:why})),play);
    // On narrow screens the picture sits below the options.
    if(play&&matchMedia('(max-width:900px)').matches) ui('run').scrollIntoView();
  }
  ui('situation').onchange=({target})=>{
    Object.assign(settings,ordinary,situations[target.value]);
    update(true);
  };
  for(const key of ['mode',...Object.keys(ordinary)]) ui(key).onchange=({target})=>{
    settings[key]=target.value;
    update(true);
  };
  update(false);
}

if(typeof module!=='undefined') module.exports={zigPath,situations,ordinary,movement};
else if(page==='routing') showZigPath();
