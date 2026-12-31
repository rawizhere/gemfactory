import { $, el, tableWrap, api, showMsg, confirmDialog, toast } from './api.js';

let loadController = null;
let onCookiesChangedCallback = null;

export function setCookiesChangedCallback(cb) {
  onCookiesChangedCallback = cb;
}

function cookieHealthBadge(c) {
  let cls = 'badge on';
  let label = 'valid';

  if (c.health === 'expired') {
    cls = 'badge expired';
    label = 'expired';
  } else if (c.health === 'expiring_soon') {
    cls = 'badge expiring';
    label = `expires in ${c.expires_in_days}d`;
  } else if (c.health === 'valid' && c.expires_in_days > 0) {
    cls = 'badge on';
    label = `valid (${c.expires_in_days}d left)`;
  } else if (c.health === 'session') {
    cls = 'badge';
    label = 'session';
  } else if (c.health === 'empty') {
    cls = 'badge expired';
    label = 'no cookies';
  } else if (c.health === 'unknown') {
    cls = 'badge';
    label = 'unknown';
  }

  return el('span', { class: cls }, label);
}

export async function loadCookies() {
  loadController?.abort();
  const controller = new AbortController();
  loadController = controller;
  const box = $('#cookies-table');
  try {
    const rows = await api('GET', '/api/cookies', undefined, { signal: controller.signal });
    box.textContent = '';

    if (!rows || !rows.length) {
      box.appendChild(el('p', { class: 'empty' }, 'No cookies stored yet. Paste a Netscape export above.'));
      return;
    }

    const table = el('table');
    const thead = el('thead');
    const headRow = el('tr');
    ['Domain', 'Count', 'Status', 'Updated', ''].forEach((title) => {
      headRow.appendChild(el('th', { scope: 'col', class: title === 'Count' ? 'num' : null }, title));
    });
    thead.appendChild(headRow);
    table.appendChild(thead);

    const tbody = el('tbody');
    rows.forEach((c) => {
      const tr = el('tr');

      const tdDomain = el('td');
      tdDomain.appendChild(el('code', { class: 'mono' }, c.domain));
      tr.appendChild(tdDomain);

      tr.appendChild(el('td', { class: 'num' }, `${c.cookie_count || 0} cookie${c.cookie_count === 1 ? '' : 's'}`));

      const tdHealth = el('td');
      tdHealth.appendChild(cookieHealthBadge(c));
      tr.appendChild(tdHealth);

      tr.appendChild(el('td', { class: 'date' }, (c.updated_at || '').slice(0, 19)));

      const tdAct = el('td', { class: 'actions-cell' });
      tdAct.appendChild(el('button', {
        class: 'btn btn-row',
        type: 'button',
        'data-action': 'delete-cookie',
        'data-domain': c.domain,
      }, 'Delete'));
      tr.appendChild(tdAct);

      tbody.appendChild(tr);
    });

    table.appendChild(tbody);
    box.appendChild(tableWrap(table, 'Stored cookies'));
  } catch (err) {
    if (err.name === 'AbortError') return;
    box.textContent = '';
    box.appendChild(el('p', { class: 'msg' }, `Failed to load cookies: ${err.message}`));
  }
}

export function initCookies() {
  $('#cookies-table').addEventListener('click', async (e) => {
    const delBtn = e.target.closest('button[data-action="delete-cookie"]');
    if (!delBtn) return;
    const domain = delBtn.dataset.domain;
    if (!domain) return;
    if (!(await confirmDialog(`Delete cookies for "${domain}"?`))) return;
    try {
      await api('DELETE', `/api/cookies/${encodeURIComponent(domain)}`);
      await loadCookies();
      onCookiesChangedCallback?.();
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
      const statusText = res && res.domains
        ? `Saved cookies for: ${res.domains.join(', ')}`
        : 'Cookies saved successfully.';
      showMsg(msg, statusText, true);
      await loadCookies();
      onCookiesChangedCallback?.();
    } catch (err) {
      showMsg(msg, err.message, false);
      // Domains are stored one by one, so some may be saved already.
      await loadCookies();
      onCookiesChangedCallback?.();
    }
  });
}
