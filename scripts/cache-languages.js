// Show the guide for one language. The guides are built from docs/guides.
if(page==='languages'){
  const names=data.languages;
  const show=name=>{
    for(const other of names) byId('guide-in-'+other).hidden=other!==name;
    byId('language-'+name).checked=true;
  };
  const wanted=query.get('language');
  show(names.includes(wanted)?wanted:names[0]);
  byId('language').onchange=({target})=>{
    show(target.value);
    // Keep the address ready to share.
    history.replaceState(null,'','?tab=languages&language='+target.value);
  };
}
