import { test, mock } from 'node:test';
import assert from 'node:assert/strict';
import { install, serve, settle, calls, answerDialog, button, $, $$ } from './dom.mjs';

install();
const api = await import('../static/js/api.js');
const app = await import('../static/js/app.js');
const settings = await import('../static/js/settings.js');

const entry = (key, value, extra = {}) => ({ key, value, source: 'default', masked: false, default: '', ...extra });
const entries = [
  entry('DOWNLOAD_CONCURRENCY', '4', { min: 1, max: 20 }),
  entry('GEMINI_API_KEY', '', { masked: true }),
  entry('GEMINI_MODEL', 'gemini-b', { default: 'gemini-a' }),
  entry('GEMINI_THINKING', 'default', { options: ['default', 'minimal'] }),
  entry('TRANSLATION_PROMPT', 'p', { default: 'p' }),
];

serve({
  'GET /api/releases': [],
  'GET /api/artists': [],
  'GET /api/translation': { key_rejected: false },
  'GET /api/stats': { artists: 0, active_artists: 0, releases: 0, warnings: [] },
  'GET /api/settings': { settings: entries, system: [{ key: 'WEB_PORT', value: '8080' }] },
  'GET /api/cookies': [],
  'GET /api/downloads/storage': { formatted: '1 MB', files: 2 },
});
await document.fire('DOMContentLoaded');
await settle();

const key = (node, k, props = {}) => node.fire('keydown', { key: k, ...props });
const openSection = async (id) => {
  app.switchTab('settings');
  await settle();
  await $(`#subtab-${id}`).click();
  await settle();
};

test('switching to Releases fetches stats once', async () => {
  calls.length = 0;
  app.switchTab('releases');
  await settle();
  assert.equal(calls.filter((c) => c.url === '/api/stats').length, 1);
});

test('tabs keep one selected, visible panel and move with the arrow keys', async () => {
  app.switchTab('schedule');
  $('#tabbtn-schedule').focus();
  await key($('#tabbtn-schedule'), 'ArrowLeft');
  assert.equal(document.activeElement, $('#tabbtn-settings'));
  assert.deepEqual($$('nav[role=tablist] button').map((b) => b.getAttribute('aria-selected')), ['false', 'false', 'false', 'false', 'true']);
  assert.deepEqual($$('nav[role=tablist] button').map((b) => b.tabIndex), [-1, -1, -1, -1, 0]);
  assert.deepEqual($$('main section[role=tabpanel]').map((s) => s.hidden), [true, true, true, true, false]);
  await settle();
  await key($('#subtab-downloads'), 'x');
  $('#subtab-downloads').focus();
  await key($('#subtab-downloads'), 'End');
  assert.equal(document.activeElement, $('#subtab-system'));
  assert.equal($('#settings-body').getAttribute('aria-labelledby'), 'subtab-system');
});

test('the palette ignores the Enter that commits IME text', async () => {
  app.switchTab('schedule');
  await $('#open-palette').click();
  $('#palette-input').value = 'releases';
  await $('#palette-input').fire('input');
  await key($('#palette-input'), 'Enter', { isComposing: true });
  await key($('#palette-input'), 'Enter', { keyCode: 229 });
  assert.equal($('#cmd-palette').open, true);
  await key($('#palette-input'), 'Enter');
  assert.equal($('#cmd-palette').open, false);
  assert.equal($('#tab-releases').hidden, false);
});

test('the palette scraper action opens the collapsed scraper form', async () => {
  app.switchTab('schedule');
  assert.equal($('.parser-card').open, false);
  await $('#open-palette').click();
  await $$('.palette-item').find((i) => i.textContent.includes('Run Web Scraper')).click();
  assert.equal($('.parser-card').open, true);
  assert.equal(document.activeElement, $('#parse-month'));
});

test('the Gemini key badge follows typing', async () => {
  await openSection('translation');
  const badge = () => $('.pipeline-detail-title-wrap .badge').textContent;
  assert.equal(badge(), 'No Key');
  $('#fld-GEMINI_API_KEY').value = 'AIza-new';
  await $('#fld-GEMINI_API_KEY').fire('input');
  assert.equal(badge(), 'Configured');
});

