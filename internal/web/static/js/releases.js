import { $, el, dataTable, rowButton, latestGet, api, showMsg, exportToCSV, confirmDialog, toast, renderReleaseLinks, bindSelection, whileBusy, debounce } from './api.js';

let releases = [];
let currentPage = 1;
let pageSize = 50;
let onReleasesLoadedCallback = null;
let selection = null;
const fetchReleases = latestGet('/api/releases');

export function setReleasesLoadedCallback(cb) {
  onReleasesLoadedCallback = cb;
}

export function getReleasesList() {
  return releases;
}

function getVisibleReleases() {
  const q = $('#rel-search').value.trim().toLowerCase();
  const artist = $('#rel-artist-input').value.trim().toLowerCase();
  const year = $('#rel-year').value;
  const month = $('#rel-month').value;
  const sort = $('#rel-sort').value;

  const rows = releases.filter((r) => {
    if (artist && !(r.artist || '').toLowerCase().includes(artist)) return false;
    if (year && (r.date || '').slice(0, 4) !== year) return false;
    if (month && (r.date || '').slice(5, 7) !== month) return false;
    return !q || `${r.artist} ${r.title} ${r.date} ${r.title_track} ${r.mv} ${r.spotify}`.toLowerCase().includes(q);
  });

  if (sort === 'new') {
    rows.sort((a, b) => b.date.localeCompare(a.date) || b.id - a.id);
  } else if (sort === 'old') {
    rows.sort((a, b) => a.date.localeCompare(b.date) || a.id - b.id);
  }
  return rows;
}

function updateFilterDatalist() {
  const datalist = $('#rel-artist-list');
  datalist.textContent = '';
  Array.from(new Set(releases.map((r) => r.artist).filter(Boolean))).sort().forEach((name) => {
    datalist.appendChild(el('option', { value: name }));
  });

  const currentYear = new Date().getFullYear();
  const yearSelect = $('#rel-year');
  const selected = yearSelect.value;
  const years = new Set(releases.map((r) => (r.date || '').slice(0, 4)).filter((y) => y.length === 4));
  years.add(String(currentYear)).add(String(currentYear + 1));
  const allYears = Array.from(years).sort((a, b) => b.localeCompare(a));

  yearSelect.textContent = '';
  yearSelect.appendChild(el('option', { value: '' }, 'All years'));
  allYears.forEach((y) => yearSelect.appendChild(el('option', { value: y }, y)));
  if (allYears.includes(selected)) yearSelect.value = selected;

  const parseYear = $('#parse-year');
  if (parseYear.children.length === 0) {
    [currentYear + 1, currentYear, currentYear - 1, currentYear - 2].forEach((y) => {
      parseYear.appendChild(el('option', { value: y }, String(y)));
    });
    parseYear.value = String(currentYear);
  }
}

function renderPager(totalRows) {
  const pager = $('#releases-pager');
  pager.textContent = '';
  if (pageSize === 0 || totalRows <= pageSize) return;

  const totalPages = Math.ceil(totalRows / pageSize);
  const turnButton = (label, step, disabled) => {
    const btn = el('button', { class: 'btn btn-ghost btn-sm', type: 'button' }, label);
    btn.disabled = disabled;
    btn.addEventListener('click', () => {
      currentPage += step;
      renderReleases();
    });
    return btn;
  };

  const sizeSelect = el('select', { class: 'pager-size', 'aria-label': 'Page size' },
    [50, 100, 200, 0].map((size) => el('option', { value: size }, size === 0 ? 'All' : `${size} / page`)));
  sizeSelect.value = String(pageSize);
  sizeSelect.addEventListener('change', () => {
    pageSize = Number(sizeSelect.value);
    currentPage = 1;
    renderReleases();
  });

  pager.appendChild(el('span', null, `Page ${currentPage} of ${totalPages} (${totalRows} items)`));
  pager.appendChild(el('div', { class: 'pager-controls' }, [
    turnButton('← Prev', -1, currentPage <= 1),
    turnButton('Next →', 1, currentPage >= totalPages),
    sizeSelect,
  ]));
}

function updateRelBar() {
  $('#rel-delete').disabled = selection.checked().length === 0;

  const search = $('#rel-search').value;
  const artist = $('#rel-artist-input').value;
  $('#rel-search-clear').hidden = !search;
  $('#rel-artist-clear').hidden = !artist;

  const filtered = Boolean(search || artist || $('#rel-year').value || $('#rel-month').value || $('#rel-sort').value);
  $('#rel-reset').classList.toggle('active-filter', filtered);
}

function releaseRow(r, index) {
  return el('tr', { 'data-id': r.id }, [
    el('td', { class: 'num' }, [el('input', { type: 'checkbox', value: r.id, 'data-index': index, 'aria-label': r.title })]),
    el('td', null, [el('button', {
      type: 'button',
      class: 'count-link',
      'data-action': 'filter-artist',
      'data-artist': r.artist,
      title: 'Filter by this artist',
    }, r.artist)]),
    el('td', { class: 'title-cell' }, r.title),
    el('td', { class: 'date' }, r.date),
    el('td', null, [el('span', { class: 'muted' }, r.title_track || '—')]),
    renderReleaseLinks(r),
    el('td', { class: 'actions-cell' }, [rowButton('Delete', { 'data-action': 'delete-release', 'data-id': r.id })]),
  ]);
}

