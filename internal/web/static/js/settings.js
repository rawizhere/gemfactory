import { $, el, tableWrap, api, toast, confirmDialog } from './api.js';
import { render as renderTranslation } from './translation.js';

const FIELD = (key, label, type, opts = {}) => ({ key, label, type, ...opts });

const SECTIONS = [
  {
    id: 'downloads',
    title: 'Downloads',
    fields: [
      FIELD('DOWNLOAD_CONCURRENCY', 'Max Concurrent Downloads', 'number', { hint: 'Parallel download & re-encode jobs' }),
      FIELD('DOWNLOAD_RETENTION_HOURS', 'Auto-Cleanup Retention', 'number', { unit: 'hours', hint: 'Downloaded files older than this are removed hourly' }),
      FIELD('TG_FILE_LIMIT_MB', 'Telegram File Limit', 'number', { unit: 'MB', hint: 'Larger clips are rejected with a "shorter interval" error' }),
      FIELD('CLIP_MAX_DURATION_SECONDS', 'Max Clip Length', 'number', { unit: 'sec', hint: 'Standard quality limit; end past video length clamps to the end' }),
      FIELD('CLIP_MAX_DURATION_HQ_SECONDS', 'Max HQ Clip Length', 'number', { unit: 'sec', hint: 'Limit for hq clips' }),
      FIELD('CLIP_MAX_INTERVALS', 'Max Clips per Message', 'number', { hint: 'Messages with more timecode pairs are rejected' }),
      FIELD('YTDLP_PROXY', 'yt-dlp Proxy', 'text', { placeholder: 'socks5://host:port (empty = direct)', hint: 'Applies to new yt-dlp processes' }),
      FIELD('YTDLP_CDN_STRATEGY', 'YouTube CDN Strategy', 'select', {
        labels: {
          fallback_first: 'Alternative CDNs first, primary last',
          primary_first: 'Primary CDN first, fallback on timeout',
          off: 'Primary CDN only (no fallback)',
        },
        hint: 'Controls how yt-dlp picks googlevideo.com CDN hosts from mn=',
      }),
      FIELD('YTDLP_SOCKET_TIMEOUT', 'yt-dlp Socket Timeout', 'number', { unit: 'sec', hint: 'Per-read socket timeout for yt-dlp' }),
      FIELD('YTDLP_RETRIES', 'yt-dlp Retries', 'number', { hint: 'Download retry count inside yt-dlp before fallback' }),
      FIELD('CLIP_DELETE_STATUS', 'Status Card After Completion', 'select', { labels: { false: 'Keep status message', true: 'Delete status message' } }),
    ],
    extra: 'storage',
  },
  {
    id: 'scraper',
    title: 'Scraper',
    fields: [
      FIELD('SCRAPER_USER_AGENTS', 'User-Agents', 'textarea', { mono: true, hint: 'One per line; on 403 an agent is skipped for 1h and the next is tried. Empty value falls back to the built-in default' }),
    ],
  },
  {
    id: 'encoding',
    title: 'Encoding',
    fields: [
      FIELD('CLIP_CRF', 'Clip Video Quality (CRF)', 'number', { hint: 'H.264 CRF: lower = better quality' }),
      FIELD('SUBS_CRF', 'Subtitled Video Quality (CRF)', 'number', { hint: 'CRF for hardsubbed video' }),
      FIELD('CLIP_PRESET', 'x264 Encoding Preset', 'select', { hint: 'CPU speed vs file compression' }),
      FIELD('CLIP_AUDIO_BITRATE', 'Audio Bitrate', 'select', { hint: 'AAC audio encoding bitrate' }),
    ],
  },
  {
    id: 'grok',
    title: 'Grok',
    fields: [
      FIELD('GROK_ENABLED', 'Enable @grok commands', 'bool', { hint: 'Enable @grok это правда / перескажи / мнение in replies' }),
      FIELD('GROK_RATE_LIMIT', 'Rate Limit (requests per min)', 'number', { unit: 'req/min', hint: 'Grok calls per user per minute, counted across all @grok commands' }),
      FIELD('GROK_MAX_CHARS', 'Max Target Text Length (chars)', 'number', { unit: 'chars', hint: 'Max input character length passed to Grok' }),
    ],
    extra: 'grok',
  },
  {
    id: 'widgets',
    title: 'Widgets',
    fields: [
      FIELD('WIDGET_CLIP_ENABLED', 'Clip Editor Widget', 'bool', { hint: 'Interactive HTML widget for video clipping in private chats' }),
      FIELD('WIDGET_PROGRESS_ENABLED', 'Download Progress Widget', 'bool', { hint: 'Live HTML widget for download & encoding progress in private chats' }),
      FIELD('WIDGET_RELEASES_ENABLED', 'Releases Widget', 'bool', { hint: 'Interactive HTML widget for releases & calendar in private chats' }),
    ],
  },
  { id: 'translation', title: 'Translation', extra: 'translation' },
  { id: 'system', title: 'System Info', extra: 'system' },
];

