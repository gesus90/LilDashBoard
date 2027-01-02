// ---- Verläufe

// Unterkante der Kopfzeile, die auf schmalen Karten zweizeilig wird.
function headOf(card) { return card.querySelector('.bar').offsetHeight; }

// Verteilt die Zeitabschnitte des Servers auf n Punktspalten. Die Spalten
// liegen auf festen Zeitgrenzen, dadurch flimmert beim Weiterlaufen nichts.
function columns(h, vals, n) {
  var width = h.window / n, last = Math.floor(h.now / width);
  var sum = new Array(n).fill(0), count = new Array(n).fill(0);
  vals.forEach(function (v, i) {
    if (v === null) return;
    var k = Math.min(n - 1, n - 1 - last + Math.floor((h.start + (i + 0.5) * h.step) / width));
    if (k >= 0) { sum[k] += v; count[k]++; }
  });
  return sum.map(function (s, k) {
    if (count[k]) return s / count[k];
    var i = Math.floor((columnTime(h, n, k) - h.start) / h.step), v = vals[Math.min(i, vals.length - 1)];
    return has(v) ? v : null;
  });
}
function columnTime(h, n, k) {
  var width = h.window / n;
  return (Math.floor(h.now / width) - (n - 1 - k) + 0.5) * width;
}
function timeAxis(pen, h, x0, x1, y, ticks) {
  while (ticks > 2 && ticks * (pen.width(clock(h.now)) + 4 * P) > x1 - x0) ticks = (ticks + 1) / 2;
  for (var i = 0; i < ticks; i++) {
    var share = i / (ticks - 1);
    pen.text(x0 + share * (x1 - x0), y, clock(h.now - h.window * (1 - share)), i === 0 ? 'left' : i === ticks - 1 ? 'right' : 'center');
  }
}
function timeOf(h, n) {
  return function (k) { return clock(columnTime(h, n, k), h.window <= 480000); };
}

// Ein Punktgelände: Säulen, die vom Boden zum Kamm wachsen, darauf der Kamm.
// Beide folgen in der Farbe der Höhe, also der Auslastung.
function terrain(pen, cols, g) {
  var i, y, t, a, b, n, j, v, top, count = 0;
  cols.forEach(function (v, k) {
    if (v === null) return;
    top = g.base - clamp(v / 100) * g.tall;
    for (y = g.base; y > top + g.crest; y -= g.row) {
      t = (g.base - y) / (g.base - top);
      pen.dot(g.x + k * g.pitch, y, g.min + (g.max - g.min) * t, heat((g.base - y) / g.tall), 0.4 + 0.45 * t);
    }
  });
  pen.flush();
  for (i = 0; i < cols.length; i++) {
    if (cols[i] === null) continue;
    a = cols[i];
    b = i + 1 < cols.length && cols[i + 1] !== null ? cols[i + 1] : null;
    n = b === null ? 1 : Math.max(2, Math.ceil(Math.hypot(g.pitch, (b - a) / 100 * g.tall) / (g.crest * 1.7)));
    for (j = 0; j < n; j++) {
      v = clamp((b === null ? a : a + (b - a) * j / n) / 100);
      y = g.base - v * g.tall;
      if (count++ % 5 === 0) g.glow.push([g.x + (i + j / n) * g.pitch, y, v]);
      pen.dot(g.x + (i + j / n) * g.pitch, y, g.crest, heat(v));
    }
  }
}
function halo(pen, glow, r) {
  glow.forEach(function (p) { pen.dot(p[0], p[1], r, heat(p[2]), 0.1); });
  pen.flush();
}

