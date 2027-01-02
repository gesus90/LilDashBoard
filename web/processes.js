// ---- Prozesse

// Eigene Abfrage, nur solange die Ansicht offen ist. Im Dokument stehen immer nur die
// Zeilen in der Nähe des Bildschirms, so bleibt die Liste auch mit tausenden flüssig.
var tasks = null; // Antwort von /api/processes
var TASK_KEY = 'lildashboard-processes';
var STATES = { R: 'running', D: 'blocked', Z: 'zombie', T: 'stopped', t: 'stopped', S: 'sleeping', I: 'idle', P: 'idle' };
var RANKS = ['running', 'blocked', 'zombie', 'stopped', 'sleeping', 'idle'];
// Spalten mit der Richtung beim ersten Klick: 1 = aufsteigend, -1 = absteigend.
var COLUMNS = { pid: 1, name: 1, user: 1, cpu: -1, ram: -1, state: 1, threads: -1, age: -1 };
var sorting = { by: 'cpu', dir: -1 }, kernel = true, query = '';
var shown = [], firstLine = -1, lineHeight = 0, barDots = 1, tableKey = '';
function readSorting() {
  var v = (stored(TASK_KEY) || '').split(' ');
  if (COLUMNS.hasOwnProperty(v[0])) sorting = { by: v[0], dir: v[1] === '1' ? 1 : -1 };
  kernel = v[2] !== '0';
}
function keepSorting() {
  store(TASK_KEY, [sorting.by, sorting.dir, +kernel].join(' '));
  savePrefs({ processes: { by: sorting.by, dir: sorting.dir, kernel: kernel } });
}
function columnName(id) { return id === 'pid' ? 'PID' : t(id === 'cpu' || id === 'ram' ? id : 'task.' + id); }
function stateName(p) { return STATES[p.state] ? t('state.' + STATES[p.state]) : '—'; }
// Unter 0,05 % steht "<0,1 %", nur ohne jede Last eine glatte Null.
function fine(v) { return !has(v) ? '—' : v > 0 && v < 0.05 ? '<' + pct1(0.1) : v ? pct1(v) : pct(0); }
function pct1(v) { return (v / 100).toLocaleString(LOCALE, { style: 'percent', minimumFractionDigits: 1, maximumFractionDigits: 1 }); }
// Die beiden größten Einheiten einer Laufzeit in Sekunden.
function age(s) {
  if (!has(s)) return '—';
  var m = Math.floor(s / 60), h = Math.floor(m / 60), d = Math.floor(h / 24), part = WORDS.span.split('|');
  function put(i, k, v) { return part[i].replace('{' + k + '}', v); }
  return joined(m < 1 ? '<' + put(2, 'm', 1) : d ? put(0, 'd', d) + put(1, 'h', h % 24).trim() : h ? put(1, 'h', h) + put(2, 'm', m % 60) : put(2, 'm', m));
}

function buildTasks() {
  readSorting();
  $('task-table').firstChild.append.apply($('task-table').firstChild, Object.keys(COLUMNS).map(function (id) {
    var head = el('div', /pid|cpu|ram|threads|age/.test(id) ? 'r' : ''), button = head.appendChild(el('button'));
    head.setAttribute('role', 'columnheader');
    head.dataset.by = id;
    button.type = 'button';
    button.addEventListener('click', function () {
      sorting = { by: id, dir: sorting.by === id ? -sorting.dir : COLUMNS[id] };
      keepSorting();
      restart();
    });
    return head;
  }));
  // Neue Reihenfolge oder Auswahl: von vorn zeigen, aber nur, wenn der Anfang der Liste
  // schon nach oben hinausgelaufen ist.
  function restart() {
    drawTasks(data);
    var tools = document.querySelector('.tools'), edge = parseFloat(getComputedStyle(tools).top), past = edge - tools.parentNode.getBoundingClientRect().top;
    if (past > 0) scrollBy(0, -past);
  }
  var find = $('task-find');
  find.addEventListener('input', function () { query = find.value; restart(); });
  find.addEventListener('keydown', function (e) { if (e.key === 'Escape') clear(); });
  $('task-clear').addEventListener('click', function () { clear(); find.focus(); });
  function clear() { find.value = query = ''; restart(); }
  $('task-kernel').addEventListener('click', function () { kernel = !kernel; keepSorting(); restart(); });
  var waiting = 0;
  addEventListener('scroll', function () {
    if (view === 'processes' && !waiting) waiting = requestAnimationFrame(function () { waiting = 0; placeTasks(false); });
  }, { passive: true });
}

