var root = document.documentElement;

// ---- Sprache

var TEXTS = /*TEXTS*/, LANGS = {};
TEXTS.codes.forEach(function (code, i) {
  LANGS[code] = Object.fromEntries(TEXTS.keys.map(function (key, k) { return [key, TEXTS.words[i][k]]; }));
});
var API = /*API*/; // Routen, die diese Seite nutzen darf
var LOG_STATE = /*LOG-STATE*/;
var langChoice = 'system', lang = 'en', WORDS = LANGS.en, LOCALE = 'en-GB', FONT = '', fontsReady = 0;
function stored(key) {
  if (demo) return null;
  try { return localStorage.getItem(key); } catch (e) { return null; }
}
function store(key, v) {
  if (demo) return;
  try { localStorage.setItem(key, v); } catch (e) { /* gilt dann nur bis zum Neuladen */ }
}
// Die erste bekannte Sprache des Browsers in jeder Region (zh-TW ist zh), sonst Englisch.
function chooseLang() {
  var tags = [].concat(navigator.languages || [], navigator.language || []);
  var bases = tags.map(function (t) { return t.toLowerCase().split('-')[0]; });
  function known(code) { return LANGS.hasOwnProperty(code); }
  lang = langChoice !== 'system' ? langChoice : bases.filter(known)[0] || 'en';
  WORDS = LANGS[lang];
  // Zahlen und Zeiten folgen der Region des Browsers, falls sie zur Sprache passt.
  LOCALE = { zh: 'zh-CN', ja: 'ja-JP' }[lang] || tags[bases.indexOf(lang)] || (lang === 'en' ? 'en-GB' : lang);
  FONT = 'LilDots, ' + ({ zh: 'LilDotsZH, ', ja: 'LilDotsJA, ' }[lang] || '') + 'system-ui, sans-serif';
  root.lang = lang === 'zh' ? 'zh-Hans' : lang;
}
// Text zu einem Schlüssel. v füllt die Platzhalter, bei v.n = 1 gilt die Einzahl.
function t(key, v) {
  var forms = (WORDS.hasOwnProperty(key) ? WORDS[key] : key).split('|');
  return forms[v && v.n === 1 ? 0 : forms.length - 1].replace(/\{(\w+)\}/g, function (all, k) { return v && k in v ? v[k] : all; });
}
// Text zu einem Code des Servers wie "expired" oder "http:500".
function say(code) {
  var at = code.indexOf(':'), x = at < 0 ? '' : code.slice(at + 1);
  return code && t('code.' + (at < 0 ? code : code.slice(0, at)), { x: x, n: +x });
}
function applyLang() {
  chooseLang();
  syncLabels();
  document.querySelectorAll('[data-t]').forEach(function (n) { n.textContent = t(n.dataset.t); });
  document.querySelectorAll('[data-t-label]').forEach(function (n) { n.setAttribute('aria-label', t(n.dataset.tLabel)); });
  document.querySelectorAll('[data-t-tip]').forEach(function (n) { n.dataset.tip = t(n.dataset.tTip); });
  document.querySelectorAll('.scale span').forEach(function (n, i) { n.textContent = pct(i * 100); });
  document.querySelectorAll('.langs button').forEach(function (b) {
    b.setAttribute('aria-pressed', String(b.dataset.lang === langChoice));
  });
  usageKey = null; // die Karten enthalten feste Texte
  if (line) { endHover(); $('tip').hidden = true; connection(); }
  draw();
  drawSettingsNote();
  drawDevices();
  drawLog();
  // Die Zeichenflächen messen und zeichnen Texte, sobald die Schrift bereitsteht.
  return document.fonts.load('20px ' + FONT).then(function () { fontsReady++; queueDraw(); });
}

// ---- Farben

