// ---- Punktschrift

// Fließtext nutzt die Schrift LilDots mit einer Punktreihe je Strich. Ihr
// Punktabstand P muss auf ganzen Gerätepixeln liegen und braucht mindestens
// zwei davon, sonst verschwimmen die Punkte. Höchstens so groß rechnet das Layout.
var P = 0;
function pitch() {
  var d = devicePixelRatio || 1, phone = mode() === 'm';
  function fit(px) { return d < 1 ? px : Math.max(2, Math.floor(px * d + 0.01)) / d; }
  var p = fit(phone ? 1.7 : 2), big = fit(phone ? 2 : 3) + 'px';
  if (p !== P) root.style.setProperty('--p', p + 'px');
  if (big !== root.style.getPropertyValue('--big')) root.style.setProperty('--big', big);
  P = p;
}

// Titel und große Zahlen: zwei Punktreihen je Strich, gezeichnet als SVG.
// 5x7-Raster (schmale Zeichen weniger Spalten), jede Zelle wird 2x2 Punkte.
var GLYPHS = {
  '0': '01110 10001 10001 10001 10001 10001 01110', '1': '00100 01100 00100 00100 00100 00100 01110',
  '2': '01110 10001 00001 00010 00100 01000 11111', '3': '11110 00001 00001 01110 00001 00001 11110',
  '4': '00010 00110 01010 10010 11111 00010 00010', '5': '11111 10000 11110 00001 00001 10001 01110',
  '6': '00110 01000 10000 11110 10001 10001 01110', '7': '11111 00001 00010 00100 01000 01000 01000',
  '8': '01110 10001 10001 01110 10001 10001 01110', '9': '01110 10001 10001 01111 00001 00010 01100',
  '%': '11000 11001 00010 00100 01000 10011 00011', '°': '111 101 111 000 000 000 000',
  'B': '11110 10001 10001 11110 10001 10001 11110', 'C': '01110 10001 10000 10000 10000 10001 01110',
  'D': '11110 10001 10001 10001 10001 10001 11110', 'L': '10000 10000 10000 10000 10000 10000 11111',
  'T': '11111 00100 00100 00100 00100 00100 00100', 'g': '00000 00000 01111 10001 01111 00001 01110',
  'j': '0001 0000 0011 0001 0001 1001 0110',
  'a': '00000 00000 01110 00001 01111 10001 01111', 'd': '00001 00001 01101 10011 10001 10001 01111',
  'h': '10000 10000 10110 11001 10001 10001 10001', 'i': '010 000 110 010 010 010 111',
  'l': '110 010 010 010 010 010 111', 'o': '00000 00000 01110 10001 10001 10001 01110',
  'r': '00000 00000 10110 11001 10000 10000 10000', 's': '00000 00000 01111 10000 01110 00001 11110',
  '.': '0 0 0 0 0 0 1', ',': '00 00 00 00 00 01 10', ':': '0 0 1 0 0 1 0',
  '—': '00000 00000 00000 11111 00000 00000 00000', '-': '000 000 000 111 000 000 000',
  '/': '001 001 010 010 010 100 100', '<': '000 001 010 100 010 001 000',
  ' ': '000 000 000 000 000 000 000'
};
// Zeigt s in node als Punktmatrix, der Text bleibt für Screenreader erhalten.
// p ist der gewünschte Punktabstand in CSS-Pixeln, max die verfügbare Breite.
// Punkte liegen auf ganzen Gerätepixeln; neu gezeichnet wird nur bei Änderung.
// Reicht der Platz nur für winzige Punkte, erscheint s in der einreihigen Schrift.
// Der Titel darf feiner werden als die Zahlen (least = kleinster Punktabstand).
// Mit like richtet sich die Größe nach diesem Text, falls er breiter ist als s.
var ruler = document.createElement('canvas').getContext('2d'), HAN = /([\u2e80-\uffff]+)/;
function matrix(s) {
  return Array.from(s, function (c) { var g = c in GLYPHS ? GLYPHS[c] : GLYPHS['—']; return g.split(' '); });
}
function columnsOf(glyphs) {
  return glyphs.reduce(function (n, g) { return n + g[0].length + 1; }, -1);
}
function dots(node, s, p, max, least, like) {
  if (design === 'synchro') { syncNumber(node, s); return; }
  var glyphs = matrix(s), cols = columnsOf(glyphs), dpr = devicePixelRatio || 1;
  var most = like ? Math.max(cols, columnsOf(matrix(like))) : cols;
  var k = Math.min(Math.max(2, Math.round(p * dpr)), Math.floor(max * dpr / (2 * most)));
  // Bei zwei Gerätepixeln Abstand bliebe von jedem Punkt nur einer übrig, das ist zu blass.
  // Mit chinesischen oder japanischen Einheiten gilt das immer: 日 sähe aus wie eine 8.
  var em = 0;
  if (k < Math.max(3, (least || 1.3) * dpr) || HAN.test(s)) {
    ruler.font = '100px ' + FONT;
    most = Math.max(ruler.measureText(s).width, like ? ruler.measureText(like).width : 0) / 10 - 1.25; // ohne Rand rechts
    em = 10 * Math.max(P, Math.floor(Math.min(2 * p * dpr, max * dpr / most)) / dpr);
  }
  var key = [s, em || k, dpr].join('|');
  if (node.dotKey === key) return;
  node.dotKey = key;
  if (em) {
    node.style.fontSize = em + 'px';
    node.style.lineHeight = 0.7; // sieben Punktreihen, so hoch wie das SVG
    // Die Einheiten selbst bleiben so groß wie im Fließtext, sie sind höher als Ziffern.
    node.replaceChildren.apply(node, s.split(HAN).map(function (part, i) { return i % 2 ? el('span', 'han', part) : part; }));
    return;
  }
  node.style.fontSize = node.style.lineHeight = '';
  var size = k - Math.max(1, Math.round(k * 0.18)), x = 0, path = '';
  glyphs.forEach(function (g) {
    g.forEach(function (row, r) {
      for (var c = 0; c < row.length; c++) {
        if (row[c] !== '1') continue;
        for (var i = 0; i < 4; i++) {
          path += 'M' + (2 * (x + c) + i % 2) * k + ' ' + (2 * r + (i >> 1)) * k + 'h' + size + 'v' + size + 'h-' + size + 'z';
        }
      }
    });
    x += g[0].length + 1;
  });
  var w = 2 * cols * k - (k - size), h = 14 * k - (k - size);
  var svg = document.createElementNS(SVG, 'svg'), shape = document.createElementNS(SVG, 'path');
  svg.setAttribute('class', 'dots');
  svg.setAttribute('aria-hidden', 'true');
  svg.setAttribute('width', w / dpr);
  svg.setAttribute('height', h / dpr);
  svg.setAttribute('viewBox', '0 0 ' + w + ' ' + h);
  shape.setAttribute('d', path);
  svg.appendChild(shape);
  node.replaceChildren(el('span', 'sr', s), svg);
}
function title() {
  var brand = document.querySelector('.brand'), conn = $('conn'), phone = mode() === 'm';
  if (design === 'synchro') {
    var nav = document.querySelector('nav');
    nav.fitKey = '';
    nav.classList.remove('tight');
    brand.dotKey = '';
    brand.style.fontSize = brand.style.lineHeight = '';
    if (brand.firstElementChild) brand.textContent = 'LilDashBoard';
    return;
  }
  if (phone && !conn.offsetWidth) return; // Vollbild: Navigation erst wieder messen, wenn sie sichtbar ist.
  var max = (phone ? conn.offsetLeft - 6 : innerWidth - conn.offsetWidth - 40) - brand.offsetLeft;
  dots(brand, 'LilDashBoard', phone ? 1.5 : 3, max, 1);
  // Passen auf dem Handy nicht alle Namen in höchstens zwei Zeilen in die Leiste, wird
  // ihre Schrift feiner, bis hinab zu einem Punktabstand von 1px. Reicht auch das nicht,
  // stehen nur die Symbole in der Leiste und der aktuelle Name darunter.
  var nav = document.querySelector('nav'), key = [phone, innerWidth, P, lang, fontsReady, nav.querySelectorAll('[hidden]').length].join();
  if (nav.fitKey === key) return;
  nav.fitKey = key;
  var dpr = devicePixelRatio || 1, step = Math.round(P * dpr);
  function name(p) { if (p) nav.style.setProperty('--name', p + 'px'); else nav.style.removeProperty('--name'); }
  function tight() {
    return nav.scrollWidth > nav.clientWidth || Array.from(nav.children).some(function (a) {
      var name = a.lastChild;
      return !a.hidden && (name.offsetWidth > a.clientWidth - 2 * P || name.offsetHeight > 2.7 * parseFloat(getComputedStyle(name).fontSize));
    });
  }
  nav.classList.remove('tight');
  name();
  if (!phone) return;
  while (tight() && step - 1 >= Math.max(2, dpr)) name(--step / dpr);
  if (tight()) { name(); nav.classList.add('tight'); }
}

