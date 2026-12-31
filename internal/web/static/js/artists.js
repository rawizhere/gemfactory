import { $, el, dataTable, rowButton, latestGet, api, showMsg, exportToCSV, downloadBlob, bindSelection, whileBusy, debounce, confirmDialog, toast } from './api.js';

let artists = [];
let releaseCounts = {};
let onSelectArtistCallback = null;
let onArtistsChangedCallback = null;
let selection = null;
const fetchArtists = latestGet('/api/artists');

export function setArtistSelectCallback(cb) {
  onSelectArtistCallback = cb;
}

export function setArtistsChangedCallback(cb) {
  onArtistsChangedCallback = cb;
}

export function setReleaseCounts(counts) {
  releaseCounts = counts || {};
  renderArtists();
}

export function getArtistsList() {
  return artists;
}

function parseArtistNames(raw) {
  const seen = new Set();
  return raw.split(/[\n,;\t]+/).map((item) => item.trim()).filter((name) => {
    if (!name || seen.has(name.toLowerCase())) return false;
    seen.add(name.toLowerCase());
    return true;
  });
}

function updateBar() {
  const none = selection.checked().length === 0;
  $('#artist-delete').disabled = none;
  $('#artist-toggle-active').disabled = none;
}

function updateClearBtn() {
  $('#artist-search-clear').hidden = !$('#artist-search').value;
}

function startInlineRename(tdName, a) {
  const input = el('input', {
    type: 'text',
    class: 'inline-rename',
    'aria-label': `Rename ${a.name}`,
    value: a.name,
  });
  tdName.textContent = '';
  tdName.appendChild(input);
  input.focus();
  input.select();

  let cancelled = false;
  const save = async () => {
    if (cancelled) return;
    const newName = input.value.trim();
    if (newName && newName !== a.name) {
      try {
        await api('PATCH', `/api/artists/${a.artist_id}`, { name: newName });
        a.name = newName;
        onArtistsChangedCallback?.();
      } catch (err) {
        toast(`Failed to rename: ${err.message}`, 'error');
      }
    }
    renderArtists();
  };

  input.addEventListener('blur', save);
  input.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') {
      if (e.isComposing || e.keyCode === 229) return;
      e.preventDefault();
      input.blur();
    } else if (e.key === 'Escape') {
      cancelled = true;
      renderArtists();
    }
  });
}

function paintStatus(btn, active) {
  btn.className = `badge badge-toggle ${active ? 'on' : ''}`;
  btn.textContent = active ? 'active' : 'inactive';
  btn.title = active ? 'Click to deactivate' : 'Click to activate';
}

function artistRow(a, index) {
  const count = releaseCounts[a.name] || 0;
  const id = a.artist_id;
  const status = el('button', { type: 'button', 'data-action': 'toggle-status', 'data-id': id });
  paintStatus(status, a.is_active);
  return el('tr', { 'data-id': id }, [
    el('td', { class: 'num' }, [el('input', { type: 'checkbox', value: id, 'data-index': index, 'aria-label': a.name })]),
    el('td', { class: 'artist-name', 'data-cell': 'name' }, [el('span', { title: 'Double-click or use Rename button to edit' }, a.name)]),
    el('td', { class: 'num' }, [count > 0
      ? el('button', { type: 'button', class: 'count-link', 'data-action': 'show-releases', 'data-artist': a.name, title: 'Show releases' }, String(count))
      : el('span', { class: 'muted' }, '0')]),
    el('td', null, [el('button', {
      type: 'button',
      class: `badge badge-toggle ${a.gender}`,
      'data-action': 'toggle-gender',
      'data-id': id,
      title: 'Click to change gender',
    }, a.gender)]),
    el('td', null, [status]),
    el('td', { class: 'actions-cell' }, [
      rowButton('Rename', { 'data-action': 'rename-artist', 'data-id': id, 'aria-label': `Rename ${a.name}` }),
      rowButton('Delete', { 'data-action': 'delete-artist', 'data-id': id, 'aria-label': `Delete ${a.name}` }),
    ]),
  ]);
}

