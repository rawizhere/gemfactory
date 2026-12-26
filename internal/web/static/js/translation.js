import { el, api, toast } from './api.js';

let modelsCache = null;

function fmtContext(n) {
  const v = typeof n === 'string' ? parseInt(n, 10) : n;
  if (typeof v !== 'number' || !isFinite(v) || v <= 0) return '—';
  if (v >= 1e6) return (v / 1e6).toFixed(v % 1e6 === 0 ? 0 : 1).replace(/\.0$/, '') + 'M';
  if (v >= 1e3) return Math.round(v / 1e3) + 'K';
  return String(v);
}

function availabilityInfo(avail) {
  switch ((avail || '').toLowerCase()) {
    case 'ok': return { cls: 'ok', label: 'ok' };
    case 'rate_limited': return { cls: 'warn', label: 'rate limited' };
    case 'slow': return { cls: 'warn', label: 'slow' };
    case 'dead': return { cls: 'dead', label: 'unavailable' };
    default: return { cls: 'unknown', label: (avail || 'unknown').replace(/_/g, ' ') };
  }
}

function keyStatus(ctx) {
  if (!ctx.effectiveValue('GEMINI_API_KEY')) return { dot: 'none', badge: el('span', { class: 'badge' }, 'No Key') };
  if (ctx.getKeyRejected()) return { dot: 'broken', badge: el('span', { class: 'badge expired' }, 'Key Rejected') };
  return { dot: 'ok', badge: el('span', { class: 'badge on' }, 'Configured') };
}

function renderGeneralCard(root, ctx) {
  const card = el('div', { class: 'trans-general-card' });
  const grid = el('div', { class: 'trans-general-grid' });

  const fRu = { key: 'SUBS_SOURCE_PREF_RU', label: 'RU Source Priority', type: 'text', mono: true, placeholder: 'ko, ja, en', hint: 'Preferred source languages' };
  const colRu = el('div', { class: 'trans-col' });
  const headRu = el('div', { class: 'trans-col-head' });
  headRu.appendChild(el('label', { for: `fld-${fRu.key}` }, fRu.label));
  headRu.appendChild(ctx.srcBadge(fRu.key));
  colRu.appendChild(headRu);
  colRu.appendChild(ctx.buildEditor(fRu));
  colRu.appendChild(el('span', { class: 'fld-hint' }, fRu.hint));
  grid.appendChild(colRu);

  const fTimeout = { key: 'TRANSLATION_TIMEOUT', label: 'Request Timeout', type: 'number', unit: 'sec', hint: 'Per Gemini request' };
  const colTimeout = el('div', { class: 'trans-col' });
  const headTimeout = el('div', { class: 'trans-col-head' });
  headTimeout.appendChild(el('label', { for: `fld-${fTimeout.key}` }, fTimeout.label));
  headTimeout.appendChild(ctx.srcBadge(fTimeout.key));
  colTimeout.appendChild(headTimeout);
  colTimeout.appendChild(ctx.buildEditor(fTimeout));
  colTimeout.appendChild(el('span', { class: 'fld-hint' }, fTimeout.hint));
  grid.appendChild(colTimeout);

  const fYouTube = { key: 'SUBS_YOUTUBE_ONLY', label: 'YouTube Auto-translate Only', type: 'bool', hint: 'Skip Gemini' };
  const colYouTube = el('div', { class: 'trans-col' });
  const headYouTube = el('label', { class: 'trans-col-head trans-toggle' });
  headYouTube.appendChild(ctx.buildEditor(fYouTube));
  headYouTube.appendChild(el('span', null, fYouTube.label));
  headYouTube.appendChild(ctx.srcBadge(fYouTube.key));
  colYouTube.appendChild(headYouTube);
  colYouTube.appendChild(el('span', { class: 'fld-hint' }, fYouTube.hint));
  grid.appendChild(colYouTube);

  card.appendChild(grid);
  root.appendChild(card);
}

