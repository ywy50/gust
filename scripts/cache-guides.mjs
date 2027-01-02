// Turn docs/guides into the "How to use Gust" tab when the site is built. The
// Markdown files stay the only source. Unknown syntax fails the build.
import {readFileSync} from 'node:fs';
import {posix} from 'node:path';

const root='docs/guides/';
// What a reader types first. The language contract must list each command.
export const commands={
  zig:'gust zig build','c-cpp':'gust make',rust:'gust cargo build',
  go:'gust go build -trimpath ./...',hare:'gust hare build',c3:'gust c3c build'
};

const escape=s=>s.replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;').replace(/"/g,'&quot;');
export const slug=s=>s.toLowerCase().replace(/`/g,'').replace(/[^\p{L}\p{N} _-]/gu,'').trim().replace(/ /g,'-');
const tab=name=>'?tab=languages&amp;language='+name;

// Links between guides stay on the site. Everything else opens on GitHub.
function target(href,name,base){
  const site=href.match(/^https:\/\/ywy50\.github\.io\/gust\/(.*)$/);
  if(site) return escape(site[1]||'?tab=architecture');
  if(/^https?:/.test(href)) return escape(href);
  const [path,anchor]=href.split('#');
  if(!path) return '#'+name+'-'+anchor;
  const file=posix.normalize(base+path);
  const guide=file.match(/^docs\/guides\/([\w-]+)\.md$/)?.[1];
  if(guide==='README') return anchor?'#guide-'+anchor:'?tab=languages';
  if(guide) return tab(guide)+(anchor?'#'+guide+'-'+anchor:'');
  return escape('https://github.com/ywy50/gust/blob/main/'+file+(anchor?'#'+anchor:''));
}

export function inline(text,name,base=root){
  return text.split(/(`[^`]+`)/).map((part,i)=>{
    if(i%2) return '<code>'+escape(part.slice(1,-1))+'</code>';
    return escape(part);
  }).join('').replace(/\[((?:[^\]])+)\]\(([^)]+)\)/g,(_,label,href)=>'<a href="'+target(href.replace(/&amp;/g,'&'),name,base)+'">'+label+'</a>')
    .replace(/\*\*(.+?)\*\*/g,'<b>$1</b>');
}

