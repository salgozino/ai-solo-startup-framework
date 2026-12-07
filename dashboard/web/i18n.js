// English and Spanish. The language comes from the browser (es* -> Spanish) until the
// user picks one, which is kept in localStorage. Only the dashboard's own text is
// translated: what the agents wrote is shown as written.

const KEY = 'asf.lang';
const dicts = {};
let lang = 'en';

export async function initI18n() {
  const [en, es] = await Promise.all(['en', 'es'].map((l) => fetch(`i18n/${l}.json`).then((r) => r.json())));
  dicts.en = en;
  dicts.es = es;
  const saved = localStorage.getItem(KEY);
  lang = saved === 'en' || saved === 'es' ? saved : (navigator.language || 'en').toLowerCase().startsWith('es') ? 'es' : 'en';
  document.documentElement.lang = lang;
}

export function getLang() { return lang; }

export function setLang(l) {
  if (l !== 'en' && l !== 'es') return;
  lang = l;
  localStorage.setItem(KEY, l);
  document.documentElement.lang = l;
}

export function t(key, vars) {
  let s = (dicts[lang] && dicts[lang][key]) ?? (dicts.en && dicts.en[key]) ?? key;
  if (vars) s = s.replace(/\{(\w+)\}/g, (m, k) => (vars[k] ?? ''));
  return s;
}

// has reports whether a key exists (used to pick a more specific variant).
export function has(key) { return !!(dicts.en && key in dicts.en); }