function renderGeminiCard(root, ctx) {
  const card = el('div', { class: 'pipeline-detail-card' });

  const status = keyStatus(ctx);
  const head = el('div', { class: 'pipeline-detail-head' });
  const titleWrap = el('div', { class: 'pipeline-detail-title-wrap' });
  const dot = el('span', { class: `status-dot ${status.dot}` });
  let badge = status.badge;
  titleWrap.appendChild(dot);
  titleWrap.appendChild(el('h2', { class: 'pipeline-detail-title' }, 'Google Gemini'));
  titleWrap.appendChild(badge);
  const refreshStatus = () => {
    const next = keyStatus(ctx);
    dot.className = `status-dot ${next.dot}`;
    badge.replaceWith(next.badge);
    badge = next.badge;
  };
  head.appendChild(titleWrap);
  card.appendChild(head);

  // API key
  const keySection = el('div', { class: 'pipeline-key-section' });
  keySection.appendChild(el('label', { class: 'pipeline-section-title', for: 'fld-GEMINI_API_KEY' }, 'API Key'));
  keySection.appendChild(el('div', { class: 'pipeline-section-desc' }, 'Google AI Studio key. "Check Key" verifies the saved key.'));
  const keyRow = el('div', { class: 'pipeline-key-row' });
  const keyInput = el('input', {
    id: 'fld-GEMINI_API_KEY',
    type: 'password',
    placeholder: 'AIzaSy... or AQ.Ab8...',
    value: ctx.effectiveValue('GEMINI_API_KEY'),
    autocomplete: 'off',
  });
  keyInput.addEventListener('input', () => {
    ctx.setEdit('GEMINI_API_KEY', keyInput.value);
    ctx.setKeyRejected(false);
    refreshStatus();
  });
  const showBtn = el('button', { class: 'btn btn-ghost btn-sm', type: 'button' }, 'Show');
  showBtn.addEventListener('click', () => {
    const isPass = keyInput.type === 'password';
    keyInput.type = isPass ? 'text' : 'password';
    showBtn.textContent = isPass ? 'Hide' : 'Show';
  });
  const checkKeyBtn = el('button', { class: 'btn btn-ghost btn-sm', type: 'button' }, 'Check Key');
  checkKeyBtn.addEventListener('click', async () => {
    checkKeyBtn.disabled = true;
    checkKeyBtn.textContent = 'Checking...';
    try {
      const res = await api('GET', '/api/translation');
      ctx.setKeyRejected(!!res.key_rejected);
      toast(ctx.getKeyRejected() ? 'Gemini rejected the saved key' : 'Saved key is accepted', ctx.getKeyRejected() ? 'error' : 'success');
    } catch (err) {
      toast(`Key check failed: ${err.message}`, 'error');
    } finally {
      checkKeyBtn.disabled = false;
      checkKeyBtn.textContent = 'Check Key';
      if (ctx.isActive()) refreshStatus();
    }
  });
  keyRow.appendChild(keyInput);
  keyRow.appendChild(showBtn);
  keyRow.appendChild(checkKeyBtn);
  keySection.appendChild(keyRow);
  card.appendChild(keySection);

  // Model
  const modelSection = el('div', { class: 'pipeline-key-section' });
  const modelHead = el('div', { class: 'fld-label-row' });
  modelHead.appendChild(el('label', { class: 'pipeline-section-title', for: 'fld-GEMINI_MODEL' }, 'Model'));
  modelHead.appendChild(ctx.srcBadge('GEMINI_MODEL'));
  modelSection.appendChild(modelHead);
  modelSection.appendChild(el('div', { class: 'pipeline-section-desc' }, `Used for subtitles and @grok. Empty = ${ctx.entryOf('GEMINI_MODEL').default || 'default'}.`));

  const modelRow = el('div', { class: 'pipeline-key-row' });
  const modelInput = el('input', {
    id: 'fld-GEMINI_MODEL',
    type: 'text',
    list: 'gemini-models',
    placeholder: ctx.entryOf('GEMINI_MODEL').default || '',
    value: ctx.effectiveValue('GEMINI_MODEL'),
    autocomplete: 'off',
  });
  const datalist = el('datalist', { id: 'gemini-models' });
  const modelInfo = el('span', { class: 'status-badge status-unknown' }, 'unknown');

  const currentModel = () => modelInput.value.trim() || ctx.entryOf('GEMINI_MODEL').default || '';
  const showModelInfo = (st) => {
    const info = availabilityInfo(st);
    modelInfo.className = `status-badge status-${info.cls}`;
    modelInfo.textContent = info.label;
  };
  const fillCatalog = () => {
    datalist.textContent = '';
    (modelsCache || []).forEach((m) => {
      datalist.appendChild(el('option', { value: m.id }, `${m.name || m.id} · ${fmtContext(m.context_length)}`));
    });
    const m = (modelsCache || []).find((x) => x.id === currentModel());
    showModelInfo(m && m.status);
  };
  const loadCatalog = async (refresh) => {
    try {
      const data = await api('GET', `/api/translation/models${refresh ? '?refresh=true' : ''}`);
      modelsCache = data.models || [];
      fillCatalog();
    } catch (err) {
      toast(`Failed to load Gemini models: ${err.message}`, 'error');
    }
  };

  modelInput.addEventListener('input', () => {
    ctx.setEdit('GEMINI_MODEL', modelInput.value.trim());
    fillCatalog();
  });
  modelInput.addEventListener('focus', () => { if (!modelsCache) loadCatalog(false); });

  const checkModelBtn = el('button', { class: 'btn btn-ghost btn-sm', type: 'button' }, 'Check Model');
  checkModelBtn.addEventListener('click', async () => {
    checkModelBtn.disabled = true;
    checkModelBtn.textContent = 'Checking...';
    try {
      const [res] = await api('POST', '/api/translation/models/check', { models: [currentModel()] });
      showModelInfo(res && res.status);
    } catch (err) {
      toast(`Model check failed: ${err.message}`, 'error');
    } finally {
      checkModelBtn.disabled = false;
      checkModelBtn.textContent = 'Check Model';
    }
  });
  const reloadBtn = el('button', { class: 'btn btn-ghost btn-sm', type: 'button', title: 'Reload the model list from Gemini' }, 'Reload List');
  reloadBtn.addEventListener('click', () => loadCatalog(true));

  modelRow.appendChild(modelInput);
  modelRow.appendChild(modelInfo);
  modelRow.appendChild(checkModelBtn);
  modelRow.appendChild(reloadBtn);
  modelSection.appendChild(modelRow);
  modelSection.appendChild(datalist);
  card.appendChild(modelSection);
  if (modelsCache) fillCatalog();

  root.appendChild(card);
}