// Split a page into blocks: heading, code, table, list or paragraph.
export function blocks(source){
  const seen=new Map();
  // Repeated headings get a number, like on GitHub.
  const anchor=text=>{
    const id=slug(text), n=seen.get(id)??0;
    seen.set(id,n+1);
    return n?id+'-'+n:id;
  };
  const lines=source.replace(/^---\n[\s\S]*?\n---\n/,'').split('\n');
  const out=[];
  for(let i=0;i<lines.length;){
    const line=lines[i];
    const take=match=>{
      const from=i;
      while(i<lines.length&&match(lines[i])) i++;
      return lines.slice(from,i);
    };
    if(!line.trim()) i++;
    else if(line.startsWith('```')){
      i++;
      const code=take(l=>!l.startsWith('```'));
      if(i>=lines.length) throw Error('Unclosed code block');
      i++;
      out.push({kind:'code',text:code.join('\n')});
    }else if(/^#{1,3} /.test(line)){
      const text=line.replace(/^#+ /,'');
      out.push({kind:'heading',level:line.indexOf(' '),text,anchor:anchor(text)});
      i++;
    }else if(line.startsWith('|')){
      const [head,rule,...rows]=take(l=>l.startsWith('|')).map(l=>l.slice(1,-1).split('|').map(c=>c.trim()));
      if(!rule?.every(c=>/^:?-+:?$/.test(c))||rows.some(r=>r.length!==head.length)) throw Error('Unsupported table: '+line);
      out.push({kind:'table',head,rows});
    }else if(/^(- |\d+\. )/.test(line)){
      const ordered=/^\d/.test(line);
      const items=take(l=>(ordered?/^\d+\. /:/^- /).test(l)).map(l=>l.replace(/^(- |\d+\. )/,''));
      out.push({kind:ordered?'ol':'ul',items});
    }else if(/^(\s|>|<|!\[|#|~|\* |\+ )/.test(line)) throw Error('Unsupported Markdown: '+line);
    else{
      const text=take(l=>l.trim()&&!/^(```|\||#|- |\d+\. )/.test(l)).join(' ');
      if(!text) throw Error('Unsupported Markdown: '+line);
      out.push({kind:'text',text});
    }
  }
  return out;
}

function render(block,name){
  const md=text=>inline(text,name);
  switch(block.kind){
    case 'code': return '<pre><code>'+escape(block.text)+'</code></pre>';
    case 'heading': return '<h3 id="'+name+'-'+block.anchor+'">'+md(block.text)+'</h3>';
    case 'table': return '<div class="scroll" tabindex="0" role="region" aria-label="'+escape(block.head.join(', '))+'"><table class="guide-table"><thead><tr>'+
      block.head.map(c=>'<th scope="col">'+md(c)+'</th>').join('')+'</tr></thead><tbody>'+
      block.rows.map(r=>'<tr>'+r.map(c=>'<td>'+md(c)+'</td>').join('')+'</tr>').join('')+'</tbody></table></div>';
    case 'ol': case 'ul': return '<'+block.kind+'>'+block.items.map(i=>'<li>'+md(i)+'</li>').join('')+'</'+block.kind+'>';
    default: return '<p>'+md(block.text)+'</p>';
  }
}

// Each second-level heading becomes a closed section.
function sections(list,name){
  const out=[];
  for(const block of list){
    if(block.kind==='heading'&&block.level===2) out.push({title:block.text,anchor:block.anchor,body:[]});
    else out.at(-1).body.push(block);
  }
  return out.map(({title,anchor,body})=>'<details id="'+name+'-'+anchor+'"><summary>'+inline(title,name)+'</summary><div class="inside">'+
    body.map(b=>render(b,name)).join('\n')+'</div></details>').join('\n');
}

// The first table of every guide says who turns which input into what.
function machines({rows},name){
  return '<div class="machines">'+rows.map(([who,input,output])=>{
    const worker=/^Worker/.test(who)||/^The worker/.test(output);
    return '<div class="machine '+(worker?'remote':'home')+'"><b>'+inline(who,name)+'</b><span>'+inline(input,name)+'</span><p>'+inline(output,name)+'</p></div>';
  }).join('')+'</div>';
}

export function guides(read=path=>readFileSync(path,'utf8')){
  const index=blocks(read(root+'README.md'));
  const at=title=>index.findIndex(b=>b.kind==='heading'&&b.text===title);
  const listed=index.slice(at('Choose a language')).find(b=>b.kind==='table').rows
    .map(([cell])=>cell.match(/^\[(.+)\]\(([\w-]+)\.md\)$/)).filter(Boolean).map(([,title,name])=>({title,name}));
  return listed.map(({title,name})=>{
    if(!commands[name]) throw Error('Add the first command for '+name);
    const list=blocks(read(root+name+'.md'));
    const first=list.findIndex(b=>b.kind==='heading'&&b.level===2);
    const [heading,answer,...intro]=list.slice(0,first);
    const table=intro.find(b=>b.kind==='table');
    if(heading?.level!==1||answer?.kind!=='text'||!table) throw Error(name+' needs a title, an answer and a table of machines');
    // Smaller headings in the introduction open their own section.
    const split=intro.findIndex(b=>b.kind==='heading');
    const visible=(split<0?intro:intro.slice(0,split)).filter(b=>b!==table);
    const extra=split<0?[]:intro.slice(split).map(b=>b.kind==='heading'?{...b,level:2}:b);
    return {name,title,command:commands[name],html:
      '<h2>'+inline(heading.text,name)+'</h2>\n<p class="first-command"><code>'+escape(commands[name])+'</code></p>\n<p class="answer">'+inline(answer.text,name)+'</p>\n'+
      machines(table,name)+'\n'+visible.map(b=>render(b,name)).join('\n')+'\n'+
      sections(list.slice(first),name)+'\n'+sections(extra,name)};
  });
}

export function languageTab(read=path=>readFileSync(path,'utf8')){
  const all=guides(read);
  const index=blocks(read(root+'README.md'));
  const from=index.findIndex(b=>b.kind==='heading'&&b.text==='Set up the examples');
  return '<fieldset id="language" class="options languages"><legend>Which programming language is your project written in?</legend>'+all.map(({name,title,command},i)=>
    '<label><input type="radio" name="language" id="language-'+name+'" value="'+name+'"'+(i?'':' checked')+'><b>'+escape(title)+'</b><span><code>'+escape(command).split(' ').map(word=>'<i>'+word+'</i>').join(' ')+'</code></span></label>').join('')+'</fieldset>\n'+
    all.map(({name,html},i)=>'<article id="guide-in-'+name+'" class="guide"'+(i?' hidden':'')+'>\n'+html+'\n</article>').join('\n')+
    '\n<section>\n<h2>For every language</h2>\n'+sections(index.slice(from),'guide')+'\n</section>';
}
