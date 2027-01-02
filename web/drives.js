// ---- Laufwerke

// Eigener Takt nur in der sichtbaren Ansicht. Beim Nachladen bleiben
// die letzten Karten samt Alter stehen. Der Status-Abruf wartet nie mit.
var driveRequest, driveTimer, driveData, driveArrays = [], driveAlerts, driveClock, driveError, driveRetry = 300;
function stopDrives() {
  clearTimeout(driveTimer);
  if (driveRequest) driveRequest.abort();
  driveRequest = null;
  driveRetry = 300;
}
async function loadDrives() {
  var brief = view === 'dashboard';
  if ((!brief && view !== 'drives') || document.hidden || driveRequest) return;
  var abort = driveRequest = new AbortController(), delay = 60000;
  var limit = setTimeout(function () { abort.abort(); }, 10000);
  try {
    var update;
    if (demo) {
      update = demo.drives();
      if (brief) update.alerts = update.arrays.concat(update.drives).filter(function (d) { return d.alert; });
    } else {
      var res = await fetch(brief ? 'api/drives/alerts' : 'api/drives', { signal: abort.signal, cache: 'no-store' });
      if (!res.ok) throw new Error();
      update = await res.json();
    }
    if (driveRequest !== abort) return;
    if (brief) {
      if (update.alerts) driveAlerts = update.alerts;
    } else if (update.drives) {
      // Unveränderte Zeilen und ihr Fokus bleiben beim Nachladen erhalten.
      if (JSON.stringify(update.drives) !== JSON.stringify(driveData)) driveData = update.drives;
      if (JSON.stringify(update.arrays || []) !== JSON.stringify(driveArrays)) driveArrays = update.arrays || [];
      driveClock = update.now - Date.now();
    }
    driveError = false;
    if (update.pending) {
      delay = driveRetry;
      driveRetry = Math.min(driveRetry * 2, 5000);
    } else driveRetry = 300;
  } catch (e) {
    if (driveRequest !== abort) return;
    driveError = true;
    delay = 10000;
  } finally {
    clearTimeout(limit);
  }
  driveRequest = null;
  if (brief) { drawDriveAlerts(); queueDraw(); }
  else drawDrives();
  if (!demo) driveTimer = setTimeout(loadDrives, delay);
}

