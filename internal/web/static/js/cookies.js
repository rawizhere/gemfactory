import { $, el, dataTable, rowButton, latestGet, api, showMsg, confirmDialog, toast } from './api.js';

const fetchCookies = latestGet('/api/cookies');
let onCookiesChangedCallback = null;

export function setCookiesChangedCallback(cb) {
  onCookiesChangedCallback = cb;
}

function cookieHealthBadge(c) {
  const days = c.expires_in_days;
  const [cls, label] = {
    expired: ['badge expired', 'expired'],
    expiring_soon: ['badge expiring', `expires in ${days}d`],
    valid: ['badge on', days > 0 ? `valid (${days}d left)` : 'valid'],
    session: ['badge', 'session'],
    empty: ['badge expired', 'no cookies'],
    unknown: ['badge', 'unknown'],
  }[c.health] || ['badge on', 'valid'];
  return el('span', { class: cls }, label);
}

function cookieRow(c) {
  return el('tr', null, [
    el('td', null, [el('code', { class: 'mono' }, c.domain)]),
    el('td', { class: 'num' }, `${c.cookie_count || 0} cookie${c.cookie_count === 1 ? '' : 's'}`),
    el('td', null, [cookieHealthBadge(c)]),
    el('td', { class: 'date' }, (c.updated_at || '').slice(0, 19)),
    el('td', { class: 'actions-cell' }, [rowButton('Delete', { 'data-action': 'delete-cookie', 'data-domain': c.domain })]),
  ]);
}

export async function loadCookies() {
  const box = $('#cookies-table');
  try {
    const rows = await fetchCookies();
    box.textContent = '';
    box.appendChild(rows?.length
      ? dataTable('Stored cookies', ['Domain', ['Count', 'num'], 'Status', 'Updated', ''], rows.map(cookieRow))
      : el('p', { class: 'empty' }, 'No cookies stored yet. Paste a Netscape export above.'));
  } catch (err) {
    if (err.name === 'AbortError') return;
    box.textContent = '';
    box.appendChild(el('p', { class: 'msg' }, `Failed to load cookies: ${err.message}`));
  }
}

async function reloadCookies() {
  await loadCookies();
  onCookiesChangedCallback?.();
}

export function initCookies() {
  $('#cookies-table').addEventListener('click', async (e) => {
    const domain = e.target.closest('button[data-action="delete-cookie"]')?.dataset.domain;
    if (!domain) return;
    if (!(await confirmDialog(`Delete cookies for "${domain}"?`))) return;
    try {
      await api('DELETE', `/api/cookies/${encodeURIComponent(domain)}`);
      await reloadCookies();
    } catch (err) {
      toast(err.message, 'error');
    }
  });

  $('#cookie-add').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const form = ev.target;
    const msg = form.querySelector('.msg');
    const content = form.content.value.trim();

    if (!content) {
      showMsg(msg, 'Please paste Netscape cookies content.', false);
      return;
    }

    try {
      const res = await api('PUT', '/api/cookies/_', { content });
      form.reset();
      showMsg(msg, res?.domains ? `Saved cookies for: ${res.domains.join(', ')}` : 'Cookies saved successfully.', true);
    } catch (err) {
      showMsg(msg, err.message, false);
    }
    // Also after a failure: domains are stored one by one, so some may be saved already.
    await reloadCookies();
  });
}
