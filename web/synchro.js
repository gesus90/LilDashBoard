// ---- Synchro: Symbole und Bedienung

var SYNC_ICONS = {
  dashboard: 'M4 19a10 10 0 1 1 16 0M12 14l5-6M5 13h1m1-5 1 1m4-4v1m6 7h1M9 19h6',
  cpu: 'M5 5h14v14H5zM9 9h6v6H9zM8 2v3m4-3v3m4-3v3M8 19v3m4-3v3m4-3v3M2 8h3m-3 4h3m-3 4h3M19 8h3m-3 4h3m-3 4h3',
  system: 'M3 4h18v14H3zM7 14v-3m5 3V8m5 6V6M9 21h6',
  processes: 'M9 6h12M9 12h9M9 18h6M3 5h2v2H3zM3 11h2v2H3zM3 17h2v2H3z',
  drives: 'M4 3h16v18H4zM15.5 10.5a3.5 3.5 0 1 1-7 0 3.5 3.5 0 1 1 7 0M8 18h.2M12 18h4',
  usage: 'M12 2l10 10-10 10L2 12zM12 8l4 4-4 4-4-4z',
  chat: 'M8 18H6a3 3 0 0 1-3-3V7a3 3 0 0 1 3-3h12a3 3 0 0 1 3 3v8a3 3 0 0 1-3 3h-5l-5 4zM8 11h.2m3.8 0h.2m3.8 0h.2',
  terminal: 'M2 4h20v16H2zM6 9l3 3-3 3m6 0h5',
  settings: 'M10 2h4l.7 2.6 1.8.9 2.6-.7 2.1 3.6-1.9 1.9v3.4l1.9 1.9-2.1 3.6-2.6-.7-1.8.9L14 22h-4l-.7-2.6-1.8-.9-2.6.7-2.1-3.6 1.9-1.9v-3.4L2.8 8.4l2.1-3.6 2.6.7 1.8-.9zM15.5 12a3.5 3.5 0 1 1-7 0 3.5 3.5 0 1 1 7 0',
  ram: 'M2 5h20v13H2zM6 9v4m4-4v4m4-4v4m4-4v4M6 18v2m4-2v2m4-2v2m4-2v2',
  disk: 'M2 13l4-8h12l4 8v6H2zM2 13h20M6 16h.2m3.8 0h.2',
  temp: 'M9 14V5a3 3 0 0 1 6 0v9a5 5 0 1 1-6 0M12 10v8M18 5h2m-2 4h1',
  sun: 'M17 12a5 5 0 1 1-10 0 5 5 0 1 1 10 0M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.5 1.5m11 11L19 19M5 19l1.5-1.5m11-11L19 5',
  moon: 'M21 13A9 9 0 0 1 11 3a9 9 0 1 0 10 10z',
  alert: 'M10.5 4a1.7 1.7 0 0 1 3 0l8 14a1.7 1.7 0 0 1-1.5 2.5H4A1.7 1.7 0 0 1 2.5 18zM12 9v4m0 4h.01',
  right: 'M9 5l7 7-7 7',
  left: 'M15 5l-7 7 7 7',
  graph: 'M2 18l6-8 5 4 8-10M15 4h6v6',
  network: 'M2 12h5l3-9 4 18 3-9h5',
  storage: 'M4 6a8 3 0 1 1 16 0 8 3 0 1 1-16 0v12a8 3 0 0 0 16 0V6M4 12a8 3 0 0 0 16 0',
  server: 'M3 3h18v7H3zM3 14h18v7H3zM7 6.5h1M7 17.5h1',
  more: 'M5 12h.2m6.8 0h.2m6.8 0h.2',
  up: 'M12 20V4m-7 7 7-7 7 7'
};