export function renderArtists() {
  const q = $('#artist-search').value.trim().toLowerCase();
  const status = $('#artist-status-filter').value;
  const gender = $('#artist-gender-filter').value;
  const box = $('#artists-table');
  box.textContent = '';
  selection.reset();
  updateClearBtn();

  const rows = artists.filter((a) => {
    if (status === 'active' && !a.is_active) return false;
    if (status === 'inactive' && a.is_active) return false;
    if (status === 'norel' && releaseCounts[a.name]) return false;
    if (gender && a.gender !== gender) return false;
    return !q || `${a.name} ${a.gender}`.toLowerCase().includes(q);
  });

  $('#artist-count').textContent = `${rows.length} of ${artists.length}`;

  if (rows.length) {
    box.appendChild(dataTable('Artists', [['', 'num'], 'Name', ['Releases', 'num'], 'Gender', 'Status', ''], rows.map(artistRow)));
  } else {
    box.appendChild(el('p', { class: 'empty' }, artists.length ? 'No artists found matching your filter.' : 'No artists yet.'));
  }
  updateBar();
}

export async function loadArtists() {
  try {
    artists = await fetchArtists();
    renderArtists();
  } catch (err) {
    if (err.name === 'AbortError') return;
    console.error('Failed to load artists:', err);
  }
}

function checkedArtists() {
  const ids = new Set(selection.checked().map((cb) => Number(cb.value)));
  return artists.filter((a) => ids.has(a.artist_id));
}

async function deleteArtists(doomed, failure) {
  try {
    await Promise.all(doomed.map((a) => api('DELETE', `/api/artists/${a.artist_id}`)));
    const ids = new Set(doomed.map((a) => a.artist_id));
    artists = artists.filter((a) => !ids.has(a.artist_id));
    renderArtists();
  } catch (err) {
    toast(`${failure}: ${err.message}`, 'error');
  }
  await loadArtists();
  onArtistsChangedCallback?.({ reloadReleases: true });
}

async function handleRowClick(e) {
  const btn = e.target.closest('button[data-action]');
  if (!btn) return;
  const action = btn.dataset.action;

  if (action === 'show-releases') {
    onSelectArtistCallback?.(btn.dataset.artist || '');
    return;
  }

  const a = artists.find((x) => x.artist_id === Number(btn.dataset.id));
  if (!a) return;

  if (action === 'rename-artist') {
    const tdName = btn.closest('tr').querySelector('td[data-cell="name"]');
    if (!tdName.querySelector('input')) startInlineRename(tdName, a);
  } else if (action === 'toggle-gender') {
    const gender = { female: 'male', male: 'mixed', mixed: 'female' }[a.gender] || 'female';
    try {
      await api('PATCH', `/api/artists/${a.artist_id}`, { gender });
      a.gender = gender;
      renderArtists();
      onArtistsChangedCallback?.();
    } catch (err) {
      toast(`Failed to change gender: ${err.message}`, 'error');
    }
  } else if (action === 'toggle-status') {
    btn.disabled = true;
    try {
      const updated = await api('PATCH', `/api/artists/${a.artist_id}`, { is_active: !a.is_active });
      a.is_active = updated.is_active;
      paintStatus(btn, a.is_active);
      onArtistsChangedCallback?.();
    } catch (err) {
      toast(`Failed to update status: ${err.message}`, 'error');
    }
    btn.disabled = false;
  } else if (action === 'delete-artist') {
    if (!(await confirmDialog(`Delete artist "${a.name}"? Their releases will also be deleted.`))) return;
    btn.disabled = true;
    await deleteArtists([a], 'Delete failed');
  }
}

