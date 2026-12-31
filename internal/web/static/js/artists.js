import { $, $$, el, tableWrap, api, showMsg, exportToCSV, downloadBlob, bindRangeSelect, debounce, confirmDialog, toast } from './api.js';

let artists = [];
let releaseCounts = {};
let onSelectArtistCallback = null;
let onArtistsChangedCallback = null;
let rangeSelect = null;
let loadController = null;

export function setArtistSelectCallback(cb) {
  onSelectArtistCallback = cb;
}

export function setArtistsChangedCallback(cb) {
  onArtistsChangedCallback = cb;
}

export function setReleaseCounts(counts, { render = true } = {}) {
  releaseCounts = counts || {};
  if (render) renderArtists();
}

export function getArtistsList() {
  return artists;
}

export function parseArtistNames(raw) {
  if (!raw) return [];
  const items = raw.split(/[\n,;\t]+/);
  const seen = new Set();
  const result = [];
  for (const item of items) {
    const trimmed = item.trim();
    if (trimmed && !seen.has(trimmed.toLowerCase())) {
      seen.add(trimmed.toLowerCase());
      result.push(trimmed);
    }
  }
  return result;
}

function updateBar() {
  const checked = $$('#artists-table input[type=checkbox]:checked').length;
  $('#artist-delete').disabled = checked === 0;
  const toggleBtn = $('#artist-toggle-active');
  if (toggleBtn) toggleBtn.disabled = checked === 0;
}

