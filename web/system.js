// ---- System: CPU, Kerne und RAM genauer

function sum(list) { return list.reduce(function (a, b) { return a + b; }, 0); }
function known(list) { return list.filter(has); }
// Werte ohne Wiederholung und ohne leere, verbunden zu einem Text.
function distinct(list, glue) {
  return list.filter(function (v, i) { return v && list.indexOf(v) === i; }).join(glue);
}
// Höchstens drei Ziffern, aus 1014 MiB wird 0,99 GiB. Darauf ist die Legende ausgelegt.
function size(v) {
  for (var i = 0, n = v; n >= 1000 && i < 5; i++) n /= 1024;
  return !has(v) ? '—' : joined(i && n < 1 ? dec(n, 2) + ' ' + unit(i) : bytes(v).join(' '));
}
function ghz(v, digits) { return has(v) ? joined(fixed(v, digits) + ' GHz') : '—'; }
function degrees(v, short) { return has(v) ? Math.round(v) + (short ? '°' : '°C') : '—'; }
function warmth(v) { return has(v) ? heat(v / 100) : C.free; }
// Beschriftung und Wert je Zeile, angelegt nur einmal. rows sind [Name, Wert, Farbe].
function facts(dl, rows) {
  while (dl.children.length < rows.length) {
    var row = el('div');
    row.append(el('dt'), el('dd'));
    dl.append(row);
  }
  rows.forEach(function (r, i) {
    var row = dl.children[i];
    setText(row.children[0], r[0]);
    setText(row.children[1], r[1]);
    row.children[1].style.color = r[2] || '';
  });
}

function drawMachine(d) {
  var hw = d.hw, m = d.mem, share = has(m.used) && m.total ? m.used / m.total : null;
  var groups = hw.groups || [], many = sum(groups.map(function (g) { return g.cores.length; }));
  $('system').classList.toggle('lots', many > 32 && mode() === 'd');

  gauge('sys-cpu', has(d.cpu.pct) ? d.cpu.pct / 100 : null, percent(d.cpu.pct), t('load.total'),
    items(t('avg') + ' ' + percent(d.cpu.avg), t('max') + ' ' + percent(d.cpu.peak)), t('since', { time: clock(d.cpu.since) }));
  var model = $('sys-spec').firstChild;
  setText(model, (hw.sockets > 1 ? hw.sockets + ' × ' : '') + (hw.model || '—'));
  model.classList.remove('long');
  model.classList.toggle('long', model.scrollWidth > model.clientWidth);
  facts($('sys-spec').lastChild, [
    [t('cores.title'), items(has(d.cpu.cores) ? String(d.cpu.cores) : '—', t('threads', { n: has(d.cpu.threads) ? d.cpu.threads : '—' }))],
    [t('layout'), groups.length && groups[0].kind ? groups.map(function (g) {
      return joined(g.cores.length + ' ' + g.kind.replace(/^(Cortex|Neoverse)-/, ''));
    }).join(' + ') : hw.uniform ? t('layout.same') : '—'],
    [t('clock'), ghz(d.cpu.ghz, 2)], [t('clock.max'), ghz(hw.max, 1)],
    [t('temp'), degrees(d.temp.now), has(d.temp.now) ? warmth(d.temp.now) : ''],
    ['L1', size(hw.l1)], ['L2', size(hw.l2)], ['L3', size(hw.l3)]
  ]);
  drawCores(d, groups, many);

  gauge('sys-ram', share, percent(share === null ? null : share * 100), t('mem.used', { size: size(m.used) }),
    t('of', { total: size(m.total) }), t('mem.avail', { size: size(m.avail) }));
  drawSplit(m);
  drawModules(d.modules || [], d.board || {});

  var h = d.history, warm = has(d.temp.now) || known(h.temp).length > 0;
  setText($('sys-cputrend').querySelector('.meta'), warm ? t('trend.layers') : items(t('load.now'), t('temp') + ' —'));
  trend('sys-cputrend', h, { name: t('load.now'), vals: h.cpu, now: d.cpu.pct, text: percent(d.cpu.pct), say: function (v) { return pct(v, 1); } },
    warm ? { name: t('temp'), vals: h.temp, now: d.temp.now, text: degrees(d.temp.now), say: function (v) { return has(v) ? dec(v, 1) + ' °C' : '—'; } } : null);
  trend('sys-ramtrend', h, { name: t('ram'), vals: h.ram, now: share === null ? null : share * 100, text: percent(share === null ? null : share * 100), say: function (v) { return pct(v, 1); } }, null);
}