export function initArtists() {
  const tableBox = $('#artists-table');
  const searchInput = $('#artist-search');
  const countBadge = $('#artist-input-count');
  const addTextarea = $('#artist-add textarea[name=names]');

  selection = bindSelection(tableBox, $('#artist-check-all'), updateBar);

  tableBox.addEventListener('dblclick', (e) => {
    const tdName = e.target.closest('td[data-cell="name"]');
    if (!tdName || tdName.querySelector('input')) return;
    const id = Number(tdName.closest('tr').dataset.id);
    const a = artists.find((x) => x.artist_id === id);
    if (a) startInlineRename(tdName, a);
  });
  tableBox.addEventListener('click', handleRowClick);

  const debouncedRender = debounce(renderArtists, 150);
  searchInput.addEventListener('input', () => {
    updateClearBtn();
    debouncedRender();
  });
  $('#artist-status-filter').addEventListener('change', renderArtists);
  $('#artist-gender-filter').addEventListener('change', renderArtists);

  $('#artist-search-clear').addEventListener('click', () => {
    searchInput.value = '';
    renderArtists();
    searchInput.focus();
  });

  addTextarea.addEventListener('input', () => {
    const count = parseArtistNames(addTextarea.value).length;
    countBadge.textContent = count ? `(${count} detected)` : '';
  });

  $('#artist-add').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const form = ev.target;
    const msg = form.querySelector('.msg');
    const names = parseArtistNames(form.names.value);
    if (!names.length) return;

    try {
      const res = await api('POST', '/api/artists/batch', { names, gender: form.gender.value });
      form.reset();
      countBadge.textContent = '';
      const skipped = res.skipped.length ? ` · already existed: ${res.skipped.join(', ')}` : '';
      showMsg(msg, `Added: ${res.added}${skipped}`, true);
      await loadArtists();
      onArtistsChangedCallback?.();
    } catch (err) {
      showMsg(msg, err.message, false);
    }
  });

  const toggleActiveBtn = $('#artist-toggle-active');
  toggleActiveBtn.addEventListener('click', async () => {
    const selected = checkedArtists();
    if (!selected.length) return;

    const is_active = selected.some((a) => !a.is_active);
    toggleActiveBtn.disabled = true;
    try {
      await Promise.all(selected.map((a) => api('PATCH', `/api/artists/${a.artist_id}`, { is_active })));
    } catch (err) {
      toast(`Failed to update status: ${err.message}`, 'error');
    }
    await loadArtists();
    onArtistsChangedCallback?.();
    toggleActiveBtn.disabled = false;
  });

  $('#artist-delete').addEventListener('click', async () => {
    const selected = checkedArtists();
    if (!selected.length) return;
    const names = selected.map((a) => a.name);
    if (!(await confirmDialog(`Delete selected artists (${names.length})? Their releases will also be deleted:\n${names.join(', ')}`))) return;
    await deleteArtists(selected, 'Bulk delete failed');
  });

  $('#artist-export').addEventListener('click', () => {
    exportToCSV('artists.csv', artists, { name: 'Name', gender: 'Gender', is_active: 'Active' });
  });

  $('#artist-export-json').addEventListener('click', () => {
    const grouped = { female: [], male: [], mixed: [] };
    artists.forEach((a) => (grouped[a.gender] || grouped.mixed).push(a.name));
    Object.values(grouped).forEach((names) => names.sort((a, b) => a.localeCompare(b)));
    downloadBlob('artists.json', new Blob([JSON.stringify(grouped, null, 2)], { type: 'application/json' }));
  });

  const importBtn = $('#artist-import-json');
  const importFile = $('#artist-import-json-file');
  importBtn.addEventListener('click', () => {
    importFile.value = '';
    importFile.click();
  });

  importFile.addEventListener('change', async (e) => {
    const file = e.target.files?.[0];
    if (!file) return;

    await whileBusy(importBtn, 'Importing...', async () => {
      try {
        const parsed = JSON.parse(await file.text());
        if (typeof parsed !== 'object' || parsed === null) {
          throw new Error('Invalid JSON format: root must be an object with female, male, or mixed blocks');
        }
        const res = await api('POST', '/api/artists/import-json', parsed);
        toast(`Imported ${res.added} new artists (${res.skipped?.length || 0} already existed).`, 'success');
        await loadArtists();
        onArtistsChangedCallback?.();
      } catch (err) {
        toast(`Import failed: ${err.message}`, 'error');
      }
    });
  });
}