function drawTasks(d) {
  var list = tasks ? tasks.list : [], m = mode(), inside = 0, threads = 0, count = {};
  list.forEach(function (p) {
    inside += p.kernel;
    threads += p.threads || 0;
    count[STATES[p.state]] = (count[STATES[p.state]] || 0) + 1;
  });
  var ram = d && has(d.mem.used) && d.mem.total ? d.mem.used / d.mem.total : null, cpu = d && has(d.cpu.pct) ? d.cpu.pct / 100 : null;
  var odd = count.zombie ? 'zombie' : count.blocked ? 'blocked' : '', states = [t('state.running') + ' ' + (count.running || 0)];
  if (odd) states.push(t('state.' + odd) + ' ' + count[odd]);
  [[tasks ? String(list.length) : '—', tasks ? items.apply(null, states) : ''], [tasks ? String(threads) : '—', tasks ? t('task.kernel') + ' ' + inside : ''],
    [percent(cpu === null ? null : cpu * 100), t('load.total'), cpu], [percent(ram === null ? null : ram * 100), d ? t('mem.used', { size: size(d.mem.used) }) : '', ram]
  ].forEach(function (s, i) {
    var sum = $('task-sums').children[i];
    sum.style.setProperty('--c', has(s[2]) ? heat(s[2]) : C.text);
    dots(sum.children[1], s[0], m === 'd' ? 3 : 2, sum.clientWidth, 0, '0000');
    setText(sum.lastChild, s[1]);
  });

  // Ob dort zwei Zeilen nötig sind, entscheidet der längste mögliche Text, sonst rückte
  // die Liste mit jeder neuen Zahl.
  function long(id) { return t('state.running') + ' 99 · ' + t('state.' + id) + ' 999'; }
  $('processes').classList.toggle('deep', need(long('zombie'), long('blocked'), t('task.kernel') + ' 9999', t('mem.used', { size: joined('999 ' + unit(3)) })) > $('task-sums').children[1].clientWidth);
  var find = $('task-find'), names = [columnName('name'), 'PID', columnName('user')].join(', ');
  find.placeholder = need(names) > find.clientWidth ? t('search') : names;
  $('task-clear').hidden = !query;
  setText($('task-kernel').lastChild, t('kernel') + (tasks ? ' ' + inside : ''));
  $('task-kernel').firstChild.className = kernel ? 'led' : 'led wait';
  $('task-kernel').setAttribute('aria-pressed', String(kernel));
  setText(document.querySelector('.tools .hint'), t('task.scale', { all: pct(100), n: tasks ? tasks.threads : '—' }) + ' · ' + t('task.rss'));

  var words = query.toLowerCase().split(/\s+/).filter(Boolean), total = d && d.mem.total;
  shown = list.filter(function (p) {
    var text = (p.name + '\n' + p.user).toLowerCase(), pid = String(p.pid);
    return (kernel || !p.kernel) && words.every(function (w) { return text.indexOf(w) >= 0 || pid.indexOf(w) === 0; });
  });
  var by = sorting.by, dir = sorting.dir, collator = new Intl.Collator(LOCALE, { numeric: true });
  function value(p) {
    return by === 'ram' ? p.rss : by === 'state' ? (STATES[p.state] ? RANKS.indexOf(STATES[p.state]) : null) : p[by] === '' ? null : p[by];
  }
  // Unbekanntes steht immer am Ende. Bei gleicher CPU-Last zählt das RAM, sonst die PID,
  // damit gleiche Werte nicht bei jeder Messung die Plätze tauschen.
  shown.sort(function (a, b) {
    var x = value(a), y = value(b);
    if (x === null || y === null) return (x === null) - (y === null) || a.pid - b.pid;
    return dir * (typeof x === 'string' ? collator.compare(x, y) : x - y) || (by === 'cpu' ? b.rss - a.rss : 0) || a.pid - b.pid;
  });
  shown.forEach(function (p) { p.share = has(p.rss) && total ? 100 * p.rss / total : null; });
  setText($('task-hits'), !tasks || !query ? '' : shown.length + (m === 'm' ? '' : ' / ' + list.length));
  // Der Hinweis auf verborgene Prozesse steht über der Liste, sonst sähe ihn niemand.
  var note = $('task-note'), partly = !!tasks && tasks.hidden && shown.length > 0, table = $('task-table');
  setText(note, !tasks ? t('query.first') : partly ? t('task.hidden') : shown.length ? '' : t('task.none'));
  note.hidden = !note.textContent || !tasks && linkState === 'offline';
  if (partly !== (note.nextElementSibling === table)) table[partly ? 'before' : 'after'](note);
  planTable();
  placeTasks(true);
}

