// Tiny DOM helpers. Text always goes in as text nodes: nothing an agent wrote is ever
// parsed as HTML.

export function h(tag, attrs, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v == null || v === false) continue;
    if (k.startsWith('on') && typeof v === 'function') el.addEventListener(k.slice(2), v);
    else if (k === 'class') el.className = v;
    else if (k === 'value') el.value = v;
    else if (k === 'style') el.style.cssText = v; // CSSOM: allowed by the CSP, unlike a style attribute
    else if (v === true) el.setAttribute(k, '');
    else el.setAttribute(k, String(v));
  }
  append(el, kids);
  return el;
}

function append(el, kids) {
  for (const c of kids) {
    if (c == null || c === false) continue;
    if (Array.isArray(c)) append(el, c);
    else el.append(c instanceof Node ? c : String(c));
  }
}

export function clear(el, ...kids) {
  el.replaceChildren();
  append(el, kids);
  return el;
}

export function money(usd) {
  const v = Number(usd || 0);
  return '$' + (v > 0 && v < 0.01 ? v.toFixed(3) : v.toFixed(2));
}

export function duration(seconds) {
  let s = Math.max(0, Math.round(Number(seconds || 0)));
  const hh = Math.floor(s / 3600); s -= hh * 3600;
  const mm = Math.floor(s / 60); s -= mm * 60;
  if (hh) return `${hh}h ${mm}m`;
  if (mm) return `${mm}m ${s}s`;
  return `${s}s`;
}

export function clock(ts) {
  const d = new Date(ts);
  return isNaN(d) || d.getFullYear() < 2000 ? '' : d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' });
}

export function when(ts, lang) {
  const d = new Date(ts);
  if (isNaN(d) || d.getFullYear() < 2000) return '';
  return d.toLocaleString(lang === 'es' ? 'es' : 'en', { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' });
}

export function short(s, n) {
  s = String(s || '').replace(/\s+/g, ' ').trim();
  return s.length > n ? s.slice(0, n) + '…' : s;
}