// Jeder Kern ist ein Feld: Säulen sind seine Threads, der Sockel ist seine Temperatur.
// Wie viele Felder in einer Zeile stehen, richtet sich nach Kernen und Breite.
var coreKey = '';
function drawCores(d, groups, many) {
  var card = $('sys-cores'), box = card.querySelector('.groups'), m = mode(), S = m === 'm' ? 4 : m === 'd' && many > 32 ? 12 : 8;
  card.style.setProperty('--c', has(d.cpu.pct) ? heat(d.cpu.pct / 100) : C.free);
  setText(card.querySelector('.meta'), items(t('hint.thread'), t('hint.temp')));
  var key = JSON.stringify(groups.map(function (g) { return [g.kind].concat(g.cores.map(function (c) { return c.threads.length; })); }));
  if (key !== coreKey) {
    coreKey = key;
    endHover();
    box.replaceChildren.apply(box, groups.map(function (g) {
      var group = el('div', 'group'), head = el('p'), grid = el('div', 'grid');
      head.append(el('b'), el('span'));
      g.cores.forEach(function (c) {
        var cell = el('div', 'core'), top = el('p', 'top'), pit = el('div', 'pit'), loads = el('p', 'loads');
        top.append(el('span'), el('span'));
        c.threads.forEach(function () { loads.append(el('span')); });
        cell.cv = el('canvas', 'plot');
        cell.cv.setAttribute('aria-hidden', 'true');
        bindHover(cell.cv);
        watcher.observe(cell.cv);
        pit.append(cell.cv);
        cell.append(top, pit, loads, el('p'));
        grid.append(cell);
      });
      group.append(head, grid);
      return group;
    }));
  }
  var plans = groups.map(function (g) {
    var n = g.cores.length, most = Math.max.apply(null, g.cores.map(function (c) { return c.threads.length; }));
    // Bei Hybrid-CPUs und wenigen Kernen bekommt jeder Thread ein Feld, sonst jeder Kern.
    var span = n <= 4 && !g.kind ? S / 4 : (n <= 8 && m !== 'm') || g.kind ? Math.min(most, S / 2) : 1;
    var rows = Math.ceil(n / Math.floor(S / span));
    return { most: most, rows: rows, per: Math.ceil(n / rows) };
  });
  var single = sum(plans.map(function (p) { return p.rows; })) === 1, tall = m === 'm' ? (single ? 66 : 46) : single ? 118 : 50, count = 0;
  groups.forEach(function (g, i) {
    var p = plans[i], group = box.children[i], grid = group.lastChild, letters = /^(P|E|LP)$/.test(g.kind);
    var threads = sum(g.cores.map(function (c) { return c.threads.length; }));
    group.firstChild.firstChild.hidden = !g.kind;
    setText(group.firstChild.firstChild, letters ? t('kind', { kind: g.kind }) : g.kind);
    setText(group.firstChild.lastChild, items(has(d.cpu.cores) ? t('cores', { n: g.cores.length }) : t('cores', { n: '—' }),
      t('threads', { n: threads }), has(g.max) ? t('clock.upto', { ghz: ghz(g.max, 1) }) : t('clock') + ' —'));
    grid.style.gridTemplateColumns = 'repeat(' + p.per + ',minmax(0,1fr))';
    var w = grid.clientWidth / p.per, names = g.cores.map(function (c, k) {
      count++;
      return has(d.cpu.cores) ? (letters ? g.kind + (k + 1) : 'C' + count) : 'T' + c.threads[0].id;
    });
    var short = w < 24 + (5 * names[names.length - 1].length + 27) * P;
    g.cores.forEach(function (c, k) { drawCore(grid.children[k], c, names[k], w, tall, short, k % p.per === 0); });
  });
}
function drawCore(cell, c, name, w, tall, short, first) {
  var T = c.threads.length, single = tall > 100, slot = Math.min(single ? 124 : 92, 0.94 * w / T), rx = T > 1 ? Math.min(single ? 34 : 20, slot * 0.31) : Math.min(single ? 34 : 20, w * 0.2);
  var loads = c.threads.map(function (th) { return th.load; }), top = cell.children[0], pit = cell.children[1], row = cell.children[2];
  cell.classList.toggle('first', first);
  cell.now = c;
  setText(top.children[0], name);
  setText(top.children[1], degrees(c.temp, short));
  top.children[1].style.color = has(c.temp) ? warmth(c.temp) : '';
  // Haben nicht alle Threads Platz für "100%", steht dort das Mittel des Kerns.
  var each = T === 1 || slot >= 21 * P, mean = known(loads).length ? sum(known(loads)) / known(loads).length : null;
  loads.forEach(function (v, i) {
    row.children[i].hidden = !each && i > 0;
    row.children[i].style.width = each && T > 1 ? slot + 'px' : '';
    setText(row.children[i], percent(each ? v : mean));
  });
  setText(cell.lastChild, ghz(known(c.threads.map(function (th) { return th.ghz; })).reduce(function (a, b) { return a === null || b > a ? b : a; }, null), 1));
  pit.style.height = tall + 26 + 'px';
  paint(cell.cv, [loads.map(function (v) { return has(v) ? Math.round(v) : '-'; }), has(c.temp) ? Math.round(c.temp) : '-', tall].join(), function (pen, w) {
    var mid = w / 2, base = tall + 7, x0 = mid - (T - 1) / 2 * slot;
    plate(pen, mid, base, Math.min(w / 2 - (w < 84 ? 5 : 8), T > 1 ? (T - 1) / 2 * slot + rx + 10 : rx + 15), c.temp);
    loads.forEach(function (v, i) { pillar(pen, x0 + i * slot, base, rx, tall, v); });
    cell.cv.plot = {
      x0: x0, pitch: slot, n: T, top: 2, base: base,
      time: function () { return items(name, t('temp') + ' ' + degrees(cell.now.temp)); },
      rows: function (k) {
        var th = cell.now.threads[k];
        return [[has(th.load) ? heat(th.load / 100) : C.free, pct(th.load, 1), t('thread', { n: th.id })], ['transparent', ghz(th.ghz, 2), t('clock')]];
      }
    };
  });
}
function around(n, cx, cy, rx, ry, fn) {
  for (var i = 0; i < n; i++) {
    var a = 2 * Math.PI * i / n;
    fn(cx + rx * Math.cos(a), cy + ry * Math.sin(a), (1 + Math.sin(a)) / 2);
  }
}
function plate(pen, cx, cy, rx, temp) {
  var color = warmth(temp), ry = Math.max(8, Math.min(14, rx * 0.2)), n = Math.round(rx * 0.62);
  [2, 1, 0].forEach(function (layer) {
    around(n, cx, cy, rx, ry, function (x, y, d) { pen.dot(x, y + layer * 3.6, 0.7 + 1.5 * d, color, [1, 0.6, 0.3][layer] * (0.45 + 0.55 * d)); });
    pen.flush();
  });
  around(Math.round(n * 0.8), cx, cy, rx * 0.8, ry * 0.72, function (x, y) { pen.dot(x, y, 0.65, color, 0.7); });
  pen.flush();
}
function pillar(pen, cx, bottom, rx, tall, load) {
  var ry = Math.max(3, rx * 0.27), n = rx < 13 ? 14 : rx > 24 ? 28 : 18, z = rx > 24 ? 1.3 : 1, rows = Math.round(tall / 5.2), step = tall / rows;
  var share = has(load) ? clamp(load / 100) : 0, color = heat(share), level = bottom - share * tall;
  function wall(front) {
    for (var j = 0; j <= rows; j++) {
      var full = share > 0 && j <= share * rows + 0.001;
      around(n, cx, bottom - j * step, rx, ry, function (x, y, d) {
        if ((d >= 0.499) !== front) return;
        if (full) pen.dot(x, y, z * (0.7 + 1.1 * d), color, front ? Math.min(1, 0.55 + 0.5 * d) : 0.4);
        else pen.dot(x, y, 0.55 + 0.5 * d, C.free, front ? 0.5 + 0.5 * d : 0.6);
      });
    }
    pen.flush();
  }
  wall(false);
  if (share > 0) {
    [[n + 4, 0.84], [Math.round(n * 0.7), 0.5]].forEach(function (r) {
      around(r[0], cx, level, rx * r[1], ry * r[1], function (x, y) { pen.dot(x, y, 1.05, color); });
    });
    pen.dot(cx, level, 1.1, color);
    pen.flush();
  }
  wall(true);
}