const state = {
  entries: new Map(),
  edited: new Map(), // key -> raw editor string while unsaved
  system: [],
  active: 'downloads',
};

let loadController = null;
let keyState = { get: () => false, set: () => {} };

export function setKeyRejectedHandlers(get, set) {
  keyState = { get, set };
}

function entryOf(key) {
  return state.entries.get(key) || { value: '', source: 'default', masked: false, default: '' };
}

function effectiveValue(key) {
  return state.edited.has(key) ? state.edited.get(key) : entryOf(key).value;
}

function isDirty() {
  return state.edited.size > 0;
}

function setEdit(key, value) {
  const saved = String(entryOf(key).value ?? '');
  if (String(value) === saved) {
    state.edited.delete(key);
  } else {
    state.edited.set(key, String(value));
  }
  updateSaveBar();
}

function updateSaveBar() {
  const bar = $('#settings-savebar');
  const count = $('#dirty-count');
  if (!bar || !count) return;
  bar.classList.toggle('visible', isDirty());
  count.textContent = `${state.edited.size} unsaved change${state.edited.size === 1 ? '' : 's'}`;
}

function srcBadge(key) {
  const e = entryOf(key);
  if (state.edited.has(key)) return el('span', { class: 'src-badge' }, 'modified');
  return el('span', { class: `src-badge src-${e.source}` }, e.source);
}

function syncAriaInvalid(node) {
  if (!node.matches?.('input, select, textarea')) return;
  const invalid = node.matches(':user-invalid') || !node.validity.valid;
  node.setAttribute('aria-invalid', invalid && node.matches(':user-invalid') ? 'true' : 'false');
}

function buildEditor(f) {
  const e = entryOf(f.key);
  const current = effectiveValue(f.key);

  if (f.type === 'bool') {
    const cb = el('input', { type: 'checkbox', id: `fld-${f.key}` });
    cb.checked = String(current) === 'true';
    cb.addEventListener('change', () => setEdit(f.key, cb.checked ? 'true' : 'false'));
    return cb;
  }

  let node;
  if (f.type === 'select') {
    node = el('select', { id: `fld-${f.key}` });
    new Set([...(e.options || []), current]).forEach((val) => {
      node.appendChild(el('option', { value: val }, f.labels?.[val] || val));
    });
    node.value = current;
    node.addEventListener('change', () => setEdit(f.key, node.value));
  } else {
    node = el('input', {
      type: f.type,
      id: `fld-${f.key}`,
      class: f.mono ? 'input-mono' : null,
      'aria-invalid': 'false',
    });
    if (e.min !== undefined) node.min = String(e.min);
    if (e.max !== undefined) node.max = String(e.max);
    if (f.placeholder) node.placeholder = f.placeholder;
    node.value = current;
    node.addEventListener('input', () => {
      setEdit(f.key, node.value);
      syncAriaInvalid(node);
    });
    node.addEventListener('blur', () => syncAriaInvalid(node));
  }
  node.dataset.key = f.key;

  if (f.unit) {
    return el('div', { class: 'fld-unit-wrap' }, [node, el('span', { class: 'fld-unit' }, f.unit)]);
  }
  return node;
}

function fieldRow(f) {
  const tr = el('tr');

  const tdLabel = el('td', { class: 'fld-label' });
  const labelWrap = el('div', { class: 'fld-label-row' });
  labelWrap.appendChild(el('label', { for: `fld-${f.key}` }, f.label));
  labelWrap.appendChild(srcBadge(f.key));
  tdLabel.appendChild(labelWrap);
  tr.appendChild(tdLabel);

  const tdEdit = el('td', { class: 'fld-edit' });
  tdEdit.appendChild(buildEditor(f));
  tr.appendChild(tdEdit);

  tr.appendChild(el('td', { class: 'fld-hint' }, f.hint || ''));
  return tr;
}

function fieldsTable(rows, title) {
  const table = el('table', { class: 'fields-table' });
  const headRow = el('tr');
  ['Setting', 'Value', 'Description'].forEach((t) => headRow.appendChild(el('th', { scope: 'col' }, t)));
  const thead = el('thead');
  thead.appendChild(headRow);
  table.appendChild(thead);
  const tbody = el('tbody');
  rows.forEach((r) => tbody.appendChild(r));
  table.appendChild(tbody);
  return tableWrap(table, `${title} settings`);
}

function renderSectionFields(section, root) {
  const short = section.fields.filter((f) => f.type !== 'textarea');
  if (short.length) {
    const card = el('div', { class: 'settings-card' });
    card.appendChild(fieldsTable(short.map((f) => fieldRow(f)), section.title));
    root.appendChild(card);
  }
  section.fields
    .filter((f) => f.type === 'textarea')
    .forEach((f) => renderTextEditor(root, { key: f.key, title: f.label, desc: f.hint, mono: f.mono }));
}