// Breite des längsten der Texte.
function need() {
  ruler.font = 10 * P + 'px ' + FONT;
  return Math.ceil(Math.max.apply(null, Array.from(arguments, function (s) { return ruler.measureText(s).width; })));
}
// Breite der Spalten nach dem breitesten möglichen Inhalt, nicht nach dem gerade
// sichtbaren: Beim Scrollen und mit neuen Werten verschiebt sich dadurch nichts.
function planTable() {
  var table = $('task-table'), heads = table.firstChild.children, m = mode();
  Array.from(heads).forEach(function (h) {
    setText(h.firstChild, columnName(h.dataset.by));
    if (h.dataset.by === sorting.by) h.setAttribute('aria-sort', sorting.dir > 0 ? 'ascending' : 'descending');
    else h.removeAttribute('aria-sort');
  });
  $('processes').style.setProperty('--tools', document.querySelector('.tools').offsetHeight + 'px');
  var key = [table.clientWidth, P, m, lang, fontsReady].join();
  if (key === tableKey) return;
  tableKey = key;
  function head(id) { return columnName(id) + ' ↓'; }
  var states = RANKS.map(function (s) { return t('state.' + s); }), share = need(pct1(100)), room = need(joined(dec(0.99, 2) + ' ' + unit(3)), joined('999 ' + unit(2)));
  var pid = need('4194304'), old = need(age(86399), age(86400 * 999 - 1)), state = need.apply(null, states), w = table.clientWidth - 2 * (m === 'm' ? 9 : 13);
  var ram = Math.max(room + 5 * P + share, need(head('ram'))), cpu = Math.max(share, need(head('cpu')));
  var firm = [Math.max(pid, need(head('pid'))), cpu, ram, Math.max(state, need(head('state'))), need('99999', head('threads')), Math.max(old, need(head('age')))];
  var name = need('systemd-journal'), user = need('systemd-timesync', head('user'));
  var spare = w - sum(firm) - name - user - 7 * 8 * P, look, cols, lines = 1;
  if (spare >= 0) {
    // Übriger Platz: erst Punktbalken bei CPU und RAM, der Rest für Name und Benutzer.
    var bar = Math.min(14, Math.floor((spare - 40 * P) / 2 / 7)) * 7, extra = bar >= 56 ? bar : 0;
    look = 'full' + (extra ? ' bars' : '');
    if (extra) { firm[1] = share + 6 * P + extra; firm[2] = room + share + 10 * P + extra; }
    cols = [firm[0] + 'px', 'minmax(' + name + 'px,3fr)', 'minmax(' + user + 'px,2fr)'].concat(firm.slice(1).map(function (v) { return v + 'px'; }));
    barDots = extra / 7 || 1;
    table.style.setProperty('--bar', extra + 'px');
    table.style.setProperty('--size', room + 'px');
  } else {
    var first = Math.max(pid, state), both = Math.max(room + 5 * P + share, old), load = need(t('cpu') + ' ' + pct1(100)), many = need(t('threads', { n: 9999 }));
    lines = m !== 'm' ? 2 : w - first - 12 * P >= Math.max(40 * P + Math.max(both, load), many + old) ? 3 : 4;
    look = ['two', 'three', 'four'][lines - 2];
    cols = [first + 'px', 'minmax(0,1fr)'].concat(lines === 2 ? [Math.max(load, many) + 'px', both + 'px'] : lines === 3 ? Math.max(both, load) + 'px' : Math.max(room, share) + 'px');
    table.style.setProperty('--load', load + 'px');
    table.style.setProperty('--old', need(age(86400 * 100 - 1)) + 'px');
  }
  lineHeight = (lines === 1 ? 16 : 13 * lines + 6) * P;
  table.className = look;
  table.style.setProperty('--cols', cols.join(' '));
  table.style.setProperty('--share', lines < 4 ? share + 'px' : 'auto');
  table.style.setProperty('--line-h', lineHeight + 'px');
}