// Verlauf einer Größe als Punktgelände, dahinter wahlweise eine zweite. Deren Achse
// steht rechts außerhalb beider Kurven, damit keine Kurve sie überdecken kann.
// front und back sind {name, vals, now, text, say}.
function trend(id, h, front, back) {
  var card = $(id), cv = card.querySelector('.plot'), head = headOf(card), phone = mode() === 'm';
  card.style.setProperty('--c', has(front.now) ? heat(front.now / 100) : C.free);
  cv.setAttribute('aria-label', [card.querySelector('h2 span').textContent, front.name + ' ' + front.text].concat(back ? back.name + ' ' + back.text : []).join(', '));
  paint(cv, [h.now, head, !!back], function (pen, w, ht) {
    var slim = phone || w < 500, shift = back ? (slim ? 21 : 56) : slim ? 14 : 40, i, j, x;
    var x0 = slim ? pen.width('100%') + 26 : 79, end = slim ? 25 : back ? 70 : 55, base = ht - (slim ? 45 : 52), top = head + (slim ? 22 : 26);
    var n = Math.round((w - x0 - end) / (slim ? 7 : 9.5)) + 1, gap = back ? Math.min(74, (base - top) * 0.36) : 0;
    var a = columns(h, front.vals, n), b = back && columns(h, back.vals, n);
    var f = { x: x0, pitch: (w - x0 - end) / (n - 1), base: base, tall: base - top - gap, row: slim ? 6 : 7, min: 0.6, max: slim ? 2 : 2.5, crest: slim ? 2.6 : 3.1, glow: [] };
    if (back) {
      var g = { x: x0 + shift, pitch: (w - x0 - end - 2 * shift) / (n - 1), base: base - Math.min(gap, 60), row: slim ? 4.2 : 4.9, min: 0.4, max: 1.35, crest: slim ? 1.6 : 1.8, glow: [] };
      g.tall = g.base - top;
      if (!slim) {
        for (i = 0; i <= 16; i++) pen.dot(w - end + 16, g.base - g.tall * i / 16, 0.75, heat(i / 16), 0.9);
        [0, 0.5, 1].forEach(function (s) {
          for (x = g.x; x < w - end + 10; x += 8) pen.dot(x, g.base - g.tall * s, 0.6, C.free, 0.7);
          if (s !== 0.5 || g.tall > 22 * P) pen.text(w - end + 23, g.base - g.tall * s, s * 100 + '°', 'left');
        });
        pen.flush();
      }
      terrain(pen, b, g);
      pen.flush();
      halo(pen, g.glow, 3.6);
    }
    var rows = slim ? 7 : 9, count = Math.round((w - x0 - end + 26) / (slim ? 7.5 : 17));
    for (i = rows - 1; i >= 0; i--) {
      var inset = i * shift / 8, left = x0 - 13 + inset, right = w - end + 13 - inset;
      for (j = 0; j <= count; j++) pen.dot(left + (right - left) * j / count, base + (slim ? 13 : 17) - i * (slim ? 7 : 8.5), (slim ? 2 : 2.4) - i * 0.17, C.free, 1 - i * 0.07);
    }
    pen.flush();
    terrain(pen, a, f);
    pen.flush();
    halo(pen, f.glow, 2 * f.crest);
    for (x = x0, i = 0; x <= w - end + 1; x += 11, i++) {
      var v = a[Math.min(n - 1, Math.round((x - x0) / f.pitch))];
      if (v === null) continue;
      v = clamp(v / 100);
      if (i % 2) pen.dot(x, base + 10 - 20 * v, slim ? 4.4 : 5, heat(v * 0.4), 0.2);
      else pen.dot(x, base + 7 - 0.4 * f.tall * v, slim ? 2.8 : 3.5, heat(v * 0.6), 0.4);
    }
    pen.flush();
    for (i = 0; i <= 16; i++) pen.dot(x0 - 9, base - f.tall * i / 16, slim ? 1 : 1.3, heat(i / 16));
    [0, 0.5, 1].forEach(function (s) {
      if (s !== 0.5 || f.tall > 22 * P) pen.text(x0 - 15, base - f.tall * s, s * 100 + '%', 'right');
    });
    timeAxis(pen, h, x0 - 13, w - end + 13, ht - (slim ? 12 : 16), slim ? 3 : 5);
    var ends = [[a, f, front.name, front.now, 26, 4.6, front.text]];
    if (back) ends.unshift([b, g, back.name, back.now, 24, 2.4, back.text]);
    if (!phone) flags(pen, head, ends);
    else {
      ends.forEach(function (e) {
        var v = e[0][n - 1], at = e[1];
        if (v === null) return;
        pen.dot(at.x + (n - 1) * at.pitch, at.base - clamp(v / 100) * at.tall, 7, heat(v / 100), 0.35);
        pen.flush();
        pen.dot(at.x + (n - 1) * at.pitch, at.base - clamp(v / 100) * at.tall, 4, heat(v / 100));
        pen.flush();
      });
    }
    cv.plot = {
      x0: x0, pitch: f.pitch, n: n, top: base - f.tall, base: base + 12, time: timeOf(h, n),
      rows: function (k) {
        var list = [[a, front]].concat(back ? [[b, back]] : []);
        return list.every(function (r) { return r[0][k] === null; }) ? null : list.map(function (r) {
          return [warmth(r[0][k]), r[1].say(r[0][k]), r[1].name];
        });
      }
    };
  });
}

