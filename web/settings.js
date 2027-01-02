// ---- Angemeldete Geräte

var devices = null, deviceNote = '', deviceCode = null, deviceTimer = 0;
function deviceLabel(d) { return d.name || t('chat.unknown'); }
function drawDevices() {
  var card = $('devices');
  if (!card) return;
  card.hidden = !demo && LOG_STATE !== 'live';
  if (card.hidden) return;
  var note = card.querySelector('.log-note'), list = $('device-list'), code = $('device-code');
  note.replaceChildren();
  note.classList.toggle('error', deviceNote === 'chat.error' || deviceNote === 'log.error');
  if (deviceNote) note.append(t(deviceNote));
  if (deviceNote === 'devices.locked') ['chat', 'terminal'].forEach(function (id) {
    if (id === 'chat' ? !chat : !terminal) return;
    var a = el('a', '', t(id));
    a.href = '#' + id;
    note.append(a);
  });
  setText($('device-count'), devices ? devices.used + ' / ' + devices.max : '');
  $('device-add').hidden = !devices || !devices.canAdd;
  code.hidden = !deviceCode;
  if (deviceCode) {
    setText(code.firstChild, deviceCode.code);
    setText(code.lastChild, t('devices.code', { time: clock(deviceCode.expiresAt) }));
  }
  list.hidden = !devices;
  list.replaceChildren.apply(list, (devices ? devices.devices : []).map(function (d) {
    var row = el('div', 'log-row'), out = el('button', '', t('term.logout'));
    var where = [d.chat && t('chat'), d.users.length && t('terminal') + ' (' + d.users.join(', ') + ')'].filter(Boolean).join(', ');
    out.type = 'button';
    out.onclick = function () {
      if (d.current || confirm(t('devices.confirm', { device: deviceLabel(d) }))) dismiss(d);
    };
    row.append(el('i', 'log-dot'), el('span', 'log-ev', deviceLabel(d)));
    if (d.current) row.append(el('span', 'log-scope', t('devices.this')));
    row.append(el('span', 'log-detail', [where, t('devices.used', { time: new Date(d.lastUsed).toLocaleString(LOCALE) })].join(' · ')), out);
    return row;
  }));
}
function deviceCall(method, path) {
  return fetch(DEVICES_ENDPOINT + path, { method: method, cache: 'no-store', credentials: 'same-origin',
    headers: method === 'GET' ? {} : { 'Content-Type': 'application/json' }, body: method === 'GET' ? undefined : '{}' });
}
async function loadDevices() {
  if (demo || !DEVICES_ENDPOINT) {
    if (demo && !devices) devices = demo.devices();
    drawDevices();
    return;
  }
  var before = devices && devices.devices.length;
  try {
    var state = await fetch(SESSION_ENDPOINT, { cache: 'no-store', credentials: 'same-origin' });
    if (!state.ok) throw new Error();
    var res = (await state.json()).authenticated ? await deviceCall('GET', '') : null;
    if (res && !res.ok && res.status !== 401) throw new Error();
    devices = res && res.ok ? await res.json() : null;
    deviceNote = devices ? '' : 'devices.locked';
    // Das neue Gerät ist da, der Code verbraucht.
    if (!devices || before && devices.devices.length > before) deviceCode = null;
  } catch (_) {
    devices = null;
    deviceNote = 'log.error';
  }
  drawDevices();
  clearTimeout(deviceTimer);
  if (deviceCode && Date.now() >= deviceCode.expiresAt) { deviceCode = null; drawDevices(); }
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
    var res = await deviceCall('DELETE', '/' + d.id);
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
    deviceCode = demo ? demo.code() : await deviceCall('POST', '/code').then(function (res) { return res.ok ? res.json() : Promise.reject(); });
    deviceNote = '';
    if (!demo) { loadDevices(); loadLog(); }
  } catch (_) { deviceNote = 'chat.error'; }
  drawDevices();
}

// ---- Geteilte Einstellungen & Protokoll

