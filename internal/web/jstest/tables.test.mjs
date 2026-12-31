import { test, beforeEach, mock } from 'node:test';
import assert from 'node:assert/strict';
import { install, serve, settle, calls, downloads, answerDialog, button, $, $$ } from './dom.mjs';

install();
const api = await import('../static/js/api.js');
const releases = await import('../static/js/releases.js');
const artists = await import('../static/js/artists.js');
const cookies = await import('../static/js/cookies.js');

const release = (id, extra = {}) => ({ id, artist: 'IVE', title: `Song ${id}`, date: '2026-03-01', title_track: '', mv: '', spotify: '', ...extra });
let releaseData = [];
let artistData = [];
let reloadedWith = [];
let selected = [];

serve({
  'GET /api/releases': () => ({ status: 200, body: releaseData }),
  'GET /api/artists': () => ({ status: 200, body: artistData }),
});
releases.initReleases();
artists.initArtists();
cookies.initCookies();
artists.setArtistsChangedCallback((o) => reloadedWith.push(o));
artists.setArtistSelectCallback((name) => selected.push(name));

const writes = () => calls.filter((c) => c.method !== 'GET');
const boxes = (table) => $$(`${table} input[type=checkbox]`);
const toasts = () => $$('.toast span').map((s) => s.textContent);

beforeEach(async () => {
  releaseData = [release(1), release(2), release(3)];
  artistData = [
    { artist_id: 1, name: 'IVE', gender: 'female', is_active: true },
    { artist_id: 2, name: 'BTS', gender: 'male', is_active: false },
  ];
  await releases.loadReleases();
  await artists.loadArtists();
  if ($('.toast-host')) $('.toast-host').textContent = '';
  artists.setReleaseCounts({ IVE: 3 });
  calls.length = 0;
  reloadedWith = [];
  selected = [];
});

test('safeLink allows only http and https', () => {
  assert.equal(api.safeLink(' https://x.example/a '), 'https://x.example/a');
  for (const bad of ['javascript:alert(1)', 'data:text/html,x', 'JavaScript:x', 'not a url', '', null]) {
    assert.equal(api.safeLink(bad), null, String(bad));
  }
});

test('CSV export has a UTF-8 BOM and revokes its URL after the download started', async () => {
  mock.timers.enable({ apis: ['setTimeout'] });
  downloads.length = 0;
  api.exportToCSV('a.csv', [{ name: '아이브 "x"' }], { name: 'Name' });
  assert.equal(downloads[0].revoked, false);
  mock.timers.tick(1000);
  assert.equal(downloads[0].revoked, true);
  mock.timers.reset();
  const bytes = new Uint8Array(await downloads[0].blob.arrayBuffer());
  assert.deepEqual([...bytes.slice(0, 3)], [0xef, 0xbb, 0xbf]);
  assert.equal(new TextDecoder().decode(bytes), '"Name"\n"아이브 ""x"""');
});

test('deleting the last page keeps the releases table populated', async () => {
  releaseData = Array.from({ length: 51 }, (_, i) => release(i + 1));
  await releases.loadReleases();
  await button($('#releases-pager'), 'Next →').click();
  assert.equal(boxes('#releases-table').length, 1);

  releaseData = releaseData.slice(0, 50);
  await releases.loadReleases();
  assert.equal(boxes('#releases-table').length, 50);
});

for (const [table, checkAll, render] of [
  ['#releases-table', '#rel-check-all', () => releases.renderReleases()],
  ['#artists-table', '#artist-check-all', () => artists.renderArtists()],
]) {
  test(`${table}: a re-render drops select-all and the shift-click anchor`, async () => {
    $(checkAll).checked = true;
    await boxes(table)[0].click();
    render();
    assert.equal($(checkAll).checked, false);
    await boxes(table)[1].fire('click', { shiftKey: true });
    assert.equal(boxes(table)[0].checked, false, 'the old anchor must not extend the selection');
  });
}

test('shift-click selects the range between two rows', async () => {
  await boxes('#releases-table')[0].click();
  boxes('#releases-table')[2].checked = true;
  await boxes('#releases-table')[2].fire('click', { shiftKey: true });
  assert.deepEqual(boxes('#releases-table').map((b) => b.checked), [true, true, true]);
  assert.equal($('#rel-delete').disabled, false);
});