// Kapseln mit dem aktuellen Wert über dem Ende der Kurven. Jede ist [Spalten, Lage,
// Name, Wert, Abstand, Punktgröße, Text], die hintere zuerst.
function flags(pen, head, list) {
  var ends = [], r = 5.5 * P + 2;
  list.forEach(function (p) {
    var end = p[0][p[0].length - 1];
    if (end === null || !has(p[3])) return;
    var x = p[1].x + (p[0].length - 1) * p[1].pitch, y = p[1].base - clamp(end / 100) * p[1].tall, up = Math.max(head + r + 2, y - p[4]);
    // Liegen beide Kapseln auf einer Höhe, rückt die vordere nach unten.
    if (ends.length && Math.abs(up - ends[0]) < 2 * r + 3) up = ends[0] + 2 * r + 4;
    ends.push(up);
    for (var q = Math.min(y, up); q < Math.max(y, up); q += 4) pen.dot(x, q, 0.9, heat(p[3] / 100));
    pen.dot(x, y, p[5] + 0.4, heat(end / 100));
    pen.dot(x, up, 10, heat(p[3] / 100), 0.35);
    pen.flush();
    pen.dot(x, up, 6, heat(p[3] / 100));
    pen.flush();
    pen.pill(x - 14, up, p[2] + ' ' + p[6], heat(p[3] / 100), r);
  });
}

function drawHistory(d) {
  var h = d.history, card = $('history'), cv = card.querySelector('.plot'), m = mode();
  card.style.setProperty('--c', has(d.cpu.pct) ? heat(d.cpu.pct / 100) : C.free);
  var ramNow = d.mem.total && has(d.mem.used) ? 100 * d.mem.used / d.mem.total : null;
  cv.setAttribute('aria-label', t('history', { cpu: pct(d.cpu.pct), ram: pct(ramNow) }));

  if (design === 'synchro') {
    syncHistory(d, ramNow);
    return;
  }
  var head = headOf(card);
  paint(cv, [h.now, head], function (pen, w, ht) {
    var phone = m === 'm', k = ht / 352, i, j, x, y;
    var f = phone ? { x: pen.width('100%') + 24, end: 25, base: ht - 47, top: ht * 0.404, shift: 21, rbase: ht * 0.6, rtop: ht * 0.25 }
      : { x: 79, end: 55, base: ht - 59, top: ht * 0.38, shift: 56, rbase: ht * 0.584, rtop: ht * 0.198 };
    var n = Math.round((w - f.x - f.end) / (phone ? 7 : 9.5)) + 1;
    var cpu = columns(h, h.cpu, n), ram = columns(h, h.ram, n);
    var front = { x: f.x, pitch: (w - f.x - f.end) / (n - 1), base: f.base, tall: f.base - f.top, row: phone ? 6.5 : 8, min: 0.6, max: phone ? 2.1 : 2.6, crest: phone ? 2.8 : 3.2, glow: [] };
    var back = { x: f.x + f.shift, pitch: (w - f.x - f.end - 2 * f.shift) / (n - 1), base: f.rbase, tall: f.rbase - f.rtop, row: phone ? 4.2 : 4.9, min: 0.4, max: 1.35, crest: phone ? 1.6 : 1.8, glow: [] };
    var bx1 = back.x + (n - 1) * back.pitch;

    // Ganz hinten ein feines Punktgewebe ohne Messwert, nur für die Tiefe.
    for (i = 0; i < 6; i++) {
      for (x = back.x + 20; x <= bx1 - 24; x += 8.2) {
        y = (52 + i * 11 + 13 * Math.sin((x - back.x) / (w * 0.08) + i * 0.6)) * (phone ? 0.9 : k);
        pen.dot(x, y + (phone ? head - 26 : 0), 0.55, C.free, 0.95);
      }
    }
    pen.flush();

    terrain(pen, ram, back);
    pen.flush();
    halo(pen, back.glow, 3.6);

    // Boden in Fluchtperspektive, vorn große und hinten kleine Punkte.
    var rows = 13, gap = (phone ? 7.7 : 11.2 * k), count = Math.round((w - f.x - f.end + 26) / (phone ? 7.5 : 17));
    for (i = rows - 1; i >= 0; i--) {
      var inset = i * f.shift / 8, left = f.x - 13 + inset, right = w - f.end + 13 - inset;
      for (j = 0; j <= count; j++) {
        pen.dot(left + (right - left) * j / count, f.base + (phone ? 15 : 20.7) - i * gap, (phone ? 2.1 : 2.4) - i * 0.14, C.free, 1 - i * 0.055);
      }
    }
    pen.flush();

    terrain(pen, cpu, front);
    pen.flush();
    halo(pen, front.glow, 6.4);

    // Vorderste Schicht: große durchscheinende Punkte, die der CPU leicht folgen.
    for (x = front.x, i = 0; x <= w - f.end + 1; x += 11, i++) {
      var v = cpu[Math.min(n - 1, Math.round((x - front.x) / front.pitch))];
      if (v === null) continue;
      v = clamp(v / 100);
      if (i % 2) pen.dot(x, f.base + 12 - 20 * v * k, phone ? 4.6 : 5, heat(v * 0.4), 0.22);
      else pen.dot(x, f.base + 9 - 55 * v * k, phone ? 3 : 3.5, heat(v * 0.6), 0.4);
    }
    pen.flush();

    // Achsen: die Punkte zeigen zugleich die Farbskala.
    for (i = 0; i <= 16; i++) {
      pen.dot(front.x - 9, front.base - front.tall * i / 16, phone ? 1 : 1.3, heat(i / 16));
      pen.dot(back.x - 7.5, back.base - back.tall * i / 16, 0.75, heat(i / 16), 0.85);
    }
    [0, 0.5, 1].forEach(function (s) {
      pen.text(front.x - 15, front.base - front.tall * s, s * 100 + '%', 'right');
      if (!phone) pen.text(back.x - 14, back.base - back.tall * s, s * 100 + '%', 'right', C.muted, true);
    });
    timeAxis(pen, h, f.x - 13, w - f.end + 13, ht - (phone ? 13 : 19), phone ? 3 : 5);

    if (!phone) {
      flags(pen, head, [[ram, back, t('ram'), ramNow, 30, 2.8, pct(ramNow)], [cpu, front, t('cpu'), d.cpu.pct, 52, 5, pct(d.cpu.pct)]]);
    }
    cv.plot = {
      x0: front.x, pitch: front.pitch, n: n, top: front.base - front.tall, base: front.base + 12, time: timeOf(h, n),
      rows: function (k) {
        return cpu[k] === null && ram[k] === null ? null : [[t('cpu'), cpu[k]], [t('ram'), ram[k]]].map(function (r) {
          return [r[1] === null ? C.free : heat(r[1] / 100), pct(r[1], 1), r[0]];
        });
      }
    };
  });
}