// Herstellerangaben und SMART-Schreibvolumen in dezimalen Einheiten.
function driveSize(v) {
  if (!has(v)) return '—';
  var i = 0;
  while (v >= 1000 && i < 6) { v /= 1000; i++; }
  return joined(dec(v, v < 100 ? 1 : 0) + ' ' + ['B', 'kB', 'MB', 'GB', 'TB', 'PB', 'EB'][i]);
}
function amount(v) { return has(v) ? v.toLocaleString(LOCALE) : '—'; }
function alertText(d) {
  if (d.alert === 'hot') return joined(d.temp + ' °C');
  if (d.alert === 'failed') return 'SMART ' + t('drive.failed');
  return t(['warning', 'worn', 'sectors'].includes(d.alert) ? 'drive.' + d.alert : 'raid.' + d.alert);
}
function drawDriveAlerts() {
  var link = $('drive-alerts'), alerts = driveAlerts || [];
  link.hidden = !alerts.length;
  if (link.hidden) return;
  var lines = alerts.slice(0, 2).map(function (a) { return a.name + '\u00a0' + alertText(a); });
  if (alerts.length > 2) lines.push('+' + (alerts.length - 2));
  var box = link.querySelector('span');
  if (box.key !== lines.join()) {
    box.key = lines.join();
    box.replaceChildren.apply(box, lines.map(function (line) { return el('span', '', line); }));
  }
}
function driveMark(warn, known) {
  var icon = el('i', warn ? 'ic danger' : known ? 'led' : 'led unknown', warn ? '/*warning*/' : '');
  icon.setAttribute('aria-hidden', 'true');
  return icon;
}
function diskRow(row, key, previous) {
  var d = row.disk, m = row.member, item = el('details', 'disk-row'), summary = el('summary');
  var line = el('span', 'disk-line'), id = el('span', 'disk-id'), values = el('span', 'disk-values');
  id.append(el('b', '', d.name), el('span', '', [d.size ? driveSize(d.size) : '', d.kind].filter(Boolean).join(' ')));
  if (m && m.role !== 'active') id.append(el('b', m.role === 'faulty' ? 'danger' : '', t('raid.' + m.role)));
  var health = el('span', 'disk-health'), data = el('span', 'disk-data'), state = d.health;
  var good = state === 'passed', missing = !state || state === 'standby';
  health.append(el('span', good ? 'ok' : missing ? '' : 'danger', 'SMART ' + (good ? 'OK' : missing ? '—' : t('drive.' + state))));
  if (d.alert === 'sectors') health.append(el('span', 'danger', t('drive.sectors')));
  if (d.standby || state === 'standby') {
    health.append(el('span', 'sleep', t('drive.standby')));
    if (d.at) health.append(driveAge('', d.at, 'drive.age'));
  }
  values.append(el('span', d.temp >= 55 ? 'danger' : '', has(d.temp) ? joined(d.temp + ' °C') : '—'),
    el('span', '', has(d.hours) ? joined(amount(d.hours) + ' h') : '—'));
  data.append(health, values);
  line.append(id, el('span', 'disk-model own', d.model || '—'), data);
  summary.append(driveMark(row.warn, good), line);
  item.append(summary);
  item.dataset.key = key + '/' + (m ? m.device : d.name);
  // Erst beim Öffnen die vollständigen SMART- und Dateityptabellen anlegen.
  function expand() {
    if (item.open && !summary.nextElementSibling) item.append(driveCard(d, m));
  }
  item.open = previous.get(item.dataset.key)?.open || false;
  expand();
  item.addEventListener('toggle', function () {
    expand();
    if (item.open) queueDraw();
  });
  return item;
}
function raidHeader(a, info) {
  var title = el('span', 'group-title'), sub = el('span', 'group-sub');
  var counts = a.expected ? ' ' + (has(a.active) ? a.active : '—') + '/' + a.expected : '';
  var bad = ['degraded', 'inactive', 'faulty'].includes(a.alert);
  var ok = !bad && a.expected && a.active === a.expected;
  title.append(el('b', '', items(a.name, a.level ? a.level.toUpperCase() : '—')),
    el('span', bad ? 'danger' : ok ? 'ok' : '', (bad ? t('raid.' + a.alert).toLocaleUpperCase(LOCALE) : ok ? 'OK' : '—') + counts));
  if (a.state === 'readonly' || a.state === 'read-auto') title.append(el('span', '', t('raid.readonly')));
  (a.mounts || []).forEach(function (fs, i) {
    if (!i) title.append(el('span', 'own', fs.mount));
    sub.append(el('span', '', (i ? fs.mount + ' · ' : '') + t('raid.used', { size: driveSize(fs.used) })));
  });
  if (a.degraded && (['raid4', 'raid5'].includes(a.level) || a.level === 'raid6' && a.degraded >= 2 || a.level === 'raid1' && a.active === 1)) {
    sub.append(el('span', 'danger', t('raid.exposed')));
  }
  if (a.action) {
    sub.append(el('span', a.action === 'check' ? '' : 'danger', t('raid.' + a.action) + (has(a.progress) ? ' ' + pct(a.progress, 1) : '')));
    if (has(a.progress)) {
      var meter = el('i', 'pips');
      meter.style.setProperty('--on', a.progress + '%');
      sub.append(meter);
    }
  }
  info.append(title);
  if (sub.childElementCount) info.append(sub);
}
function driveGroups(previous) {
  var disks = new Map(driveData.map(function (d) { return [d.name, d]; })), assigned = new Set(), groups = [];
  function group(a, rows) {
    if (!a && !rows.length) return;
    var key = a ? a.name : 'single', item = el('details', 'card drive-group'), head = el('summary'), info = el('span');
    rows.forEach(function (row) { row.warn = row.member?.role === 'faulty' || !!row.disk.alert; });
    rows.sort(function (x, y) { return y.warn - x.warn; });
    var danger = rows.filter(function (row) { return row.warn; });
    // Bei einem neuen Problem wieder öffnen. Ein neuer Prozentwert
    // allein ändert die vom Benutzer gewählte Ansicht nicht.
    var risk = a?.alert ? [a.alert, a.degraded, a.action].join(':') : '';
    danger.forEach(function (row) { risk += '/' + row.disk.name + ':' + (row.disk.alert || 'faulty'); });
    var old = previous.get(key);
    item.dataset.key = key;
    item.dataset.risk = risk;
    item.open = old && old.dataset.risk === risk ? old.open : !a || !!risk;
    if (a) {
      raidHeader(a, info);
      head.append(driveMark(!!a.alert, a.expected && a.active === a.expected));
    } else {
      info.appendChild(el('span', 'group-title')).append(el('b', '', t('raid.single')));
      var icon = el('i', 'ic', '/*drives*/');
      icon.setAttribute('aria-hidden', 'true');
      head.append(icon);
    }
    if (danger.length) {
      var d = danger[0].disk;
      info.append(el('span', 'group-sub collapsed-alert danger', d.name + ' ' + (d.alert ? alertText(d) : t('raid.faulty')) +
        (danger.length > 1 ? ' · +' + (danger.length - 1) : '')));
    }
    head.append(info);
    item.append(head);
    rows.forEach(function (row) { item.append(diskRow(row, key, previous)); });
    if (a && a.missing) {
      var missing = el('p', 'missing danger');
      missing.append(el('b', '', '×'), el('span', '', t('raid.missing', { n: a.missing })));
      item.append(missing);
    }
    var priority = a?.alert === 'degraded' || a?.alert === 'inactive' ? 3 : a?.alert ? 2 : risk ? 1 : 0;
    groups.push({ item: item, priority: priority });
  }
  driveArrays.forEach(function (a) {
    group(a, (a.members || []).map(function (m) {
      assigned.add(m.disk);
      return { disk: disks.get(m.disk) || { name: m.disk }, member: m };
    }));
  });
  group(null, driveData.filter(function (d) { return !assigned.has(d.name); }).map(function (d) { return { disk: d }; }));
  groups.sort(function (x, y) { return y.priority - x.priority; });
  return groups.map(function (g) { return g.item; });
}
function driveCard(d, member) {
  var card = el('section', 'drive'), label = el('div', 'drive-label'), body = el('div', 'drive-body'), smart = el('div');
  var icon = el('i', 'ic', d.kind === 'SSD' ? '/*disk*/' : '/*drives*/'), info = el('div');
  icon.setAttribute('aria-hidden', 'true');
  var name = member && member.device !== d.name ? d.name + ' (' + member.device + ')' : d.name;
  info.append(el('h2', 'own', d.model || '—'), el('p', '', items(name, d.kind || '—', d.size ? driveSize(d.size) : '—')));
  label.append(icon, info);

  var status = el('p', 'drive-state ' + d.health);
  status.append(el('span', '', 'SMART'), el('i', 'led'), el('b', '', d.health ? t('drive.' + d.health) : '—'));
  var wear = el('p', 'drive-wear'), meter = el('i', 'pips');
  meter.style.setProperty('--c', has(d.wear) ? heat(d.wear / 100) : C.free);
  meter.style.setProperty('--on', Math.min(100, d.wear || 0) + '%');
  wear.append(el('span', '', t('drive.wear')), meter, el('b', '', pct(d.wear)));

  var list = el('dl');
  facts(list, [
    [t('drive.hours'), has(d.hours) ? joined(amount(d.hours) + ' h') : '—'],
    [t('drive.temp'), has(d.temp) ? joined(d.temp + ' °C') : '—', d.temp >= 55 ? C.g5 : ''],
    [t('drive.reallocated'), amount(d.reallocated), d.reallocated > 0 ? C.g5 : ''],
    [t('drive.pending'), amount(d.pending), d.pending > 0 ? C.g5 : ''],
    [t('drive.uncorrectable'), amount(d.uncorrectable), d.uncorrectable > 0 ? C.g5 : ''],
    [t('drive.written'), driveSize(d.written)],
    [t('drive.spare'), pct(d.spare)],
    [t('drive.cycles'), amount(d.cycles)],
    [t('drive.unsafe'), amount(d.unsafe)],
    [t('drive.media'), amount(d.media), d.media > 0 ? C.g5 : ''],
    [t('drive.log'), amount(d.logEntries)],
    [t('drive.firmware'), d.firmware || '—']
  ]);
  smart.append(status);
  if (d.smartAt) smart.append(driveAge('', d.smartAt, 'drive.verdict'));
  smart.append(wear, list, driveAge('', d.at, 'drive.age'));
  if (d.standbyAt) smart.append(driveAge('', d.standbyAt, 'drive.sleepAge'));
  body.append(smart);
  if (d.types) body.append(typesPart(d.types));
  card.append(label, body);
  return card;
}
// Zeile für das Alter, mit wait stattdessen die Ladepunkte und dieser Text.
function driveAge(wait, at, key) {
  var line = el('span', wait ? 'drive-age loading' : 'drive-age'), icon = el('i', wait ? '' : 'ic', wait ? '' : '/*clock*/');
  icon.setAttribute('aria-hidden', 'true');
  line.append(icon, el('span', '', wait || ''));
  line.at = at;
  line.ageKey = key;
  return line;
}