// Farbschema vor dem ersten Zeichnen setzen, damit nichts aufblitzt.
var prefersDark = matchMedia('(prefers-color-scheme: dark)');
// Das gespeicherte "theme" bleibt das Farbschema. Das Design ist unabhängig davon.
var DESIGNS = {
  classic: { name: 'Classic', mark: circleMark },
  gravity: { name: 'Gravity', mark: plusMark },
  synchro: { name: 'Synchro', mark: circleMark }
};
var choice = 'system', design = 'classic';
var C = {}, RAMP = [];
function applyTheme() {
  root.dataset.theme = choice === 'system' ? (prefersDark.matches ? 'dark' : 'light') : choice;
  root.dataset.design = design;
  document.querySelectorAll('button[data-choice],button[data-preset]').forEach(function (b) {
    b.setAttribute('aria-pressed', String(b.dataset.preset ? b.dataset.preset === design : b.dataset.choice === choice));
  });
  var scale = document.querySelector('.scale');
  if (scale) {
    scale.dataset.tLabel = design === 'classic' ? 'scale' : 'scale.range';
    scale.setAttribute('aria-label', t(scale.dataset.tLabel));
  }
  document.querySelectorAll('.presets i').forEach(function (i) { i.dataset.theme = root.dataset.theme; });
  var icon = $('favicon');
  icon.dataset.light = icon.dataset.light || icon.href;
  icon.href = icon.dataset[root.dataset.theme];
  readColors(root);
  if (line && design === 'synchro') { syncLabels(); syncLogo(); }
  draw();
}
function readColors(node) {
  var css = getComputedStyle(node);
  C = { look: design + node.dataset.theme };
  RAMP = [];
  ['bg', 'line', 'tick', 'panel', 'accent', 'on-accent', 'nav', 'text', 'muted', 'free', 's0', 's1', 's2', 's3', 'g0', 'g1', 'g2', 'g3', 'g4', 'g5',
    't0', 't1', 't2', 't3', 't4', 't5', 't6'].forEach(function (n) {
    C[n] = css.getPropertyValue('--' + n).trim();
  });
  if (design === 'synchro') {
    for (var load = 0; load <= 100; load++) RAMP.push(load > 90 ? C.g5 : load >= 65 ? C.g1 : C.g0);
    return;
  }
  var stops = [0, 15, 35, 55, 75, 95, 100];
  var rgb = [C.g0, C.g1, C.g2, C.g3, C.g4, C.g5, C.g5].map(function (hex) {
    return [1, 3, 5].map(function (i) { return parseInt(hex.slice(i, i + 2), 16); });
  });
  for (var v = 0, k = 0; v <= 100; v++) {
    while (v > stops[k + 1]) k++;
    var t = (v - stops[k]) / (stops[k + 1] - stops[k]);
    RAMP[v] = 'rgb(' + rgb[k].map(function (c, i) { return Math.round(c + t * (rgb[k + 1][i] - c)); }).join(',') + ')';
  }
}
// Auslastungsfarbe für einen Anteil von 0 bis 1.
function heat(share) { return RAMP[Math.round(clamp(share) * 100)]; }
function clamp(v) { return v < 0 ? 0 : v > 1 ? 1 : v; }

// ---- Hilfen