test('a failed scrape shows the error and reloads what was saved', async () => {
  serve({ 'POST /api/parse': () => ({ status: 502, body: 'parser failed after saving 2 releases' }) });
  await $('#parser-form').fire('submit');
  assert.equal($('#parse-msg').textContent, 'Scraper error: parser failed after saving 2 releases');
  assert.ok(calls.some((c) => c.url === '/api/releases'));
  assert.equal($('#parse-btn').disabled, false);
});

test('release delete asks first and reports failures as a toast', async () => {
  serve({ 'DELETE /api/releases/1': () => ({ status: 500, body: 'boom' }) });
  button($('#releases-table'), 'Delete').click();
  assert.equal(await answerDialog('Cancel'), 'Delete release "Song 1" (IVE)?');
  assert.deepEqual(writes(), []);

  button($('#releases-table'), 'Delete').click();
  await answerDialog('Confirm');
  assert.deepEqual(writes().map((c) => c.method), ['DELETE']);
  assert.deepEqual(toasts(), ['Delete failed: boom']);
});

test('bulk release delete sends the checked ids only after confirmation', async () => {
  serve({ 'POST /api/releases/delete': { deleted: 2 } });
  await boxes('#releases-table')[0].click();
  await boxes('#releases-table')[2].click();
  $('#rel-delete').click();
  await answerDialog('Cancel');
  assert.deepEqual(writes(), []);
  $('#rel-delete').click();
  await answerDialog('Confirm');
  assert.deepEqual(writes()[0].body, { ids: [1, 3] });
});

const nameCell = () => $('#artists-table td[data-cell="name"]');
const startRename = async () => {
  await nameCell().fire('dblclick');
  const input = $('.inline-rename');
  assert.equal(document.activeElement, input);
  return input;
};

test('the artist name is plain text and double-click renames it', async () => {
  assert.equal(nameCell().querySelector('a, button'), null);
  await nameCell().querySelector('span').click();
  assert.deepEqual(selected, []);
  await button($('#artists-table'), '3').click();
  assert.deepEqual(selected, ['IVE'], 'the release count still opens releases');

  serve({ 'PATCH /api/artists/1': {} });
  const input = await startRename();
  input.value = ' IVE2 ';
  await input.fire('keydown', { key: 'Enter' });
  await settle();
  assert.deepEqual(writes(), [{ method: 'PATCH', url: '/api/artists/1', body: { name: 'IVE2' } }]);
});

test('Escape cancels a rename even though removing the input blurs it', async () => {
  const input = await startRename();
  input.value = 'typo';
  await input.fire('keydown', { key: 'Escape' });
  await settle();
  assert.deepEqual(writes(), []);
  assert.equal($('.inline-rename'), null);
});

test('Enter that commits IME text does not save the rename', async () => {
  const input = await startRename();
  input.value = '아이';
  await input.fire('keydown', { key: 'Enter', isComposing: true });
  await input.fire('keydown', { key: 'Enter', keyCode: 229 });
  await settle();
  assert.deepEqual(writes(), []);
  assert.equal(document.activeElement, input);
});

test('a refused rename shows a toast and keeps the old name', async () => {
  serve({ 'PATCH /api/artists/1': () => ({ status: 409, body: 'artist already exists' }) });
  const input = await startRename();
  input.value = 'BTS';
  input.blur();
  await settle();
  assert.deepEqual(toasts(), ['Failed to rename: artist already exists']);
  assert.equal(nameCell().textContent, 'IVE');
});

test('artist deletes ask first', async () => {
  serve({ 'DELETE /api/artists/1': {} });
  button($('#artists-table'), 'Delete').click();
  await answerDialog('Cancel');
  await boxes('#artists-table')[0].click();
  $('#artist-delete').click();
  await answerDialog('Cancel');
  assert.deepEqual(writes(), []);

  $('#artist-delete').click();
  assert.match(await answerDialog('Confirm'), /^Delete selected artists \(1\)\?.*\nIVE$/);
  assert.deepEqual(writes().map((c) => c.url), ['/api/artists/1']);
});

