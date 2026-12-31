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

function openPalette() {
  const dialog = $('#cmd-palette');
  const input = $('#palette-input');
  dialog.showModal();
  input.setAttribute('aria-expanded', 'true');
  input.value = '';
  renderPaletteResults('');
  input.focus();
}

function closePalette() {
  $('#cmd-palette').close();
}

function getAvailableActions() {
  const navigation = ['Schedule', 'Releases', 'Artists', 'Cookies', 'Settings'].map((name) => (
    { title: `Go to ${name}`, type: 'Navigation', action: () => onSwitchTab?.(name.toLowerCase()) }
  ));
  return [
    ...navigation,
    {
      title: 'Run Web Scraper',
      type: 'Action',
      action: () => {
        onSwitchTab?.('releases');
        $('.parser-card').open = true;
        $('#parse-month').focus();
      },
    },
    { title: 'Export Artists (CSV)', type: 'Export', action: () => $('#artist-export').click() },
    { title: 'Export Releases (CSV)', type: 'Export', action: () => $('#rel-export').click() },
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

function showReleasesOf(artist) {
  return () => {
    onSwitchTab?.('releases');
    filterByArtist(artist);
  };
}

function findItems(q) {
  const matches = (text) => text.toLowerCase().includes(q);
  const found = getAvailableActions().filter((a) => matches(a.title));
  if (q) {
    found.push(
      ...getArtistsList().filter((a) => matches(a.name))
        .map((a) => ({ title: a.name, type: 'Artist', action: showReleasesOf(a.name) })),
      ...getReleasesList().filter((r) => matches(`${r.artist} - ${r.title}`))
        .map((r) => ({ title: `${r.artist} — ${r.title} (${r.date})`, type: 'Release', action: showReleasesOf(r.artist) })),
    );
  }
  return found.slice(0, 15);
}

function runItem(item) {
  closePalette();
  item.action();
}

function renderPaletteResults(query) {
  const container = $('#palette-results');
  container.textContent = '';
  $('#palette-input').removeAttribute('aria-activedescendant');
  items = findItems(query.trim().toLowerCase());

  if (!items.length) {
    container.appendChild(el('div', { class: 'empty empty-compact' }, 'No matching commands or items.'));
    return;
  }

  if (selectedIndex >= items.length) selectedIndex = 0;

  items.forEach((item, idx) => {
    const itemEl = el('div', { class: 'palette-item', role: 'option', id: `palette-opt-${idx}` }, [
      el('span', null, item.title),
      el('span', { class: 'item-type' }, item.type),
    ]);
    itemEl.addEventListener('click', () => runItem(item));
    itemEl.addEventListener('mouseenter', () => {
      selectedIndex = idx;
      updateSelection();
    });
    container.appendChild(itemEl);
  });
  updateSelection();
}

function updateSelection() {
  $$('#palette-results .palette-item').forEach((node, idx) => {
    node.classList.toggle('selected', idx === selectedIndex);
    node.setAttribute('aria-selected', String(idx === selectedIndex));
    if (idx === selectedIndex) node.scrollIntoView({ block: 'nearest' });
  });
  $('#palette-input').setAttribute('aria-activedescendant', `palette-opt-${selectedIndex}`);
}

function isOutsideDialog(dialog, e) {
  const r = dialog.getBoundingClientRect();
  return e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom;
}

export function initPalette() {
  const input = $('#palette-input');
  const dialog = $('#cmd-palette');

  $('#open-palette').addEventListener('click', openPalette);
  dialog.addEventListener('close', () => {
    input.setAttribute('aria-expanded', 'false');
    input.removeAttribute('aria-activedescendant');
  });

  if (!('commandForElement' in HTMLButtonElement.prototype)) {
    $('#palette-close').addEventListener('click', closePalette);
  }
  // Fallback for browsers without closedby="any" using pointerdown+pointerup to ignore drags.
  if (!('closedBy' in HTMLDialogElement.prototype)) {
    let downOnBackdrop = false;
    dialog.addEventListener('pointerdown', (e) => {
      downOnBackdrop = e.target === dialog && isOutsideDialog(dialog, e);
    });
    dialog.addEventListener('pointerup', (e) => {
      if (downOnBackdrop && e.target === dialog && isOutsideDialog(dialog, e)) {
        closePalette();
      }
      downOnBackdrop = false;
    });
  }

  input.addEventListener('input', () => {
    selectedIndex = 0;
    renderPaletteResults(input.value);
  });

  input.addEventListener('keydown', (e) => {
    const step = { ArrowDown: 1, ArrowUp: -1 }[e.key];
    if (step) {
      e.preventDefault();
      if (items.length) {
        selectedIndex = (selectedIndex + step + items.length) % items.length;
        updateSelection();
      }
    } else if (e.key === 'Enter') {
      if (e.isComposing || e.keyCode === 229) return;
      e.preventDefault();
      if (items[selectedIndex]) runItem(items[selectedIndex]);
    }
  });

  window.addEventListener('keydown', (e) => {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
      e.preventDefault();
      if (dialog.open) {
        closePalette();
      } else {
        openPalette();
      }
    }
  });
}
