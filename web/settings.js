// ---- Angemeldete Geräte

var devices = null, deviceNote = '', deviceCode = null, deviceTimer = 0;
function viewLink(id) {
  var a = el('a', '', t(id));
  a.href = '#' + id;
  return a;
}
function drawDevices() {
  var card = $('devices'), note = card.querySelector('.log-note'), list = $('device-list'), code = $('device-code');
  card.hidden = !demo && !API.devices;
  note.classList.toggle('error', deviceNote === 'chat.error' || deviceNote === 'log.error');
  note.replaceChildren(deviceNote && t(deviceNote));
  if (deviceNote === 'devices.locked') note.append.apply(note, [chat && viewLink('chat'), terminal && viewLink('terminal')].filter(Boolean));
  setText($('device-count'), devices ? devices.used + ' / ' + devices.max : '');
  $('device-add').hidden = !devices || !devices.canAdd;
  code.hidden = !deviceCode;
  if (deviceCode) {
    setText(code.firstChild, deviceCode.code);
    setText(code.lastChild, t('devices.code', { time: clock(deviceCode.expiresAt) }));
  }
  list.hidden = !devices;
  list.replaceChildren.apply(list, (devices ? devices.devices : []).map(function (d) {
    var row = el('div', 'log-row'), name = d.name || t('chat.unknown');
    var where = [d.chat && t('chat'), d.users.length && t('terminal') + ' (' + d.users.join(', ') + ')'].filter(Boolean).join(', ');
    row.append(el('i', 'log-dot'), el('span', 'log-ev', name));
    if (d.current) row.append(el('span', 'log-scope', t('devices.this')));
    row.append(el('span', 'log-detail', [where, t('devices.used', { time: dateTime(d.lastUsed) })].join(' · ')), button(t('term.logout'), function () {
      if (d.current || confirm(t('devices.confirm', { device: name }))) dismiss(d);
    }));
    return row;
  }));
}
async function loadDevices() {
  if (!API.devices) {
    if (demo && !devices) devices = demo.devices();
    drawDevices();
    return;
  }
  var before = devices && devices.devices.length;
  try {
    var state = await call(API.session);
    if (!state.ok) throw new Error();
    var res = (await state.json()).authenticated ? await call(API.devices) : null;
    if (res && !res.ok && res.status !== 401) throw new Error();
    devices = res && res.ok ? await res.json() : null;
    deviceNote = devices ? '' : 'devices.locked';
    // Das neue Gerät ist da, der Code verbraucht.
    if (!devices || before && devices.devices.length > before) deviceCode = null;
  } catch (_) {
    devices = null;
    deviceNote = 'log.error';
  }
  clearTimeout(deviceTimer);
  if (deviceCode && Date.now() >= deviceCode.expiresAt) deviceCode = null;
  drawDevices();
  if (deviceCode) deviceTimer = setTimeout(function () { if (view === 'settings') loadDevices(); }, 3000);
}
async function dismiss(d) {
  if (demo) {
    devices.devices = devices.devices.filter(function (o) { return o !== d; });
    devices.used = devices.devices.length;
    drawDevices();
    return;
  }
  try {
    var res = await call(API.devices + '/' + d.id, 'DELETE');
    if (!res.ok && res.status !== 404) throw new Error();
  } catch (_) {
    deviceNote = 'chat.error';
    drawDevices();
    return;
  }
  if (d.current) dispatchEvent(new Event('lilsession'));
  else loadDevices();
  loadLog();
}
async function addDevice() {
  try {
    if (demo) deviceCode = demo.code();
    else {
      var res = await call(API.devices + '/code', 'POST');
      if (!res.ok) throw new Error();
      deviceCode = await res.json();
      loadDevices();
      loadLog();
    }
    deviceNote = '';
  } catch (_) { deviceNote = 'chat.error'; }
  drawDevices();
}

// ---- Geteilte Einstellungen

