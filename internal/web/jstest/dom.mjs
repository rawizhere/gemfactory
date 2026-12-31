// Minimal DOM for panel tests: only what static/js uses, built from the real index.html.
import { readFileSync } from 'node:fs';

const VOID = new Set(['meta', 'link', 'input', 'br', 'img', 'hr']);

class Node {
  childNodes = [];
  parentNode = null;
  listeners = {};

  addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn); }

  // fire runs the listeners here and up the tree, returning once async handlers settle.
  fire(type, props = {}) {
    const event = {
      type, target: this, defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
      ...props,
    };
    const waits = [];
    const bubbles = !['focus', 'blur', 'close', 'pointerenter', 'pointerleave', 'mouseenter'].includes(type);
    for (let n = this; n; n = bubbles ? n.parentNode || (n !== window && window) : null) {
      for (const fn of [...(n.listeners[type] || [])]) waits.push(fn.call(n, event));
    }
    const done = Promise.all(waits).then(() => event);
    done.event = event;
    return done;
  }

  get children() { return this.childNodes.filter((c) => c instanceof Element); }
  get firstChild() { return this.childNodes[0] || null; }
  get nextElementSibling() { return this.sibling(1); }
  get previousElementSibling() { return this.sibling(-1); }
  sibling(d) {
    const all = this.parentNode?.children || [];
    return all[all.indexOf(this) + d] || null;
  }
  hasChildNodes() { return this.childNodes.length > 0; }
  contains(node) {
    for (let n = node; n; n = n.parentNode) if (n === this) return true;
    return false;
  }
  appendChild(c) { c.remove(); c.parentNode = this; this.childNodes.push(c); return c; }
  prepend(c) { c.remove(); c.parentNode = this; this.childNodes.unshift(c); }
  removeChild(c) { c.remove(); return c; }
  remove() {
    const p = this.parentNode;
    if (!p) return;
    // Browsers fire blur when the focused element leaves the document.
    const focused = this.contains(document.activeElement) ? document.activeElement : null;
    if (focused) focused.blur();
    p.childNodes = p.childNodes.filter((c) => c !== this);
    this.parentNode = null;
  }
  replaceWith(node) {
    const p = this.parentNode;
    const i = p.childNodes.indexOf(this);
    node.remove();
    p.childNodes[i] = node;
    node.parentNode = p;
    this.parentNode = null;
  }
  get textContent() { return this.childNodes.map((c) => c.textContent).join(''); }
  set textContent(v) {
    [...this.childNodes].forEach((c) => c.remove());
    if (v !== '') this.appendChild(new Text(String(v)));
  }
}

class Text extends Node {
  constructor(data) { super(); this.data = data; }
  get textContent() { return this.data; }
}