// Aufteilung des RAM als liegende Röhre mit Legende. "Used" ist gesamt minus
// verfügbar und deshalb nicht die Summe der Teile.
function drawSplit(m) {
  var card = $('sys-split'), cv = card.querySelector('.plot'), dl = card.querySelector('dl');
  var parts = [['apps', m.apps, 's0'], ['shared', m.shared, 's3'], ['cache', m.cache, 's2'], ['buffers', m.buffers, 's1'], ['free', m.free, 'free']];
  setText(card.querySelector('.meta'), t('of', { total: size(m.total) }));
  if (!dl.firstChild) {
    parts.concat([['inuse']]).forEach(function (p) {
      var row = el('div'), name = el('dt'), led = el('i', 'led');
      if (p[2]) { led.style.setProperty('--c', 'var(--' + p[2] + ')'); row.append(led); }
      row.append(name, el('dd'));
      dl.append(row);
    });
  }
  var widest = 0;
  ruler.font = 10 * P + 'px ' + FONT;
  parts.concat([['inuse', m.used]]).forEach(function (p, i) {
    var name = t('mem.' + p[0]), row = dl.children[i];
    widest = Math.max(widest, ruler.measureText(name + ' 99,9 ' + unit(2)).width + 14);
    setText(row.querySelector('dt'), name);
    setText(row.lastChild, size(p[1]));
  });
  card.classList.toggle('single', 2 * widest + (mode() === 'm' ? 14 : 24) > card.clientWidth - 28);

  // Ohne vollständige Angaben bleibt die Röhre leer.
  var whole = m.total > 0 && parts.every(function (p) { return has(p[1]); }), upto = 0;
  var ends = parts.map(function (p) { return whole ? (upto += p[1]) / m.total : 0; });
  paint(cv, ends.map(function (v) { return Math.round(v * 400); }).join(), function (pen, w, h) {
    pipe(pen, w, h, function (n) {
      return Array.from({ length: n }, function (_, i) {
        for (var k = 0; k < 4 && (i + 0.5) / n > ends[k]; k++);
        return C[parts[k][2]];
      });
    });
  });

  var swap = card.querySelector('.swap'), pips = swap.children[1], used = m.swapTotal > 0 && has(m.swapUsed) ? m.swapUsed / m.swapTotal : null;
  setText(swap.lastChild, used !== null ? usage(m.swapUsed, m.swapTotal) : m.swapTotal === 0 ? t('swap.none') : '—');
  swap.style.setProperty('--c', used === null ? C.free : heat(used));
  var n = Math.max(1, Math.round(pips.clientWidth / 7));
  pips.style.setProperty('--on', 100 * lit(used, n) / n + '%');
}