async function runTranslationTest(text, resultEl, btn, ctx) {
  btn.disabled = true;
  btn.textContent = 'Testing...';
  resultEl.textContent = '';

  const body = { text, target_lang: 'ru' };
  const edited = ctx.edited;
  if (edited.has('GEMINI_API_KEY')) body.api_key = edited.get('GEMINI_API_KEY');
  if (edited.has('GEMINI_MODEL')) body.model = edited.get('GEMINI_MODEL');
  if (edited.has('TRANSLATION_PROMPT')) body.prompt = edited.get('TRANSLATION_PROMPT');

  let res;
  try {
    res = await api('POST', '/api/translation/test', body);
  } catch (err) {
    res = { ok: false, error: err.message };
  }
  btn.disabled = false;
  btn.textContent = 'Test';

  resultEl.appendChild(el('div', { class: `timeline-step ${res.ok ? 'ok' : 'err'}` }, [
    el('div', { class: 'timeline-step-head' }, [
      el('span', { class: 'timeline-step-title' }, res.model || 'Gemini'),
      el('span', { class: 'timeline-step-meta' }, [
        el('span', { class: 'timeline-latency' }, res.latency_ms !== undefined ? `${res.latency_ms}ms` : ''),
        el('span', { class: `timeline-status-badge ${res.ok ? 'ok' : 'err'}` }, res.ok ? 'OK' : 'FAIL'),
      ]),
    ]),
    el('div', { class: 'timeline-step-body' }, res.ok ? res.result : (res.error || 'Unknown error')),
  ]));
}

function renderTestCard(root, ctx) {
  const card = el('div', { class: 'pipeline-test-card' });
  const head = el('div', { class: 'pipeline-card-header' });
  head.appendChild(el('h2', null, 'Test Translation'));
  card.appendChild(head);

  const form = el('div', { class: 'pipeline-test-form' });
  const row = el('div', { class: 'pipeline-test-row' });
  const input = el('input', {
    type: 'text',
    class: 'pipeline-test-input',
    'aria-label': 'Sample text to translate',
    placeholder: '리브 미모 난리도 아니야',
    value: '리브 미모 난리도 아니야',
  });
  const btn = el('button', { class: 'btn btn-primary btn-sm', type: 'button' }, 'Test');
  row.appendChild(input);
  row.appendChild(btn);
  form.appendChild(row);

  const result = el('div');
  form.appendChild(result);
  card.appendChild(form);
  btn.addEventListener('click', () => runTranslationTest(input.value, result, btn, ctx));

  root.appendChild(card);
}

export function render(root, ctx) {
  root.textContent = '';
  renderGeneralCard(root, ctx);
  renderGeminiCard(root, ctx);
  ctx.renderTextEditor(root, {
    key: 'TRANSLATION_PROMPT',
    title: 'Translation Prompt',
    desc: 'System prompt sent to Gemini with every subtitle translation.',
    collapsed: true,
  });
  renderTestCard(root, ctx);
}
