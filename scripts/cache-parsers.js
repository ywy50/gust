// Both measured views use the same generated source counts and definitions.
function parserTitle(p){
  return fmt(p.size)+' programs · '+fmt(p.source.LinesPerFile)+' lines each';
}

function recordSize(p){
  return p.records===1?'1 record · '+fmt(p.extra+2)+' fields':fmt(p.records)+' records · '+fmt(p.extra+2)+' fields each';
}

function parserTask(p){
  const record=p.records===1?'one JSON record':'each of '+fmt(p.records)+' JSON records';
  const checks=p.extra?' and '+fmt(p.extra)+' measurements. It checks their weighted sum.':'.';
  return 'Each executable parses '+record+'. Each record has '+fmt(p.extra+2)+
    ' fields including a seed and a program number'+checks+
    ' Zig optimizes for '+(p.optimization==='fast'?'faster execution.':'smaller binaries.');
}

function parserSources(p){
  const s=p.source;
  const bytes=s.MinBytes===s.MaxBytes?fmt(s.MinBytes):fmt(s.MinBytes)+'–'+fmt(s.MaxBytes);
  return table('Source files before compilation, regenerated from both original inputs.',
    ['Source','Files','Lines','Bytes'],[
      ['One program','1',fmt(s.LinesPerFile),bytes],
      ['All numbered programs',fmt(p.size),fmt(s.LinesPerFile*p.size),fmt(s.ProgramBytes)],
      ['Project including shared code',fmt(s.SourceFiles),fmt(s.SourceLines),fmt(s.SourceBytes)]
    ]);
}