// ---- Zeichenfläche

// Jeder Pfad besteht aus vielen gleichfarbigen Zeichen. Auch die kleinen
// Punkte auf den hinteren Ebenen brauchen noch genug Fläche für die Glättung.
function circleMark(ctx, x, y, r) {
  if (r < 0.8) { r *= 0.89; ctx.rect(x - r, y - r, 2 * r, 2 * r); return; }
  ctx.moveTo(x + r, y);
  ctx.arc(x, y, r, 0, 6.2832);
}
function plusMark(ctx, x, y, r) {
  r *= 1.13;
  var a = Math.min(r * .52, Math.max(.48, r * .34));
  ctx.rect(x - a, y - r, 2 * a, 2 * r);
  ctx.rect(x - r, y - a, 2 * r, 2 * a);
}
// Pen sammelt Punkte gleicher Farbe und füllt sie gemeinsam. flush() beendet
// eine Tiefenschicht: Was danach kommt, liegt davor.
function Pen(ctx, dpr) { this.ctx = ctx; this.dpr = dpr; this.sets = new Map(); }
Pen.prototype.dot = function (x, y, r, color, alpha) {
  var a = alpha === undefined ? 20 : Math.round(alpha * 20), key = color + a, set = this.sets.get(key);
  if (a < 1) return;
  if (!set) this.sets.set(key, set = { color: color, alpha: a / 20, xyr: [] });
  set.xyr.push(x, y, r);
};
Pen.prototype.flush = function () {
  var ctx = this.ctx, mark = DESIGNS[design].mark;
  this.sets.forEach(function (set) {
    var p = set.xyr;
    ctx.globalAlpha = set.alpha;
    ctx.fillStyle = set.color;
    ctx.beginPath();
    for (var i = 0; i < p.length; i += 3) mark(ctx, p[i], p[i + 1], p[i + 2]);
    ctx.fill();
  });
  ctx.globalAlpha = 1;
  this.sets.clear();
};
Pen.prototype.width = function (s) {
  this.ctx.font = 10 * P + 'px ' + FONT;
  return this.ctx.measureText(s).width - P; // ohne die Leerspalte am Ende
};
// Schreibt s senkrecht mittig auf y, ausgerichtet auf ganze Gerätepixel.
// halo stellt die Zeichen frei, wenn darunter schon Punkte liegen können.
Pen.prototype.text = function (x, y, s, align, color, halo) {
  var ctx = this.ctx, w = this.width(s), dpr = this.dpr;
  x = Math.round((x - (align === 'right' ? w : align === 'center' ? w / 2 : 0)) * dpr) / dpr;
  y = Math.round((y + 3.5 * P) * dpr) / dpr;
  if (halo) {
    ctx.strokeStyle = C.panel;
    ctx.lineWidth = 3 * P;
    ctx.lineJoin = 'round';
    ctx.strokeText(s, x, y);
  }
  ctx.fillStyle = color || C.muted;
  ctx.fillText(s, x, y);
};
// Rahmen der Messwerte und der Vorschaukarten.
function framePath(ctx, x, y, w, h, corner) {
  if (design !== 'synchro') {
    ctx.roundRect(x, y, w, h, corner);
    return;
  }
  ctx.moveTo(x, y);
  ctx.lineTo(x + w - corner, y);
  ctx.lineTo(x + w, y + corner);
  ctx.lineTo(x + w, y + h);
  ctx.lineTo(x, y + h);
  ctx.closePath();
}
// Werte wie "CPU 24 %" in einem Rahmen, rechts am Punkt x ausgerichtet.
Pen.prototype.pill = function (x, y, s, color, r) {
  var ctx = this.ctx, left = x - this.width(s) - 20;
  ctx.beginPath();
  if (design === 'classic') {
    ctx.arc(left + r, y, r, Math.PI / 2, Math.PI * 1.5);
    ctx.arc(x - r, y, r, -Math.PI / 2, Math.PI / 2);
    ctx.closePath();
  } else framePath(ctx, left, y - r, x - left, 2 * r, r * 0.55);
  ctx.fillStyle = C.panel;
  ctx.fill();
  ctx.strokeStyle = color;
  ctx.lineWidth = 2;
  ctx.stroke();
  this.text(left + 10, y, s, 'left', C.text);
};

