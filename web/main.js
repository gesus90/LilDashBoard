// ---- Ablauf

var queued = 0;
function queueDraw() {
  cancelAnimationFrame(queued);
  queued = requestAnimationFrame(draw);
}
function draw() {
  pitch();
  var d = data;
  if (line) { switchView(); title(); }
  if (view === 'chat') { if (chat) chat.draw(); return; }
  if (view === 'terminal') { terminal.draw(); return; }
  if (view === 'drives') { drawDrives(); return; }
  if (view === 'settings') { drawLooks(); return; }
  if (view === 'processes') { drawTasks(d); return; } // zeigt auch das Warten auf die erste Antwort
  if (!d) return;
  if (view === 'usage') { drawUsage(d); return; }
  if (view === 'system') { drawMachine(d); return; }
  var used = 0, total = 0, temp = d.temp;
  var or = function (v) { return has(v) ? v : '—'; }, round = function (v) { return has(v) ? Math.round(v) : '—'; };
  (d.fs || []).forEach(function (fs) { used += fs.used; total += fs.total; });
  var mem = has(d.mem.used) && d.mem.total ? d.mem.used / d.mem.total : null, disk = total ? used / total : null;
  // Speicher, Dienste und Kurzform bestimmen die Kartenhöhen, deshalb zuerst.
  drawDriveAlerts();
  drawBrief(d);
  drawServices(d);
  drawStorage(d);
  gauge('cpu', has(d.cpu.pct) ? d.cpu.pct / 100 : null, percent(d.cpu.pct),
    items(t('cores', { n: or(d.cpu.cores) }), t('threads', { n: or(d.cpu.threads) })),
    items(dec2(d.cpu.ghz) + ' GHz', t('avg') + ' ' + (mode() === 'm' ? percent : pct)(d.cpu.avg)));
  gauge('ram', mem, percent(mem === null ? null : mem * 100),
    mem === null ? '—' : items(bytes(d.mem.used).join(' ')), mem === null ? '' : items(t('of', { total: bytes(d.mem.total).join(' ') })));
  gauge('disk', disk, percent(disk === null ? null : disk * 100),
    disk === null ? '—' : items(bytes(used).join(' ')), disk === null ? '' : items(t('of', { total: bytes(total).join(' ') })));
  // 0 bis 100 °C liegen wie im Entwurf direkt auf der Skala von 0 bis 100 %.
  gauge('temp', has(temp.now) ? clamp(temp.now / 100) : null, has(temp.now) ? Math.round(temp.now) + '°C' : '—',
    items(t('min') + ' ' + round(temp.min), t('avg') + ' ' + round(temp.avg)), items(t('max') + ' ' + round(temp.max) + (has(temp.max) ? ' °C' : '')));
  drawHistory(d);
  var marks = [t('read.mark'), t('write.mark')];
  stackRates([['↓', '↑', t('network')], marks.concat(t('diskio'))]);
  rates('network', d.history, d.history.rx, d.history.tx, [d.net.rx, d.net.tx], ['↓', '↑'], [t('down'), t('up'), t('network')]);
  rates('diskio', d.history, d.history.r, d.history.w, [d.io.r, d.io.w], marks, [t('read'), t('write'), t('diskio')]);
  drawServer(d);
}
// Angaben einer Zeile, umbrochen wird nur zwischen ihnen.
function items() { return Array.from(arguments, joined).join('\u00a0· '); }