function matchesCompound(node, compound) {
  const parts = compound.match(/:not\(\[[^\]]+\]\)|\[[^\]]+\]|[#.:]?[\w-]+/g) || [];
  return parts.every((p) => {
    if (p.startsWith(':not(')) return !matchesCompound(node, p.slice(5, -1));
    if (p[0] === '#') return node.id === p.slice(1);
    if (p[0] === '.') return node.classList.contains(p.slice(1));
    if (p === ':checked') return node.checked;
    if (p[0] === ':') return false;
    if (p[0] === '[') {
      const [name, value] = p.slice(1, -1).split('=');
      if (value === undefined) return node.hasAttribute(name);
      return node.getAttribute(name) === value.replace(/^["']|["']$/g, '');
    }
    return node.tagName === p.toUpperCase();
  });
}

class Element extends Node {
  attrs = new Map();

  constructor(tag) { super(); this.tagName = tag.toUpperCase(); }

  setAttribute(k, v) { this.attrs.set(k, String(v)); }
  getAttribute(k) { return this.attrs.has(k) ? this.attrs.get(k) : null; }
  hasAttribute(k) { return this.attrs.has(k); }
  removeAttribute(k) { this.attrs.delete(k); }

  get className() { return this.getAttribute('class') || ''; }
  set className(v) { this.setAttribute('class', v); }
  get classList() {
    const set = new Set(this.className.split(/\s+/).filter(Boolean));
    const save = () => { this.className = [...set].join(' '); };
    return {
      contains: (c) => set.has(c),
      add: (c) => { set.add(c); save(); },
      remove: (c) => { set.delete(c); save(); },
      toggle: (c, on = !set.has(c)) => { if (on) set.add(c); else set.delete(c); save(); return on; },
    };
  }
  get dataset() {
    return new Proxy({}, { get: (_, k) => this.getAttribute(`data-${k}`) ?? undefined });
  }

  get value() {
    if (this.tagName === 'SELECT') {
      const options = this.querySelectorAll('option').map((o) => o.getAttribute('value') ?? o.textContent);
      return options.includes(this.current) ? this.current : options[0] ?? '';
    }
    return this.current ?? this.getAttribute('value') ?? '';
  }
  set value(v) { this.current = String(v); }
  get checked() { return this.isChecked ?? this.hasAttribute('checked'); }
  set checked(v) { this.isChecked = !!v; }

  matches(selector) {
    return selector.split(',').some((one) => {
      const chain = one.trim().split(/\s+(?![^[]*\])/);
      if (!matchesCompound(this, chain.pop())) return false;
      let n = this.parentNode;
      while (chain.length) {
        const want = chain.pop();
        while (n instanceof Element && !matchesCompound(n, want)) n = n.parentNode;
        if (!(n instanceof Element)) return false;
        n = n.parentNode;
      }
      return true;
    });
  }
  closest(selector) {
    for (let n = this; n instanceof Element; n = n.parentNode) if (n.matches(selector)) return n;
    return null;
  }
  querySelectorAll(selector) {
    const out = [];
    for (const c of this.children) {
      if (c.matches(selector)) out.push(c);
      out.push(...c.querySelectorAll(selector));
    }
    return out;
  }
  querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }

  focus() {
    if (document.activeElement === this) return;
    document.activeElement.blur();
    document.activeElement = this;
    this.fire('focus');
    this.fire('focusin', { relatedTarget: null });
  }
  blur() {
    if (document.activeElement !== this) return;
    document.activeElement = document.body;
    this.fire('blur');
    this.fire('focusout', { relatedTarget: null });
  }
  click() {
    if (this.disabled) return Promise.resolve();
    if (this.tagName === 'INPUT' && this.type === 'checkbox') this.checked = !this.checked;
    const done = this.fire('click');
    const form = this.closest('form[method=dialog]');
    if (form && this.type === 'submit') form.closest('dialog').close(this.value);
    return done;
  }
  select() {}
  scrollIntoView() {}
  getBoundingClientRect() { return { top: 0, left: 0, right: 0, bottom: 0 }; }
  get validity() { return { valid: true }; }
  checkValidity() { return true; }
  showModal() { this.open = true; }
  close(value) { this.returnValue = value ?? this.returnValue ?? ''; this.open = false; this.fire('close'); }
  showPopover() { this.popoverOpen = true; }
  hidePopover() { this.popoverOpen = false; }
  reset() {
    this.querySelectorAll('input, textarea, select').forEach((f) => { f.current = undefined; f.isChecked = undefined; });
  }
}

for (const name of ['id', 'type', 'title', 'name', 'placeholder']) {
  Object.defineProperty(Element.prototype, name, {
    get() { return this.getAttribute(name) || ''; },
    set(v) { this.setAttribute(name, v); },
  });
}
for (const name of ['hidden', 'disabled', 'open']) {
  Object.defineProperty(Element.prototype, name, {
    get() { return this.hasAttribute(name); },
    set(v) { if (v) this.setAttribute(name, ''); else this.removeAttribute(name); },
  });
}
// Named form controls, as in form.content.
for (const name of ['names', 'gender', 'content']) {
  Object.defineProperty(Element.prototype, name, { get() { return this.querySelector(`[name=${name}]`); } });
}

function parse(html, root) {
  const stack = [root];
  const tokens = html.replace(/<!--[\s\S]*?-->|<!DOCTYPE[^>]*>/gi, '').match(/<[^>]+>|[^<]+/g);
  for (const t of tokens) {
    if (t.startsWith('</')) {
      stack.pop();
    } else if (t[0] === '<') {
      const node = new Element(t.match(/^<([\w-]+)/)[1]);
      for (const m of t.replace(/^<[\w-]+/, '').matchAll(/([\w-]+)(?:="([^"]*)")?/g)) node.setAttribute(m[1], m[2] ?? '');
      stack.at(-1).appendChild(node);
      if (!VOID.has(node.tagName.toLowerCase()) && !t.endsWith('/>')) stack.push(node);
    } else if (t.trim()) {
      stack.at(-1).appendChild(new Text(t));
    }
  }
}

export const calls = [];
export const downloads = [];
let routes = {};

// serve sets the fake API: keys are "METHOD /path", values a body or a function returning {status, body}.
export function serve(next) { routes = { ...routes, ...next }; }

async function fakeFetch(url, { method, body }) {
  calls.push({ method, url, body: body && JSON.parse(body) });
  let res = routes[`${method} ${url}`];
  if (typeof res === 'function') res = res(body && JSON.parse(body));
  else res = { status: res === undefined ? 404 : 200, body: res };
  const text = typeof res.body === 'string' ? res.body : JSON.stringify(res.body ?? '');
  return { ok: res.status < 400, status: res.status, statusText: 'error', text: async () => text };
}

export const settle = () => new Promise((r) => setImmediate(() => setImmediate(r)));

export function install() {
  const doc = new Element('#document');
  parse(readFileSync(new URL('../static/index.html', import.meta.url), 'utf8'), doc);
  doc.body = doc.querySelector('body');
  doc.activeElement = doc.body;
  doc.createElement = (tag) => new Element(tag);
  doc.createTextNode = (data) => new Text(data);

  const win = new Node();
  win.matchMedia = () => ({ matches: true });
  Object.assign(globalThis, {
    Node,
    window: win,
    document: doc,
    HTMLElement: class { popover() {} },
    HTMLButtonElement: class { commandForElement() {} },
    HTMLDialogElement: class { closedBy() {} },
    requestAnimationFrame: (fn) => fn(),
    fetch: fakeFetch,
  });
  URL.createObjectURL = (blob) => { downloads.push({ blob, revoked: false }); return `blob:${downloads.length - 1}`; };
  URL.revokeObjectURL = (url) => { downloads[Number(url.slice(5))].revoked = true; };
  return doc;
}

export const $ = (selector) => document.querySelector(selector);
export const $$ = (selector) => document.querySelectorAll(selector);

export const button = (root, label) => root.querySelectorAll('button').find((b) => b.textContent === label);

// answerDialog presses a button of the open confirm dialog and returns its question.
export async function answerDialog(label) {
  const dialog = $('.confirm-dialog');
  if (!dialog) throw new Error('no confirm dialog is open');
  const question = dialog.querySelector('h2').textContent;
  button(dialog, label).click();
  await settle();
  return question;
}