var watcher = new IntersectionObserver(function (list) {
  var fresh = false;
  list.forEach(function (e) { e.target.away = !e.isIntersecting; fresh = fresh || e.isIntersecting; });
  if (fresh) queueDraw();
}, { rootMargin: '120px' });

// Eine neue Zeichenfläche für paint.
function plot(cls) {
  var cv = el('canvas', cls);
  cv.setAttribute('aria-hidden', 'true');
  watcher.observe(cv);
  return cv;
}
// Zeichnet nur, wenn sich etwas Sichtbares geändert hat. Flächen außerhalb
// des Bildschirms behalten ihr letztes Bild, bis sie wieder in Sicht kommen.
function paint(cv, state, fn) {
  var box = cv.getBoundingClientRect(), w = box.width, h = box.height;
  var dpr = Math.min(4, devicePixelRatio || 1);
  var key = [w, h, dpr, C.look, lang, fontsReady, state].join('|'), look = C.look + w;
  if (!w || !h || cv.key === key || (cv.away && cv.look === look)) return;
  cv.key = key;
  cv.look = look;
  // So rundet auch der Browser die Fläche, sonst würde er das Bild nachskalieren.
  var x = box.left + scrollX, y = box.top + scrollY;
  var pw = Math.round((x + w) * dpr) - Math.round(x * dpr), ph = Math.round((y + h) * dpr) - Math.round(y * dpr);
  if (cv.width !== pw || cv.height !== ph) { cv.width = pw; cv.height = ph; }
  var ctx = cv.getContext('2d');
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  ctx.clearRect(0, 0, w, h);
  var pen = new Pen(ctx, dpr);
  fn(pen, w, h);
  pen.flush();
  if (hover && hover.cv === cv) drawHover();
}