test('Check Model checks only the selected model', async () => {
  serve({ 'POST /api/translation/models/check': [{ status: 'rate_limited' }] });
  await openSection('translation');
  calls.length = 0;
  await button($('#settings-body'), 'Check Model').click();
  await settle();
  assert.deepEqual(calls.map((c) => c.body), [{ models: ['gemini-b'] }]);
  assert.equal($('.status-badge').textContent, 'rate limited');
});

test('Test Translation sends unsaved edits and nothing else', async () => {
  serve({ 'POST /api/translation/test': { ok: true, result: 'ok', model: 'm', latency_ms: 5 } });
  await openSection('translation');
  button($('#settings-savebar'), 'Revert').click();
  $('#fld-GEMINI_THINKING').value = 'minimal';
  await $('#fld-GEMINI_THINKING').fire('change');
  calls.length = 0;
  await button($('#settings-body'), 'Test').click();
  await settle();
  assert.deepEqual(calls[0].body, { text: '리브 미모 난리도 아니야', target_lang: 'ru', thinking: 'minimal' });
  button($('#settings-savebar'), 'Revert').click();
});

test('settings save posts only changed keys and rejects out-of-range numbers', async () => {
  serve({ 'POST /api/settings': {} });
  await openSection('downloads');
  const field = $('#fld-DOWNLOAD_CONCURRENCY');
  field.value = '99';
  await field.fire('input');
  calls.length = 0;
  await $('#settings-save-btn').click();
  assert.deepEqual(calls, []);
  field.value = '6';
  await field.fire('input');
  assert.equal($('#dirty-count').textContent, '1 unsaved change');
  await $('#settings-save-btn').click();
  await settle();
  assert.deepEqual(calls[0].body, { DOWNLOAD_CONCURRENCY: '6' });
  assert.equal($('#settings-savebar').classList.contains('visible'), false);
});

test('typing into a masked key is refused instead of being dropped', async () => {
  serve({ 'POST /api/settings': {} });
  await openSection('translation');
  $('#fld-GEMINI_API_KEY').value = 'AIza••••••••wxyzNEW';
  await $('#fld-GEMINI_API_KEY').fire('input');
  calls.length = 0;
  await $('#settings-save-btn').click();
  await settle();
  assert.deepEqual(calls.filter((c) => c.method === 'POST'), []);
  assert.ok($('#settings-savebar').classList.contains('visible'));
  button($('#settings-savebar'), 'Revert').click();
});

test('toasts are a mounted live region, dismissable and paused while focused', () => {
  const host = $('.toast-host');
  assert.equal(host.getAttribute('aria-live'), 'polite');
  assert.equal(host.getAttribute('role'), 'region');
  host.textContent = '';
  mock.timers.enable({ apis: ['setTimeout'] });
  api.toast('first');
  api.toast('second');
  const [first, second] = $$('.toast');
  const close = first.querySelector('.toast-close');
  assert.equal(close.getAttribute('aria-label'), 'Dismiss notification');
  close.focus();
  mock.timers.tick(10_000);
  assert.deepEqual($$('.toast'), [first], 'only the unfocused toast expires');
  assert.ok(second);
  close.click();
  assert.equal($$('.toast').length, 0);
  mock.timers.reset();
});

test('confirmDialog is labelled, focuses Cancel and resolves true only for Confirm', async () => {
  for (const [label, want] of [['Cancel', false], ['Confirm', true]]) {
    const answer = api.confirmDialog('Sure?');
    const dialog = $('.confirm-dialog');
    assert.equal(dialog.open, true);
    assert.equal(dialog.getAttribute('aria-labelledby'), dialog.querySelector('h2').id);
    assert.ok(button(dialog, 'Cancel').hasAttribute('autofocus'));
    await answerDialog(label);
    assert.equal(await answer, want);
    assert.equal($('.confirm-dialog'), null);
  }
});

test('the slash key focuses the search of the open tab', async () => {
  app.switchTab('artists');
  document.activeElement.blur();
  await key(document.body, '/');
  assert.equal(document.activeElement, $('#artist-search'));
});
