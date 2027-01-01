// Synthetic browser checks; the HTTP route fixture never contacts a live backend.
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const http = require('node:http');
const { chromium } = require('playwright');

const output = process.argv[2];
const executablePath = process.env.SERAPH_UI_TEST_BROWSER;
if (!output || !executablePath) throw new Error('Pass an external output directory and SERAPH_UI_TEST_BROWSER');
fs.mkdirSync(output, { recursive: true });
const html = fs.readFileSync(path.join(__dirname, 'save-admin.html'), 'utf8');
const code = html.split('<script>')[1].split('</script>')[0];
new vm.Script(code);
const codec = vm.createContext({ JSON, Number, BigInt, Object, WeakSet, Array, String, Error });
vm.runInContext(code.slice(0, code.indexOf('const S =')), codec);
const parse = text => { codec.text = text; return vm.runInContext('parseJSON(text)', codec); };
const encode = value => { codec.value = value; return vm.runInContext('encodeJSON(value)', codec); };
const preciseCases = ['9223372036854775807', '9007199254740993', '-9007199254740993', '-0', '0.1234567890123456789012345', '1e-1234', '[1,9223372036854775807,0.123456789012345678901]', '{"a":9223372036854775807,"__proto__":{"polluted":true}}'];
for (const text of preciseCases) assert.equal(encode(parse(text)), text);
const invalidCases = ['01', '1.', '1e', '[1,]', '{"a":1,}', '{}{}', '"line\nfeed"'];
for (const text of invalidCases) assert.throws(() => parse(text));
assert.equal(vm.runInContext('String(integerSum(new RawNumber("9223372036854775806"),1))', codec), '9223372036854775807');
assert.equal(vm.runInContext('({}).polluted', codec), undefined);
assert.throws(() => vm.runInContext('safeInteger("9007199254740993","ID",1)', codec));

let archive = parse('{"format":"lilypad-export/1","exportedAt":1,"editorRevision":"' + 'a'.repeat(64) + '","account":{"userId":9223372036854775807,"userName":"合成测试账号","rank":2,"registeredAt":1},"tables":{"user_profile":[{"_userName":"合成测试账号","_rank":2}],"user_item":[{"_id":1,"_num":4,"_totalNum":4,"precise":0.123456789012345678901,"wide":9223372036854775807}],"user_currency":[],"user_character":[],"user_accessory":[],"user_weapon":[]},"hashes":{},"stats":{"tableCount":6,"rowCount":2},"extras":{"paymentBalance":{"balance_free_gem":10,"balance_charge_gem":2,"balance_total_gem":12}}}');
const futureTable = 'future"><img src=x onerror="globalThis.__syntheticInjected=true">';
const futureField = 'field"><img src=x onerror="globalThis.__syntheticInjected=true">';
Object.defineProperty(archive.tables, futureTable, { value: [{ future: 1 }], enumerable: true, writable: true });
Object.defineProperty(archive.tables, '__proto__', { value: [{ future: 1 }], enumerable: true, writable: true });
Object.defineProperty(archive.tables.user_item[0], futureField, { value: 'synthetic text', enumerable: true, writable: true });
archive.stats.tableCount = 8; archive.stats.rowCount = 4;
const backup = encode(archive);
const state = () => ({ ok: true, userId: '9223372036854775807', rank: 2, clearedMainStoryId: 1, editorRevision: archive.editorRevision, latestStory: [], chapterIndex: [], storyIndex: [{ id: 1, label: 'MC01', desc: '合成话数' }], sixSense: [], memoryStory: [], memoryStoryIndex: [], titleBadge: [], badgeGroups: [], userStory: [] });
const imports = [], modifies = [], errors = [];
let failImport = false, browser;
const server = http.createServer((_req, res) => { res.writeHead(404); res.end(); });
const jsonReply = (route, body, status = 200) => route.fulfill({ status, contentType: 'application/json', body: typeof body === 'string' ? body : JSON.stringify(body) });

