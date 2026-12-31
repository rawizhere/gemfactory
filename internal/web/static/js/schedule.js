import { $, el, dataTable, renderReleaseLinks, debounce } from './api.js';
import { getReleasesList } from './releases.js';
import { getArtistsList } from './artists.js';

// The first day of the month on screen.
let shown = monthStart(new Date().getFullYear(), new Date().getMonth());

function monthStart(year, month) {
  return new Date(year, month, 1);
}

const pad2 = (n) => String(n).padStart(2, '0');
const isoDate = (d) => `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;

function parseDate(dateStr) {
  const [y, m, d] = dateStr.split('-').map(Number);
  return new Date(y, m - 1, d);
}

function getRelativeDateBadge(dateStr) {
  const today = new Date();
  today.setHours(0, 0, 0, 0);
  const days = Math.round((parseDate(dateStr) - today) / (1000 * 60 * 60 * 24));
  const label = { 0: 'today', 1: 'tomorrow', '-1': 'yesterday' }[days] || (days > 1 ? `in ${days}d` : `${-days}d ago`);
  const extra = { 0: ' today', 1: ' soon' }[days] || '';
  return el('span', { class: `rel-date${extra}` }, label);
}

function scheduleRow(r, gender, today) {
  const track = r.title_track && r.title_track !== r.title;
  return el('tr', { class: r.date === today ? 'is-today' : r.date < today ? 'is-past' : '' }, [
    el('td', { class: 'date nowrap' }, [r.date, getRelativeDateBadge(r.date)]),
    el('td', { class: 'muted nowrap' }, parseDate(r.date).toLocaleDateString('en-US', { weekday: 'long' })),
    el('td', null, [
      el('span', { class: 'artist-name' }, r.artist),
      gender && el('span', { class: `badge badge-gap ${gender}` }, gender),
    ]),
    el('td', { class: 'title-cell' }, r.title),
    el('td', null, [el('span', { class: track ? 'ink' : 'muted' }, track ? r.title_track : '—')]),
    renderReleaseLinks(r),
  ]);
}

export function renderSchedule() {
  const box = $('#schedule-table');
  const label = shown.toLocaleDateString('en-US', { month: 'long', year: 'numeric' });
  box.textContent = '';
  $('#sched-current-month').textContent = label;

  const monthPrefix = isoDate(shown).slice(0, 7);
  const genders = new Map(getArtistsList().map((a) => [a.name.toLowerCase(), a.gender]));
  const genderOf = (r) => genders.get((r.artist || '').toLowerCase());
  const genderFilter = $('#sched-gender').value;
  const search = $('#sched-search').value.trim().toLowerCase();

  const releases = getReleasesList().filter((r) => {
    if (!r.date?.startsWith(monthPrefix)) return false;
    if (genderFilter && genderOf(r) !== genderFilter) return false;
    return !search || `${r.artist} ${r.title} ${r.title_track}`.toLowerCase().includes(search);
  });
  releases.sort((a, b) => a.date.localeCompare(b.date) || a.id - b.id);

  $('#sched-count').textContent = `${releases.length} releases`;

  if (!releases.length) {
    box.appendChild(el('p', { class: 'empty' }, `No releases scheduled for ${label}.`));
    return;
  }

  const today = isoDate(new Date());
  const rows = releases.map((r) => scheduleRow(r, genderOf(r), today));
  const wrap = dataTable(`Release schedule for ${label}`, ['Date', 'Day', 'Artist', 'Title', 'Title Track', 'Links'], rows);
  box.appendChild(wrap);
  scrollToToday(wrap);
}

function scrollToToday(wrap) {
  const rows = [...wrap.querySelectorAll('tbody tr')];
  const idx = rows.findIndex((tr) => !tr.classList.contains('is-past'));
  if (idx <= 0) return;
  const anchor = rows[idx - 1];
  const headHeight = wrap.querySelector('thead')?.offsetHeight || 0;
  wrap.scrollTop += anchor.getBoundingClientRect().top - wrap.getBoundingClientRect().top - headHeight;
}

function showMonth(year, month) {
  shown = monthStart(year, month);
  renderSchedule();
}

export function initSchedule() {
  $('#sched-prev-month').addEventListener('click', () => showMonth(shown.getFullYear(), shown.getMonth() - 1));
  $('#sched-next-month').addEventListener('click', () => showMonth(shown.getFullYear(), shown.getMonth() + 1));
  $('#sched-today-btn').addEventListener('click', () => showMonth(new Date().getFullYear(), new Date().getMonth()));
  $('#sched-gender').addEventListener('change', renderSchedule);

  const searchInput = $('#sched-search');
  const clearBtn = $('#sched-search-clear');
  const debouncedRender = debounce(renderSchedule, 150);

  searchInput.addEventListener('input', () => {
    clearBtn.hidden = !searchInput.value;
    debouncedRender();
  });
  clearBtn.addEventListener('click', () => {
    searchInput.value = '';
    clearBtn.hidden = true;
    renderSchedule();
    searchInput.focus();
  });
}