var SVG = 'http://www.w3.org/2000/svg';
var data = null;
function $(id) { return document.getElementById(id); }
function has(v) { return typeof v === 'number'; }
function setText(node, s) { if (node.textContent !== s) node.textContent = s; }
function el(tag, cls, text) {
  var n = document.createElement(tag);
  if (cls) n.className = cls;
  if (text !== undefined) n.textContent = text;
  return n;
}
// Ein Punktzeichen wie Icons, Screenreader lesen es nicht vor.
function icon(sign, cls) {
  var i = el('i', cls === undefined ? 'ic' : cls, sign);
  i.setAttribute('aria-hidden', 'true');
  return i;
}
function button(text, fn, cls) {
  var b = el('button', cls, text);
  b.type = 'button';
  b.onclick = fn;
  return b;
}
// Ruft eine eigene Route auf. Mit method ändert sie etwas und bekommt body als JSON.
function call(path, method, body) {
  var o = { credentials: 'same-origin', cache: 'no-store' };
  if (method) Object.assign(o, { method: method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body || {}) });
  return fetch(path, o);
}
// Trennt einen WebSocket, ohne dass seine Ereignisse noch etwas auslösen.
function hangUp(ws) {
  if (!ws) return;
  ws.onclose = ws.onmessage = ws.onopen = null;
  ws.close();
}
// Ein Dialog schließt auch mit seinem × und einem Klick daneben.
function closable(dialog) {
  dialog.querySelector('.chat-x,.term-x').onclick = function () { dialog.close(); };
  dialog.addEventListener('click', function (e) {
    if (e.target !== dialog) return;
    var r = dialog.getBoundingClientRect();
    if (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom) dialog.close();
  });
}
// Merkt sich je Tab die Kennung der zuletzt gezeigten Sitzung, sie nützt ohne Anmeldung nichts.
function lastShown(key) {
  var last = { id: '', keep: function (id) {
    last.id = id || '';
    try {
      if (id) sessionStorage.setItem(key, id);
      else sessionStorage.removeItem(key);
    } catch (_) {}
  } };
  try { last.id = sessionStorage.getItem(key) || ''; } catch (_) {}
  return last;
}
function dec(v, digits) {
  return v.toLocaleString(LOCALE, { maximumFractionDigits: digits, useGrouping: false });
}
function fixed(v, digits) {
  return !has(v) ? '—' : v.toLocaleString(LOCALE, { minimumFractionDigits: digits, maximumFractionDigits: digits, useGrouping: false });
}
function dec2(v) { return fixed(v, 2); }
function small(v) { return dec(v, v < 10 ? 1 : 0); }
// Geschützte Leerzeichen halten Zahl und Einheit beim Umbruch zusammen.
function joined(s) { return s.replace(/ /g, '\u00a0'); }
// Knapp für große Zahlen und Achsen, sonst in der Schreibweise der Sprache.
function percent(v) { return has(v) ? Math.round(v) + '%' : '—'; }
function pct(v, digits) {
  return has(v) ? (v / 100).toLocaleString(LOCALE, { style: 'percent', maximumFractionDigits: digits || 0 }) : '—';
}

function unit(i) { return WORDS.units.split(' ')[i]; }
function bytes(v) {
  var i = 0;
  while (v >= 1024 && i < 5) { v /= 1024; i++; }
  return [dec(v, (i > 3 ? 1 : 0) + (v < 100 ? 1 : 0)), unit(i)];
}
function usage(used, total) {
  var u = bytes(used), t = bytes(total);
  return joined(u[0] + (u[1] === t[1] ? '' : ' ' + u[1]) + ' /') + ' ' + joined(t.join(' '));
}
// Skala als Zweierpotenz ab 4 KiB/s, damit alle Achsenwerte ganzzahlig sind.
function rateScale(peak) {
  var max = 4096;
  while (max < peak) max *= 2;
  var i = max >= 4 * Math.pow(1024, 3) ? 3 : max >= 4 * 1024 * 1024 ? 2 : 1;
  return { max: max, unit: unit(i) + '/s', tick: function (share) { return dec(share * max / Math.pow(1024, i), 0); } };
}
// Zwei aktuelle Raten in gemeinsamer Einheit, unabhängig von der Skala.
function ratePair(a, b) {
  var top = Math.max(a, b), i = top >= Math.pow(1024, 3) ? 3 : top >= 1024 * 1024 ? 2 : 1, div = Math.pow(1024, i);
  return [small(a / div), small(b / div), unit(i) + '/s'];
}
function rate(v) { var p = ratePair(v, 0); return p[0] + ' ' + p[2]; }
function peak(cols) {
  return cols.reduce(function (m, v) { return v !== null && v > m ? v : m; }, 0);
}
function clock(ms, seconds) {
  var o = { hour: '2-digit', minute: '2-digit' };
  if (seconds) o.second = '2-digit';
  if (lang === 'zh' || lang === 'ja') o.hourCycle = 'h23'; // Zeichen für Vormittag und Nachmittag fehlen der Schrift
  return new Date(ms).toLocaleTimeString(LOCALE, o);
}
function dateTime(at) { return new Date(at).toLocaleString(LOCALE); }
function dayMonth(ms) { return new Date(ms).toLocaleDateString(LOCALE, { day: '2-digit', month: '2-digit' }); }
function mode() {
  return matchMedia('(max-width:699px)').matches ? 'm' : matchMedia('(max-width:1099px)').matches ? 't' : 'd';
}