var mono = false; // Schrift des Terminals
// Was alle Geräte teilen. key ist der Platz im Browser, er gilt ohne Zugriff auf die Datei des
// Servers und war vor v1.8.3 der einzige. read und write übersetzen zwischen beiden, take
// übernimmt einen Wert in die Seite und show zeigt ihn. now ist der geltende Wert, so
// geschrieben wie im Browser.
var PREFS = {
  lang: {
    key: 'lildashboard-lang', now: 'system', read: String, write: String, show: applyLang,
    valid: function (v) { return v === 'system' || LANGS.hasOwnProperty(v); },
    take: function (v) { langChoice = v; }
  },
  theme: {
    key: 'lildashboard-theme', now: 'system', read: String, write: String, show: applyTheme,
    valid: function (v) { return v === 'system' || v === 'light' || v === 'dark'; },
    take: function (v) { choice = v; }
  },
  design: {
    key: 'lildashboard-design', now: 'classic', read: String, write: String, show: applyTheme,
    valid: function (v) { return Object.hasOwn(DESIGNS, v); },
    take: function (v) { design = v; }
  },
  processes: {
    key: 'lildashboard-processes', now: 'cpu -1 1',
    read: function (s) { var v = s.split(' '); return { by: v[0], dir: v[1] === '1' ? 1 : -1, kernel: v[2] !== '0' }; },
    write: function (v) { return [v.by, v.dir, +v.kernel].join(' '); },
    valid: function (v) { return COLUMNS.hasOwnProperty(v.by) && (v.dir === 1 || v.dir === -1) && typeof v.kernel === 'boolean'; },
    take: function (v) { sorting = v; },
    show: function () { if (view === 'processes') drawTasks(data); }
  },
  terminal: {
    key: 'lildashboard-terminal-mono', now: '0',
    read: function (s) { return { mono: s === '1' }; },
    write: function (v) { return v.mono ? '1' : '0'; },
    valid: function (v) { return typeof v.mono === 'boolean'; },
    take: function (v) { mono = v.mono; },
    show: function () { if (terminal) terminal.draw(); }
  }
};
function localPref(id) {
  var raw = stored(PREFS[id].key), v = raw !== null && PREFS[id].read(raw);
  return v && PREFS[id].valid(v) ? v : null;
}
function takePref(id, v) {
  var pref = PREFS[id];
  pref.take(v);
  pref.now = pref.write(v);
  store(pref.key, pref.now);
}
// Eine Wahl auf dieser Seite, sie gilt danach auf allen Geräten.
function choosePref(id, v) {
  takePref(id, v);
  savePrefs({ [id]: v });
}
function drawSettingsNote() {
  $('settings-note').classList.toggle('error', settingsError);
  setText($('settings-note'), demo ? t('settings.demo') : settingsError ? t('settings.storage') : API.settings ? t('settings.shared') : '');
}
var settingsLoaded = false, settingsSeq = 0, settingsWriting = false, settingsQueued = null, settingsError = false;
async function loadSettings() {
  if (!API.settings || settingsWriting) return;
  var seq = settingsSeq;
  try {
    var res = await call(API.settings);
    if (!res.ok) return;
    var srv = await res.json(), missing = {};
    if (seq !== settingsSeq || settingsWriting) return;
    settingsError = !!srv.storageError;
    Object.keys(PREFS).forEach(function (id) {
      var v = srv[id], pref = PREFS[id], own = localPref(id);
      if (v && pref.valid(v)) {
        var changed = pref.write(v) !== pref.now;
        takePref(id, v);
        if (changed) pref.show();
      } else if (!settingsLoaded && own) missing[id] = own;
    });
    settingsLoaded = true;
    drawSettingsNote();
    if (!settingsError && Object.keys(missing).length) savePrefs(missing);
  } catch (_) {}
}
function savePrefs(patch) {
  if (!API.settings) return;
  settingsSeq++;
  settingsQueued = Object.assign(settingsQueued || {}, patch);
  if (!settingsWriting) drainPrefs();
}
async function drainPrefs() {
  settingsWriting = true;
  while (settingsQueued) {
    var patch = settingsQueued;
    settingsQueued = null;
    try {
      var res = await call(API.settings, 'PUT', patch);
      settingsError = res.ok ? !!(await res.json()).storageError : res.status >= 500;
      drawSettingsNote();
      if (res.ok && view === 'settings') loadLog();
    } catch (_) {}
  }
  settingsWriting = false;
}