// Zwei verwobene Wellen. Jede besteht aus Punktlagen: hinten fein und nach
// oben versetzt, vorn groß auf dem Messwert. An Kreuzungen wechselt, wer vorn liegt.
var ECHO = [[-11, -26, 0.65, 6, 0.6], [-7, -16, 0.9, 5, 0.6], [-3, -8, 1.4, 2, 0.75]];
function weave(id, h, va, vb, names, known) {
  var cv = $(id).querySelector('.plot'), head = headOf($(id));
  paint(cv, [h.now, head], function (pen, w, ht) {
    var x0 = pen.width('0000') + 24, x1 = w - 22, base = ht - 33, top = head + 12, tall = base - top, half = 3.25, row = 5.1;
    var n = Math.floor((x1 - x0) / (2 * half)) + 1, pitch = (x1 - x0) / (n - 1);
    var a = columns(h, va, n), b = columns(h, vb, n), scale = rateScale(Math.max(peak(a), peak(b)));
    var ca = id === 'network' ? C.s0 : C.s2, cb = id === 'network' ? C.s1 : C.s3;
    half = pitch / 2;
    [0, 0.5, 1].forEach(function (s) {
      for (var x = x0; x <= x1; x += 8) pen.dot(x, base - s * tall, 0.6, C.free, 0.6);
      if (known && (s !== 0.5 || tall > 20 * P)) pen.text(x0 - 10, base - s * tall, scale.tick(s), 'right');
    });
    pen.flush();

    function level(cols, c) { // Höhe an halben Spalten, linear zwischen Nachbarn
      var i = c >> 1, v = cols[i];
      if (v === undefined || v === null) return null;
      if (c % 2) { if (!has(cols[i + 1])) return null; v = (v + cols[i + 1]) / 2; }
      return base - clamp(v / scale.max) * tall;
    }
    function snap(y, c, step) { // Wabenraster: ungerade Spalten liegen eine halbe Reihe höher
      var off = c % 2 ? step : 0;
      return base - off - Math.round((base - off - y) / (2 * step)) * 2 * step;
    }
    ECHO.forEach(function (e) {
      [[b, cb], [a, ca]].forEach(function (s) {
        for (var c = 0; c < 2 * n - 1; c++) {
          var y = level(s[0], c), j;
          if (y === null) continue;
          y = snap(y + e[1], c, row / 2);
          for (j = 0; j < e[3]; j++) {
            if (y + j * row > head + 2 && c * half + e[0] > -3) pen.dot(x0 + c * half + e[0], y + j * row, e[2], s[1], e[4] * (0.5 + 0.5 * (j + 1) / e[3]));
          }
        }
      });
      pen.flush();
    });

    var over = [], sign = 0, first = true;
    for (var c = 0; c < 2 * n - 1; c++) {
      var ya = level(a, c), yb = level(b, c);
      var now = ya === null || yb === null ? sign : Math.sign(yb - ya) || sign;
      if (sign && now !== sign) first = !first;
      sign = now;
      over[c] = first;
    }
    [false, true].forEach(function (front) {
      for (var c = 0; c < 2 * n - 1; c++) {
        var useA = over[c] === front, y = level(useA ? a : b, c), color = useA ? ca : cb, x = x0 + c * half;
        if (y === null) continue;
        y = snap(y, c, row);
        pen.dot(x, y, 2.9, color);
        if (y - 2 * row > head + 2) pen.dot(x, y - 2 * row, 1.9, color, 0.75);
        if (y + 2 * row < base + 3) pen.dot(x, y + 2 * row, 1.6, color, 0.65);
      }
      pen.flush();
    });
    for (c = 0; c < 2 * n - 1; c += 5) {
      ya = level(a, c); yb = level(b, c);
      if (ya !== null) pen.dot(x0 + c * half - 3, Math.min(base + 5, ya + 9), c % 2 ? 3 : 4.3, ca, 0.22);
      if (yb !== null) pen.dot(x0 + c * half + 3, Math.min(base + 5, yb + 9), c % 2 ? 4.3 : 3, cb, 0.22);
    }
    pen.flush();
    timeAxis(pen, h, x0, w - 14, ht - 12, 3);
    if (known) pen.text(x0 - 10 + 5 * P, top, scale.unit, 'left', C.muted, true);
    cv.plot = {
      x0: x0, pitch: pitch, n: n, top: top, base: base, time: timeOf(h, n),
      rows: function (k) {
        return a[k] === null ? null : [[ca, rate(a[k]), names[0]], [cb, rate(b[k] || 0), names[1]]];
      }
    };
  });
}
// Die Werte stehen rechts vom Titel, wenn dort auch vierstellige Platz haben, sonst
// in beiden Karten darunter. Nach den aktuellen Werten darf sich das nicht richten,
// sonst spränge die Seite beim Aktualisieren.
function stackRates(cards) {
  ruler.font = 10 * P + 'px ' + FONT;
  var need = cards.map(function (c) {
    var s = c[2] + c[0] + ' 1023' + c[1] + ' 1023 ' + unit(2) + '/s';
    return ruler.measureText(s).width + 23 * P + 14; // dazu Icon und Abstände
  });
  document.querySelectorAll('.rate').forEach(function (card) {
    card.classList.toggle('stacked', Math.max.apply(null, need) > card.clientWidth - 28);
  });
}
function rates(id, h, va, vb, now, marks, names) {
  var known = has(now[0]) && has(now[1]), p = known ? ratePair(now[0], now[1]) : null, m = $(id).querySelector('.meta');
  var text = known ? [marks[0] + ' ' + p[0], marks[1] + ' ' + p[1] + ' ' + p[2]] : ['—', ''];
  if (m.children.length !== 2) m.replaceChildren(el('span', 'a'), el('span', 'b'));
  for (var i = 0; i < 2; i++) {
    var part = m.children[i];
    if (known && design === 'synchro') {
      if (!part.children.length) part.replaceChildren(el('b'), el('small'));
      setText(part.firstChild, marks[i] + ' ' + p[i]);
      setText(part.lastChild, ' ' + p[2]);
    } else if (part.children.length || part.textContent !== text[i]) part.textContent = text[i];
  }
  setText($(id).querySelector('h2 span'), names[2]);
  $(id).querySelector('.plot').setAttribute('aria-label',
    names[2] + ', ' + (known ? names[0] + ' ' + rate(now[0]) + ', ' + names[1] + ' ' + rate(now[1]) : t('nodata')));
  if (design === 'synchro') {
    syncPlot($(id), h, h.window, [
      [va, id === 'network' ? C.g0 : C.g1, names[0], rate], [vb, C.g2, names[1], rate]
    ], true);
  } else weave(id, h, va, vb, names, known);
}

