export const $ = (sel) => document.querySelector(sel);
export const $$ = (sel) => document.querySelectorAll(sel);

export function el(tag, attrs, children) {
  const node = document.createElement(tag);
  if (attrs) {
    for (const [k, v] of Object.entries(attrs)) {
      if (v !== null && v !== undefined && v !== false) {
        node.setAttribute(k, v === true ? '' : String(v));
      }
    }
  }
  if (children !== undefined && children !== null) {
    if (Array.isArray(children)) {
      children.forEach((c) => {
        if (c) node.appendChild(typeof c === 'string' ? document.createTextNode(c) : c);
      });
    } else if (typeof children === 'string' || typeof children === 'number') {
      node.textContent = String(children);
    } else if (children instanceof Node) {
      node.appendChild(children);
    }
  }
  return node;
}

// safeLink allows only http and https URLs to prevent javascript: or data: XSS.
export function safeLink(url) {
  if (!url || typeof url !== 'string') return null;
  try {
    const parsed = new URL(url.trim());
    if (parsed.protocol === 'http:' || parsed.protocol === 'https:') {
      return parsed.href;
    }
  } catch (_) {
    return null;
  }
  return null;
}

// whileBusy disables btn and shows label until work is done.
export async function whileBusy(btn, label, work) {
  const idle = btn.textContent;
  btn.disabled = true;
  btn.textContent = label;
  try {
    await work();
  } finally {
    btn.disabled = false;
    btn.textContent = idle;
  }
}

export function debounce(fn, ms = 150) {
  let timer;
  return (...args) => {
    clearTimeout(timer);
    timer = setTimeout(() => fn(...args), ms);
  };
}