function updateClearBtn() {
  const searchInput = $('#artist-search');
  const clearBtn = $('#artist-search-clear');
  if (clearBtn) clearBtn.hidden = !searchInput.value;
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

export function renderArtists() {
  const q = $('#artist-search').value.trim().toLowerCase();
  const statusFilter = $('#artist-status-filter')?.value || '';
  const genderFilter = $('#artist-gender-filter')?.value || '';
  const box = $('#artists-table');
  box.textContent = '';
  $('#artist-check-all').checked = false;
  rangeSelect?.reset();
  updateClearBtn();

  const rows = artists.filter((a) => {
    if (statusFilter === 'active' && !a.is_active) return false;
    if (statusFilter === 'inactive' && a.is_active) return false;
    if (statusFilter === 'norel' && releaseCounts[a.name]) return false;
    if (genderFilter && a.gender !== genderFilter) return false;
    if (!q) return true;
    return `${a.name} ${a.gender}`.toLowerCase().includes(q);
  });

  $('#artist-count').textContent = `${rows.length} of ${artists.length}`;

  if (!rows.length) {
    box.appendChild(el('p', { class: 'empty' }, artists.length ? 'No artists found matching your filter.' : 'No artists yet.'));
    updateBar();
    return;
  }

  const table = el('table');
  const thead = el('thead');
  const headRow = el('tr');
  ['', 'Name', 'Releases', 'Gender', 'Status', ''].forEach((title, idx) => {
    headRow.appendChild(el('th', { scope: title ? 'col' : null, class: idx === 0 || idx === 2 ? 'num' : '' }, title));
  });
  thead.appendChild(headRow);
  table.appendChild(thead);

  const tbody = el('tbody');
  rows.forEach((a, rowIndex) => {
    const tr = el('tr', { 'data-id': String(a.artist_id) });

    const tdChk = el('td', { class: 'num' });
    tdChk.appendChild(el('input', {
      type: 'checkbox',
      value: String(a.artist_id),
      'data-index': String(rowIndex),
      'aria-label': a.name,
    }));
    tr.appendChild(tdChk);

    const tdName = el('td', { class: 'artist-name', 'data-cell': 'name' });
    tdName.appendChild(el('span', { title: 'Double-click or use Rename button to edit' }, a.name));
    tr.appendChild(tdName);

    const count = releaseCounts[a.name] || 0;
    const tdRel = el('td', { class: 'num' });
    if (count > 0) {
      tdRel.appendChild(el('button', {
        type: 'button',
        class: 'count-link',
        'data-action': 'show-releases',
        'data-artist': a.name,
        title: 'Show releases',
      }, String(count)));
    } else {
      tdRel.appendChild(el('span', { class: 'muted' }, '0'));
    }
    tr.appendChild(tdRel);

    const tdG = el('td');
    tdG.appendChild(el('button', {
      type: 'button',
      class: `badge badge-toggle ${a.gender}`,
      'data-action': 'toggle-gender',
      'data-id': String(a.artist_id),
      title: 'Click to change gender',
    }, a.gender));
    tr.appendChild(tdG);

    const tdStatus = el('td');
    tdStatus.appendChild(el('button', {
      type: 'button',
      class: `badge badge-toggle ${a.is_active ? 'on' : ''}`,
      'data-action': 'toggle-status',
      'data-id': String(a.artist_id),
      title: a.is_active ? 'Click to deactivate' : 'Click to activate',
    }, a.is_active ? 'active' : 'inactive'));
    tr.appendChild(tdStatus);

    const tdAct = el('td', { class: 'actions-cell' });
    tdAct.appendChild(el('button', {
      class: 'btn btn-row',
      type: 'button',
      'data-action': 'rename-artist',
      'data-id': String(a.artist_id),
      'aria-label': `Rename ${a.name}`,
    }, 'Rename'));
    tdAct.appendChild(el('button', {
      class: 'btn btn-row',
      type: 'button',
      'data-action': 'delete-artist',
      'data-id': String(a.artist_id),
      'aria-label': `Delete ${a.name}`,
    }, 'Delete'));
    tr.appendChild(tdAct);

    tbody.appendChild(tr);
  });

  table.appendChild(tbody);
  box.appendChild(tableWrap(table, 'Artists'));
  updateBar();
}

export async function loadArtists() {
  loadController?.abort();
  const controller = new AbortController();
  loadController = controller;
  try {
    artists = await api('GET', '/api/artists', undefined, { signal: controller.signal });
    renderArtists();
  } catch (err) {
    if (err.name === 'AbortError') return;
    console.error('Failed to load artists:', err);
  }
}

export function initArtists() {
  const tableBox = $('#artists-table');
  const searchInput = $('#artist-search');
  const clearBtn = $('#artist-search-clear');
  const statusFilter = $('#artist-status-filter');
  const genderFilter = $('#artist-gender-filter');
  const addTextarea = $('#artist-add textarea[name=names]');
  const countBadge = $('#artist-input-count');

  rangeSelect = bindRangeSelect(tableBox, updateBar);

  tableBox.addEventListener('dblclick', (e) => {
    const tdName = e.target.closest('td[data-cell="name"]');
    if (!tdName || tdName.querySelector('input')) return;
    const id = Number(tdName.closest('tr')?.dataset.id);
    const a = artists.find((x) => x.artist_id === id);
    if (a) startInlineRename(tdName, a);
  });

  tableBox.addEventListener('click', async (e) => {
    const btn = e.target.closest('button[data-action]');
    if (!btn) return;
    const action = btn.dataset.action;

    if (action === 'show-releases') {
      onSelectArtistCallback?.(btn.dataset.artist || '');
      return;
    }

    const id = Number(btn.dataset.id);
    const a = artists.find((x) => x.artist_id === id);
    if (!a) return;

    if (action === 'rename-artist') {
      const tdName = btn.closest('tr')?.querySelector('td[data-cell="name"]');
      if (tdName && !tdName.querySelector('input')) startInlineRename(tdName, a);
      return;
    }

    if (action === 'toggle-gender') {
      const nextGender = { female: 'male', male: 'mixed', mixed: 'female' };
      const target = nextGender[a.gender] || 'female';
      try {
        await api('PATCH', `/api/artists/${a.artist_id}`, { gender: target });
        a.gender = target;
        renderArtists();
        onArtistsChangedCallback?.();
      } catch (err) {
        toast(`Failed to change gender: ${err.message}`, 'error');
      }
      return;
    }

    if (action === 'toggle-status') {
      try {
        btn.disabled = true;
        const updated = await api('PATCH', `/api/artists/${a.artist_id}`, { is_active: !a.is_active });
        a.is_active = updated.is_active;
        btn.className = `badge badge-toggle ${a.is_active ? 'on' : ''}`;
        btn.textContent = a.is_active ? 'active' : 'inactive';
        btn.title = a.is_active ? 'Click to deactivate' : 'Click to activate';
        btn.disabled = false;
        onArtistsChangedCallback?.();
      } catch (err) {
        btn.disabled = false;
        toast(`Failed to update status: ${err.message}`, 'error');
      }
      return;
    }

    if (action === 'delete-artist') {
      if (!(await confirmDialog(`Delete artist "${a.name}"? Their releases will also be deleted.`))) return;
      try {
        btn.disabled = true;
        await api('DELETE', `/api/artists/${a.artist_id}`);
        artists = artists.filter((x) => x.artist_id !== a.artist_id);
        renderArtists();
        await loadArtists();
        onArtistsChangedCallback?.({ reloadReleases: true });
      } catch (err) {
        toast(`Delete failed: ${err.message}`, 'error');
        await loadArtists();
      }
    }
  });

  const debouncedRender = debounce(renderArtists, 150);
  searchInput.addEventListener('input', () => {
    updateClearBtn();
    debouncedRender();
  });
  statusFilter?.addEventListener('change', renderArtists);
  genderFilter?.addEventListener('change', renderArtists);

  clearBtn?.addEventListener('click', () => {
    searchInput.value = '';
    renderArtists();
    searchInput.focus();
  });

  if (addTextarea && countBadge) {
    addTextarea.addEventListener('input', () => {
      const parsed = parseArtistNames(addTextarea.value);
      countBadge.textContent = parsed.length > 0 ? `(${parsed.length} detected)` : '';
    });
  }

  $('#artist-add').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const form = ev.target;
    const msg = form.querySelector('.msg');
    const names = parseArtistNames(form.names.value);
    if (!names.length) return;

    try {
      const res = await api('POST', '/api/artists/batch', {
        names,
        gender: form.gender.value,
      });
      form.reset();
      if (countBadge) countBadge.textContent = '';
      const statusText = `Added: ${res.added}${res.skipped.length ? ` · already existed: ${res.skipped.join(', ')}` : ''}`;
      showMsg(msg, statusText, true);
      await loadArtists();
      onArtistsChangedCallback?.();
    } catch (err) {
      showMsg(msg, err.message, false);
    }
  });

  $('#artist-check-all').addEventListener('change', function () {
    const isChecked = this.checked;
    $$('#artists-table input[type=checkbox]').forEach((cb) => {
      cb.checked = isChecked;
    });
    updateBar();
  });

  tableBox.addEventListener('change', (ev) => {
    if (ev.target.type === 'checkbox') updateBar();
  });

  const toggleActiveBtn = $('#artist-toggle-active');
  toggleActiveBtn?.addEventListener('click', async () => {
    const checkedBoxes = Array.from($$('#artists-table input[type=checkbox]:checked'));
    if (!checkedBoxes.length) return;

    const byId = Object.fromEntries(artists.map((a) => [String(a.artist_id), a]));
    const selected = checkedBoxes.map((cb) => byId[cb.value]).filter(Boolean);
    if (!selected.length) return;

    const targetState = selected.some((a) => !a.is_active);
    try {
      toggleActiveBtn.disabled = true;
      await Promise.all(
        selected.map((a) => api('PATCH', `/api/artists/${a.artist_id}`, { is_active: targetState }))
      );
      await loadArtists();
      onArtistsChangedCallback?.();
    } catch (err) {
      toast(`Failed to update status: ${err.message}`, 'error');
      await loadArtists();
      onArtistsChangedCallback?.();
    } finally {
      toggleActiveBtn.disabled = false;
    }
  });

  $('#artist-export')?.addEventListener('click', () => {
    exportToCSV('artists.csv', artists, {
      name: 'Name',
      gender: 'Gender',
      is_active: 'Active',
    });
  });

  $('#artist-export-json')?.addEventListener('click', () => {
    const grouped = { female: [], male: [], mixed: [] };
    for (const a of artists) {
      if (grouped[a.gender]) grouped[a.gender].push(a.name);
      else grouped.mixed.push(a.name);
    }
    grouped.female.sort((a, b) => a.localeCompare(b));
    grouped.male.sort((a, b) => a.localeCompare(b));
    grouped.mixed.sort((a, b) => a.localeCompare(b));

    downloadBlob('artists.json', new Blob([JSON.stringify(grouped, null, 2)], { type: 'application/json' }));
  });

  const importBtn = $('#artist-import-json');
  const importFile = $('#artist-import-json-file');
  if (importBtn && importFile) {
    importBtn.addEventListener('click', () => {
      importFile.value = '';
      importFile.click();
    });

    importFile.addEventListener('change', async (e) => {
      const file = e.target.files?.[0];
      if (!file) return;

      try {
        importBtn.disabled = true;
        importBtn.textContent = 'Importing...';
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
      } finally {
        importBtn.disabled = false;
        importBtn.textContent = 'Import JSON';
      }
    });
  }

  $('#artist-delete').addEventListener('click', async () => {
    const checkedBoxes = Array.from($$('#artists-table input[type=checkbox]:checked'));
    if (!checkedBoxes.length) return;

    const byId = Object.fromEntries(artists.map((a) => [String(a.artist_id), a]));
    const names = checkedBoxes.map((cb) => byId[cb.value]?.name).filter(Boolean);

    if (!(await confirmDialog(`Delete selected artists (${names.length})? Their releases will also be deleted:\n${names.join(', ')}`))) {
      return;
    }

    try {
      const idsToDelete = new Set(checkedBoxes.map((cb) => Number(cb.value)));
      await Promise.all(checkedBoxes.map((cb) => api('DELETE', `/api/artists/${cb.value}`)));
      artists = artists.filter((x) => !idsToDelete.has(x.artist_id));
      renderArtists();
      await loadArtists();
      onArtistsChangedCallback?.({ reloadReleases: true });
    } catch (err) {
      toast(`Bulk delete failed: ${err.message}`, 'error');
      await loadArtists();
      onArtistsChangedCallback?.({ reloadReleases: true });
    }
  });
}