export function renderReleases() {
  const box = $('#releases-table');
  box.textContent = '';
  selection.reset();

  const visible = getVisibleReleases();
  const totalPages = pageSize === 0 ? 1 : Math.max(1, Math.ceil(visible.length / pageSize));
  currentPage = Math.min(Math.max(currentPage, 1), totalPages);
  $('#rel-count').textContent = `${visible.length} of ${releases.length}`;

  if (!visible.length) {
    box.appendChild(el('p', { class: 'empty' }, releases.length ? 'No releases match your filter.' : 'No releases yet.'));
  } else {
    const paged = pageSize === 0 ? visible : visible.slice((currentPage - 1) * pageSize, currentPage * pageSize);
    box.appendChild(dataTable('Releases', [['', 'num'], 'Artist', 'Title', 'Date', 'Title Track', 'Links', ''], paged.map(releaseRow)));
  }
  renderPager(visible.length);
  updateRelBar();
}

export function computeReleaseCounts() {
  const counts = {};
  releases.forEach((r) => {
    if (r.artist) counts[r.artist] = (counts[r.artist] || 0) + 1;
  });
  return counts;
}

export async function loadReleases({ silent = false } = {}) {
  try {
    releases = await fetchReleases();
    updateFilterDatalist();
    if (!silent) onReleasesLoadedCallback?.(computeReleaseCounts());
    renderReleases();
  } catch (err) {
    if (err.name === 'AbortError') return;
    console.error('Failed to load releases:', err);
  }
}

function refilter() {
  currentPage = 1;
  renderReleases();
}

export function filterByArtist(artistName) {
  $('#rel-artist-input').value = artistName;
  $('#rel-search').value = '';
  refilter();
}

function resetFilters() {
  ['#rel-search', '#rel-artist-input', '#rel-year', '#rel-month', '#rel-sort'].forEach((id) => {
    $(id).value = '';
  });
  refilter();
}

async function deleteAndReload(request, ids, failure) {
  try {
    await request();
    releases = releases.filter((r) => !ids.has(r.id));
    renderReleases();
  } catch (err) {
    toast(`${failure}: ${err.message}`, 'error');
  }
  await loadReleases();
}

export function initReleases() {
  const tableBox = $('#releases-table');
  selection = bindSelection(tableBox, $('#rel-check-all'), updateRelBar);

  tableBox.addEventListener('click', async (e) => {
    const btn = e.target.closest('button[data-action]');
    if (!btn) return;
    if (btn.dataset.action === 'filter-artist') {
      filterByArtist(btn.dataset.artist || '');
      return;
    }
    const r = releases.find((x) => x.id === Number(btn.dataset.id));
    if (!r || !(await confirmDialog(`Delete release "${r.title}" (${r.artist})?`))) return;
    btn.disabled = true;
    await deleteAndReload(() => api('DELETE', `/api/releases/${r.id}`), new Set([r.id]), 'Delete failed');
  });

  $('#rel-delete').addEventListener('click', async () => {
    const ids = selection.checked().map((cb) => Number(cb.value));
    if (!ids.length) return;
    if (!(await confirmDialog(`Delete ${ids.length} selected releases?`))) return;
    await deleteAndReload(() => api('POST', '/api/releases/delete', { ids }), new Set(ids), 'Bulk delete failed');
  });

  const debouncedFilter = debounce(refilter, 150);
  [['#rel-search', '#rel-search-clear'], ['#rel-artist-input', '#rel-artist-clear']].forEach(([input, clear]) => {
    $(input).addEventListener('input', () => {
      updateRelBar();
      debouncedFilter();
    });
    $(clear).addEventListener('click', () => {
      $(input).value = '';
      refilter();
      $(input).focus();
    });
  });
  ['#rel-year', '#rel-month', '#rel-sort'].forEach((id) => $(id).addEventListener('change', refilter));
  $('#rel-reset').addEventListener('click', resetFilters);

  $('#parser-form').addEventListener('submit', async (e) => {
    e.preventDefault();
    const btn = $('#parse-btn');
    const msg = $('#parse-msg');
    const month = $('#parse-month').value;
    const year = Number($('#parse-year').value);
    const label = month === 'all' ? `all 12 months of ${year}` : `${month} ${year}`;

    await whileBusy(btn, 'Parsing...', async () => {
      showMsg(msg, `Scraping releases for ${label}...`, true, 0);
      try {
        const res = await api('POST', '/api/parse', { month, year });
        showMsg(msg, `Scraping complete. Found ${res.found} releases for ${label}.`, true, 6000);
      } catch (err) {
        showMsg(msg, `Scraper error: ${err.message}`, false, 6000);
      }
      await loadReleases();
    });
  });

  $('#rel-export').addEventListener('click', () => {
    exportToCSV('releases.csv', getVisibleReleases(), {
      artist: 'Artist',
      title: 'Title',
      date: 'Date',
      title_track: 'Title Track',
      mv: 'MV Link',
      spotify: 'Spotify Link',
    });
  });
}
