// Optional smoke test for the exact exported HTML. No server, npm install
// or network is required when playwright-core and a local browser are present.
const { chromium } = require('playwright-core');
const assert = require('node:assert/strict');
const { resolve, join } = require('node:path');
const { pathToFileURL } = require('node:url');
const { mkdirSync } = require('node:fs');

async function testEditor() {
  const file = resolve(process.argv[2] || join(__dirname, '../../output/my-fedora/my-fedora.html'));
  const output = process.env.MY_FEDORA_SCREENSHOTS;
  if (output) mkdirSync(output, { recursive: true });
  const browser = await chromium.launch({ executablePath: process.env.PW_EXE, headless: true });
  try {
    const page = await browser.newPage({ viewport: { width: 1296, height: 850 }, offline: true });
    const errors = [];
    page.setDefaultTimeout(7000);
    page.on('pageerror', e => errors.push(e.message));
    const at = id => page.locator(id);
    const shot = name => output && page.screenshot({path:join(output,name+'.png')});
    const profile = () => page.evaluate(() => exportProfile());
    const merge = data => at('#merge-file').setInputFiles({
      name:'remote.json', mimeType:'application/json', buffer:Buffer.from(JSON.stringify(data))
    });
    await page.goto(pathToFileURL(file).href);
    const initial = await profile();
    const optional = await page.evaluate(() => catalog.optIn);
    assert(optional.includes('rpm:rudesktop'));
    assert(optional.every(key => !initial.selected.includes(key) && !initial.manual.includes(key)));
    const missing = await page.evaluate(() => starterProfiles.flatMap(p =>
      p.keys.filter(k => !Object.hasOwn(items,k) && !Object.hasOwn(extras,k))));
    assert.deepEqual(missing, [], 'template references an unknown program');
    console.log('Initial count',await at('#stats').innerText());
    await shot('html');
    await at('#profiles-tab').click();
    assert.equal(await at('.profile-tile').count(),4);
    await at('#theme').selectOption('dark');
    await shot('profiles');
    await page.reload();
    assert.equal(await at('#theme').inputValue(), 'dark');
    await at('#theme').selectOption('system');
    for (const colorScheme of ['light','dark']) {
      await page.emulateMedia({colorScheme});
      await page.waitForFunction(tone => document.documentElement.dataset.tone === tone, colorScheme);
    }
    await at('#profiles-tab').click();
    for (let i=0; i<4; i++) {
      await at('.profile-tile button').nth(i).click();
      assert(await at('#profile-lines input:checked').count() >= 5);
      await at('#profile-cancel').click();
      assert.deepEqual(await profile(),initial,'cancel changed the selection');
    }
    await at('.profile-tile button').nth(1).click();
    await at('#profile-lines input').nth(1).uncheck();
    await at('#profile-apply').click();
    const local = await profile();
    assert.equal(local.selected.length+local.manual.length,8);
    assert(!local.selected.includes('rpm:git'));
    assert.deepEqual(local.extras,['extra:dbeaver']);
    assert.deepEqual(local.presets['rpm:code'],[]);
    await at('#profiles-tab').click();
    const incoming = {...local,selected:['rpm:git',...local.selected],presets:{'rpm:code':['sst-dev.opencode']}};
    await merge(incoming);
    await at('#profile-lines select[aria-label="Visual Studio Code"]').selectOption('union');
    await at('#profile-apply').click();
    const combined = await profile();
    assert(combined.selected.includes('rpm:git'));
    assert.deepEqual(combined.presets['rpm:code'],['sst-dev.opencode']);
    await at('#profiles-tab').click();
    await merge(combined);
    await at('#profile-dialog[open]').waitFor();
    assert(await at('#profile-apply').isDisabled());
    await at('#profile-cancel').click();
    await merge({ ...combined,store:['../../unsafe'] });
    await page.waitForFunction(() => document.getElementById('notice').textContent.includes('прочитать профиль'));
    assert.deepEqual(await profile(), combined);
    await page.evaluate(() => importInventory({items:[
      {key:'rpm:git',title:'Git'}, {key:'rpm:git',title:'Git'}, {key:'untracked',title:'Local app'}
    ]}));
    assert.equal(await at('#profile-lines input').count(), 1);
    assert.match(await at('#profile-issues').innerText(),/Повторные копии · 1/);
    assert.match(await at('#profile-issues').innerText(),/Не распознаны · 1/);
    await at('#profile-append').check();
    await at('#profile-apply').click();
    assert.deepEqual(await profile(),combined);
    await page.setViewportSize({width:390,height:800});
    await shot('mobile');
    for (const width of [360,760,960,1420]) {
      await page.setViewportSize({width,height:800});
      for (const tab of [0,1,2,-3]) {
        const overflow = await page.evaluate(tab => {
          navigate(tab);
          return document.documentElement.scrollWidth > window.innerWidth;
        },tab);
        assert(!overflow,'Overflow '+width+' tab '+tab);
      }
    }
    assert.deepEqual(errors,[]);
    console.log('PASS themes, opt-in, profiles, merge, invalid JSON fields, duplicates, four widths');
  } finally {
    await browser.close();
  }
}
testEditor().catch(e => { console.error(e); process.exitCode = 1; });
