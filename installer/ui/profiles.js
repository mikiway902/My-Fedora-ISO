const starterProfiles=[
  {name:'Игровой ПК',description:'Игровые магазины, запись экрана и голосовая связь.',icon:'M8 6h8c3 0 4 3 5 9 1 5-2 6-5 2l-1-1H9l-1 1c-3 4-6 3-5-2 1-6 2-9 5-9zM6 11h4m-2-2v4m7-3h.1m2.9 2h.1',keys:['extra:steam','extra:heroic','extra:prism','extra:obs','local:discord','extra:vlc','flatpak:com.moonlight_stream.Moonlight']},
  {name:'Разработка',description:'Редактор кода, Git, контейнеры и инструменты командной строки.',icon:'m7 7-5 5 5 5m10-10 5 5-5 5M14 4l-4 16',keys:['rpm:code','rpm:git','rpm:python3','rpm:nodejs22','rpm:nodejs22-npm','rpm:podman','cli:ripgrep','rpm:jq','rpm:tree','extra:dbeaver']},
  {name:'Учёба',description:'Конспекты, литература, карточки и вычисления.',icon:'m2 9 10-5 10 5-10 5zM6 11v6q6 5 12 0v-6m4-2v8',keys:['extra:libreoffice','extra:zotero','extra:anki','extra:xournalpp','extra:okular','extra:qalculate','extra:octave','extra:drawio']},
  {name:'Офис',description:'Документы, почта, встречи и безопасный обмен файлами.',icon:'M4 7h16a2 2 0 0 1 2 2v10H2V9a2 2 0 0 1 2-2zM8 7V4h8v3M2 12q10 4 20 0m-10 0v4',keys:['extra:libreoffice','extra:thunderbird','extra:pdfarranger','extra:zoom','extra:localsend','extra:keepassxc','rpm:7zip']}
];
function titleFor(key) { return items[key] || extras[key]?.title || remote.get(key)?.title || key; }
function profileMap(profile) {
  const {chosen,plugins}=decodeProfile(profile);
  const out=new Map();
  for (const key of [...chosen,...(profile.store||[])]) {
    const actual=canonicalKey(key);
    const id=Object.hasOwn(items,actual)||Object.hasOwn(extras,actual)?actual:key;
    if(!out.has(id))out.set(id,[]);
    out.set(id,[...new Set([...out.get(id),...(plugins[id]||[])])].sort());
  }
  return out;
}
function applyMap(map) {
  const next={format:'my-fedora-favorites-v2',selected:[],manual:[],presets:{},extras:[],store:[]};
  for(const [key,ids] of map){
    if(Object.hasOwn(items,key)){
      next[manual.has(key)?'manual':'selected'].push(key);
      if(Object.hasOwn(presets,key))next.presets[key]=ids;
    }else if(Object.hasOwn(extras,key))next.extras.push(key);
    else if(storeID(key))next.store.push(key);
  }
  loadProfile(next);
  notify('Выбрано программ · '+map.size+'. Перед установкой проверьте план.');
}
function renderProfiles(){
  const profile=profileMap(exportProfile());
  const summary=el('div');
  summary.append(el('strong','','Сейчас выбрано · '+profile.size),el('p','','В готовых наборах можно изменить состав. Программы установятся только после проверки и подтверждения.'));
  const button=el('button','soft','Редактировать');
  button.onclick=()=>navigate(0);
  $('#profile-summary').replaceChildren(summary,button);
  $('#import-row').hidden=!bridge;
}
function profileDialog(title,description){
  const dialog=$('#profile-dialog');
  $('#profile-title').textContent=title;
  $('#profile-description').textContent=description;
  $('#profile-issues').replaceChildren();
  $('#profile-lines').replaceChildren();
  $('#profile-count').textContent='';
  $('#profile-append-row').hidden=false;
  $('#profile-append').checked=false;
  $('#profile-apply').disabled=false;
  $('#profile-apply').textContent='Применить';
  $('#profile-cancel').textContent='Отмена';
  if(!dialog.open)dialog.showModal();
  return dialog;
}
function profileChoice(title,description,keys,issues=[]) {
  const dialog=profileDialog(title,description);
  const previous=profileMap(exportProfile());
  const checks=new Map();
  const picked=()=>{
    const result=$('#profile-append').checked?new Map(previous):new Map();
    for(const [key,box] of checks)if(box.checked)result.set(key,result.get(key)||[]);
    return result;
  };
  const count=()=>{
    const n=picked().size;
    $('#profile-count').textContent='Итоговый выбор · '+n;
    $('#profile-apply').disabled=!n||![...checks.values()].some(b=>b.checked);
  };
  for (const [label,values] of issues){
    if(!values.length)continue;
    const details=el('details');
    details.append(el('summary','',label+' · '+values.length),el('p','',values.join(', ')));
    $('#profile-issues').append(details);
  }
  for(const key of keys){
    const row=el('label','profile-line'),check=el('input'),text=el('span','',titleFor(key));
    check.type='checkbox';check.checked=true;check.onchange=count;
    const hints=[];
    if(previous.has(key)) hints.push('Уже выбрано');
    if(manual.has(key)) hints.push('Вручную');
    if(extras[key]) hints.push('Ещё программы');
    if(presets[key]) hints.push('Настройте плагины в «Моих предустановках»');
    if(hints.length)text.append(el('span','info',hints.join(' · ')));
    row.append(check,text);
    $('#profile-lines').append(row);
    checks.set(key,check);
  }
  $('#profile-append').onchange=count;
  $('#profile-apply').onclick=()=>{const result=picked();dialog.close();applyMap(result);};
  count();
}
for (const p of starterProfiles){
  const tile=el('article','profile-tile'),icon=el('span','app-mark');
  icon.innerHTML='<svg viewBox="0 0 24 24" aria-hidden="true"><path d="'+p.icon+'"/></svg>';
  const choose=el('button','soft','Выбрать программы · '+p.keys.length);
  choose.onclick=()=>profileChoice(p.name,'Отметьте нужные программы. По умолчанию набор заменит текущий выбор в окне. Сохранённые файлы и установленные программы останутся на месте.',p.keys);
  tile.append(icon,el('h2','',p.name),el('p','',p.description),choose);
  $('#profile-tiles').append(tile);
}
$('#profile-cancel').onclick=()=>$('#profile-dialog').close();
$('#save-current').onclick=()=>$('#save').click();
function importInventory(data){
  const keys=new Set(), duplicates=new Set(), unknown=new Set();
  const titles=new Map();
  for(const [key,value] of Object.entries(items))titles.set(value.toLowerCase(),key);
  for(const [key,value] of Object.entries(extras))titles.set(value.title.toLowerCase(),key);
  for(const app of data.items||[]){
    let key=app.key;
    if(!Object.hasOwn(items,key)&&!Object.hasOwn(extras,key)){
      if(app.source?.startsWith('Flatpak · flathub')){
        const id='flathub:'+app.id.split('/')[0];
        key=canonicalKey(id);
      }else if(app.key?.startsWith('windows:'))key=titles.get(app.title.toLowerCase());
      if(!key||(!storeID(key)&&!Object.hasOwn(items,key)&&!Object.hasOwn(extras,key))){unknown.add(app.title);continue;}
    }
    if(keys.has(key)){duplicates.add(titleFor(key));continue;}
    keys.add(key);
  }
  profileChoice('Из установленных программ','Распознано · '+keys.size+'. Проверьте выбор. Каждую программу добавим один раз, независимо от количества копий.',[...keys].sort((a,b)=>collator.compare(titleFor(a),titleFor(b))),
    [['Повторные копии',[...duplicates]],['Не распознаны',[...unknown]],['Ошибки проверки',data.errors||[]]]);
}
$('#import-installed').onclick=async()=>{
  const b=$('#import-installed');
  b.disabled=true;b.textContent='Проверяем…';
  try{importInventory(await copyRequest('inventory',{}));}
  catch(e){notify(e.message);}
  finally{b.disabled=false;b.textContent='Сверить список';}
};
function mergeProfile(incoming) {
  const ours=profileMap(exportProfile()),theirs=profileMap(incoming);
  const changes=new Map();
  const dialog=profileDialog('Объединение профилей','Для каждого различия выберите нужный вариант. Одинаковые программы сохранятся автоматически. Затем сохраните результат в новый JSON.');
  $('#profile-append-row').hidden=true;
  const keys=[...new Set([...ours.keys(),...theirs.keys()])].sort((a,b)=>collator.compare(titleFor(a),titleFor(b)));
  for(const key of keys){
    const local=ours.get(key),remoteIDs=theirs.get(key);
    if(JSON.stringify(local)===JSON.stringify(remoteIDs))continue;
    const row=el('div','profile-line'),text=el('span','',titleFor(key)),select=el('select');
    select.setAttribute('aria-label',titleFor(key));
    if(local && remoteIDs){
      const summary=ids=>ids.map(id=>presets[key][id]).join(', ')||'без плагинов';
      text.append(el('small','info','Здесь · '+summary(local)),el('small','info','В файле · '+summary(remoteIDs)));
      select.add(new Option('Оставить местные','local'));
      select.add(new Option('Взять из файла','file'));
      select.add(new Option('Объединить плагины','union'));
    }else{
      text.append(el('small','info',local?'Только здесь':'Только в файле'));
      select.add(new Option('Сохранить','union'));
      select.add(new Option('Исключить','omit'));
    }
    changes.set(key,select);row.append(text,select);$('#profile-lines').append(row);
  }
  $('#profile-count').textContent=changes.size?'Различий · '+changes.size+' из '+keys.length:'Профили совпадают';
  $('#profile-apply').disabled=!changes.size;
  $('#profile-apply').textContent='Объединить';
  $('#profile-apply').onclick=()=>{
    const next=new Map(ours);
    for(const [key,control] of changes){
      if(control.value==='omit')next.delete(key);
      if(control.value==='file')next.set(key,theirs.get(key));
      if(control.value==='union')next.set(key,[...new Set([...(ours.get(key)||[]),...(theirs.get(key)||[])])]);
    }
    dialog.close();applyMap(next);
  };
}
$('#merge-profile').onclick=()=>{choosingFile=true;$('#merge-file').click();};
$('#merge-file').oncancel=()=>{choosingFile=false;};
$('#merge-file').onchange=async e=>{
  const file=e.target.files[0];
  try{
    if(!file)return;
    if(file.size>512*1024)throw Error('Слишком большой файл');
    mergeProfile(JSON.parse(await file.text()));
  }catch{notify('Не удалось прочитать профиль. Текущий выбор сохранён.');}
  finally{choosingFile=false;e.target.value='';}
};
