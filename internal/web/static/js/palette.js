import { $, $$, el } from './api.js';
import { getArtistsList } from './artists.js';
import { getReleasesList, filterByArtist } from './releases.js';
import { openSection, triggerCleanStorage } from './settings.js';

let selectedIndex = 0;
let items = [];
let onSwitchTab = null;

export function setPaletteTabCallback(cb) {
  onSwitchTab = cb;
}

export function openPalette() {
  const dialog = $('#cmd-palette');
  const input = $('#palette-input');
  if (!dialog || !input) return;

  dialog.showModal();
  input.setAttribute('aria-expanded', 'true');
  input.value = '';
  renderPaletteResults('');
  input.focus();
}

export function closePalette() {
  const dialog = $('#cmd-palette');
  if (dialog?.open) {
    dialog.close();
  }
}

function getAvailableActions() {
  return [
    { title: 'Go to Schedule', type: 'Navigation', action: () => onSwitchTab?.('schedule') },
    { title: 'Go to Releases', type: 'Navigation', action: () => onSwitchTab?.('releases') },
    { title: 'Go to Artists', type: 'Navigation', action: () => onSwitchTab?.('artists') },
    { title: 'Go to Cookies', type: 'Navigation', action: () => onSwitchTab?.('cookies') },
    { title: 'Go to Settings', type: 'Navigation', action: () => onSwitchTab?.('settings') },
    {
      title: 'Run Web Scraper',
      type: 'Action',
      action: () => {
        onSwitchTab?.('releases');
        $('.parser-card').open = true;
        $('#parse-month')?.focus();
      },
    },
    {
      title: 'Export Artists (CSV)',
      type: 'Export',
      action: () => $('#artist-export')?.click(),
    },
    {
      title: 'Export Releases (CSV)',
      type: 'Export',
      action: () => $('#rel-export')?.click(),
    },
    {
      title: 'Clean Downloads Storage',
      type: 'Storage',
      action: () => {
        openSection('downloads');
        onSwitchTab?.('settings');
        triggerCleanStorage();
      },
    },
  ];
}

function renderPaletteResults(query) {
  const container = $('#palette-results');
  if (!container) return;
  container.textContent = '';
  $('#palette-input')?.removeAttribute('aria-activedescendant');
  const q = query.trim().toLowerCase();

  const actions = getAvailableActions();
  const artists = getArtistsList();
  const releases = getReleasesList();

  items = [];
  const limit = 15;

  for (const act of actions) {
    if (items.length >= limit) break;
    if (!q || act.title.toLowerCase().includes(q)) {
      items.push(act);
    }
  }

  if (q) {
    for (const a of artists) {
      if (items.length >= limit) break;
      if (a.name.toLowerCase().includes(q)) {
        items.push({
          title: a.name,
          type: 'Artist',
          action: () => {
            onSwitchTab?.('releases');
            filterByArtist(a.name);
          },
        });
      }
    }

    for (const r of releases) {
      if (items.length >= limit) break;
      if (`${r.artist} - ${r.title}`.toLowerCase().includes(q)) {
        items.push({
          title: `${r.artist} — ${r.title} (${r.date})`,
          type: 'Release',
          action: () => {
            onSwitchTab?.('releases');
            filterByArtist(r.artist);
          },
        });
      }
    }
  }

  if (!items.length) {
    $('#palette-input')?.removeAttribute('aria-activedescendant');
    container.appendChild(el('div', { class: 'empty empty-compact' }, 'No matching commands or items.'));
    return;
  }

  if (selectedIndex >= items.length) selectedIndex = 0;

  items.forEach((item, idx) => {
    const itemEl = el('div', {
      class: `palette-item ${idx === selectedIndex ? 'selected' : ''}`,
      role: 'option',
      id: `palette-opt-${idx}`,
      'aria-selected': String(idx === selectedIndex),
    });

    itemEl.appendChild(el('span', null, item.title));
    itemEl.appendChild(el('span', { class: 'item-type' }, item.type));

    itemEl.addEventListener('click', () => {
      closePalette();
      item.action();
    });

    itemEl.addEventListener('mouseenter', () => {
      selectedIndex = idx;
      updateSelection();
    });

    container.appendChild(itemEl);
  });
  $('#palette-input')?.setAttribute('aria-activedescendant', `palette-opt-${selectedIndex}`);
}

function updateSelection() {
  const resultEls = $$('#palette-results .palette-item');
  resultEls.forEach((el, idx) => {
    el.classList.toggle('selected', idx === selectedIndex);
    el.setAttribute('aria-selected', String(idx === selectedIndex));
    if (idx === selectedIndex) {
      el.scrollIntoView({ block: 'nearest' });
    }
  });
  $('#palette-input')?.setAttribute('aria-activedescendant', `palette-opt-${selectedIndex}`);
}

function isOutsideDialog(dialog, e) {
  const r = dialog.getBoundingClientRect();
  return e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom;
}

export function initPalette() {
  const input = $('#palette-input');
  const dialog = $('#cmd-palette');
  const openBtn = $('#open-palette');
  const closeBtn = $('#palette-close');

  openBtn?.addEventListener('click', openPalette);
  dialog?.addEventListener('close', () => {
    input?.setAttribute('aria-expanded', 'false');
    input?.removeAttribute('aria-activedescendant');
  });

  if (!('commandForElement' in HTMLButtonElement.prototype)) {
    closeBtn?.addEventListener('click', closePalette);
  }
  // Fallback for browsers without closedby="any" using pointerdown+pointerup to ignore drags.
  if (!('closedBy' in HTMLDialogElement.prototype)) {
    let downOnBackdrop = false;
    dialog?.addEventListener('pointerdown', (e) => {
      downOnBackdrop = e.target === dialog && isOutsideDialog(dialog, e);
    });
    dialog?.addEventListener('pointerup', (e) => {
      if (downOnBackdrop && e.target === dialog && isOutsideDialog(dialog, e)) {
        closePalette();
      }
      downOnBackdrop = false;
    });
  }

  input?.addEventListener('input', () => {
    selectedIndex = 0;
    renderPaletteResults(input.value);
  });

  input?.addEventListener('keydown', (e) => {
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      if (items.length) {
        selectedIndex = (selectedIndex + 1) % items.length;
        updateSelection();
      }
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      if (items.length) {
        selectedIndex = (selectedIndex - 1 + items.length) % items.length;
        updateSelection();
      }
    } else if (e.key === 'Enter') {
      if (e.isComposing || e.keyCode === 229) return;
      e.preventDefault();
      if (items[selectedIndex]) {
        closePalette();
        items[selectedIndex].action();
      }
    }
  });

  window.addEventListener('keydown', (e) => {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
      e.preventDefault();
      if (dialog?.open) {
        closePalette();
      } else {
        openPalette();
      }
    }
  });
}