// Füllt die Zeilen von einem Bildschirm über dem sichtbaren Teil bis einen darunter.
function placeTasks(fresh) {
  var box = $('task-table').lastChild, room = Math.ceil(innerHeight / lineHeight), step = 8;
  var from = Math.floor(-box.getBoundingClientRect().top / lineHeight) - room, count = 3 * room + step;
  from = Math.max(0, Math.min(shown.length - count, from));
  from -= from % step; // in Stufen, damit nicht jede Bewegung alles neu füllt
  if (!fresh && from === firstLine) return;
  firstLine = from;
  count = Math.min(count + step, shown.length - from);
  box.style.height = shown.length * lineHeight + 'px';
  box.style.paddingTop = from * lineHeight + 'px';
  while (box.children.length > count) box.lastChild.remove();
  while (box.children.length < count) box.append(taskRow());
  $('task-table').setAttribute('aria-rowcount', shown.length + 1);
  for (var i = 0; i < count; i++) fillTask(box.children[i], shown[from + i], from + i);
}
function taskRow() {
  var row = el('div', 'task');
  row.setAttribute('role', 'row');
  Object.keys(COLUMNS).forEach(function (id) {
    var cell = row.appendChild(el('div', 't-' + id + (id === 'name' || id === 'user' ? ' own' : '')));
    cell.setAttribute('role', 'cell');
    if (id === 'cpu' || id === 'ram') cell.append(el('span'), el('i', 'pips'), el('b'));
  });
  return row;
}
function fillTask(row, p, i) {
  var c = row.children, table = lineHeight < 20 * P, state = STATES[p.state];
  function level(cell, v) { // Farbe und Punktbalken eines Anteils in Prozent
    var some = has(v) && v >= 0.05, color = some ? heat(v / 100) : 'var(--muted)', on = 100 * lit(some ? v / 100 : 0, barDots) / barDots + '%';
    if (cell.color !== color) cell.style.setProperty('--c', cell.color = color);
    if (cell.on !== on) cell.style.setProperty('--on', cell.on = on);
    setText(cell.lastChild, fine(v));
  }
  row.setAttribute('aria-rowindex', i + 2);
  setText(c[0], String(p.pid));
  setText(c[1], p.name || '—');
  setText(c[2], p.user || '—');
  setText(c[3].firstChild, t('cpu') + ' ');
  level(c[3], p.cpu);
  setText(c[4].firstChild, size(p.rss));
  level(c[4], p.share);
  setText(c[5], stateName(p));
  var tone = state === 'running' ? 'var(--accent)' : state === 'zombie' || state === 'blocked' ? 'var(--g4)' : 'var(--muted)';
  if (c[5].tone !== tone) c[5].style.setProperty('--c', c[5].tone = tone);
  setText(c[6], !has(p.threads) ? '—' : table ? String(p.threads) : t('threads', { n: p.threads }));
  setText(c[7], age(p.age));
  // Längere Namen haben nur Kernel-Threads, sie stehen vollständig im Hinweis.
  var tip = p.name.length > 15 ? p.name : undefined;
  if (c[1].dataset.tip === tip) return;
  if (tip) c[1].dataset.tip = tip;
  else delete c[1].dataset.tip;
  if (c[1].matches(':hover')) $('tip').hidden = true; // gehörte zur vorigen Zeile
}
