import { $, $$, el, api, initToasts } from './api.js';
import { initArtists, loadArtists, setArtistSelectCallback, setArtistsChangedCallback, setReleaseCounts } from './artists.js';
import { initReleases, loadReleases, filterByArtist, setReleasesLoadedCallback, computeReleaseCounts } from './releases.js';
import { initSchedule, renderSchedule } from './schedule.js';
import { initCookies, loadCookies, setCookiesChangedCallback } from './cookies.js';
import { initSettings, loadConfig, openSection, setKeyRejectedHandlers } from './settings.js';
import { initPalette, setPaletteTabCallback } from './palette.js';

// Shared Gemini key status across header warnings and settings.
let keyRejected = false;
let lastWarnings = [];
let statsController = null;

function setKeyRejected(val) {
  keyRejected = !!val;
  renderWarnings(lastWarnings);
}

export function switchTab(tabName) {
  $$('nav[role=tablist] button').forEach((b) => {
    const on = b.dataset.tab === tabName;
    b.setAttribute('aria-selected', String(on));
    b.tabIndex = on ? 0 : -1;
  });

  $$('main section[role=tabpanel]').forEach((s) => {
    s.hidden = s.id !== `tab-${tabName}`;
  });

  if (tabName === 'schedule') renderSchedule();
  if (tabName === 'cookies') loadCookies();
  if (tabName === 'settings') loadConfig();
  if (tabName === 'artists') loadArtists();
  if (tabName === 'releases') loadReleases();
  else updateStats();
}

async function checkGeminiKey() {
  try {
    keyRejected = !!(await api('GET', '/api/translation')).key_rejected;
  } catch (_) {
    keyRejected = false;
  }
}

function renderWarnings(warnings) {
  lastWarnings = warnings || [];
  const box = $('#stats-warnings');
  const dot = $('#system-stats .status-dot');
  if (!box) return;
  box.textContent = '';
  const all = keyRejected
    ? [...lastWarnings, { text: 'Gemini rejects the API key', tab: 'settings/translation' }]
    : lastWarnings;
  all.forEach((w) => {
    const [tab, section] = w.tab.split('/');
    const b = el('button', { type: 'button', class: 'warn-pill', title: `Open ${w.tab}` }, w.text);
    b.addEventListener('click', () => {
      if (section) openSection(section);
      switchTab(tab);
    });
    box.appendChild(b);
  });
  dot?.classList.toggle('warn', all.length > 0);
}

async function updateStats() {
  const statsEl = $('#stats-summary');
  if (!statsEl) return;
  statsController?.abort();
  const controller = new AbortController();
  statsController = controller;
  try {
    const stats = await api('GET', '/api/stats', undefined, { signal: controller.signal });
    if (stats) {
      statsEl.textContent = `${stats.artists} artists (${stats.active_artists} active) · ${stats.releases} releases · ${stats.storage_formatted || '0 B'} stored`;
      renderWarnings(stats.warnings || []);
    }
  } catch (err) {
    if (err.name === 'AbortError') return;
    statsEl.textContent = 'Server unreachable';
    $('#system-stats .status-dot')?.classList.add('warn');
  }
}

function initNavigation() {
  $$('nav[role=tablist] button').forEach((btn) => {
    btn.addEventListener('click', () => switchTab(btn.dataset.tab));
  });

  $('nav[role=tablist]')?.addEventListener('keydown', (e) => {
    const tabs = [...$$('nav[role=tablist] button')];
    const i = tabs.indexOf(document.activeElement);
    if (i < 0) return;
    const next = {
      ArrowRight: (i + 1) % tabs.length,
      ArrowLeft: (i - 1 + tabs.length) % tabs.length,
      Home: 0,
      End: tabs.length - 1,
    }[e.key];
    if (next === undefined) return;
    e.preventDefault();
    tabs[next].focus();
    switchTab(tabs[next].dataset.tab);
  });

  setArtistSelectCallback((artistName) => {
    switchTab('releases');
    filterByArtist(artistName);
  });

  setReleasesLoadedCallback((counts) => {
    setReleaseCounts(counts);
    renderSchedule();
    updateStats();
  });

  setArtistsChangedCallback(({ reloadReleases = false } = {}) => {
    if (reloadReleases) {
      loadReleases();
    } else {
      renderSchedule();
      updateStats();
    }
  });

  setCookiesChangedCallback(() => updateStats());
  setKeyRejectedHandlers(() => keyRejected, setKeyRejected);
  setPaletteTabCallback((tabName) => switchTab(tabName));
}

function initHotkeys() {
  window.addEventListener('keydown', (e) => {
    if (e.metaKey || e.ctrlKey || e.altKey) return;

    const activeEl = document.activeElement;
    const isEditing = activeEl && (
      activeEl.tagName === 'INPUT' ||
      activeEl.tagName === 'TEXTAREA' ||
      activeEl.tagName === 'SELECT' ||
      activeEl.isContentEditable
    );

    if (e.key === 'Escape') {
      if (isEditing && !activeEl.closest('dialog')) {
        activeEl.blur();
      }
      return;
    }

    if (isEditing) return;

    if (e.key === '/') {
      const activePanel = $('section[role=tabpanel]:not([hidden])');
      const searchInput = activePanel?.querySelector('input[type=search], input[type=text]');
      if (searchInput) {
        e.preventDefault();
        searchInput.focus();
        searchInput.select();
      }
      return;
    }

    const tabs = ['schedule', 'releases', 'artists', 'cookies', 'settings'];
    const num = parseInt(e.key, 10);
    if (num >= 1 && num <= tabs.length) {
      e.preventDefault();
      switchTab(tabs[num - 1]);
    }
  });
}

document.addEventListener('DOMContentLoaded', async () => {
  initToasts();
  initNavigation();
  initHotkeys();
  initPalette();
  initArtists();
  initReleases();
  initSchedule();
  initCookies();
  initSettings();

  // Load initial data in parallel without double-rendering schedule or stats.
  await Promise.all([loadReleases({ silent: true }), loadArtists(), checkGeminiKey()]);
  setReleaseCounts(computeReleaseCounts());
  renderSchedule();
  updateStats();
});