export function downloadBlob(filename, blob) {
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  document.body.removeChild(a);
  // Revoking synchronously can abort the download in some browsers.
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

// bindSelection wires row checkboxes: select-all, Shift-click ranges and onUpdate after every change.
export function bindSelection(container, checkAll, onUpdate) {
  let lastIndex = -1;
  container.addEventListener('click', (e) => {
    const chk = e.target.closest('input[type="checkbox"][data-index]');
    if (!chk || !container.contains(chk)) return;
    const idx = Number(chk.dataset.index);
    if (e.shiftKey && lastIndex !== -1) {
      const boxes = Array.from(container.querySelectorAll('input[type="checkbox"][data-index]'));
      const start = Math.min(lastIndex, idx);
      const end = Math.max(lastIndex, idx);
      boxes.slice(start, end + 1).forEach((c) => {
        c.checked = chk.checked;
      });
    }
    lastIndex = idx;
    onUpdate();
  });
  container.addEventListener('change', (e) => {
    if (e.target.type === 'checkbox') onUpdate();
  });
  checkAll.addEventListener('change', () => {
    container.querySelectorAll('input[type="checkbox"]').forEach((c) => {
      c.checked = checkAll.checked;
    });
    onUpdate();
  });
  return {
    checked: () => Array.from(container.querySelectorAll('input[type="checkbox"]:checked')),
    reset() {
      checkAll.checked = false;
      lastIndex = -1;
    },
  };
}

// bindRovingTabs moves focus between the tabs of tablist with the arrow, Home and End keys and calls onSelect with the new tab.
export function bindRovingTabs(tablist, onSelect) {
  tablist?.addEventListener('keydown', (e) => {
    const tabs = [...tablist.querySelectorAll('[role=tab]')];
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
    onSelect(tabs[next]);
  });
}

export function renderReleaseLinks(r) {
  const td = el('td', { class: 'nowrap' });
  [['MV', safeLink(r.mv)], ['Spotify', safeLink(r.spotify)]].forEach(([label, href]) => {
    if (!href) return;
    if (td.hasChildNodes()) td.appendChild(document.createTextNode(' · '));
    td.appendChild(el('a', { href, target: '_blank', rel: 'noopener noreferrer' }, label));
  });
  if (!td.hasChildNodes()) td.appendChild(el('span', { class: 'muted' }, '—'));
  return td;
}

let tableCaptionSeq = 0;

// dataTable builds a captioned, scrollable table; a column is a title or a [title, class] pair.
export function dataTable(caption, columns, rows, cls) {
  const id = `tbl-cap-${++tableCaptionSeq}`;
  const head = columns.map((column) => {
    const [title, thClass] = [].concat(column);
    return el('th', { scope: title ? 'col' : null, class: thClass }, title);
  });
  const table = el('table', { class: cls }, [
    el('caption', { id, class: 'visually-hidden' }, caption),
    el('thead', null, [el('tr', null, head)]),
    el('tbody', null, rows),
  ]);
  return el('div', { class: 'tablewrap', tabindex: '0', role: 'region', 'aria-labelledby': id }, table);
}

export function rowButton(label, attrs) {
  return el('button', { class: 'btn btn-row', type: 'button', ...attrs }, label);
}

// latestGet aborts the previous request for url, so a slow response never overwrites a newer one.
export function latestGet(url) {
  let controller;
  return () => {
    controller?.abort();
    controller = new AbortController();
    return api('GET', url, undefined, { signal: controller.signal });
  };
}

export async function api(method, url, body, opts = {}) {
  const hasBody = body !== undefined;
  const res = await fetch(url, {
    method,
    headers: hasBody ? { 'Content-Type': 'application/json' } : undefined,
    body: hasBody ? JSON.stringify(body) : undefined,
    cache: 'no-store',
    signal: opts.signal,
  });
  if (!res.ok) {
    const text = await res.text();
    throw new Error(text || res.statusText);
  }
  if (res.status === 204) return null;
  const text = await res.text();
  return text ? JSON.parse(text) : null;
}

export function showMsg(target, text, isOk = false, timeout = 4000) {
  if (!target) return;
  target.textContent = text;
  target.className = 'msg' + (isOk ? ' ok' : '');
  if (timeout > 0 && text) {
    setTimeout(() => {
      if (target.textContent === text) {
        target.textContent = '';
        target.className = 'msg';
      }
    }, timeout);
  }
}

let toastHost = null;
let priorFocus = null;

const hasPopover = 'popover' in HTMLElement.prototype;
const prefersReducedMotion = () => window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;

// Mount the live region on load so assistive technologies register it before the first toast.
export function initToasts() {
  if (toastHost) return toastHost;
  toastHost = el('div', {
    class: 'toast-host',
    role: 'region',
    'aria-label': 'Notifications',
    'aria-live': 'polite',
    popover: hasPopover ? 'manual' : null,
  });
  toastHost.addEventListener('focusin', (e) => {
    if (e.relatedTarget && !toastHost.contains(e.relatedTarget)) {
      priorFocus = e.relatedTarget;
    }
  });
  document.body.appendChild(toastHost);
  return toastHost;
}

export function toast(message, kind = 'info', timeout = 3500) {
  const host = initToasts();
  if (hasPopover && !host.matches(':popover-open')) {
    host.showPopover();
  }
  const close = el('button', { type: 'button', class: 'toast-close', 'aria-label': 'Dismiss notification' }, '×');
  const t = el('div', { class: `toast toast-${kind}` }, [el('span', null, message), close]);

  const removeToast = (manual) => {
    const hadFocus = t.contains(document.activeElement);
    const nextClose = t.nextElementSibling?.querySelector('.toast-close')
      || t.previousElementSibling?.querySelector('.toast-close');
    const finish = () => {
      t.remove();
      if (hasPopover && host.children.length === 0 && host.matches(':popover-open')) {
        host.hidePopover();
      }
      if (manual && hadFocus) {
        if (nextClose) nextClose.focus();
        else if (priorFocus && document.contains(priorFocus)) priorFocus.focus();
      }
    };
    if (prefersReducedMotion()) {
      finish();
      return;
    }
    t.classList.remove('show');
    setTimeout(finish, 300);
  };

  let timer = setTimeout(() => removeToast(false), timeout);
  const pause = () => clearTimeout(timer);
  const resume = () => {
    if (!t.matches(':hover, :focus-within')) timer = setTimeout(() => removeToast(false), timeout);
  };
  t.addEventListener('pointerenter', pause);
  t.addEventListener('focusin', pause);
  t.addEventListener('pointerleave', resume);
  t.addEventListener('focusout', (e) => { if (!t.contains(e.relatedTarget)) resume(); });
  close.addEventListener('click', () => { pause(); removeToast(true); });
  host.appendChild(t);
  if (prefersReducedMotion()) {
    t.classList.add('show');
  } else {
    requestAnimationFrame(() => t.classList.add('show'));
  }
}

let confirmSeq = 0;

export function confirmDialog(message) {
  return new Promise((resolve) => {
    const titleId = `confirm-title-${++confirmSeq}`;
    const dlg = el('dialog', { class: 'confirm-dialog', 'aria-labelledby': titleId });
    const heading = el('h2', { class: 'confirm-text', id: titleId }, message);
    const cancel = el('button', { class: 'btn btn-ghost btn-sm', type: 'submit', value: 'cancel', autofocus: true }, 'Cancel');
    const ok = el('button', { class: 'btn btn-danger btn-sm', type: 'submit', value: 'ok' }, 'Confirm');
    dlg.addEventListener('close', () => { dlg.remove(); resolve(dlg.returnValue === 'ok'); });
    const form = el('form', { method: 'dialog', class: 'confirm-box' }, [
      heading,
      el('div', { class: 'confirm-actions' }, [cancel, ok]),
    ]);
    dlg.appendChild(form);
    document.body.appendChild(dlg);
    dlg.showModal();
  });
}

export function exportToCSV(filename, rows, headers) {
  if (!rows || !rows.length) return;
  const headerKeys = Object.keys(headers);
  const headerLabels = Object.values(headers);

  const csvContent = [
    headerLabels.map((h) => `"${String(h).replace(/"/g, '""')}"`).join(','),
    ...rows.map((row) =>
      headerKeys
        .map((k) => `"${String(row[k] ?? '').replace(/"/g, '""')}"`)
        .join(',')
    ),
  ].join('\n');

  // BOM so Excel reads UTF-8 (Korean names) correctly.
  downloadBlob(filename, new Blob(['\uFEFF' + csvContent], { type: 'text/csv;charset=utf-8;' }));
}