// Liegende Röhre aus Punktspalten, colors(n) liefert deren n Farben. C.free steht für
// leer und bekommt kleinere Punkte.
function pipe(pen, w, h, colors) {
  var flat = 5, r = 14, n = Math.round((w - 2 * flat - 4) / 6), pitch = (w - 2 * flat - 4) / n;
  colors(n + 1).forEach(function (color, i) {
    for (var j = 0; j <= 5; j++) {
      var a = (j / 5 - 0.5) * Math.PI, d = Math.cos(a);
      pen.dot(2 + i * pitch + flat * d, h / 2 + r * Math.sin(a), color === C.free ? 0.7 + 0.8 * d : 0.9 + 1.5 * d, color, 0.55 + 0.45 * d);
    }
  });
}

// Oben Größe, Typ und laufender Takt, darunter die Timings. Dann ein Bild je Modul und
// die Einzelheiten. Ohne Angaben vom System stehen dort zwei leere Umrisse.
function drawModules(list, board) {
  var card = $('sys-modules'), box = card.querySelector('.mods'), lines = card.querySelectorAll(':scope>p'), dl = card.querySelector('dl'), n = list.length;
  // Sind die Module verschieden, stehen alle Werte da, auch ein fehlender.
  function mix(key, say, after) {
    var seen = list.map(function (m) { return m[key] ? joined(say ? say(m[key]) : String(m[key])) : '—'; });
    var text = distinct(seen, '\u00a0/ ') || '—';
    return text === '—' ? text : text + (after || '');
  }
  var sizes = list.map(function (m) { return m.size; }).filter(function (v, i, all) { return all.indexOf(v) === i; });
  var ecc = n && list.every(function (m) { return m.ecc; }) ? ' ECC' : '', clockNow = mix('speed', null, '\u00a0MT/s');
  setText(lines[0], n ? items(size(sum(list.map(function (m) { return m.size; }))), mix('type') + ecc, clockNow === '—' ? t('clock') + ' —' : clockNow)
    : items(t('mods.size') + ' —', t('mods.type') + ' —', t('clock') + ' —'));
  // Aktive Timings aus dem Speichercontroller haben Vorrang. Ohne sie bleibt das Profil,
  // das nur sagt, was ein Modul über sich angibt.
  var active = board.active || [], timings = active.length ? active : board.timings || [], notes = [];
  setText(lines[1], !timings.length ? t('mods.timings') + ' —' : timings.map(function (p) {
    return items((timings.length > 1 ? p.count + ' × ' : '') + [p.cl, p.rcd, p.rp, p.ras].join('-'),
      active.length ? t('mods.active') : t('mods.profile', { rate: p.speed + ' MT/s' }));
  }).join('\n'));
  if (!n) notes.push(t('mods.none'));
  else if (active.length) {
    if (active.length > 1) notes.push(t('mods.split'));
    if (active[0].type === 'LPDDR5') notes.push(t('mods.wck'));
  } else if (timings.length) notes.push(t('mods.passive'));
  lines[2].hidden = !notes.length;
  setText(lines[2], notes.join('\n'));

  facts(dl, [
    [t('modules'), sizes.map(function (s) { return joined(list.filter(function (m) { return m.size === s; }).length + ' × ' + size(s)); }).join(' + ') || '—'],
    [t('mods.form'), mix('form', t)],
    [t('clock'), clockNow], [t('clock.max'), mix('rated', null, '\u00a0MT/s')],
    [t('mods.maker'), mix('maker')], [t('mods.volt'), mix('volt', function (v) { return dec(v, 3); }, '\u00a0V')],
    [t('mods.ranks'), mix('ranks')], [t('mods.channels'), has(board.channels) ? String(board.channels) : '—'],
    [t('mods.slots'), has(board.slots) ? t('mods.filled', { n: board.filled, all: board.slots }) : '—']
  ]);
  ruler.font = 10 * P + 'px ' + FONT;
  var half = (card.clientWidth - 28 - (mode() === 'm' ? 14 : 24)) / 2;
  Array.from(dl.children).forEach(function (row) {
    row.className = ruler.measureText(row.textContent).width + 10 > half ? 'wide' : '';
  });

  var count = n || 2, per = Math.max(2, Math.ceil(count / Math.ceil(count / 8)));
  if (box.children.length !== count) {
    box.replaceChildren.apply(box, Array.from({ length: count }, function () {
      var cell = el('div', 'mod'), pit = el('div', 'pit');
      cell.cv = el('canvas', 'plot');
      cell.cv.setAttribute('aria-hidden', 'true');
      watcher.observe(cell.cv);
      pit.append(cell.cv);
      pit.style.height = '56px';
      cell.append(pit, el('p'));
      return cell;
    }));
  }
  box.style.gridTemplateColumns = 'repeat(' + per + ',minmax(0,1fr))';
  Array.from(box.children).forEach(function (cell, i) {
    var m = list[i], wide = Math.min(box.clientWidth / per - 12, 190), cols = Math.floor((wide - 5) / 5);
    setText(cell.lastChild, m ? m.slot : '—');
    cell.lastChild.style.width = 5 * cols + 4 + 'px';
    paint(cell.cv, [!!m, cols].join(), function (pen) { chip(pen, cols, !!m); });
  });
}
function chip(pen, cols, real) {
  var rows = 8, color = real ? C.accent : C.free, c, q;
  [[5, -5, 0.6, 0.35], [2.5, -2.5, 0.9, 0.55]].forEach(function (s) {
    for (c = 0; c <= cols; c++) {
      for (q = 0; q <= rows; q++) if (c === cols || !q || !c) pen.dot(2 + 5 * c + s[0], 8 + 5 * q + s[1], s[2], color, s[3]);
    }
    pen.flush();
  });
  for (c = 0; c <= cols; c++) {
    for (q = 0; q <= rows; q++) {
      var x = 2 + 5 * c, y = 8 + 5 * q;
      if (q === rows) { if (c % 2 === 0 || !real) pen.dot(x, y, 1.9, real ? C.g3 : C.free); }
      else if (!c || c === cols || !q) pen.dot(x, y, 1.5, color);
      else if (real && c > 1 && c < cols - 1 && q > 1 && q < rows - 1 && (cols < 12 || c % 5 !== 1)) pen.dot(x, y, 1.9, color, 0.75);
    }
  }
}
