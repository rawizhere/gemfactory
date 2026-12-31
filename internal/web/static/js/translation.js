import { el, api, toast, whileBusy } from './api.js';

let modelsCache = null;

function fmtContext(n) {
  if (!(n > 0)) return '—';
  if (n >= 1e6) return `${+(n / 1e6).toFixed(1)}M`;
  if (n >= 1e3) return `${Math.round(n / 1e3)}K`;
  return String(n);
}

function availabilityInfo(avail) {
  const [cls, label] = {
    ok: ['ok', 'ok'],
    rate_limited: ['warn', 'rate limited'],
    slow: ['warn', 'slow'],
    dead: ['dead', 'unavailable'],
  }[avail] || ['unknown', (avail || 'unknown').replace(/_/g, ' ')];
  return { cls, label };
}

function keyStatus(ctx) {
  if (!ctx.effectiveValue('GEMINI_API_KEY')) return { dot: 'none', badge: el('span', { class: 'badge' }, 'No Key') };
  if (ctx.getKeyRejected()) return { dot: 'broken', badge: el('span', { class: 'badge expired' }, 'Key Rejected') };
  return { dot: 'ok', badge: el('span', { class: 'badge on' }, 'Configured') };
}

function ghostButton(label, title) {
  return el('button', { class: 'btn btn-ghost btn-sm', type: 'button', title }, label);
}

function settingCol(ctx, f) {
  return el('div', { class: 'trans-col' }, [
    el('div', { class: 'trans-col-head' }, [el('label', { for: `fld-${f.key}` }, f.label), ctx.srcBadge(f.key)]),
    ctx.buildEditor(f),
    el('span', { class: 'fld-hint' }, f.hint),
  ]);
}

function renderGeneralCard(root, ctx) {
  const fYouTube = { key: 'SUBS_YOUTUBE_ONLY', label: 'YouTube Auto-translate Only', type: 'bool', hint: 'Skip Gemini' };
  const colYouTube = el('div', { class: 'trans-col' }, [
    el('label', { class: 'trans-col-head trans-toggle' }, [
      ctx.buildEditor(fYouTube),
      el('span', null, fYouTube.label),
      ctx.srcBadge(fYouTube.key),
    ]),
    el('span', { class: 'fld-hint' }, fYouTube.hint),
  ]);
  root.appendChild(el('div', { class: 'trans-general-card' }, [el('div', { class: 'trans-general-grid' }, [
    settingCol(ctx, { key: 'SUBS_SOURCE_PREF_RU', label: 'RU Source Priority', type: 'text', mono: true, placeholder: 'ko, ja, en', hint: 'Preferred source languages' }),
    settingCol(ctx, { key: 'TRANSLATION_TIMEOUT', label: 'Request Timeout', type: 'number', unit: 'sec', hint: 'Per Gemini request' }),
    colYouTube,
  ])]));
}

// keySection returns the API key row and the card head whose status follows it.
function keySection(ctx) {
  const status = keyStatus(ctx);
  const dot = el('span', { class: `status-dot ${status.dot}` });
  let { badge } = status;
  const head = el('div', { class: 'pipeline-detail-head' }, [
    el('div', { class: 'pipeline-detail-title-wrap' }, [dot, el('h2', { class: 'pipeline-detail-title' }, 'Google Gemini'), badge]),
  ]);
  const refreshStatus = () => {
    const next = keyStatus(ctx);
    dot.className = `status-dot ${next.dot}`;
    badge.replaceWith(next.badge);
    badge = next.badge;
  };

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
  const showBtn = ghostButton('Show');
  showBtn.addEventListener('click', () => {
    const hidden = keyInput.type === 'password';
    keyInput.type = hidden ? 'text' : 'password';
    showBtn.textContent = hidden ? 'Hide' : 'Show';
  });
  const checkBtn = ghostButton('Check Key');
  checkBtn.addEventListener('click', async () => {
    await whileBusy(checkBtn, 'Checking...', async () => {
      try {
        const res = await api('GET', '/api/translation');
        ctx.setKeyRejected(!!res.key_rejected);
        toast(ctx.getKeyRejected() ? 'Gemini rejected the saved key' : 'Saved key is accepted', ctx.getKeyRejected() ? 'error' : 'success');
      } catch (err) {
        toast(`Key check failed: ${err.message}`, 'error');
      }
    });
    if (ctx.isActive()) refreshStatus();
  });

  const section = el('div', { class: 'pipeline-key-section' }, [
    el('label', { class: 'pipeline-section-title', for: 'fld-GEMINI_API_KEY' }, 'API Key'),
    el('div', { class: 'pipeline-section-desc' }, 'Google AI Studio key. "Check Key" verifies the saved key.'),
    el('div', { class: 'pipeline-key-row' }, [keyInput, showBtn, checkBtn]),
  ]);
  return [head, section];
}