async function loadStorageUsage() {
  const sizeEl = $('#storage-size');
  const filesEl = $('#storage-files');
  if (!sizeEl || !filesEl) return;
  try {
    const res = await api('GET', '/api/downloads/storage');
    sizeEl.textContent = res.formatted || '0 B';
    filesEl.textContent = `(${res.files || 0} files)`;
  } catch (err) {
    console.error('Failed to load storage usage:', err);
  }
}

export async function triggerCleanStorage() {
  const ok = await confirmDialog('Delete all downloaded clips and cache? Active downloads are kept.');
  if (!ok) return;
  try {
    await api('POST', '/api/downloads/storage/clean');
    toast('Storage cleaned', 'success');
    await loadStorageUsage();
  } catch (err) {
    toast(`Failed to clean storage: ${err.message}`, 'error');
  }
}

function renderStorageCard(root) {
  const card = el('div', { class: 'settings-card' });
  const row = el('div', { class: 'settings-row' });
  const info = el('div', { class: 'storage-info' });
  info.appendChild(el('span', { class: 'storage-label' }, 'Downloads Folder: '));
  info.appendChild(el('strong', { id: 'storage-size' }, '…'));
  info.appendChild(el('span', { class: 'hint hint-inline', id: 'storage-files' }, ''));
  const btn = el('button', { class: 'btn btn-danger btn-sm', type: 'button', id: 'clean-storage-btn' }, 'Clean Downloads');
  btn.addEventListener('click', triggerCleanStorage);
  row.appendChild(info);
  row.appendChild(btn);
  card.appendChild(row);
  root.appendChild(card);
  loadStorageUsage();
}

function renderSystemSection(root) {
  const table = el('table');
  const headRow = el('tr');
  ['Key', 'Value'].forEach((t) => headRow.appendChild(el('th', { scope: 'col' }, t)));
  const thead = el('thead');
  thead.appendChild(headRow);
  table.appendChild(thead);

  const tbody = el('tbody');
  state.system.forEach((row) => {
    const tr = el('tr');
    const k = el('td');
    k.appendChild(el('code', { class: 'mono' }, row.key));
    tr.appendChild(k);
    tr.appendChild(el('td', null, row.value || '—'));
    tbody.appendChild(tr);
  });
  table.appendChild(tbody);
  root.appendChild(tableWrap(table, 'System configuration'));
}

function renderTextEditor(root, { key, title, desc, mono = false, collapsed = false }) {
  const details = el('details', { class: 'pipeline-prompt-details' });
  details.open = !collapsed;
  const summary = el('summary', { class: 'pipeline-prompt-summary' });
  summary.appendChild(el('span', null, title));
  summary.appendChild(srcBadge(key));

  const area = el('textarea', {
    id: `fld-${key}`,
    class: `text-editor${mono ? ' mono' : ''}`,
    'aria-label': title,
    spellcheck: 'false',
    placeholder: 'Empty = built-in default',
  });
  if (mono) area.wrap = 'off';
  area.value = effectiveValue(key);
  area.addEventListener('input', () => setEdit(key, area.value));

  const resetBtn = el('button', { class: 'btn btn-ghost btn-sm', type: 'button' }, 'Reset to Default');
  resetBtn.addEventListener('click', () => {
    area.value = entryOf(key).default || '';
    setEdit(key, area.value);
  });

  const body = el('div', { class: 'pipeline-prompt-body' });
  if (desc) body.appendChild(el('div', { class: 'pipeline-section-desc' }, desc));
  body.appendChild(area);
  body.appendChild(el('div', { class: 'text-editor-actions' }, resetBtn));
  details.appendChild(summary);
  details.appendChild(body);
  root.appendChild(details);
}

function translationCtx() {
  return {
    edited: state.edited,
    entryOf,
    effectiveValue,
    setEdit,
    srcBadge,
    buildEditor,
    renderTextEditor,
    getKeyRejected: () => keyState.get(),
    setKeyRejected: (v) => keyState.set(v),
    isActive: () => state.active === 'translation',
  };
}