// ---- Speicher als Punktzylinder

// Ein Zylinder braucht samt Beschriftung 90 px und 8 px Abstand. Passen nicht alle
// nebeneinander, wird die Karte breiter, reicht auch das nicht, werden es Zeilen.
var fsKey = '';
function placeStorage(list, count) {
  var box = $('bottom'), key = [count, $('main').clientWidth, box.classList.contains('none'), box.classList.contains('many')].join();
  if (key === fsKey) return;
  fsKey = key;
  function fits() { return list.clientWidth - 28 >= 98 * count - 8; }
  list.classList.remove('lines');
  box.classList.remove('broad');
  if (!fits()) box.classList.add('broad');
  list.classList.toggle('lines', !fits());
  queueDraw(); // die Dienste sind schon gezeichnet, aber jetzt anders breit
}
function drawStorage(d) {
  var list = $('storage').querySelector('.fslist'), max = 0;
  if (design === 'synchro') {
    fsKey = '';
    list.classList.add('lines');
    $('bottom').classList.remove('broad');
  } else placeStorage(list, (d.fs || []).length);
  if (!d.fs || !d.fs.length) {
    var empty = el('p');
    dots(empty, '—', 2, list.clientWidth - 28);
    list.replaceChildren(empty);
    $('storage').style.setProperty('--c', C.free);
    return;
  }
  var lines = list.classList.contains('lines');
  while (list.children.length > d.fs.length || (list.firstChild && !list.firstChild.cv)) list.lastChild.remove();
  d.fs.forEach(function (fs, i) {
    var cell = list.children[i], share = clamp(fs.used / fs.total);
    if (!cell) {
      cell = el('div', 'fs');
      var label = el('div', 'label');
      label.append(el('p'), el('p', 'size'));
      cell.append(el('p'), el('div', 'tank'), label);
      cell.cv = cell.children[1].appendChild(plot('plot'));
      list.appendChild(cell);
    }
    max = Math.max(max, share);
    var name = cell.children[2].firstChild;
    dots(cell.children[0], fs.used > 0 && share < 0.005 ? '<1%' : percent(share * 100), mode() === 'm' ? 1.5 : 2, lines ? cell.children[0].clientWidth : cell.clientWidth);
    var caption = fs.label.normalize() || t('root');
    setText(name, fs.kind && design !== 'synchro' ? fs.kind + ' (' + caption + ')' : caption);
    name.classList.toggle('own', !!fs.label);
    setText(cell.children[2].lastChild, usage(fs.used, fs.total));
    cell.dataset.tip = fs.mount.normalize();
    if (design === 'synchro') {
      cell.tabIndex = 0;
      cell.style.setProperty('--level', heat(share));
      cell.dataset.tip += (fs.kind ? ' · ' + fs.kind : '') + ' · ' + cell.children[2].lastChild.textContent;
    } else cell.removeAttribute('tabindex');
    paint(cell.cv, Math.round(share * 200) + (fs.used > 0 ? 'x' : '') + lines, function (pen, w, h) {
      if (design === 'synchro') { syncMeter(pen, w, h, share); return; }
      (lines ? tube : cylinder)(pen, w, h, share, fs.used > 0);
    });
  });
  $('storage').style.setProperty('--c', heat(max));
}
function cylinder(pen, w, h, share, used) {
  // In schmalen Zellen wird der Zylinder schlanker, aber nicht entsprechend flacher.
  var s = Math.min(w / 166, h / 176, 1.5), tall = Math.min(126 * 1.7 * s, h - 50 * s), cx = w / 2;
  var bottom = h - (h - tall - 50 * s) / 2 - 28 * s;
  var n = 28, rows = 14, step = tall / rows, color = heat(share), level = bottom - share * rows * step, j;
  function wall(front) {
    for (j = 0; j <= rows; j++) {
      var full = used && j <= share * rows + 0.001;
      around(n, cx, bottom - j * step, 50 * s, 13 * s, function (x, y, d) {
        if ((d >= 0.499) !== front) return;
        if (full) pen.dot(x, y, (0.7 + 2.4 * d) * s, color, front ? 0.55 + 0.5 * d : 0.4);
        else pen.dot(x, y, (0.6 + 1.5 * d) * s, C.free, front ? 0.45 + 0.55 * d : 0.6);
      });
    }
    pen.flush();
  }
  around(30, cx, bottom, 78 * s, 21 * s, function (x, y) { pen.dot(x, y, 1.5 * s, color, 0.15); });
  around(44, cx, bottom, 64 * s, 17 * s, function (x, y) { pen.dot(x, y, 0.6 * s, color, 0.4); });
  pen.flush();
  wall(false);
  if (used) {
    [[34, 43], [28, 36], [22, 24], [16, 13]].forEach(function (r, i) {
      around(r[0], cx, level, r[1] * s, r[1] * 0.26 * s, function (x, y) { pen.dot(x, y, (i ? 1.35 : 0.9) * s, color); });
    });
    pen.dot(cx, level, 1.3 * s, color);
    pen.flush();
  }
  wall(true);
}