async function run() {
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  const base = 'http://127.0.0.1:' + server.address().port;
  browser = await chromium.launch({ executablePath, headless: true, args: ['--no-first-run'] });
  const page = await browser.newPage({ viewport: { width: 390, height: 844 }, deviceScaleFactor: 1 });
  page.on('pageerror', error => errors.push(error.message));
  await page.route('**/*', async route => {
    const request = route.request(), url = new URL(request.url()), endpoint = url.pathname;
    if (endpoint === '/save/') return route.fulfill({ contentType: 'text/html', body: html });
    if (endpoint === '/api/login') {
      assert.equal(JSON.parse(request.postData()).token, 'synthetic-admin-token');
      return jsonReply(route, { ok: true, token: 'synthetic-tool-session' });
    }
    if (!endpoint.startsWith('/api/')) return route.fulfill({ status: 404, body: '' });
    assert.equal(request.headers()['x-tool-token'], 'synthetic-tool-session');
    if (endpoint === '/api/save-editor/export') {
      if (url.search) assert.equal(url.searchParams.get('userId'), '9223372036854775807');
      return jsonReply(route, encode(archive));
    }
    if (endpoint === '/api/save-editor/names') return jsonReply(route, { ok: true, dir: 'names', files: { zh: '{"1":"合成物品"}' } });
    if (endpoint.startsWith('/api/save-editor/master/')) return jsonReply(route, '{"items":[{"id":1,"name":"合成物品","label":"Synthetic.Item"},{"id":9223372036854775807,"name":"合成大整数物品","label":"Synthetic.Wide"}]}');
    if (endpoint === '/api/save-editor/backups') {
      assert.equal(url.searchParams.get('userId'), '9223372036854775807');
      return jsonReply(route, { ok: true, dir: 'backups', kept: 60, items: [{ name: 'archive-1-synthetic-before.json', mtime: '2026-01-01', size: 100 }] });
    }
    if (endpoint.startsWith('/api/save-editor/backup/')) {
      assert.equal(url.searchParams.get('userId'), '9223372036854775807'); return jsonReply(route, backup);
    }
    if (endpoint === '/api/save-editor/state') {
      assert.equal(url.searchParams.get('userId'), '9223372036854775807'); return jsonReply(route, state());
    }
    if (endpoint === '/api/save-editor/import') {
      assert.equal(url.searchParams.get('userId'), '9223372036854775807');
      const text = request.postData(); assert(text.includes('"userId":9223372036854775807'));
      const body = parse(text); imports.push({ force: body.force, revision: body.revision, text });
      if (failImport) { failImport = false; return jsonReply(route, { ok: false, error: '存档版本已变化' }, 409); }
      assert(body.force === false || body.force === true); archive = body.archive; archive.editorRevision = 'b'.repeat(64);
      return jsonReply(route, { ok: true, message: '合成写入成功', backup: 'synthetic-before.json' });
    }
    if (endpoint === '/api/save-editor/modify') {
      const text = request.postData(); assert(text.includes('"userId":9223372036854775807'));
      const body = parse(text); assert.equal(body.revision, archive.editorRevision); modifies.push(body);
      return jsonReply(route, { ok: true, backup: 'synthetic-shortcut-before.json', applied: ['rank'] });
    }
    if (endpoint === '/api/logout') return jsonReply(route, { ok: true });
    return jsonReply(route, { ok: false, error: 'unsupported fixture route' }, 404);
  });
  await page.goto(base + '/save/');
  await page.locator('#adminToken').fill('synthetic-admin-token'); await page.locator('#doLogin').click();
  await page.locator('#who').filter({ hasText: '9223372036854775807' }).waitFor();
  assert.equal(await page.locator('#targetUserId').inputValue(), '9223372036854775807');
  assert.equal(await page.evaluate(() => { try { validateArchive({ ...S.archive, account: { ...S.archive.account, userId: String(S.archive.account.userId) } }); return false; } catch { return true; } }), true);
  await page.screenshot({ path: path.join(output, 'synthetic-mobile-overview.png'), fullPage: true });
  await page.locator('#tabs button[data-t="user_item"]').click(); await page.locator('#tbody').waitFor();
  assert.equal(await page.evaluate(() => globalThis.__syntheticInjected), undefined);
  assert.equal(await page.evaluate(field => [...document.querySelectorAll('input.cf')].some(input => input.dataset.f === field), futureField), true);
  assert.equal(await page.locator('input[data-f="wide"]').inputValue(), '9223372036854775807');
  assert.equal(await page.locator('input[data-f="precise"]').inputValue(), '0.123456789012345678901');
  await page.locator('#openSearch').click(); await page.locator('#qnum').fill('9007199254740993');
  await page.getByRole('button', { name: '+ Synthetic.Wide', exact: true }).click();
  assert.equal(await page.evaluate(() => S.archive.tables.user_item.length), 1);
  await page.locator('#qnum').fill('2'); await page.getByRole('button', { name: '+ Synthetic.Wide', exact: true }).click();
  await page.waitForFunction(() => S.archive.tables.user_item.length === 2);
  assert.equal(await page.evaluate(() => String(S.archive.tables.user_item[1]._id)), '9223372036854775807');
  await page.locator('input[data-f="_num"]').first().fill('8'); await page.locator('input[data-f="_num"]').first().blur();
  await page.locator('#save').click(); assert.equal(imports.length, 0); await page.locator('.modal [data-yes]').click();
  await page.waitForFunction(() => !S.writePending); assert.equal(imports.length, 1); assert.equal(imports[0].force, false);
  assert(imports[0].text.includes('0.123456789012345678901')); assert(imports[0].text.includes('"wide":9223372036854775807'));
  assert.equal(parse(imports[0].text).archive.tables[futureTable][0].future, 1);
  assert.equal(parse(imports[0].text).archive.tables.__proto__[0].future, 1);
  assert.equal(String(parse(imports[0].text).archive.tables.user_item[1]._id), '9223372036854775807');
  await page.locator('input[data-f="_num"]').first().fill('9'); await page.locator('input[data-f="_num"]').first().blur(); failImport = true;
  await page.locator('#save').click(); await page.locator('.modal [data-yes]').click(); await page.locator('.modal [data-reload]').waitFor();
  assert.equal(imports.length, 2); assert.equal(imports[1].force, false); await page.locator('.modal [data-no]').click(); assert.equal(imports.length, 2);
  await page.locator('#loadFile').click();
  await page.locator('#archiveFile').setInputFiles({ name: 'synthetic.json', mimeType: 'application/json', buffer: Buffer.from(backup) });
  await page.locator('.modal [data-yes]').click(); assert.equal(imports.length, 2);
  await page.locator('#tabs button[data-t="backups"]').click(); await page.locator('[data-load]').click(); await page.locator('.modal [data-yes]').click(); assert.equal(imports.length, 2);
  await page.locator('#pull').click(); await page.locator('.modal [data-yes]').click(); await page.waitForFunction(() => !S.loading);
  await page.locator('#tabs button[data-t="saveadmin"]').click(); await page.locator('#saRank').waitFor();
  await page.locator('#saRank').fill('3'); await page.locator('#saApply').click(); assert.equal(modifies.length, 0); await page.locator('.modal [data-yes]').click();
  await page.waitForFunction(() => !S.writePending); assert.equal(modifies.length, 1);
  await page.locator('#tabs button[data-t="raw"]').click(); await page.locator('#rawJson').waitFor();
  await page.locator('#rawJson').fill('[{"wide":9223372036854775807,"precise":0.123456789012345678901}]'); await page.locator('#save').click(); assert.equal(imports.length, 2);
  await page.locator('#rawApply').click(); await page.locator('#rawJson').fill('[1]'); await page.locator('#rawApply').click();
  await page.locator('#rawErr').filter({ hasText: '每一行必须' }).waitFor(); assert.equal(imports.length, 2);
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false);
  await page.screenshot({ path: path.join(output, 'synthetic-mobile-raw.png'), fullPage: true });
  await page.locator('#rawPick').selectOption(futureTable);
  assert.equal(await page.locator('#rawPick').inputValue(), futureTable);
  assert.equal(await page.evaluate(() => globalThis.__syntheticInjected), undefined);
  assert.equal(await page.locator('#pane img').count(), 0);
  await page.locator('#rawJson').fill('[{"future":2}]'); await page.locator('#rawApply').click();
  assert.equal(await page.evaluate(name => S.archive.tables[name][0].future, futureTable), 2);
  await page.locator('#rawPick').selectOption('__proto__'); await page.locator('#rawJson').fill('[{"future":3}]');
  assert.equal(await page.evaluate(() => Object.hasOwn(S.rawDrafts, '__proto__')), true);
  await page.locator('#save').click(); assert.equal(imports.length, 2);
  await page.locator('#rawApply').click();
  assert.equal(await page.evaluate(() => S.archive.tables.__proto__[0].future), 3);
  assert.deepEqual(errors, []);
  await page.setViewportSize({ width: 1280, height: 900 }); await page.locator('#tabs button[data-t="overview"]').click();
  await page.screenshot({ path: path.join(output, 'synthetic-desktop-overview.png'), fullPage: true });
  const summary = { format: 'seraph-synthetic-save-ui-verification/1', realDeviceOperations: false, realPlayerPayloadUsed: false, viewportWidths: [390, 1280], scriptSyntaxPassed: true, numericRoundTripCases: preciseCases.length, invalidJSONCasesRejected: invalidCases.length, loginWithAdminTokenPassed: true, exactUnsafeUidBoundToRequests: true, precisionPreservedOnFullImport: true, masterLargeIdPreservedOnAdd: true, unsafeQuantityRejected: true, wholeSaveRequiresConfirmation: true, server409DoesNotAutoForce: true, localJsonLoadDoesNotWrite: true, backupLoadDoesNotWrite: true, shortcutRequiresConfirmation: true, shortcutRevisionAndUidIncluded: true, rawDraftBlocksSave: true, nonObjectRowsRejected: true, stringAccountIdRejected: true, unknownFutureTablesPreserved: true, importedNamesRenderedAsText: true, prototypeNamedTableDraftsPreserved: true, noMobileDocumentHorizontalOverflow: true, pageErrors: errors, apiImportCount: imports.length, apiShortcutCount: modifies.length };
  fs.writeFileSync(path.join(output, 'synthetic-ui-verification.json'), JSON.stringify(summary, null, 2) + '\n');
  console.log(JSON.stringify(summary));
}
run().catch(error => { console.error(error.stack); process.exitCode = 1; }).finally(async () => {
  if (browser) await browser.close(); if (server.listening) await new Promise(resolve => server.close(resolve));
});
