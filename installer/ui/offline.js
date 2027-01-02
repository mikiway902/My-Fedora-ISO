let offlineGeneration = 0;
async function loadOffline() {
  const gen = ++offlineGeneration;
  const list = $('#offline-list'), sets = $('#offline-set'), info = $('#offline-info');
  const prepare = $('#prepare-offline'), open = $('#open-offline');
  const selected = () => [...list.querySelectorAll('input:checked')].map(e => e.value);
  const chosen = selected();
  function count() {
    const n = selected().length;
    prepare.disabled = n === 0;
    info.textContent = n ? 'Выбрано программ · '+n : 'Выберите программы, которые хотите скачать для установки без сети.';
  }
  info.textContent = 'Проверяем доступные форматы…';
  prepare.disabled = open.disabled = sets.disabled = true;
  try {
    const {items,sets:available,root,arch} = await copyRequest('offline-list',{});
    if (gen !== offlineGeneration) return;
    list.replaceChildren();
    sets.replaceChildren();
    $('#offline-about').textContent = root+' · '+arch+'. Скопируйте папку набора целиком в такой же каталог на втором компьютере. Откройте раздел заново, чтобы обновить список.';
    if (!available?.length) sets.add(new Option('Нет готовых наборов',''));
    else {
      for (const id of available) sets.add(new Option(id,id));
      open.disabled = sets.disabled = false;
    }
    for (const item of items || []) {
      const row = el('div','split-row'), label = el('label'), desc = el('span');
      const box = el('input');
      box.type = 'checkbox';
      box.value = item.key;
      box.checked = chosen.includes(item.key);
      box.onchange = count;
      desc.append(el('strong','',item.title),el('p','',[item.source,item.version].filter(Boolean).join(' · ')));
      label.append(box,desc);
      row.append(label);
      list.append(row);
    }
    if (items?.length) count();
    else info.textContent = 'Для этой системы и архитектуры пока нет подходящих файлов.';
    prepare.onclick = () => previewOffline({keys:selected()});
    open.onclick = () => previewOffline({id:sets.value});
  } catch(e) { if (gen === offlineGeneration) info.textContent = e.message; }
}
let offlinePreview = 0;
async function previewOffline(request) {
  const dlg = $('#offline-dialog'), confirm = $('#offline-confirm'), close = $('#offline-close');
  if (dlg.open) return;
  const gen = ++offlinePreview, install = !!request.id;
  const message = $('#offline-message'), steps = $('#offline-steps');
  $('#offline-title').textContent = install ? 'Установка из набора' : 'Создание набора';
  steps.replaceChildren();
  message.textContent = install ? 'Проверяем подписи RPM, контрольные суммы и установленные программы…' : 'Сверяем список с каталогом…';
  confirm.textContent = install ? 'Установить' : 'Скачать';
  confirm.hidden = true;
  close.disabled = false;
  close.textContent = 'Отмена';
  close.onclick = () => dlg.close();
  dlg.oncancel = e => { if (close.disabled) e.preventDefault(); };
  dlg.showModal();
  try {
    const data = await copyRequest('offline-plan',request);
    if (!dlg.open || gen !== offlinePreview) return;
    for (const step of data.steps) steps.append(el('li','',step));
    if (!data.token) {
      message.textContent = 'Все выбранные программы уже установлены.';
      close.textContent = 'Закрыть';
      return;
    }
    message.textContent = install ? 'Проверьте состав набора и изменения на этом компьютере.' : 'Для загрузки файлов понадобится интернет.';
    confirm.hidden = false;
    confirm.onclick = async () => {
      confirm.hidden = true;
      close.disabled = true;
      steps.replaceChildren();
      message.textContent = install ? 'Устанавливаем программы из проверенных файлов…' : 'Подготавливаем набор и проверяем файлы…';
      const finish = watchTransfer('#offline-progress', install ? 'Установка' : 'Загрузка файлов');
      try {
        message.textContent = (await copyRequest('copy-apply',{token:data.token})).status;
      } catch(e) { message.textContent = e.message; }
      finally {
        finish();
        close.disabled = false;
        close.textContent = 'Закрыть';
        loadOffline();
      }
    };
  } catch(e) {
    if (dlg.open && gen === offlinePreview) {
      message.textContent = e.message;
      close.textContent = 'Закрыть';
    }
  }
}