function renderSectionBody(sectionId) {
  const body = $('#settings-body');
  if (!body) return;
  body.textContent = '';

  const section = SECTIONS.find((s) => s.id === sectionId) || SECTIONS[0];
  body.setAttribute('aria-labelledby', `subtab-${section.id}`);

  switch (section.extra) {
    case 'storage':
      renderStorageCard(body);
      renderSectionFields(section, body);
      break;
    case 'grok':
      renderSectionFields(section, body);
      renderTextEditor(body, { key: 'GROK_PROMPT', title: 'Factcheck Prompt', desc: 'Instructions for "@grok это правда".', collapsed: true });
      renderTextEditor(body, { key: 'GROK_RETELL_PROMPT', title: 'Retell Prompt', desc: 'Instructions for "@grok перескажи".', collapsed: true });
      renderTextEditor(body, { key: 'GROK_OPINION_PROMPT', title: 'Opinion Prompt', desc: 'Instructions for "@grok мнение".', collapsed: true });
      break;
    case 'translation':
      renderTranslation(body, translationCtx());
      break;
    case 'system': {
      const card = el('div', { class: 'settings-card' });
      renderSystemSection(card);
      body.appendChild(card);
      break;
    }
    default:
      renderSectionFields(section, body);
  }
}

function selectSubtab(id, moveFocus = false) {
  state.active = id;
  renderSubtabs();
  renderSectionBody(id);
  if (moveFocus) $(`#subtab-${id}`)?.focus();
}

function renderSubtabs() {
  const host = $('#settings-subtabs');
  if (!host) return;
  host.textContent = '';
  SECTIONS.forEach((s) => {
    const active = s.id === state.active;
    const b = el('button', {
      id: `subtab-${s.id}`,
      class: `subtab${active ? ' active' : ''}`,
      type: 'button',
      role: 'tab',
      'aria-selected': String(active),
      'aria-controls': 'settings-body',
      tabindex: active ? '0' : '-1',
    }, s.title);
    b.addEventListener('click', () => selectSubtab(s.id));
    host.appendChild(b);
  });
}

export async function loadConfig() {
  loadController?.abort();
  const controller = new AbortController();
  loadController = controller;
  try {
    const data = await api('GET', '/api/settings', undefined, { signal: controller.signal });
    state.entries = new Map(data.settings.map((e) => [e.key, e]));
    state.system = data.system || [];
    // Drop edited entries that already match the server's saved value.
    for (const [k, v] of state.edited.entries()) {
      if (String(v) === String(entryOf(k).value ?? '')) {
        state.edited.delete(k);
      }
    }
    if (!SECTIONS.some((s) => s.id === state.active)) {
      state.active = 'downloads';
    }
    updateSaveBar();
    renderSubtabs();
    renderSectionBody(state.active);
  } catch (err) {
    if (err.name === 'AbortError') return;
    toast(`Failed to load settings: ${err.message}`, 'error');
  }
}

function validateEdits() {
  for (const [key, raw] of state.edited.entries()) {
    if (raw === '') continue; // empty resets to default
    const e = entryOf(key);
    if (e.min !== undefined || e.max !== undefined) {
      const n = Number(raw);
      if (!Number.isFinite(n) || !Number.isInteger(n)) {
        return `${key} must be an integer`;
      }
      if (e.min !== undefined && n < e.min) {
        return `${key} must be at least ${e.min}`;
      }
      if (e.max !== undefined && n > e.max) {
        return `${key} must be at most ${e.max}`;
      }
    }
    const input = $(`#fld-${key}`);
    if (input && typeof input.checkValidity === 'function' && !input.checkValidity()) {
      input.setAttribute('aria-invalid', 'true');
      input.focus();
      return `${key}: ${input.validationMessage || 'invalid value'}`;
    }
  }
  return null;
}

async function saveChanges() {
  if (!isDirty()) return;
  const errMsg = validateEdits();
  if (errMsg) {
    toast(errMsg, 'error');
    return;
  }
  const payload = {};
  state.edited.forEach((v, k) => { payload[k] = v; });
  try {
    await api('POST', '/api/settings', payload);
    toast('Settings saved', 'success');
    state.edited.clear();
    await loadConfig();
  } catch (err) {
    toast(`Failed to save: ${err.message}`, 'error');
  }
}

// openSection selects the target subtab before the Settings tab is shown.
export function openSection(id) {
  if (SECTIONS.some((s) => s.id === id)) state.active = id;
}

export function initSettings() {
  $('#settings-subtabs')?.addEventListener('keydown', (e) => {
    const idx = SECTIONS.findIndex((s) => s.id === state.active);
    if (idx < 0) return;
    const next = {
      ArrowRight: (idx + 1) % SECTIONS.length,
      ArrowLeft: (idx - 1 + SECTIONS.length) % SECTIONS.length,
      Home: 0,
      End: SECTIONS.length - 1,
    }[e.key];
    if (next === undefined) return;
    e.preventDefault();
    selectSubtab(SECTIONS[next].id, true);
  });

  $('#settings-save-btn')?.addEventListener('click', saveChanges);
  $('#settings-revert-btn')?.addEventListener('click', () => {
    state.edited.clear();
    updateSaveBar();
    renderSectionBody(state.active);
  });

  window.addEventListener('beforeunload', (e) => {
    if (isDirty()) {
      e.preventDefault();
      e.returnValue = '';
    }
  });
}