// Derselbe Zylinder liegend für die Zeilen, gefüllt von links.
function tube(pen, w, h, share, used) {
  var r = h / 2 - 3, flat = 0.3 * r, n = Math.max(4, Math.round((w - 2 * flat - 6) / 6)), pitch = (w - 2 * flat - 6) / n;
  var x0 = flat + 3, cy = h / 2, on = used ? lit(share, n) : -1, color = heat(share), i, j, a, d;
  for (i = 0; i <= n; i++) {
    for (j = 0; j <= 4; j++) {
      a = (j / 4 - 0.5) * Math.PI;
      d = Math.cos(a);
      pen.dot(x0 + i * pitch + flat * d, cy + r * Math.sin(a), i <= on ? 0.9 + 1.1 * d : 0.7 + 0.6 * d, i <= on ? color : C.free, 0.55 + 0.45 * d);
    }
  }
  pen.flush();
}

function drawServer(d) {
  var up = d.uptime, two = function (v) { return String(v).padStart(2, '0'); };
  function value(id, text) {
    var node = $(id);
    dots(node, text, mode() === 'm' ? 1.5 : 2, node.parentNode.clientWidth);
  }
  value('uptime', !has(up) ? '—' :
    t('uptime.value', { d: Math.floor(up / 86400), time: two(Math.floor(up / 3600) % 24) + ':' + two(Math.floor(up / 60) % 60) }));
  // Zwei Nachkommastellen nur unter 10. Reicht die Breite nicht, fallen sie weg.
  for (var digits = d.load && Math.max.apply(null, d.load) >= 9.95 ? 1 : 2; digits >= 0; digits--) {
    value('load', d.load ? d.load.map(function (v) { return fixed(v, digits); }).join('/') : '—');
    if ($('load').scrollWidth <= $('load').clientWidth) break;
  }
  value('procs', has(d.procs) ? String(d.procs) : '—');
  value('containers', has(d.containers) ? String(d.containers) : '—');
}