// ---- Protokoll

// entries ist null, solange das Protokoll gesperrt ist. link führt dann zur nötigen Anmeldung.
var activity = { entries: null, note: '', link: '' }, logFilter = 'all', logBusy = false;
function setLog(entries, note, link) {
  activity = { entries: entries, note: note, link: link };
  drawLog();
}
function buildLog() {
  ['all', 'chat', 'terminal', 'settings'].forEach(function (scope) {
    $('log-filters').appendChild(button('', function () {
      logFilter = scope;
      drawLog();
    })).dataset.scope = scope;
  });
  $('log-refresh').onclick = loadLog;
  drawLog();
}
function drawLog() {
  var note = $('activity-log').querySelector('.log-note'), list = $('log-list'), filters = $('log-filters'), entries = activity.entries;
  filters.querySelectorAll('button').forEach(function (b) {
    setText(b, t(b.dataset.scope === 'all' ? 'log.all' : b.dataset.scope));
    b.setAttribute('aria-pressed', String(b.dataset.scope === logFilter));
  });
  filters.hidden = $('log-refresh').hidden = list.hidden = !entries;
  note.classList.toggle('error', activity.note === 'log.error');
  note.replaceChildren(activity.note && t(activity.note));
  if (activity.link) note.append(' ', viewLink(activity.link));
  var rows = (entries || []).filter(function (ev) { return logFilter === 'all' || ev.scope === logFilter; }).map(logRow);
  list.replaceChildren.apply(list, rows.length ? rows : [el('div', 'log-row', t('log.empty'))]);
}
function logRow(ev) {
  var row = el('div', 'log-row' + ({ failed: ' fail', expired: ' warn', rate_limited: ' warn' }[ev.outcome] || ''));
  function named(prefix, code) { return WORDS.hasOwnProperty(prefix + code) ? t(prefix + code) : code; }
  var labels = { lang: 'lang', theme: 'look', design: 'design', sessionDays: 'chat.duration', 'processes.by': 'processes', 'processes.dir': 'processes',
    'processes.kernel': 'kernel', 'terminal.mono': 'term.font' };
  var details = (ev.reason ? [named('log.r.', ev.reason)] : []).concat(Object.keys(ev.changes || {}).sort().map(function (key) {
    return t(labels[key] || key) + ': ' + ev.changes[key];
  }));
  row.append(el('i', 'log-dot'), el('span', 'log-time', dateTime(ev.time)), el('span', 'log-scope', t(ev.scope)), el('span', 'log-ev', named('log.ev.', ev.event)));
  if (details.length) row.append(el('span', 'log-detail', details.join(' · ')));
  if (ev.peer) row.append(el('span', 'log-peer', ev.peer));
  return row;
}
async function loadLog() {
  if (demo) { setLog(demo.log(), 'log.demo'); return; }
  if (!API.log) { setLog(null, LOG_STATE === 'blocked' ? 'log.blocked' : 'log.disabled'); return; }
  if (logBusy) return;
  logBusy = true;
  try {
    var state = await call(API.session);
    if (!state.ok) throw new Error();
    var info = await state.json(), res = info.authenticated && (info.chat || !info.hasChat) ? await call(API.log) : null;
    if (!res || res.status === 401 || res.status === 403) setLog(null, info.hasChat ? 'log.locked' : 'log.lockedTerm', info.hasChat ? 'chat' : 'terminal');
    else if (!res.ok) throw new Error();
    else setLog((await res.json()).entries || [], '');
  } catch (_) {
    setLog(null, 'log.error');
  } finally {
    logBusy = false;
  }
}

// ---- Settings

