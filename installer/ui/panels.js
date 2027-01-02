// Colour preference is the only setting stored by the offline editor.
const scheme = matchMedia('(prefers-color-scheme: dark)');
function setTheme(mode) {
  if (!['system','dark','light'].includes(mode)) mode='system';
  $('#theme').value=mode;
  document.documentElement.dataset.tone = mode==='system' ? (scheme.matches?'dark':'light') : mode;
}
try { setTheme(bridge?.theme || localStorage.getItem('my-fedora-theme')); } catch { setTheme('system'); }
scheme.addEventListener('change',()=>setTheme($('#theme').value));
$('#theme').onchange=async e=>{
  const theme=e.target.value;
  setTheme(theme);
  if (bridge?.desktop) {
    try { await copyRequest('appearance',{theme}); } catch (e) { notify(e.message); }
  } else {
    try { localStorage.setItem('my-fedora-theme',theme); } catch { /* private window */ }
  }
};
function addToolPage(page,title,id,path) {
  const b=el('button');
  b.dataset.page=page;
  b.id=id+'-tab';
  b.innerHTML='<svg viewBox="0 0 24 24" aria-hidden="true"><path d="'+path+'"/></svg>';
  b.append(title);
  b.onclick=()=>navigate(page);
  $('nav').append(b);
}
function addPanels() {
  addToolPage(-3,'Профили','profiles','M3 5a2 2 0 0 1 2-2h5l3 3h6a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2zM8 13h8m-4-4v8');
  if (bridge?.desktop) {
    addToolPage(-4,'Журнал','history','M3 12a9 9 0 1 0 2-5.7L3 9M3 3v6h6m3-2v5l4 2');
    addToolPage(-5,'Оборудование','hardware','M5 5h14v14H5zM9 9h6v6H9zM9 2v3m6-3v3M9 19v3m6-3v3M2 9h3m-3 6h3m14-6h3m-3 6h3');
    if (!windows) addToolPage(-6,'Офлайн-набор','offline','M3 12l3-8h12l3 8v7H3zM3 12h18M6 16h2m2 0h2');
  }
}
function showPanel(page) {
  const ids=['profiles','history','hardware','offline'];
  ids.forEach((id,i)=>$('#'+id+'-page').hidden=page!==-3-i);
  if (page===-3) renderProfiles();
  if (page===-4) loadJournal();
  if (page===-5) loadHardware();
  if (page===-6) loadOffline();
  if (page<=-3) window.scrollTo(0,0);
}
function flatID(key) {
  return bridge?.flatIDs?.[key] || extras[key]?.flatpak ||
    (/^(?:flatpak|flathub):/.test(key) ? key.slice(key.indexOf(':')+1) : '');
}
const iconCache=new Map();
const icons = typeof IntersectionObserver==='undefined'?null:new IntersectionObserver(entries=>{
  for (const {target:mark,isIntersecting} of entries) if (isIntersecting) {
    icons.unobserve(mark);
    const id=mark.dataset.app;
    if (!iconCache.has(id)) {
      if(iconCache.size>256) iconCache.delete(iconCache.keys().next().value);
      iconCache.set(id,copyRequest('art',{id}).then(x=>x.image).catch(()=>''));
    }
    iconCache.get(id).then(src=>{
      if (!src || !mark.isConnected) return;
      const img=el('img');img.alt='';img.src=src;
      img.onload=()=>mark.replaceChildren(img);
    });
  }
},{rootMargin:'120px'});
function appMark(key,title) {
  const id=flatID(key);
  const local=bridge?.platform==='linux' && !!id;
  const mark=el(local?'button':'span','app-mark',title.slice(0,1).toLocaleUpperCase());
  if (!local) { mark.setAttribute('aria-hidden','true'); return mark; }
  mark.type='button';
  mark.dataset.app=id;
  mark.title='Сведения и снимок из Flathub';
  mark.setAttribute('aria-label','Сведения о программе '+title);
  mark.onclick=()=>{
    const dialog=$('#art-dialog');
    $('#shot-title').textContent=title;
    $('#shot-summary').textContent=extras[key]?.description || remote.get(key)?.description || id;
    $('#shot-source').textContent='Flathub · '+id+'. Снимок будет загружен при нажатии и сохранён в локальном кеше.';
    $('#shot-image').hidden=true;
    $('#shot-load').hidden=false;
    $('#shot-load').disabled=false;
    $('#shot-load').onclick=async()=>{
      const generation=++shotRequest;
      $('#shot-source').textContent='Загружаем снимок из Flathub…';
      $('#shot-load').disabled=true;
      try {
        const {image}=await copyRequest('art',{id,shot:true});
        if(generation!==shotRequest||!dialog.open) return;
        const img=$('#shot-image');img.alt='Снимок экрана '+title;img.src=image;img.hidden=false;
        $('#shot-source').textContent='Источник · Flathub · '+id;
        $('#shot-load').hidden=true;
      } catch(e) { if(generation===shotRequest) $('#shot-source').textContent=e.message; }
      finally { if(generation===shotRequest) $('#shot-load').disabled=false; }
    };
    dialog.showModal();
  };
  icons?.observe(mark);
  return mark;
}
let shotRequest=0;
$('#shot-close').onclick=()=>$('#art-dialog').close();
$('#art-dialog').onclose=()=>{shotRequest++;$('#shot-image').removeAttribute('src');};