var historyMinutes = 5;
function syncIcon(name) {
  var svg = document.createElementNS(SVG, 'svg'), path = document.createElementNS(SVG, 'path');
  svg.setAttribute('viewBox', '0 0 24 24');
  svg.setAttribute('aria-hidden', 'true');
  svg.setAttribute('class', 'sync-icon');
  path.setAttribute('d', SYNC_ICONS[name]);
  svg.append(path);
  return svg;
}
function buildSynchro() {
  document.querySelectorAll('nav a').forEach(function (a) {
    a.prepend(syncIcon(a.hash.slice(1)));
    a.dataset.tLabel = a.dataset.tTip;
  });
  var heads = { history: 'graph', network: 'network', diskio: 'disk', storage: 'storage', server: 'server',
    brief: 'usage', 'sys-cputrend': 'graph', 'sys-ramtrend': 'graph', 'term-login': 'terminal' };
  Object.keys(heads).forEach(function (id) {
    if ($(id)) $(id).querySelector('h2').prepend(syncIcon(heads[id]));
  });
  var alert = $('drive-alerts').querySelector('div');
  alert.before(syncIcon('alert'));
  alert.after(syncIcon('right'));
  if ($('chat-bar')) {
    $('chat-bar').querySelector('a').append(syncIcon('left'));
    $('chat-more').append(syncIcon('more'));
    $('chat-send').append(syncIcon('up'));
  }
  document.querySelectorAll('.sync-theme').forEach(function (b) {
    b.onclick = function () {
      choosePref('theme', root.dataset.theme === 'light' ? 'dark' : 'light');
      applyTheme();
    };
  });
  document.querySelectorAll('#history-range button').forEach(function (b) {
    b.onclick = function () {
      historyMinutes = Number(b.dataset.min);
      syncLabels();
      endHover();
      draw();
    };
  });
}
function syncLabels() {
  document.querySelectorAll('.sync-theme').forEach(function (b) {
    var light = root.dataset.theme === 'light';
    b.title = t(light ? 'dark' : 'light');
    b.setAttribute('aria-label', b.title);
    b.replaceChildren(syncIcon(light ? 'moon' : 'sun'));
  });
  document.querySelectorAll('#history-range button').forEach(function (b) {
    if (!b.dataset.t) setText(b, t('history.minutes', { n: b.dataset.min }));
    b.setAttribute('aria-pressed', String(historyMinutes === Number(b.dataset.min)));
  });
}
function syncLogo() {
  var ctx = $('sync-logo').getContext('2d');
  ctx.setTransform(3, 0, 0, 3, 63, 63);
  ctx.clearRect(-21, -21, 42, 42);
  for (var k = 0; k < 3; k++) {
    for (var i = 0; i < 26; i++) {
      var angle = (-136 + i * 10.88) * Math.PI / 180, r = 19 - k * 4;
      ctx.fillStyle = i > 17 ? C.g1 : i > 10 ? C.g2 : C.accent;
      ctx.beginPath();
      circleMark(ctx, r * Math.sin(angle), -r * Math.cos(angle), 1.52 - k * .12);
      ctx.fill();
    }
  }
  ctx.fillStyle = ctx.strokeStyle = C.text;
  ctx.lineWidth = 2;
  ctx.stroke(new Path2D('M0 0L11 -7'));
  ctx.beginPath();
  circleMark(ctx, 0, 0, 2.65);
  ctx.fill();
}