function captureLegacyPrefs() {
  if (demo) return null;
  var leg = {};
  var lv = stored(LANG_KEY);
  if (lv !== null && (lv === 'system' || LANGS.hasOwnProperty(lv))) leg.lang = lv;
  var tv = stored(KEY);
  if (tv === 'system' || tv === 'light' || tv === 'dark') leg.theme = tv;
  var pv = stored(TASK_KEY);
  if (pv !== null) {
    var parts = pv.split(' ');
    if (COLUMNS.hasOwnProperty(parts[0])) {
      leg.processes = { by: parts[0], dir: parts[1] === '1' ? 1 : -1, kernel: parts[2] !== '0' };
    }
  }
  var mv = stored(MONO_KEY);
  if (mv === '0' || mv === '1') leg.terminal = { mono: mv === '1' };
  return leg;
}
function drawSettingsNote() {
  var note = $('settings-note');
  if (!note) return;
  note.classList.toggle('error', !demo && settingsStorageErr);
  setText(note, demo ? t('settings.demo') : settingsStorageErr ? t('settings.storage') : SETTINGS_ENDPOINT ? t('settings.shared') : '');
}
function applyServerSettings(srv, allowMigrate) {
  if (!srv || typeof srv !== 'object') return;
  settingsStorageErr = !!srv.storageError;
  var migrate = {}, changedLang = false, changedTheme = false, changedTasks = false, changedMono = false;
  if (typeof srv.lang === 'string' && (srv.lang === 'system' || LANGS.hasOwnProperty(srv.lang))) {
    if (langChoice !== srv.lang) { langChoice = srv.lang; changedLang = true; }
    store(LANG_KEY, langChoice);
  } else if (allowMigrate && settingsLegacy && settingsLegacy.lang) {
    migrate.lang = settingsLegacy.lang;
  }
  if (typeof srv.theme === 'string' && (srv.theme === 'system' || srv.theme === 'light' || srv.theme === 'dark')) {
    if (choice !== srv.theme) { choice = srv.theme; changedTheme = true; }
    store(KEY, choice);
  } else if (allowMigrate && settingsLegacy && settingsLegacy.theme) {
    migrate.theme = settingsLegacy.theme;
  }
  if (srv.processes && COLUMNS.hasOwnProperty(srv.processes.by) && (srv.processes.dir === 1 || srv.processes.dir === -1) && typeof srv.processes.kernel === 'boolean') {
    var p = srv.processes;
    if (sorting.by !== p.by || sorting.dir !== p.dir || kernel !== p.kernel) {
      sorting = { by: p.by, dir: p.dir };
      kernel = p.kernel;
      changedTasks = true;
    }
    store(TASK_KEY, [sorting.by, sorting.dir, +kernel].join(' '));
  } else if (allowMigrate && settingsLegacy && settingsLegacy.processes) {
    migrate.processes = settingsLegacy.processes;
  }
  if (srv.terminal && typeof srv.terminal.mono === 'boolean') {
    if (monoChoice !== srv.terminal.mono) {
      monoChoice = srv.terminal.mono;
      changedMono = true;
    }
    store(MONO_KEY, monoChoice ? '1' : '0');
  } else if (allowMigrate && settingsLegacy && settingsLegacy.terminal) {
    migrate.terminal = settingsLegacy.terminal;
  }
  if (changedTheme) applyTheme();
  if (changedLang) applyLang();
  if (changedTasks && view === 'processes') drawTasks(data);
  if (changedMono && terminal && terminal.setMono) terminal.setMono(monoChoice);
  drawSettingsNote();
  if (allowMigrate && !settingsStorageErr && Object.keys(migrate).length) savePrefs(migrate);
}
async function loadSettings() {
  if (demo || !SETTINGS_ENDPOINT || settingsWriting) return;
  var seq = settingsSeq;
  try {
    var res = await fetch(SETTINGS_ENDPOINT, { cache: 'no-store', credentials: 'same-origin' });
    if (!res.ok) return;
    var srv = await res.json();
    if (seq !== settingsSeq || settingsWriting) return;
    var first = !settingsLoaded;
    settingsLoaded = true;
    applyServerSettings(srv, first);
    if (first) settingsLegacy = null;
  } catch (_) {}
}
function savePrefs(patch) {
  if (demo || !SETTINGS_ENDPOINT) return;
  settingsSeq++;
  settingsQueued = Object.assign(settingsQueued || {}, patch);
  if (settingsWriting) return;
  drainPrefs();
}
async function drainPrefs() {
  settingsWriting = true;
  while (settingsQueued) {
    var payload = settingsQueued;
    settingsQueued = null;
    try {
      var res = await fetch(SETTINGS_ENDPOINT, {
        method: 'PUT',
        credentials: 'same-origin',
        cache: 'no-store',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      });
      if (!res.ok) {
        settingsStorageErr = res.status >= 500;
        drawSettingsNote();
        continue;
      }
      var srv = await res.json();
      settingsStorageErr = !!srv.storageError;
      drawSettingsNote();
      if (view === 'settings') loadLog();
    } catch (_) {}
  }
  settingsWriting = false;
}