// Das Alter zählt ab dem letzten Empfang, die Ausfallfrist nur im sichtbaren Tab.
var demo = window.lilDemo, linkState = 'connecting', lastReply = 0, expiry = 0;
function ago(ms) {
  var s = Math.max(0, Math.floor(ms / 1000));
  if (s < 60) return t('ago.s', { n: s });
  if (s < 3600) return t('ago.m', { n: Math.floor(s / 60) });
  if (s < 86400) return t('ago.h', { n: Math.floor(s / 3600) });
  return t('ago.d', { n: Math.floor(s / 86400) });
}
function connection() {
  var c = $('conn').firstChild, offline = linkState === 'offline';
  c.firstChild.className = 'led' + { connecting: ' wait', online: '', delayed: ' delayed', offline: ' off' }[linkState];
  setText(c.lastChild, demo ? 'Demo' : offline ? say('offline') : t(linkState));
  setText($('age'), offline && lastReply ? ago(Date.now() - lastReply) : '');
  root.classList.toggle('demo', !!demo);
  $('main').classList.toggle('stale', offline);
  if (view === 'processes' && !tasks) $('task-note').hidden = offline;
  title();
}
function delayed() {
  if (linkState === 'offline' || linkState === 'delayed') return;
  linkState = 'delayed';
  connection();
}
// Unabhängig vom Abruf, damit auch während eines zweiten Timeouts die Frist greift.
function watchConnection() {
  clearTimeout(expiry);
  if (demo) return;
  expiry = setTimeout(function offline() {
    linkState = 'offline';
    connection();
    if (lastReply) expiry = setTimeout(offline, 1000);
  }, 15000);
}

var timer = 0, request = null;
async function poll() {
  clearTimeout(timer);
  if (request || document.hidden) return;
  var abort = new AbortController(), listed = view === 'processes';
  request = abort;
  var slow = setTimeout(delayed, 3000), limit = setTimeout(function () { abort.abort(); }, 10000);
  async function get(name) {
    if (demo) return demo[name]();
    var r = await fetch('api/' + name, { signal: abort.signal, cache: 'no-store' });
    if (!r.ok) throw new Error('HTTP ' + r.status);
    return r.json();
  }
  var d;
  try {
    d = await Promise.all([get('status'), listed ? get('processes') : null]);
  } catch (e) {
    abort.abort(); // auch den zweiten Abruf beenden
  } finally {
    clearTimeout(slow);
    clearTimeout(limit);
  }
  if (request !== abort) return; // durch refresh ersetzt, keinen weiteren Poll planen
  request = null;
  if (!d) {
    delayed();
    timer = setTimeout(poll, 1000);
    return;
  }
  data = d[0];
  if (view === 'processes') tasks = d[1] || tasks;
  lastReply = Date.now();
  linkState = 'online';
  watchConnection();
  connection();
  draw();
  timer = setTimeout(poll, view === 'processes' && !listed ? 0 : 2000); // gerade erst geöffnet
}
function refresh(e) {
  clearTimeout(timer);
  if (request) { request.abort(); request = null; }
  if (document.hidden || e.type === 'pagehide') {
    stopDrives();
    clearTimeout(expiry);
    expiry = 0;
    return;
  }
  if (e.type !== 'pageshow' || e.persisted) {
    stopDrives();
    loadDrives();
    loadSettings();
    if (view === 'settings') { loadDevices(); loadLog(); }
  }
  if (!expiry) {
    if (linkState === 'offline') {
      linkState = lastReply ? 'delayed' : 'connecting';
      connection();
    }
    watchConnection();
  }
  poll();
}

var terminal, chat;
/*CHAT-CODE*/
/*TERMINAL-CODE*/

// Ansichten, gewählt über die Adresse. Ohne oder mit fremdem Anker gilt
// das Dashboard, ebenso #usage, wenn alle Anbieter abgeschaltet sind.
var VIEWS = ['dashboard', 'system', 'processes', 'drives', 'usage', 'chat', 'settings'], view = '';
function switchView() {
  var on = !data || !!data.usage, next = location.hash.slice(1);
  if (VIEWS.indexOf(next) < 0 || (next === 'usage' && !on)) next = 'dashboard';
  document.querySelector('nav a[href="#usage"]').hidden = !on;
  if (next !== view) {
    if (view === 'terminal') terminal.leave();
    if (view === 'chat' && chat) chat.leave();
    view = next;
    stopDrives();
    loadDrives();
    if (view === 'settings' || view === 'processes' || view === 'terminal') loadSettings();
    if (view === 'settings') { loadDevices(); loadLog(); }
    else deviceCode = null;
    tasks = null; // beim nächsten Öffnen wäre die Liste veraltet
    endHover();
    $('main').dataset.view = view;
    VIEWS.forEach(function (id) { $(id).hidden = id !== view; });
    document.querySelector('.scale').hidden = view === 'settings' || view === 'drives' || view === 'terminal' || view === 'chat';
    document.querySelectorAll('nav a').forEach(function (a) {
      if (a.hash === '#' + view) a.setAttribute('aria-current', 'page');
      else a.removeAttribute('aria-current');
    });
  }
  setText(document.querySelector('h1'), t(view));
  // Der Name des Servers steht in einem eigenen Feld, er folgt nicht der Sprache.
  var live = view === 'system' || view === 'processes', own = !demo && (view === 'dashboard' || view === 'drives' || view === 'terminal' || view === 'chat' || live), rest = '';
  if (demo) rest = t('demo');
  else if (live && data) rest = '\u00a0· ' + t('asof', { time: moment(data.history.now) });
  else if (view === 'usage') rest = t('asof', { time: usageTime() });
  $('host').classList.toggle('full', own || !!rest);
  $('host').firstChild.className = 'own';
  setText($('host').firstChild, own ? data && data.host || '—' : '');
  setText($('host').children[1], rest);
  $('version').hidden = !own && !rest;
}