test('a partly failed bulk status change shows what was saved', async () => {
  serve({
    'PATCH /api/artists/1': () => { artistData[0].is_active = false; return { status: 200, body: {} }; },
    'PATCH /api/artists/2': () => ({ status: 500, body: 'boom' }),
  });
  artistData[1].is_active = true;
  await artists.loadArtists();
  for (const b of boxes('#artists-table')) await b.click();
  await $('#artist-toggle-active').click();
  await settle();
  assert.deepEqual($$('#artists-table button[data-action="toggle-status"]').map((b) => b.textContent), ['inactive', 'active']);
});

test('a partly failed bulk artist delete reloads releases too', async () => {
  serve({
    'DELETE /api/artists/1': {},
    'DELETE /api/artists/2': () => ({ status: 500, body: 'boom' }),
  });
  for (const b of boxes('#artists-table')) await b.click();
  $('#artist-delete').click();
  await answerDialog('Confirm');
  assert.deepEqual(reloadedWith, [{ reloadReleases: true }]);
});

const cookie = (domain, count) => ({ domain, cookie_count: count, health: 'valid', expires_in_days: 30, updated_at: '2026-01-02 03:04:05' });

test('cookie counts are singular for one and the Count header is numeric', async () => {
  serve({ 'GET /api/cookies': [cookie('a.com', 1), cookie('b.com', 2)] });
  await cookies.loadCookies();
  assert.deepEqual($$('#cookies-table td.num').map((td) => td.textContent), ['1 cookie', '2 cookies']);
  assert.equal($$('#cookies-table th').find((th) => th.textContent === 'Count').className, 'num');
});

test('cookie delete asks first and reports failures as a toast', async () => {
  serve({ 'GET /api/cookies': [cookie('a.com', 1)], 'DELETE /api/cookies/a.com': () => ({ status: 500, body: 'boom' }) });
  await cookies.loadCookies();
  button($('#cookies-table'), 'Delete').click();
  await answerDialog('Cancel');
  assert.deepEqual(writes(), []);
  button($('#cookies-table'), 'Delete').click();
  await answerDialog('Confirm');
  assert.deepEqual(toasts(), ['boom']);
});

test('a partly saved cookie paste still shows the saved domains', async () => {
  serve({ 'GET /api/cookies': [cookie('a.com', 1)], 'PUT /api/cookies/_': () => ({ status: 500, body: 'internal error' }) });
  $('#cookies-table').textContent = '';
  $('#cookie-content-input').value = 'a\tb';
  await $('#cookie-add').fire('submit');
  await settle();
  assert.equal($('#cookie-add .msg').textContent, 'internal error');
  assert.equal($$('#cookies-table tbody tr').length, 1);
});

test('an unreadable cookie record is not reported as valid', async () => {
  serve({ 'GET /api/cookies': [{ domain: 'a.com', health: 'unknown' }] });
  await cookies.loadCookies();
  assert.equal($('#cookies-table .badge').textContent, 'unknown');
});

test('adding artists sends unique names and reports the skipped ones', async () => {
  serve({ 'POST /api/artists/batch': { added: 1, skipped: ['IVE'] } });
  $('#artist-add textarea[name=names]').value = 'aespa, IVE\nAESPA';
  $('#artist-add select[name=gender]').value = 'female';
  await $('#artist-add').fire('submit');
  assert.deepEqual(writes()[0].body, { names: ['aespa', 'IVE'], gender: 'female' });
  assert.equal($('#artist-add .msg').textContent, 'Added: 1 · already existed: IVE');
});

test('JSON import posts the file and restores its button', async () => {
  serve({ 'POST /api/artists/import-json': { added: 2, skipped: [] } });
  const file = { text: async () => '{"female":["a","b"]}' };
  await $('#artist-import-json-file').fire('change', { target: { files: [file] } });
  assert.deepEqual(writes()[0].body, { female: ['a', 'b'] });
  assert.deepEqual(toasts(), ['Imported 2 new artists (0 already existed).']);
  assert.equal($('#artist-import-json').disabled, false);
  assert.equal($('#artist-import-json').textContent, 'Import JSON');
});