let journal=[];
const formatDate=seconds=>new Date(seconds*1000).toLocaleString('ru-RU',{dateStyle:'short',timeStyle:'short'});
async function loadJournal() {
  $('#history-status').textContent='Читаем журнал…';
  $('#history-refresh').disabled=true;
  try {
    journal=(await copyRequest('journal',{})).items||[];
    for (const [selector,key,all] of [['#history-action','action','Все действия'],['#history-result','outcome','Все результаты']]) {
      const field=$(selector),prev=field.value;
      field.replaceChildren(new Option(all,''));
      const values=[...new Set(journal.map(e=>e[key]))].sort(collator.compare);
      for(const value of values)field.add(new Option(value,value));
      field.value=values.includes(prev)?prev:'';
    }
    showJournal();
  } catch(e){$('#history-status').textContent=e.message;}
  finally{$('#history-refresh').disabled=false;}
}
function showJournal() {
  const items=$('#history-list'),q=$('#history-query').value.toLowerCase().trim();
  const action=$('#history-action').value,result=$('#history-result').value;
  const start=Date.now()/1000-Number($('#history-days').value)*86400;
  items.replaceChildren();
  for (const entry of journal){
    if (entry.at<start || (action&&entry.action!==action)||(result&&entry.outcome!==result) ||
      ![entry.title,entry.source,entry.before,entry.after].join(' ').toLowerCase().includes(q))continue;
    const row=el('article','split-row'), desc=el('div');
    const versions=[entry.before,entry.after].filter(Boolean).join(' → ');
    desc.append(el('strong','',entry.title),el('p','',[entry.action,entry.source,versions].filter(Boolean).join(' · ')));
    const state=entry.outcome==='Готово'?'done':entry.outcome==='Ошибка'?'failed':'manual';
    row.append(desc,el('time','',formatDate(entry.at)),el('span','outcome '+state,entry.outcome));
    items.append(row);
  }
  $('#history-status').textContent='Записей · '+items.children.length;
  if (!items.children.length)items.append(el('p','empty-state',journal.length?'Нет записей по выбранным условиям.':'Здесь появятся результаты установки, обновления и других действий.'));
}
$('#history-refresh').onclick=loadJournal;
for (const id of ['query','action','result','days']) $('#history-'+id).oninput=showJournal;
async function loadHardware() {
  if ($('#hardware-refresh').disabled) return;
  const list=$('#device-list'), info=$('#hardware-info');
  $('#hardware-refresh').disabled=true;
  info.textContent='Определяем устройства…';
  list.replaceChildren();$('#hardware-notes').replaceChildren();
  try{
    const data=await copyRequest('hardware',{});
    info.replaceChildren(el('strong','',data.platform),el('span','','Secure Boot · '+data.secure));
    for (const d of data.devices||[]){
      const row=el('article','device');
      row.append(el('h2','',d.kind),el('strong','',d.name));
      if (d.driver) row.append(el('p','','Драйвер · '+d.driver));
      if (d.package) row.append(el('code','',[d.package,d.version].filter(Boolean).join(' · ')));
      row.append(el('p',d.offer?'manual':'',d.state));
      if (d.offer) {
        const button=el('button','soft','Проверить пакет…');
        button.onclick=()=>previewCopy({title:d.package,device:d},'driver');
        row.append(button);
      }
      list.append(row);
    }
    if(!list.children.length) list.append(el('p','empty-state','Нет доступных сведений об устройствах.'));
    for (const text of data.notes||[])$('#hardware-notes').append(el('p','help',text));
  }catch(e){info.textContent=e.message;}
  finally{$('#hardware-refresh').disabled=false;}
}
$('#hardware-refresh').onclick=loadHardware;
function bytesLabel(size) {
  if (!(size>0))return '0 Б';
  const n=Math.min(3,Math.floor(Math.log(size)/Math.log(1024)));
  return (size/1024**n).toLocaleString('ru-RU',{maximumFractionDigits:1})+' '+['Б','КиБ','МиБ','ГиБ'][n];
}
function watchTransfer(id,text) {
  const box=$(id),meter=el('progress'),status=el('span','',text);
  box.replaceChildren(meter,status);box.hidden=false;
  let active=true;
  async function poll() {
    try{
      const data=await copyRequest('progress',{});
      if(!active)return;
      const {received,total,rate,stage,attempt}=data;
      const labels=[stage||text];
      if(attempt>1)labels.push('попытка '+attempt+' из 4');
      if(total>0){
        meter.max=total;meter.value=Math.min(total,received);
        labels.push(bytesLabel(received)+' из '+bytesLabel(total));
      }else{
        meter.removeAttribute('value');
        if(received>0)labels.push(bytesLabel(received));
      }
      if(rate>0){
        labels.push(bytesLabel(rate)+'/с');
        if(total>received){
          const sec=Math.ceil((total-received)/rate);
          labels.push('осталось ≈ '+(sec>60?Math.ceil(sec/60)+' мин':sec+' с'));
        }
      }
      status.textContent=labels.join(' · ');
    }catch{ /* The operation itself reports errors. */ }
    if(active) setTimeout(poll,650);
  }
  poll();
  return ()=>{active=false;box.hidden=true;box.replaceChildren();};
}
let updateTransfer,seenNotice='';
function renderActivity(state) {
  if (state.running && !updateTransfer)updateTransfer=watchTransfer('#update-progress',state.running);
  if (!state.running && updateTransfer){updateTransfer();updateTransfer=null;}
  $('#update-reboot').hidden=!state.result?.reboot;
  const wait=state.waiting||[];
  $('#update-waiting').hidden=!wait.length;
  $('#waiting-text').textContent=wait.join(', ')+'. Полностью закройте программы, включая трей. Повторим проверку в течение минуты. Ожидание действует до 6 часов, пока открыта My Fedora.';
  if(state.noticeID && state.noticeID!==seenNotice){
    seenNotice=state.noticeID;
    if(!state.installed || !state.prefs.notifications) notify(state.notice);
  }
}
$('#waiting-cancel').onclick=()=>desktopRequest('updates-cancel-wait');
async function loadRecovery() {
  if (!bridge?.desktop)return;
  try{
    const res=await post('recovery',{});
    if(!res.ok)return;
    const data=await res.json();
    $('#recovery-bar').hidden=!data.id;
    if(!data.id)return;
    $('#recovery-message').textContent=data.error||[formatDate(data.created),'Выполнено '+data.completed+' из '+data.total,'Повторно проверим версии и источники'].join(' · ');
    $('#recovery-review').hidden=!!data.error;
    $('#recovery-review').onclick=()=>showFavorites(false,data.id);
    $('#recovery-dismiss').onclick=async()=>{
      try{await copyRequest('discard-plan',{id:data.id});$('#recovery-bar').hidden=true;}
      catch(e){notify(e.message);}
    };
  }catch{ /* Status will be checked on the next launch. */ }
}