// Dateitypen in fester Folge mit ihrer Farbe, Medien auch einzeln. Zuletzt steht, was
// belegt, aber nicht lesbar ist.
var TYPES = [['media', 't0', ['image', 'audio', 'video']], ['program', 't1'], ['archive', 't2'], ['source', 't3'],
  ['document', 't4'], ['database', 't5'], ['other', 't6'], ['locked', 'free']];
function typesPart(f) {
  var part = el('div', 'types'), groups = f.groups, sizes = [], files = 0;
  if (f.state === 'skipped' || f.state === 'none') {
    part.append(el('h3', '', t('types')), el('p', '', t('types.' + f.state)));
    return part;
  }
  var table = part.appendChild(el('table')), head = table.createTHead().insertRow(), body = table.createTBody();
  ['types', 'types.files', 'types.space'].forEach(function (key) { head.appendChild(el('th', '', t(key))).scope = 'col'; });
  var cell = body.insertRow().insertCell(), cv = cell.appendChild(el('div', 'tube')).appendChild(el('canvas', 'plot'));
  cell.colSpan = 3;
  cv.setAttribute('aria-hidden', 'true');
  // Bis zur ersten Zählung steht überall ein Strich, so bleibt die Karte danach gleich hoch.
  function line(name, count, bytes, color) {
    var row = body.insertRow(), title = row.appendChild(el('th'));
    title.scope = 'row';
    if (color) title.appendChild(el('i', 'led')).style.setProperty('--c', 'var(--' + color + ')');
    title.append(name);
    row.append(el('td', '', groups ? amount(count) : '—'), el('td', '', groups ? size(bytes) : '—'));
    return row;
  }
  function total(keys, what) { return sum(keys.map(function (key) { return groups && groups[key] ? groups[key][what] : 0; })); }
  TYPES.forEach(function (type) {
    var keys = type[2] || [type[0]], locked = type[0] === 'locked', bytes = locked ? f.locked : total(keys, 'bytes');
    line(t('types.' + type[0]), locked ? null : total(keys, 'files'), bytes, type[1]);
    if (type[2]) keys.forEach(function (key) { line(t('types.' + key), total([key], 'files'), total([key], 'bytes')).className = 'part'; });
    files += total(keys, 'files');
    sizes.push(bytes);
  });
  line(t('total'), files, sum(sizes));
  cv.sizes = sizes;
  if (f.shared) part.append(el('p', '', t('types.shared')));
  part.append(driveAge(groups ? '' : t('types.counting'), f.at, 'types.age'));
  return part;
}
// Auch die kleinste Gruppe bekommt eine Spalte, die größte gleicht das aus. Ohne
// Ergebnis bleibt die Röhre leer.
function drawTypes(cv) {
  paint(cv, cv.sizes.join(), function (pen, w, h) {
    pipe(pen, w, h, function (n) {
      var all = sum(cv.sizes), list = [];
      var cols = cv.sizes.map(function (v) { return v > 0 ? Math.max(1, Math.round(v / all * n)) : 0; });
      cols[all ? cols.indexOf(Math.max.apply(null, cols)) : cols.length - 1] += n - sum(cols);
      cols.forEach(function (count, k) { while (count-- > 0) list.push(C[TYPES[k][1]]); });
      return list;
    });
  });
}
function drawDrives() {
  var box = $('drive-list'), note = $('drive-note'), empty = driveData && !driveData.length && !driveArrays.length;
  note.hidden = !!driveData && !empty && !driveError;
  note.classList.toggle('loading', !driveData && !driveError);
  setText(note.lastChild, driveError ? say('unavailable') : empty ? t('nodata') : t('drive.loading'));
  if (!driveData) return;
  var key = [lang, LOCALE, root.dataset.theme].join();
  if (box.data !== driveData || box.arrays !== driveArrays || box.key !== key) {
    var previous = new Map(), focused = document.activeElement?.parentElement?.dataset.key;
    box.querySelectorAll('details').forEach(function (item) { previous.set(item.dataset.key, item); });
    box.replaceChildren.apply(box, driveGroups(previous));
    if (focused && previous.has(focused)) box.querySelectorAll('details').forEach(function (item) {
      if (item.dataset.key === focused) item.firstChild.focus({ preventScroll: true });
    });
    box.key = key;
    box.arrays = driveArrays;
    box.data = driveData;
    $('drive-hint').hidden = !driveData.some(function (d) { return d.logEntries > 0; });
    $('types-hint').hidden = !driveData.some(function (d) { return d.types; });
    $('types-hint').lastChild.hidden = !driveData.some(function (d) { return d.types && d.types.state === 'skipped'; });
  }
  box.querySelectorAll('.drive-group[open] .drive-age:not(.loading)').forEach(function (line) {
    setText(line.lastChild, t(line.ageKey, { age: line.at ? ago(Date.now() + driveClock - line.at) : '—' }));
  });
  box.querySelectorAll('.drive-group[open] .disk-row[open] .types canvas').forEach(drawTypes);
}
