// ---- AI Usage

var PROVIDERS = {
  agy: ['Gemini · agy', '/*logo-agy*/'], codex: ['Codex', '/*logo-codex*/'],
  claude: ['Claude', '/*logo-claude*/'], zai: ['Z.AI', '/*logo-zai*/'],
  openrouter: ['OpenRouter', '/*logo-openrouter*/'], opencode: ['OpenCode Zen', '/*logo-opencode*/']
};
// Zeitpunkt mit Wochentag, ab sechs Tagen Abstand eindeutig mit Datum.
function moment(ms) {
  var near = Math.abs(ms - data.history.now) < 518400000;
  return joined((near ? WORDS.weekdays.split(' ')[new Date(ms).getDay()] : dayMonth(ms)) + ' ' + clock(ms));
}
// Aufgerundet, damit Uhrzeit plus Restzeit den Reset ergibt.
function span(ms) {
  var m = Math.ceil(ms / 60000), d = Math.floor(m / 1440), h = Math.floor(m / 60) % 24, part = WORDS.span.split('|');
  return joined((d ? part[0].replace('{d}', d) : '') + (d || h ? part[1].replace('{h}', h) : '') + part[2].replace('{m}', m % 60));
}
// Name eines Zeitfensters wie "5h", short kürzt Stunden für die Kurzform ab.
function windowName(label, short) {
  var n = parseInt(label, 10), u = label.slice(-1);
  return !n ? t('win.quota') : short && u === 'h' ? t('win.short', { n: n }) : t('win.' + u, { n: n });
}
function usageTime() {
  var at = Math.max.apply(null, (data && data.usage || []).map(function (p) { return p.at; }).concat(0));
  return at ? moment(at) : '—';
}
function lamp(node, text, color) {
  if (!node.firstChild) node.append(el('i', 'led'), el('span'));
  node.hidden = !text;
  node.style.setProperty('--c', color || C.muted);
  setText(node.lastChild, text);
}
function resetLine(cls) {
  var line = el('div', cls), left = el('p', 'reset');
  left.append(icon('/*clock*/'), el('span'));
  line.append(left, el('p', 'when'));
  return line;
}
// Anteil eines Fensters. Nach dem Reset gilt der alte Wert nicht mehr, der neue
// kommt mit der nächsten Abfrage.
function isOver(w) { return w.reset > 0 && w.reset <= data.history.now; }
function shareOf(w) { return has(w.used) && !isOver(w) ? w.used / 100 : null; }
function shareText(share) {
  return !has(share) ? '—' : share >= 1 ? '100%' : share > 0 && share < 0.005 ? '<1%' : Math.min(99, Math.round(share * 100)) + '%';
}
function setReset(line, name, at, why) {
  var left = at - data.history.now;
  setText(line.firstChild.lastChild, !at ? t(name + '.none') : left > 0 ? t(name + '.in', { span: span(left) }) : t(name + '.done'));
  setText(line.lastChild, at ? moment(at) : why);
}