chooseLang();
readChoice();
applyTheme(); // ruft über draw() auch pitch() auf
prefersDark.addEventListener('change', applyTheme);
addEventListener('languagechange', applyLang);
addEventListener('storage', function (e) {
  if (demo) return;
  if (e.key === LANG_KEY) applyLang();
  if (e.key === KEY) { readChoice(); applyTheme(); }
  if (e.key === TASK_KEY) { readSorting(); if (view === 'processes') drawTasks(data); }
  if (e.key === MONO_KEY) { monoChoice = stored(MONO_KEY) === '1'; if (terminal && terminal.setMono) terminal.setMono(monoChoice); }
});
addEventListener('lilsession', function () {
  if (view === 'settings') { loadDevices(); loadLog(); }
});

document.addEventListener('DOMContentLoaded', function () {
  line = $('cursor');
  settingsLegacy = captureLegacyPrefs();
  monoChoice = stored(MONO_KEY) === '1';
  buildTasks();
  buildLog();
  $('device-add').onclick = addDevice;
  drawSettingsNote();
  if ($('chat-panel')) {
    chat = buildChat();
    addEventListener('pagehide', chat.hide || chat.leave);
  }
  if ($('terminal')) {
    VIEWS.push('terminal');
    terminal = buildTerminal();
    addEventListener('pagehide', terminal.hide || terminal.leave);
  }
  applyTheme();
  Object.keys(LANGS).forEach(function (code) {
    var b = el('button', '', LANGS[code].name);
    b.type = 'button';
    b.lang = code;
    b.dataset.lang = code;
    document.querySelector('.langs div').appendChild(b);
  });
  document.querySelectorAll('.langs button').forEach(function (b) {
    b.addEventListener('click', function () {
      langChoice = b.dataset.lang;
      store(LANG_KEY, langChoice);
      savePrefs({ lang: langChoice });
      applyLang();
    });
  });
  document.querySelectorAll('.looks button').forEach(function (b) {
    b.addEventListener('click', function () {
      choice = b.dataset.choice;
      store(KEY, choice);
      savePrefs({ theme: choice });
      applyTheme();
    });
  });
  document.querySelectorAll('.value, #server dd').forEach(function (n) { dots(n, '—', mode() === 'm' ? 1.5 : 2, 100); });
  document.querySelectorAll('canvas.plot').forEach(function (cv) { watcher.observe(cv); });
  document.querySelectorAll('.plot[tabindex]').forEach(bindHover);
  addEventListener('scroll', function () { endHover(); $('tip').hidden = true; }, { passive: true });
  ['pointerover', 'focusin', 'focusout'].forEach(function (type) { document.addEventListener(type, note); });
  root.addEventListener('pointerleave', note);
  addEventListener('hashchange', function () {
    draw();
    scrollTo(0, 0);
    if (view === 'processes') poll();
  });
  document.addEventListener('visibilitychange', refresh);
  addEventListener('online', refresh);
  addEventListener('pagehide', refresh);
  addEventListener('pageshow', refresh); // auch der erste Abruf
  new ResizeObserver(queueDraw).observe($('main'));
  applyLang();
  loadSettings();
  if (view === 'settings') { loadDevices(); loadLog(); }
});