// Die schmalen LilDots-Ziffern mit vier runden Punkten je gesetztem Feld.
var SYNC_DIGITS = [
  '0110 1001 1001 1001 1001 1001 0110', '0010 0110 0010 0010 0010 0010 0111',
  '0110 1001 0001 0010 0100 1000 1111', '1110 0001 0001 0110 0001 0001 1110',
  '0010 0110 1010 1010 1111 0010 0010', '1111 1000 1110 0001 0001 1001 0110',
  '0110 1000 1000 1110 1001 1001 0110', '1111 0001 0001 0010 0010 0100 0100',
  '0110 1001 1001 0110 1001 1001 0110', '0110 1001 1001 0111 0001 0001 0110'
];
function syncNumber(node, value) {
  var key = 'sync|' + value;
  if (node.dotKey === key) return;
  node.dotKey = key;
  node.style.fontSize = node.style.lineHeight = node.style.top = '';
  var match = /^([<\d.,-]+)(%|°C)?$/.exec(value);
  if (!match || !node.matches('.value,.big')) { node.textContent = value; return; }
  var path = '', offset = 0;
  function dot(x, y) { path += 'M' + (offset + x + .5) + ' ' + (y + .5) + 'h0'; }
  Array.from(match[1]).forEach(function (c) {
    var rows = (SYNC_DIGITS[c] || GLYPHS[c]).split(' ');
    rows.forEach(function (row, y) {
      for (var x = 0; x < row.length; x++) {
        if (row[x] !== '1') continue;
        for (var i = 0; i < 4; i++) dot(2 * x + i % 2, 2 * y + (i >> 1));
        // Diagonale Nachbarn durch zwei zusätzliche Punkte verbinden.
        if (!y || rows[y - 1][x] === '1') continue;
        for (var dx = -1; dx <= 1; dx += 2) {
          if (row[x + dx] === '1' || rows[y - 1][x + dx] !== '1') continue;
          dot(2 * x + (dx > 0 ? 1 : 0), 2 * y - 1);
          dot(2 * x + (dx > 0 ? 2 : -1), 2 * y);
        }
      }
    });
    offset += 2 * (rows[0].length + 1);
  });
  var svg = document.createElementNS(SVG, 'svg'), shape = document.createElementNS(SVG, 'path');
  svg.setAttribute('aria-hidden', 'true');
  svg.setAttribute('viewBox', '0 0 ' + (offset - 2) + ' 14');
  svg.style.width = (offset - 2) / 15 + 'em';
  shape.setAttribute('d', path);
  svg.append(shape);
  node.replaceChildren(el('span', 'sr', match[1]), svg);
  if (match[2]) node.append(el('span', 'sync-unit', match[2]));
}

// Frontale Skala von links unten bis rechts unten. Bei fehlenden Werten
// bleiben alle Segmente leer, auch der Zeiger im Innenring entfällt.
function syncDial(ctx, x, y, size, share, color, name) {
  ctx.save();
  ctx.translate(x, y);
  ctx.scale(size / 100, size / 100);
  function radial(a, r, end, width, ink) {
    ctx.save();
    ctx.rotate(a * Math.PI / 180);
    ctx.strokeStyle = ink;
    ctx.lineWidth = width;
    ctx.beginPath();
    ctx.moveTo(0, -r);
    ctx.lineTo(0, -end);
    ctx.stroke();
    ctx.restore();
  }
  var on = lit(share, 40);
  for (var i = 0; i <= 40; i++) {
    radial(-140 + i * 7, 45, i % 5 ? 46.5 : 49, 1.3, C.tick);
    if (i < 40) radial(-140 + (i + .5) * 7, 32, 41, 4.05, i < on ? color : C.free);
  }
  ctx.fillStyle = ctx.strokeStyle = color;
  if (has(share)) {
    var a = (clamp(share) * 280 - 230) * Math.PI / 180;
    ctx.beginPath();
    ctx.arc(0, 0, 27, -230 * Math.PI / 180, a);
    ctx.lineWidth = 1.7;
    ctx.stroke();
    ctx.beginPath();
    circleMark(ctx, 27 * Math.cos(a), 27 * Math.sin(a), 2.6);
    ctx.fill();
  }
  ctx.fill(new Path2D('M-7 33H7L0 40Z'));
  ctx.lineWidth = 2.3;
  ctx.stroke(new Path2D('M-50 0h6m88 0h6M0 -50v6'));
  ctx.scale(1.25, 1.25);
  ctx.translate(-12, -12);
  ctx.lineWidth = 1.6;
  ctx.lineJoin = ctx.lineCap = 'round';
  ctx.stroke(new Path2D(SYNC_ICONS[name]));
  ctx.restore();
}
function syncGauge(card, share, value, sub, more, last) {
  var id = card.id.replace('sys-', ''), color = id === 'ram' ? C.g1 : id === 'disk' ? C.g2 : C.g0;
  if (last === undefined) {
    if ((id === 'disk' || id === 'ram') && has(share)) sub = t('raid.used', { size: sub });
    if (id === 'temp') {
      if (has(data.temp.avg)) sub += ' °C';
      color = has(share) ? heat(share) : C.muted;
    }
  } else setText(card.querySelector('.last'), last);
  card.style.setProperty('--c', color);
  syncNumber(card.querySelector('.value'), value);
  setText(card.querySelector('.sub'), sub);
  setText(card.querySelector('.more'), more);
  paint(card.querySelector('.plot'), [share, color], function (pen, w, h) {
    syncDial(pen.ctx, w / 2, h / 2, Math.min(w, h), share, color, id);
  });
}
function syncMeter(pen, w, h, share) {
  var n = Math.max(1, Math.round(w / 8.6)), on = lit(share, n);
  for (var x = 0; x < n; x++) {
    for (var y = -1; y <= 1; y++) pen.dot((x + .5) * w / n, h / 2 + y * 5.5, x < on ? 2.2 : 2, x < on ? heat(share) : C.free);
  }
}

