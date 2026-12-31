import { $, el, dataTable, latestGet, api, bindRovingTabs, toast, confirmDialog } from './api.js';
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
  edited: new Map(),
  system: [],
  active: 'downloads',
};

const fetchSettings = latestGet('/api/settings');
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
  $('#settings-savebar').classList.toggle('visible', isDirty());
  $('#dirty-count').textContent = `${state.edited.size} unsaved change${state.edited.size === 1 ? '' : 's'}`;
}

function srcBadge(key) {
  if (state.edited.has(key)) return el('span', { class: 'src-badge' }, 'modified');
  const { source } = entryOf(key);
  return el('span', { class: `src-badge src-${source}` }, source);
}

function syncAriaInvalid(node) {
  node.setAttribute('aria-invalid', String(node.matches(':user-invalid')));
}

function buildEditor(f) {
  const e = entryOf(f.key);
  const current = effectiveValue(f.key);
  const id = `fld-${f.key}`;

  if (f.type === 'bool') {
    const cb = el('input', { type: 'checkbox', id });
    cb.checked = String(current) === 'true';
    cb.addEventListener('change', () => setEdit(f.key, cb.checked ? 'true' : 'false'));
    return cb;
  }

  let node;
  if (f.type === 'select') {
    const options = Array.from(new Set([...(e.options || []), current]));
    node = el('select', { id }, options.map((val) => el('option', { value: val }, f.labels?.[val] || val)));
    node.value = current;
    node.addEventListener('change', () => setEdit(f.key, node.value));
  } else {
    node = el('input', { type: f.type, id, class: f.mono ? 'input-mono' : null, 'aria-invalid': 'false' });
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
  return el('tr', null, [
    el('td', { class: 'fld-label' }, [
      el('div', { class: 'fld-label-row' }, [el('label', { for: `fld-${f.key}` }, f.label), srcBadge(f.key)]),
    ]),
    el('td', { class: 'fld-edit' }, [buildEditor(f)]),
    el('td', { class: 'fld-hint' }, f.hint || ''),
  ]);
}

function renderSectionFields(section, root) {
  const short = section.fields.filter((f) => f.type !== 'textarea');
  if (short.length) {
    const table = dataTable(`${section.title} settings`, ['Setting', 'Value', 'Description'], short.map(fieldRow), 'fields-table');
    root.appendChild(el('div', { class: 'settings-card' }, [table]));
  }
  section.fields
    .filter((f) => f.type === 'textarea')
    .forEach((f) => renderTextEditor(root, { key: f.key, title: f.label, desc: f.hint, mono: f.mono }));
}

async function loadStorageUsage() {
  const sizeEl = $('#storage-size');
  const filesEl = $('#storage-files');
  // The palette can clean storage before the Downloads section has ever been rendered.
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
  const btn = el('button', { class: 'btn btn-danger btn-sm', type: 'button', id: 'clean-storage-btn' }, 'Clean Downloads');
  btn.addEventListener('click', triggerCleanStorage);
  const info = el('div', { class: 'storage-info' }, [
    el('span', { class: 'storage-label' }, 'Downloads Folder: '),
    el('strong', { id: 'storage-size' }, '…'),
    el('span', { class: 'hint hint-inline', id: 'storage-files' }, ''),
  ]);
  root.appendChild(el('div', { class: 'settings-card' }, [el('div', { class: 'settings-row' }, [info, btn])]));
  loadStorageUsage();
}

function renderSystemSection(root) {
  const rows = state.system.map((row) => el('tr', null, [
    el('td', null, [el('code', { class: 'mono' }, row.key)]),
    el('td', null, row.value || '—'),
  ]));
  root.appendChild(el('div', { class: 'settings-card' }, [dataTable('System configuration', ['Key', 'Value'], rows)]));
}

function renderTextEditor(root, { key, title, desc, mono = false, collapsed = false }) {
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

  const details = el('details', { class: 'pipeline-prompt-details' }, [
    el('summary', { class: 'pipeline-prompt-summary' }, [el('span', null, title), srcBadge(key)]),
    el('div', { class: 'pipeline-prompt-body' }, [
      desc && el('div', { class: 'pipeline-section-desc' }, desc),
      area,
      el('div', { class: 'text-editor-actions' }, resetBtn),
    ]),
  ]);
  details.open = !collapsed;
  root.appendChild(details);
}

function translationCtx() {
  return {
    editedValue: (key) => state.edited.get(key),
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

const GROK_PROMPTS = [
  ['GROK_PROMPT', 'Factcheck Prompt', 'Instructions for "@grok это правда".'],
  ['GROK_RETELL_PROMPT', 'Retell Prompt', 'Instructions for "@grok перескажи".'],
  ['GROK_OPINION_PROMPT', 'Opinion Prompt', 'Instructions for "@grok мнение".'],
];

function renderSectionBody(sectionId) {
  const body = $('#settings-body');
  body.textContent = '';

  const section = SECTIONS.find((s) => s.id === sectionId) || SECTIONS[0];
  body.setAttribute('aria-labelledby', `subtab-${section.id}`);

  if (section.extra === 'translation') {
    renderTranslation(body, translationCtx());
  } else if (section.extra === 'system') {
    renderSystemSection(body);
  } else {
    if (section.extra === 'storage') renderStorageCard(body);
    renderSectionFields(section, body);
    if (section.extra === 'grok') {
      GROK_PROMPTS.forEach(([key, title, desc]) => renderTextEditor(body, { key, title, desc, collapsed: true }));
    }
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
      'data-section': s.id,
      tabindex: active ? '0' : '-1',
    }, s.title);
    b.addEventListener('click', () => selectSubtab(s.id));
    host.appendChild(b);
  });
}

export async function loadConfig() {
  try {
    const data = await fetchSettings();
    state.entries = new Map(data.settings.map((e) => [e.key, e]));
    state.system = data.system || [];
    for (const [k, v] of state.edited.entries()) {
      if (String(v) === String(entryOf(k).value ?? '')) {
        state.edited.delete(k);
      }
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
    if (raw === '') continue;
    const e = entryOf(key);
    // The server reads a value with mask dots as unchanged, so saving it would silently do nothing.
    if (e.masked && raw.includes('•')) return `${key}: clear the field and enter the whole value`;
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
    if (input && !input.checkValidity()) {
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
  try {
    await api('POST', '/api/settings', Object.fromEntries(state.edited));
    toast('Settings saved', 'success');
    state.edited.clear();
    await loadConfig();
  } catch (err) {
    toast(`Failed to save: ${err.message}`, 'error');
  }
}

export function openSection(id) {
  if (SECTIONS.some((s) => s.id === id)) state.active = id;
}

export function initSettings() {
  bindRovingTabs($('#settings-subtabs'), (tab) => selectSubtab(tab.dataset.section, true));

  $('#settings-save-btn').addEventListener('click', saveChanges);
  $('#settings-revert-btn').addEventListener('click', () => {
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