var logEntries = [], logFilter = 'all', logStateNote = '', logLockedLink = '', logUnlocked = false, logBusy = false;
var LOG_SCOPES = ['all', 'chat', 'terminal', 'settings'];
function buildLog() {
  var box = $('log-filters');
  if (!box) return;
  LOG_SCOPES.forEach(function (scope) {
    var labelKey = scope === 'all' ? 'log.all' : scope;
    var b = el('button', '', t(labelKey));
    b.type = 'button';
    b.dataset.scope = scope;
    b.onclick = function () {
      logFilter = scope;
      drawLog();
    };
    box.append(b);
  });
  $('log-refresh').onclick = loadLog;
  drawLog();
}
function formatLogChange(key, val) {
  var label = {
    lang: t('lang'),
    theme: t('look'),
    sessionDays: t('chat.duration'),
    'processes.by': t('processes'),
    'processes.dir': t('processes'),
    'processes.kernel': t('kernel'),
    'terminal.mono': t('term.font')
  }[key] || key;
  return label + ': ' + val;
}
function scopeLabel(scope) {
  if (scope === 'chat' || scope === 'terminal' || scope === 'settings') return t(scope);
  return scope;
}
function drawLog() {
  var card = $('activity-log');
  if (!card) return;
  var note = card.querySelector('.log-note'), list = $('log-list'), filters = $('log-filters'), refreshBtn = $('log-refresh');
  filters.querySelectorAll('button').forEach(function (b) {
    var sc = b.dataset.scope;
    setText(b, t(sc === 'all' ? 'log.all' : sc));
    b.setAttribute('aria-pressed', String(sc === logFilter));
  });
  var showData = demo || logUnlocked;
  filters.hidden = refreshBtn.hidden = !showData;
  list.hidden = !showData;
  note.classList.toggle('error', logStateNote === 'log.error');
  note.replaceChildren();
  if (demo) {
    note.textContent = t('log.demo');
  } else if (logStateNote) {
    note.append(t(logStateNote));
    if (logLockedLink) {
      var a = el('a', '', t(logLockedLink === '#chat' ? 'chat' : 'terminal'));
      a.href = logLockedLink;
      note.append(' ', a);
    }
  }
  if (!showData) {
    list.replaceChildren();
    return;
  }
  var visible = logEntries.filter(function (ev) {
    if (logFilter === 'all') return true;
    return ev.scope === logFilter;
  });
  list.replaceChildren();
  if (!visible.length) {
    list.append(el('div', 'log-row', t('log.empty')));
    return;
  }
  visible.forEach(function (ev) {
    var cls = 'log-row' + (ev.outcome === 'failed' ? ' fail' : ev.outcome === 'expired' || ev.outcome === 'rate_limited' ? ' warn' : '');
    var row = el('div', cls);
    row.append(el('i', 'log-dot'));
    row.append(el('span', 'log-time', new Date(ev.time).toLocaleString(LOCALE)));
    row.append(el('span', 'log-scope', scopeLabel(ev.scope)));
    var evKey = 'log.ev.' + ev.event;
    row.append(el('span', 'log-ev', WORDS.hasOwnProperty(evKey) ? t(evKey) : ev.event));
    var details = [];
    if (ev.reason) {
      var rKey = 'log.r.' + ev.reason;
      details.push(WORDS.hasOwnProperty(rKey) ? t(rKey) : ev.reason);
    }
    if (ev.changes && typeof ev.changes === 'object') {
      Object.keys(ev.changes).sort().forEach(function (k) {
        details.push(formatLogChange(k, ev.changes[k]));
      });
    }
    if (details.length) row.append(el('span', 'log-detail', details.join(' · ')));
    if (ev.peer) row.append(el('span', 'log-peer', ev.peer));
    list.append(row);
  });
}
async function loadLog() {
  if (!$('activity-log')) return;
  if (demo) {
    logEntries = demo.log ? demo.log() : [];
    drawLog();
    return;
  }
  if (LOG_STATE !== 'live' || !LOG_ENDPOINT || !SESSION_ENDPOINT) {
    logUnlocked = false;
    logEntries = [];
    logLockedLink = '';
    logStateNote = LOG_STATE === 'blocked' ? 'log.blocked' : 'log.disabled';
    drawLog();
    return;
  }
  if (logBusy) return;
  logBusy = true;
  try {
    var sres = await fetch(SESSION_ENDPOINT, { cache: 'no-store', credentials: 'same-origin' });
    if (!sres.ok) throw new Error();
    var info = await sres.json();
    if (!info.authenticated || (info.hasChat && !info.chat)) {
      logUnlocked = false;
      logEntries = [];
      logLockedLink = info.hasChat ? '#chat' : '#terminal';
      logStateNote = info.hasChat ? 'log.locked' : 'log.lockedTerm';
      drawLog();
      return;
    }
    var lres = await fetch(LOG_ENDPOINT, { cache: 'no-store', credentials: 'same-origin' });
    if (lres.status === 401 || lres.status === 403) {
      logUnlocked = false;
      logEntries = [];
      logLockedLink = info.hasChat ? '#chat' : '#terminal';
      logStateNote = info.hasChat ? 'log.locked' : 'log.lockedTerm';
      drawLog();
      return;
    }
    if (!lres.ok) throw new Error();
    var body = await lres.json();
    logUnlocked = true;
    logLockedLink = '';
    logStateNote = '';
    logEntries = body.entries || [];
    drawLog();
  } catch (_) {
    logUnlocked = false;
    logEntries = [];
    logLockedLink = '';
    logStateNote = 'log.error';
    drawLog();
  } finally {
    logBusy = false;
  }
}

// ---- Settings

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
        readColors(probe);
        probe.remove();
        if (look === 'system' && theme === 'dark') { ctx.beginPath(); ctx.rect(w / 2, 0, w / 2, h); ctx.clip(); }
        preview(pen, w, h);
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
    ctx.roundRect(r[0], r[1], r[2], r[3], 4 * s);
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