var usageKey = null;
function buildUsage(list) {
  $('usage').replaceChildren.apply($('usage'), list.map(function (p) {
    var card = el('section', 'card prov'), head = el('div', 'phead');
    head.innerHTML = PROVIDERS[p.id][1];
    head.append(el('h2', '', PROVIDERS[p.id][0]), el('p'));
    card.append(head, el('p', 'note'));
    if (p.resets) {
      var facts = card.appendChild(el('div', 'facts')), left = facts.appendChild(el('p', '', t('resets') + ' '));
      left.append(el('b'), el('span'));
      facts.append(el('p'));
    } else if (p.id === 'zai') {
      card.append(el('div', 'facts', 'GLM Coding Plan'));
    }
    if (p.credit) {
      var sums = el('div', 'sums');
      ['today', 'week', 'month', 'total'].forEach(function (name) {
        var sum = el('div', 'sum'), label = el('h3', '', t(name)), row = el('div');
        label.append(el('span', '', ' · USD'));
        row.append(el('p', 'big'), el('p', 'unit', 'USD'));
        sum.append(label, row);
        sums.append(sum);
      });
      card.append(sums, resetLine('renew'));
      card.lastChild.append(el('p', 'limit'));
      return card;
    }
    card.append(el('div', 'wins'));
    p.windows.forEach(function () {
      var win = el('div', 'win'), cap = el('div', 'cap'), mid = el('div', 'mid'), text = el('div');
      cap.append(el('h3'), el('p', 'lamp'));
      text.append(el('p', '', t('used')), el('p', 'big'), el('p'));
      win.cv = plot();
      mid.append(text, win.cv);
      win.append(cap, mid, resetLine('cap'));
      card.lastChild.append(win);
    });
    return card;
  }));
}
function drawUsage(d) {
  var list = d.usage, m = mode(), cards = $('usage').children;
  var key = JSON.stringify(list.map(function (p) { return [p.id, (p.windows || []).length]; }));
  if (key !== usageKey) { usageKey = key; buildUsage(list); }
  var n = list.filter(function (p) { return p.windows; }).length;
  $('usage').style.setProperty('--n', Math.max(1, n));
  // Erst alle Breiten festlegen, dann zeichnen.
  list.forEach(function (p, i) {
    var wide = !p.windows || (m === 'd' ? n === 1 : n % 2 === 1 && i === n - 1);
    cards[i].className = 'card prov' + (wide ? ' wide' : '') + (p.state === 'fail' ? ' fail' : '') +
      (p.windows && p.windows.length === 1 && !wide && m !== 'm' ? ' solo' : '');
    var note = cards[i].children[1];
    lamp(note, p.state === 'pending' ? t('query.first') : p.state === 'old' ? t('asof', { time: moment(p.at) }) + ' · ' + say(p.note) : say(p.note));
    note.firstChild.className = 'led' + (p.state === 'pending' ? ' wait' : '');
    setText(cards[i].firstChild.lastChild, p.credit ? t('payg') : t('plan', { plan: p.plan || '—' }));
    if (p.resets) drawResets(cards[i].children[2], p);
  });
  // Nebeneinander sind diese Zeilen gleich hoch, damit die Ringe fluchten.
  ['.phead', '.facts'].forEach(function (name) {
    var rows = document.querySelectorAll('.prov:not(.wide) ' + name), tall = 0;
    rows.forEach(function (row) { row.style.minHeight = ''; tall = Math.max(tall, row.offsetHeight); });
    if (m !== 'm') rows.forEach(function (row) { row.style.minHeight = tall + 'px'; });
  });
  list.forEach(function (p, i) { p.windows ? drawWindows(cards[i], p) : drawCredit(cards[i], p, m); });
}
// Zeile unter dem Namen: Zahl der Resets mit Ablauf, rechts Guthaben oder Grund.
function drawResets(facts, p) {
  var r = p.resets, left = facts.firstChild, right = facts.lastChild, some = r.count > 0;
  left.className = some ? 'some' : '';
  setText(left.children[0], has(r.count) ? String(r.count) : '—');
  setText(left.children[1], some && r.until ? ' · ' + t('resets.until', { date: dayMonth(r.until) }) : '');
  right.className = p.extra ? 'extra' : '';
  setText(right, say(p.extra || r.note));
}
function drawWindows(card, p) {
  p.windows.forEach(function (w, i) {
    var win = card.lastChild.children[i], mid = win.children[1], text = mid.firstChild;
    var share = shareOf(w), color = has(share) ? heat(share) : C.free;
    setText(win.firstChild.firstChild, windowName(w.label));
    lamp(win.firstChild.lastChild, share >= 1 ? t('empty') : share >= NEARLY ? t('nearly') : '', color);
    dots(text.children[1], shareText(share), 3, card.classList.contains('solo') ? mid.clientWidth : mid.clientWidth - win.cv.offsetWidth - GAP);
    setText(text.lastChild, isOver(w) ? t('next') : has(share) ? t('ofall', { all: pct(100) }) : say(w.note) || '\u00a0');
    setReset(win.lastChild, 'reset', w.reset, has(w.used) ? say('unreported') : '');
    var on = lit(share, 40);
    paint(win.cv, [share, color].join(), function (pen, wd, ht) {
      if (design === 'synchro') {
        syncDial(pen.ctx, wd / 2, ht / 2, Math.min(wd, ht), share, color, 'usage');
        return;
      }
      var s = (wd - 4) / 114;
      ring(pen, wd / 2, 32.5 * s + 2, s, 40, on, color, -1);
    });
  });
}
function drawCredit(card, p, m) {
  var c = p.credit, sums = card.children[2].children, used = has(c.limit) && has(c.left) && c.limit > 0 ? 1 - c.left / c.limit : null;
  // Der längste Betrag bestimmt die Schriftgröße für alle vier.
  var texts = [c.day, c.week, c.month, c.total].map(dec2), longest = texts.slice().sort(function (a, b) { return b.length - a.length; })[0];
  texts.forEach(function (s, i) { dots(sums[i].lastChild.firstChild, s, m === 'd' ? 3 : 2, sums[0].clientWidth - (m === 'd' ? 48 : 0), 0, longest); });
  var side = card.lastChild.lastChild;
  lamp(side, p.at === 0 ? '' : !has(c.limit) ? t('nolimit') : t('left', { left: dec2(c.left), limit: dec2(c.limit) }), has(used) ? heat(used) : '');
  side.firstChild.hidden = !has(used);
  // Ohne Limit zählt nur, wann der Wochenbetrag neu beginnt.
  var renew = card.lastChild;
  if (c.reset && !has(c.limit)) {
    setText(renew.firstChild.lastChild, t('weekstart'));
    setText(renew.children[1], moment(c.reset));
  } else setReset(renew, 'limit', c.reset, '');
}