// ---- Dienste

var serviceKey = null;
function buildServices(list) {
  var box = $('services');
  $('bottom').classList.toggle('none', !list.length);
  $('bottom').classList.toggle('many', list.length > 4);
  box.replaceChildren.apply(box, list.map(function (s, i) {
    var a = el('a', 'card svc'), bar = el('div', 'bar'), title = el('h2'), state = el('p', 'state');
    title.append(icon('/*globe*/'), el('span', 'own', s.name.normalize()));
    bar.append(title, state);
    // Der Server lässt nur http(s) zu, hier zur Sicherheit noch einmal geprüft.
    if (/^https?:\/\//i.test(s.url)) a.href = s.url;
    a.target = '_blank';
    a.rel = 'noopener noreferrer';
    a.style.setProperty('--c', 'var(--s' + i % 4 + ')');
    a.led = state.appendChild(el('i', 'led'));
    a.state = state.appendChild(el('span'));
    a.foot = el('p', 'foot');
    a.cv = plot('plot');
    a.append(a.cv, bar, a.foot);
    bindHover(a.cv);
    return a;
  }));
}
function drawServices(d) {
  var list = d.services || [], m = mode();
  var key = JSON.stringify(list.map(function (s) { return [s.name, s.url]; }));
  if (key !== serviceKey) { serviceKey = key; buildServices(list); }
  list.forEach(function (s, i) {
    var a = $('services').children[i], last = s.checks[s.checks.length - 1];
    var good = s.checks.filter(function (c) { return c.ms !== null; }).length;
    a.led.className = 'led' + (s.state === 'up' ? '' : s.state === 'down' ? ' off' : ' wait');
    setText(a.state, s.state === 'pending' ? t('svc.pending') : say(s.detail));
    setText(a.foot, !last ? t('svc.first') : joined(
      (last.ms !== null ? small(last.ms) + ' ms' : '—') + ' · ' + t('svc.ok', { good: good, all: s.checks.length })));
    var head = headOf(a), foot = m === 'm' ? a.foot.offsetWidth : 0;
    paint(a.cv, [last ? last.t : 0, head, foot], function (pen, w, h) { latency(pen, w, h, a.cv, s.checks, C['s' + i % 4], head, foot); });
  });
}
// Antwortzeiten als gerasterte Säulen, dahinter zwei blassere Lagen. Auf dem
// Handy stehen sie neben der Fußzeile (foot = deren Breite), sonst darüber.
function latency(pen, w, h, cv, checks, color, head, foot) {
  var phone = foot > 0, x0 = phone ? Math.max(foot + 4, w - 216) : 22, x1 = phone ? w - 30 : w - 42, base = h - (phone ? 23 : 40), row = phone ? 4 : 6;
  var n = Math.floor((x1 - x0) / (phone ? 7 : 8)) + 1, pitch = (x1 - x0) / (n - 1);
  var most = Math.max(2, Math.floor((base - head - (phone ? 7 : 16)) / row)), k, j;
  var shown = checks.slice(-n), lead = n - shown.length, max = peak(shown.map(function (c) { return c.ms; })) * 1.1 || 1;
  function each(dx, dy, depth, fn) {
    shown.forEach(function (c, i) {
      if (c.ms === null) return;
      var tall = Math.max(1, Math.round(c.ms / max * most)), x = x0 + (lead + i) * pitch + dx;
      for (j = 0; j < Math.min(depth, tall + 1); j++) fn(x, base - (tall - j) * row + dy, j, tall);
    });
    pen.flush();
  }
  each(11, phone ? -8 : -13, 4, function (x, y) { pen.dot(x, y, 0.85, color, 0.25); });
  each(5, phone ? -4 : -6, 3, function (x, y) { pen.dot(x, y, 1.35, color, 0.4); });
  for (k = 0; k < lead; k++) pen.dot(x0 + k * pitch, base, 0.8, C.free);
  each(0, 0, 99, function (x, y, j, tall) {
    if (!j) pen.dot(x, y, phone ? 2.4 : 2.3, color);
    else pen.dot(x, y, 1.6 - 0.8 * j / tall, color, 0.75 - 0.5 * j / tall);
  });
  shown.forEach(function (c, i) { if (c.ms === null) pen.dot(x0 + (lead + i) * pitch, base, 2.3, C.g5); });
  for (k = 0; k < n; k += 2) pen.dot(x0 + (k + 0.5) * pitch, base + 5, phone ? 2.8 : 3.2, color, 0.13);
  cv.plot = {
    x0: x0, pitch: pitch, n: n, top: base - most * row, base: base,
    time: function (k) { return clock(shown[k - lead].t, true); },
    rows: function (k) {
      var c = shown[k - lead];
      return !c ? null : c.ms === null ? [[C.g5, t('svc.failed'), '']] : [[color, small(c.ms) + ' ms', t('svc.time')]];
    }
  };
}