// ---- Kurven auf einer gemeinsamen Zeitachse

// Jeder Abschnitt des Servers geht höchstens einmal in eine Spalte ein.
// Leere Spalten bleiben leer. Keine Fortsetzung des ersten oder letzten Werts.
function syncColumns(h, values, span, n, current) {
  var sums = new Array(n).fill(0), counts = new Array(n).fill(0);
  values.forEach(function (value, i) {
    var at = h.start + i * h.step;
    if (!has(value) || at < h.now - span || at > h.now) return;
    var age = Math.max(0, h.now - at - h.step / 2);
    var k = n - 1 - Math.round(age * (n - 1) / span);
    sums[k] += value;
    counts[k]++;
  });
  return sums.map(function (s, i) {
    if (!counts[i]) return null;
    // Der große Endpunkt zeigt wie die Legende den letzten Messwert.
    if (i === n - 1 && has(current)) return current;
    return s / counts[i];
  });
}
function syncHistory(d, ram) {
  var span = historyMinutes * 60000, h = demo ? demo.historyFor(d.history.now, span) : d.history;
  // Für fünf Minuten liefert der Server feinere Abschnitte.
  if (!demo && historyMinutes === 5) h = Object.assign({ now: d.history.now }, d.history.recent);
  var legend = $('history-legend');
  setText(legend.children[0].lastChild, percent(d.cpu.pct));
  setText(legend.children[1].lastChild, percent(ram));
  var first = h.cpu.findIndex(function (v, i) {
    return h.start + i * h.step >= h.now - span && (has(v) || has(h.ram[i]));
  });
  var since = Math.max(d.cpu.since || 0, h.start + first * h.step);
  setText(legend.lastChild, first < 0 ? t('nodata') : !demo && since > h.now - span + h.step ? t('since', { time: clock(since, true) }) : '');
  syncPlot($('history'), h, span, [[h.cpu, C.g0, t('cpu'), pct, d.cpu.pct], [h.ram, C.g1, t('ram'), pct, ram]]);
}
function syncTrends(d, ram, warm) {
  var h = d.history, cpu = $('sys-cputrend'), mem = $('sys-ramtrend');
  var curves = [[h.cpu, C.g0, t('load.now'), pct, d.cpu.pct]];
  if (warm) curves.push([h.temp, C.g2, t('temp'), function (v) { return dec(v, 1) + ' °C'; }, d.temp.now]);
  var text = items(t('cpu') + ' ' + percent(d.cpu.pct), t('temp') + ' ' + degrees(d.temp.now));
  setText(cpu.querySelector('.meta'), text);
  cpu.querySelector('.plot').setAttribute('aria-label', t('trend.cpu') + ', ' + text);
  mem.querySelector('.plot').setAttribute('aria-label', t('trend.ram') + ', ' + pct(has(ram) ? ram * 100 : null));
  syncPlot(cpu, h, h.window, curves);
  syncPlot(mem, h, h.window, [[h.ram, C.g1, t('ram'), pct, has(ram) ? ram * 100 : null]]);
}
// Je Kurve: Messreihe, Farbe, Name, Format für den Hinweis und ggf. aktueller Wert.
function syncPlot(card, h, span, curves, mini) {
  var cv = card.querySelector('.plot'), header = card.id === 'history' ? $('history-legend') : card.querySelector('.bar');
  var edge = header.offsetLeft, head = header.offsetTop + header.offsetHeight;
  paint(cv, [h.now, span, head, edge], function (pen, w, ht) {
    var ctx = pen.ctx, temp = card.id === 'sys-cputrend' && curves.length > 1;
    var x0 = edge + (mini ? 2 : 39), x1 = w - edge - (mini ? 2 : temp ? 49 : 9);
    var top = head + (mini ? 12 : 22), base = ht - edge - (mini ? 2 : 24);
    var n = 1 + Math.max(1, Math.min(Math.floor(span / h.step), Math.round((x1 - x0) / (mini ? 5.25 : 6.6))));
    var pitch = (x1 - x0) / (n - 1), radius = mini ? 1.8 : 2.45;
    var cols = curves.map(function (r) { return syncColumns(h, r[0], span, n, r[4]); });
    var max = mini ? rateScale(Math.max(peak(cols[0]), peak(cols[1]))).max : 100;
    function X(k) { return x0 + k * pitch; }
    function Y(v) { return base - clamp(v / max) * (base - top); }
    function at(k) { return h.now - span * (1 - k / (n - 1)); }
    ctx.save();
    if (!mini) {
      ctx.font = '11.5px "Liberation Mono", monospace';
      ctx.fillStyle = C.muted;
      ctx.strokeStyle = C.line;
      ctx.beginPath();
      for (var v = 0; v <= 100; v += base - top < 74 ? 50 : 25) {
        ctx.textAlign = 'right';
        ctx.fillText(v + '%', x0 - 9, Y(v) + 4);
        if (temp) {
          ctx.textAlign = 'left';
          ctx.fillText(v + '°C', x1 + 6, Y(v) + 4);
        }
        ctx.moveTo(x0, Y(v));
        ctx.lineTo(x1, Y(v));
      }
      ctx.stroke();
      ctx.beginPath();
      ctx.setLineDash([2, 5]);
      var times = x1 - x0 >= 400 ? [0, .2, .4, .6, .8, 1] : x1 - x0 < 238 ? [0, .5, 1] :
        span === 300000 ? [0, .4, .6, 1] : [0, 1 / 3, 2 / 3, 1];
      times.forEach(function (t) {
        var x = x0 + (x1 - x0) * t;
        ctx.textAlign = !t ? 'left' : t === 1 ? 'right' : 'center';
        var date = new Date(h.now - span * (1 - t));
        ctx.fillText(String(date.getHours()).padStart(2, '0') + ':' + String(date.getMinutes()).padStart(2, '0'), x, base + 23);
        ctx.moveTo(x, top);
        ctx.lineTo(x, base);
      });
      ctx.stroke();
      ctx.setLineDash([]);
    }
    // Erst die auslaufenden Punktspalten, dann beide Kämme darüber.
    for (var j = cols.length - 1; j >= 0; j--) {
      var color = curves[j][1], step = mini ? 5 : 6;
      cols[j].forEach(function (v, i) {
        if (!has(v)) return;
        var y = Y(v), depth = base - y;
        for (var dy = step; dy < depth - 1; dy += step) {
          if (j > 0 && has(cols[0][i]) && y + dy > Y(cols[0][i])) break;
          var faded = dy / depth;
          pen.dot(X(i), y + dy, radius * (.86 - .48 * faded), color, .62 - .51 * faded);
        }
      });
      pen.flush();
    }
    cols.forEach(function (row, j) {
      var color = curves[j][1];
      ctx.strokeStyle = color;
      ctx.lineWidth = mini ? 1 : 1.4;
      ctx.beginPath();
      row.forEach(function (v, i) {
        if (!has(v)) return;
        if (has(row[i - 1])) ctx.lineTo(X(i), Y(v));
        else ctx.moveTo(X(i), Y(v));
        pen.dot(X(i), Y(v), radius, color);
      });
      ctx.globalAlpha = .66;
      ctx.stroke();
      pen.flush();
      if (!mini && has(row[n - 1])) {
        pen.dot(x1, Y(row[n - 1]), 6, C.panel);
        pen.flush();
        pen.dot(x1, Y(row[n - 1]), 4, color);
        pen.flush();
      }
    });
    ctx.restore();
    cv.plot = {
      x0: x0, pitch: pitch, n: n, top: top, base: base,
      time: function (k) { return clock(at(k), true); },
      rows: function (k) {
        if (!cols.some(function (row) { return has(row[k]); })) return null;
        return curves.map(function (r, j) {
          return [r[1], has(cols[j][k]) ? r[3](cols[j][k], 1) : '—', r[2]];
        });
      }
    };
  });
}