// ---- Werte beim Überfahren oder per Pfeiltasten

// Die Linie wandert in die jeweilige Karte und wird deshalb gemerkt.
var hover = null, line = null;
function drawHover() {
  var cv = hover.cv, p = cv.plot, tip = $('tip');
  var k = Math.max(0, Math.min(p.n - 1, hover.k)), rows = p.rows(k);
  if (!rows) { tip.hidden = line.hidden = true; return; }
  var x = p.x0 + k * p.pitch, box = cv.getBoundingClientRect();
  if (line.parentNode !== cv.parentNode) cv.parentNode.appendChild(line);
  line.style.left = x + 'px';
  line.style.top = p.top + 'px';
  line.style.height = p.base - p.top + 'px';
  line.hidden = false;
  tip.replaceChildren(el('p', '', p.time(k)));
  rows.forEach(function (r) {
    var item = el('p'), mark = el('i');
    mark.style.background = r[0];
    item.append(mark, el('b', '', r[1]), el('span', '', r[2]));
    tip.appendChild(item);
  });
  placeTip(box.left + x - 12, box.left + x + 12, box.top + p.top);
}
// Stellt den Hinweis rechts neben eine Stelle, notfalls links davon.
function placeTip(before, after, top) {
  var tip = $('tip'), left = after;
  tip.hidden = false;
  if (left + tip.offsetWidth > innerWidth - 8) left = before - tip.offsetWidth;
  top = Math.max(8, Math.min(innerHeight - tip.offsetHeight - 8, top));
  tip.style.transform = 'translate(' + Math.round(Math.max(8, left)) + 'px,' + Math.round(top) + 'px)';
}
// Hinweise zu Navigation und Einhängepunkten. title-Attribute zeigt der
// Browser in seiner eigenen Schrift, deshalb übernimmt das dieselbe Box.
function note(e) {
  if (hover) return;
  var at = e.type !== 'focusout' && e.pointerType !== 'touch' && e.target.closest('[data-tip]');
  $('tip').hidden = true;
  if (!at) return;
  $('tip').replaceChildren(el('p', at.dataset.tTip ? '' : 'own', at.dataset.tip));
  var box = at.getBoundingClientRect();
  placeTip(box.left - 8, box.right + 8, box.top);
}
function endHover() {
  if (!hover) return;
  hover = null;
  $('tip').hidden = line.hidden = true;
}
function bindHover(cv) {
  function follow(e) {
    var p = cv.plot;
    if (!p) return;
    var k = Math.round((e.clientX - cv.getBoundingClientRect().left - p.x0) / p.pitch);
    if (k < -1 || k > p.n) { endHover(); return; }
    hover = { cv: cv, k: Math.max(0, Math.min(p.n - 1, k)) };
    drawHover();
  }
  cv.addEventListener('pointermove', follow);
  cv.addEventListener('pointerdown', follow);
  cv.addEventListener('pointerleave', endHover);
  cv.addEventListener('blur', endHover);
  cv.addEventListener('keydown', function (e) {
    var step = e.key === 'ArrowLeft' ? -1 : e.key === 'ArrowRight' ? 1 : 0;
    if (e.key === 'Escape') endHover();
    if (!step || !cv.plot) return;
    e.preventDefault();
    var from = hover && hover.cv === cv ? hover.k + step : cv.plot.n - 1;
    hover = { cv: cv, k: Math.max(0, Math.min(cv.plot.n - 1, from)) };
    drawHover();
  });
}