// Kurzform im Dashboard: je Anbieter der Verbrauch der Woche, bei OpenRouter der Betrag. Ist ein
// anderes Fenster fast aufgebraucht, steht es dabei. Nennt ein Anbieter keinen Wochenwert, zeigt
// die Zeile seinen echten Wert unter dem eigenen Namen und sagt das dazu.
var NEARLY = 0.85;
function weekOf(p) { return (p.windows || []).find(function (w) { return /^(1w|7d)$/.test(w.label); }); }
function briefOf(p) {
  var week = weekOf(p), c = p.credit || {}, share = week ? shareOf(week) : null;
  var others = (p.windows || []).filter(function (w) { return w !== week && has(shareOf(w)); });
  var full = others.find(function (w) { return shareOf(w) >= NEARLY; }), last = others[others.length - 1];
  function named(w, more) { return windowName(w.label, true) + more; }
  if (has(share)) return { name: t('week') + (full ? ' · ' + named(full, ' ' + shareText(shareOf(full))) : ''), share: share, text: shareText(share) };
  if (has(c.week)) return { name: t('week'), text: dec2(c.week) + '\u00a0USD' };
  if (week && isOver(week)) return { name: t('week') + ' · ' + t('next'), text: '—' };
  if (last) return { name: named(last, ' · ' + t('noweek')), share: shareOf(last), text: shareText(shareOf(last)) };
  if (has(c.day)) return { name: t('today') + ' · ' + t('noweek'), text: dec2(c.day) + '\u00a0USD' };
  return { name: p.note ? say(p.note) : p.state === 'pending' ? t('query.pending') : say('unreported'), text: '—' };
}
function drawBrief(d) {
  var list = d.usage || [], box = $('brief').querySelector('.cells');
  $('brief').hidden = !list.length;
  box.style.setProperty('--n', list.length);
  if (box.children.length !== list.length) {
    box.replaceChildren.apply(box, list.map(function (p) {
      var cell = el('div', 'cell'), head = el('h3'), row = el('p');
      head.innerHTML = PROVIDERS[p.id][1].replace(/gem-/g, 'mini-'); // eigene Verlaufs-IDs
      head.append(el('span', '', PROVIDERS[p.id][0]));
      row.append(el('span'), el('i', 'pips'), el('b'));
      cell.append(head, row);
      return cell;
    }));
  }
  list.forEach(function (p, i) {
    var cell = box.children[i], row = cell.lastChild, pips = row.children[1], now = briefOf(p);
    cell.className = 'cell' + (p.state === 'old' ? ' old' : '');
    setText(row.firstChild, now.name);
    setText(row.lastChild, now.text);
    row.style.setProperty('--c', has(now.share) ? heat(now.share) : C.text);
    pips.hidden = !has(now.share);
    var n = Math.max(1, Math.round(pips.clientWidth / 7));
    pips.style.setProperty('--on', 100 * lit(now.share, n) / n + '%');
  });
}