function modelSection(ctx) {
  const fallback = ctx.entryOf('GEMINI_MODEL').default || '';
  const input = el('input', {
    id: 'fld-GEMINI_MODEL',
    type: 'text',
    list: 'gemini-models',
    placeholder: fallback,
    value: ctx.effectiveValue('GEMINI_MODEL'),
    autocomplete: 'off',
  });
  const datalist = el('datalist', { id: 'gemini-models' });
  const info = el('span', { class: 'status-badge status-unknown' }, 'unknown');

  const currentModel = () => input.value.trim() || fallback;
  const showInfo = (status) => {
    const { cls, label } = availabilityInfo(status);
    info.className = `status-badge status-${cls}`;
    info.textContent = label;
  };
  const fillCatalog = () => {
    datalist.textContent = '';
    (modelsCache || []).forEach((m) => {
      datalist.appendChild(el('option', { value: m.id }, `${m.name || m.id} · ${fmtContext(m.context_length)}`));
    });
    showInfo(modelsCache?.find((m) => m.id === currentModel())?.status);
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

  input.addEventListener('input', () => {
    ctx.setEdit('GEMINI_MODEL', input.value.trim());
    fillCatalog();
  });
  input.addEventListener('focus', () => { if (!modelsCache) loadCatalog(false); });

  const checkBtn = ghostButton('Check Model');
  checkBtn.addEventListener('click', () => whileBusy(checkBtn, 'Checking...', async () => {
    try {
      const [res] = await api('POST', '/api/translation/models/check', { models: [currentModel()] });
      showInfo(res?.status);
    } catch (err) {
      toast(`Model check failed: ${err.message}`, 'error');
    }
  }));
  const reloadBtn = ghostButton('Reload List', 'Reload the model list from Gemini');
  reloadBtn.addEventListener('click', () => loadCatalog(true));
  if (modelsCache) fillCatalog();

  return el('div', { class: 'pipeline-key-section' }, [
    el('div', { class: 'fld-label-row' }, [
      el('label', { class: 'pipeline-section-title', for: 'fld-GEMINI_MODEL' }, 'Model'),
      ctx.srcBadge('GEMINI_MODEL'),
    ]),
    el('div', { class: 'pipeline-section-desc' }, `Used for subtitles and @grok. Empty = ${fallback || 'default'}.`),
    el('div', { class: 'pipeline-key-row' }, [input, info, checkBtn, reloadBtn]),
    datalist,
  ]);
}

function renderGeminiCard(root, ctx) {
  const thinking = settingCol(ctx, { key: 'GEMINI_THINKING', label: 'Thinking', type: 'select', hint: 'default omits thinkingConfig; use minimal or budget0 if a model thinks too much.' });
  root.appendChild(el('div', { class: 'pipeline-detail-card' }, [
    ...keySection(ctx),
    modelSection(ctx),
    el('div', { class: 'pipeline-key-section' }, [thinking]),
  ]));
}

async function runTranslationTest(text, resultEl, ctx) {
  resultEl.textContent = '';

  const body = {
    text,
    target_lang: 'ru',
    api_key: ctx.editedValue('GEMINI_API_KEY'),
    model: ctx.editedValue('GEMINI_MODEL'),
    thinking: ctx.editedValue('GEMINI_THINKING'),
    prompt: ctx.editedValue('TRANSLATION_PROMPT'),
  };

  let res;
  try {
    res = await api('POST', '/api/translation/test', body);
  } catch (err) {
    res = { ok: false, error: err.message };
  }
  const state = res.ok ? 'ok' : 'err';

  resultEl.appendChild(el('div', { class: `timeline-step ${state}` }, [
    el('div', { class: 'timeline-step-head' }, [
      el('span', { class: 'timeline-step-title' }, res.model || 'Gemini'),
      el('span', { class: 'timeline-step-meta' }, [
        el('span', { class: 'timeline-latency' }, res.latency_ms !== undefined ? `${res.latency_ms}ms` : ''),
        el('span', { class: `timeline-status-badge ${state}` }, res.ok ? 'OK' : 'FAIL'),
      ]),
    ]),
    el('div', { class: 'timeline-step-body' }, res.ok ? res.result : (res.error || 'Unknown error')),
  ]));
}

function renderTestCard(root, ctx) {
  const input = el('input', {
    type: 'text',
    class: 'pipeline-test-input',
    'aria-label': 'Sample text to translate',
    placeholder: '리브 미모 난리도 아니야',
    value: '리브 미모 난리도 아니야',
  });
  const btn = el('button', { class: 'btn btn-primary btn-sm', type: 'button' }, 'Test');
  const result = el('div');
  btn.addEventListener('click', () => whileBusy(btn, 'Testing...', () => runTranslationTest(input.value, result, ctx)));

  root.appendChild(el('div', { class: 'pipeline-test-card' }, [
    el('div', { class: 'pipeline-card-header' }, [el('h2', null, 'Test Translation')]),
    el('div', { class: 'pipeline-test-form' }, [el('div', { class: 'pipeline-test-row' }, [input, btn]), result]),
  ]));
}

export function render(root, ctx) {
  root.textContent = '';
  renderGeneralCard(root, ctx);
  renderGeminiCard(root, ctx);
  ctx.renderTextEditor(root, {
    key: 'TRANSLATION_PROMPT',
    title: 'Subtitle Translation Prompt',
    desc: 'System prompt sent to Gemini with every subtitle translation.',
    collapsed: true,
  });
  ctx.renderTextEditor(root, {
    key: 'POST_TRANSLATION_PROMPT',
    title: 'Post Translation Prompt',
    desc: 'System prompt sent to Gemini when translating X post captions.',
    collapsed: true,
  });
  renderTestCard(root, ctx);
}