// Das schmale Menü im Chat teilt sich Auswahl und Zustand mit den Einstellungen.
function buildAppearance() {
  var schemes = $('chat-schemes');
  if (schemes) document.querySelectorAll('.looks button').forEach(function (b) {
    var copy = button();
    copy.dataset.choice = b.dataset.choice;
    copy.dataset.t = b.querySelector('b').dataset.t;
    schemes.append(copy);
  });
  document.querySelectorAll('.presets').forEach(function (group) {
    Object.keys(DESIGNS).forEach(function (id) {
      var b = button(DESIGNS[id].name);
      b.dataset.preset = id;
      if (!group.closest('#chat-sheet')) {
        var swatch = el('i');
        swatch.dataset.design = id;
        swatch.setAttribute('aria-hidden', 'true');
        b.prepend(swatch);
      }
      group.append(b);
    });
  });
  document.querySelectorAll('button[data-choice],button[data-preset]').forEach(function (b) {
    b.onclick = function () {
      if (b.dataset.preset) choosePref('design', b.dataset.preset);
      else choosePref('theme', b.dataset.choice);
      applyTheme();
    };
  });
}

// Vorschau der Farbschemata mit festen Beispielwerten. "System" zeigt links
// Hell und rechts Dunkel.
function drawLooks() {
  document.querySelectorAll('.looks button').forEach(function (b) {
    paint(b.firstChild, '', function (pen, w, h) {
      var look = b.dataset.choice, own = [C, RAMP], ctx = pen.ctx;
      ['light', 'dark'].forEach(function (theme) {
        if (look !== theme && look !== 'system') return;
        var probe = b.appendChild(el('i'));
        probe.dataset.theme = theme;
        probe.dataset.design = design;
        readColors(probe);
        probe.remove();
        ctx.save();
        if (look === 'system' && theme === 'dark') { ctx.beginPath(); ctx.rect(w / 2, 0, w / 2, h); ctx.clip(); }
        preview(pen, w, h);
        ctx.restore();
      });
      C = own[0];
      RAMP = own[1];
    });
  });
}
function preview(pen, w, h) {
  var ctx = pen.ctx, s = w / 392, edge = 15 * s, half = (w - 2 * edge - 10 * s) / 2, tall = 60 * s, top = edge + tall + 10 * s, i, j;
  ctx.fillStyle = C.bg;
  ctx.fillRect(0, 0, w, h);
  ctx.fillStyle = C.panel;
  [[edge, edge, half, tall], [w - edge - half, edge, half, tall], [edge, top, w - 2 * edge, h - top - edge]].forEach(function (r) {
    ctx.beginPath();
    framePath(ctx, r[0], r[1], r[2], r[3], (design === 'classic' ? 4 : 12) * s);
    ctx.fill();
  });
  [['3%', 0.03, edge], ['42%', 0.42, w - edge - half]].forEach(function (g) {
    var k = Math.max(1, Math.round(2.4 * s * pen.dpr)) / pen.dpr, x = g[2] + 11 * s, n = 26, on = lit(g[1], n);
    matrix(g[0]).forEach(function (rows) {
      rows.forEach(function (row, r) {
        for (i = 0; i < row.length; i++) if (row[i] === '1') pen.dot(x + i * k, edge + tall / 2 + (r - 3) * k, 0.45 * k, C.text);
      });
      x += (rows[0].length + 1) * k;
    });
    if (design === 'synchro') {
      syncDial(ctx, g[2] + half - 42 * s, edge + tall / 2, tall * .85, g[1], g[2] === edge ? C.g0 : C.g1, g[2] === edge ? 'cpu' : 'ram');
      return;
    }
    for (i = 0; i < n; i++) {
      var a = 2 * Math.PI * i / n;
      pen.dot(g[2] + half - 47 * s - 31 * s * Math.cos(a), edge + tall / 2 + 13 * s * Math.sin(a), 2.3 * s, i < on ? heat(g[1]) : C.free);
    }
  });
  var row = 11 * s, base = h - edge - 15 * s, n = Math.round((w - 2 * edge - 24 * s) / (6.9 * s)), most = Math.floor((base - top - 12 * s) / row);
  for (i = 0; i <= n; i++) {
    var x = edge + 12 * s + i * (w - 2 * edge - 24 * s) / n, up = Math.round(most * (0.42 + 0.22 * Math.sin(i / 3.1) + 0.2 * Math.sin(i / 7.3 + 4)));
    for (j = 0; j < up; j++) pen.dot(x, base - j * row, 1.7 * s, C.accent, 0.5);
    pen.dot(x, base - up * row, 2.8 * s, C.accent);
  }
  pen.flush();
}