// ---- Kennzahlen mit 3D-Ring

// Die Zahl bekommt den Platz links vom Ring abzüglich GAP. Alle vier richten
// sich nach "48°C", nur eine breitere wie "100%" wird für sich allein kleiner.
var GAP = 14, MIDDLE = 61; // MIDDLE ist die gemeinsame Mittelachse von Zahl und Ring
// Mit last ist es die große Fassung der Ansicht "System" mit drei Zeilen darunter.
function gauge(id, share, value, sub, more, last) {
  if (design === 'synchro') { syncGauge($(id), share, value, sub, more, last); return; }
  var card = $(id), color = has(share) ? heat(share) : C.free, tiny = innerWidth < 360, dpr = devicePixelRatio || 1;
  card.style.setProperty('--c', color);
  var hero = last !== undefined, middle = !hero ? MIDDLE : mode() === 'm' ? 68 : 66, drop = hero && mode() !== 'm' ? 20 : 0;
  var place = ringPlace(card.clientWidth, hero), node = card.querySelector('.value');
  dots(node, value, mode() !== 'm' ? 3 : tiny ? 1.5 : 2, place.left - GAP - node.offsetLeft, tiny ? 2 : 0, hero ? '100%' : '48°C');
  node.style.top = Math.round((middle - node.offsetHeight / 2) * dpr) / dpr + 'px';
  setText(card.querySelector('.sub'), sub);
  setText(card.querySelector('.more'), more);
  if (hero) setText(card.querySelector('.last'), last);
  var n = 34, on = lit(share, n);
  paint(card.querySelector('.plot'), [on, color].join(), function (pen, w) {
    var at = ringPlace(w, hero);
    ring(pen, at.cx, middle + drop - 5.5 * at.s, at.s, n, on, color, 1);
  });
}
// Ruft fn für n Punkte auf einer Ellipse auf, das dritte Argument ist 0 hinten und 1 vorn.
function around(n, cx, cy, rx, ry, fn) {
  for (var i = 0; i < n; i++) {
    var a = 2 * Math.PI * i / n;
    fn(cx + rx * Math.cos(a), cy + ry * Math.sin(a), (1 + Math.sin(a)) / 2);
  }
}
// Zahl der farbigen von n Punkten: mindestens einer, voll erst bei 100 %.
function lit(share, n) {
  if (!has(share) || share <= 0) return 0;
  return share >= 1 ? n : Math.max(1, Math.min(n - 1, Math.round(share * n)));
}
// Größe und Lage des Rings in einer Karte der Breite w, left ist seine linke Kante.
function ringPlace(w, hero) {
  var big = Math.min(mode() === 'm' ? 1 : 1.2, w / 270);
  if (hero) return { s: big, cx: w - 14 - 57 * big, left: w - 15 - 114 * big };
  var s = Math.min(1, w / (w < 260 ? 345 : 300)), cx = w - 9 - 57 * s;
  return { s: s, cx: cx, left: cx - 57 * s - 1 };
}
// Der Ring beginnt links und läuft vorn herum. Vordere Punkte sind groß,
// hintere klein; zwei blassere Lagen darunter geben ihm Höhe. Der feine Innenring
// beginnt bei side = 1 rechts, bei -1 links.
function ring(pen, cx, cy, s, n, on, color, side) {
  var i, a, d, layer, f = Math.max(1, s);
  for (i = 0; i < 80; i++) {
    a = i * Math.PI / 40;
    pen.dot(cx + 57 * s * Math.cos(a), cy + (3.5 + 36 * Math.sin(a)) * s, 0.6 * f, C.free);
  }
  for (i = 0; i < n; i++) {
    a = 2 * Math.PI * i / n;
    pen.dot(cx + side * 28.6 * s * Math.cos(a), cy + (5.5 + 16.7 * Math.sin(a)) * s, (i < on ? 0.95 : 0.8) * f, i < on ? color : C.free, i < on ? 0.8 : 1);
  }
  pen.flush();
  for (layer = 2; layer >= 0; layer--) {
    for (i = 0; i < n; i++) {
      a = 2 * Math.PI * i / n;
      d = (1 + Math.sin(a)) / 2;
      pen.dot(cx - 46 * s * Math.cos(a), cy + (27.5 * Math.sin(a) + layer * 5.6) * s,
        (i < on ? 1 + 3.2 * d : 0.8 + 2.1 * d) * s,
        i < on ? color : C.free, [1, 0.6, 0.35][layer] * Math.min(1, 0.55 + d));
    }
    pen.flush();
  }
}
