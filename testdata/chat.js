// Prüft die Abläufe aus chat/chat.js und chat/live.js mit Node statt im Browser:
// node testdata/chat.js <Skript mit buildChat und den Hilfen der Seite>. Aufgerufen von TestChatClient.
'use strict';
const assert = require('node:assert');

class Element {
  constructor(tag) {
    Object.assign(this, { tag: tag, nodes: [], dataset: {}, style: {}, value: '', className: '', scrollTop: 0, scrollHeight: 0, clientHeight: 0 });
    this.classList = { add() {}, remove() {}, toggle() {} };
  }
  get textContent() { return this.nodes.map(function (n) { return n.textContent === undefined ? String(n) : n.textContent; }).join(''); }
  set textContent(text) { this.nodes = text === '' ? [] : [text]; }
  set innerHTML(_) { this.nodes = [new Element('svg')]; }
  get children() { return this.nodes.filter(function (n) { return n instanceof Element; }); }
  get childElementCount() { return this.children.length; }
  get firstChild() { return this.nodes[0]; }
  get lastChild() { return this.nodes[this.nodes.length - 1]; }
  append(...nodes) { nodes.forEach((n) => { if (n instanceof Element) n.parent = this; this.nodes.push(n); }); }
  prepend(n) { n.parent = this; this.nodes.unshift(n); }
  moveBefore(n) { n.remove(); this.append(n); }
  get isConnected() { return this === page['chat-messages'] || !!this.parent?.isConnected; }
  get protocol() { return new URL(this.href).protocol; }
  get hostname() { return new URL(this.href).hostname; }
  async decode() {}
  async play() { this.playing = true; }
  appendChild(n) { this.append(n); return n; }
  replaceChildren(...nodes) { this.nodes = []; this.append(...nodes); }
  remove() { this.parent.nodes.splice(this.parent.nodes.indexOf(this), 1); }
  querySelector(name) { return (this.found = this.found || {})[name] = this.found[name] || new Element(name); }
  querySelectorAll(selector) {
    return this.children.flatMap(n => [
      ...(n.tag === selector || '.' + n.className === selector ? [n] : []),
      ...n.querySelectorAll(selector)
    ]);
  }
  getContext() { return { beginPath() {}, arc() {}, fill() {} }; }
  cloneNode() { return new Element(this.tag); }
}
for (const name of ['setAttribute', 'addEventListener', 'focus', 'select', 'showModal', 'close', 'scrollIntoView']) Element.prototype[name] = function () {};

let intersect;
const phone = { matches: false, addEventListener(_, fn) { this.change = fn; }, set(value) { this.matches = value; this.change(); } };
const page = {}, sockets = [], store = { 'lildashboard-chat-session': 'ses_old' };
const words = { 'chat.retryAt': 'next {time}' };
Object.assign(globalThis, {
  $: function (id) { return page[id] = page[id] || new Element(id); },
  el: function (tag, cls, text) { const n = new Element(tag); n.className = cls || ''; if (text !== undefined) n.textContent = text; return n; },
  t: function (key, v) { return (words[key] || key).replace(/\{(\w+)\}/g, function (_, k) { return v[k]; }); },
  setText: function (n, text) { n.textContent = text; },
  dateTime: function (at) { return new Date(at).toISOString(); },
  clock: function (ms) { return new Date(ms).toISOString().slice(11, 19); },
  dayMonth: function (ms) { return new Date(ms).toISOString().slice(5, 10); },
  weekOf: function () { return null; },
  PROVIDERS: new Proxy({}, { get: function () { return ['', '<svg/>']; } }),
  LOCALE: 'en', lang: 'en', demo: null, data: null, view: 'chat', root: { dataset: {} },
  window: {}, matchMedia: () => phone,
  ResizeObserver: class { observe() {} },
  location: { protocol: 'https:', host: 'test' },
  sessionStorage: { getItem: (k) => store[k] || null, setItem: (k, v) => { store[k] = v; }, removeItem: (k) => { delete store[k]; } },
  addEventListener: function () {}, dispatchEvent: function () {}, document: { addEventListener: function () {}, hidden: false },
  fetch: async function () { return { ok: true, json: async () => ({ authenticated: true, chat: true, days: 5 }) }; },
  bytes: n => [n, "B"],
  IntersectionObserver: class { constructor(cb) { intersect = cb; } observe() {} unobserve() {} },
  WebSocket: class { constructor() { this.readyState = 1; this.sent = []; sockets.push(this); } send(raw) { this.sent.push(JSON.parse(raw)); } close() {} },
});
WebSocket.OPEN = 1;
$('chat-panel').hidden = true;
$('chat-thinking').append(new Element('span'));
const chat = (0, eval)('(function () {\n' + require('node:fs').readFileSync(process.argv[2], 'utf8') + '\nreturn buildChat();\n})()');

(async function () {
  chat.draw();
  await new Promise(setImmediate);
  let ws = sockets[0];
  const feed = $('chat-feed');
  const receive = function (type, data, session) { ws.onmessage({ data: JSON.stringify({ type: type, data: data, session: session }) }); };
  const session = function (id) { return { id: id, title: id, metadata: {}, time: { updated: 1, archived: 0 }, model: { id: 'free', providerID: 'opencode' } }; };
  const message = function (role, text, error, model) { return { info: { role, error, model }, parts: text ? [{ id: text, type: 'text', text: text }] : [] }; };
  const shown = function () { return $('chat-messages').children.map(function (n) { return n.textContent; }); };
  const sent = function () { return ws.sent.splice(0); };
  receive('ready', { folder: '~', providers: [{ id: 'opencode', models: [{ id: 'free', name: 'Free', variants: [] }] }, { id: 'openrouter', models: [], reason: 'nokey' }] });
  receive('sessions', [session('ses_old')]);
  assert.deepEqual(sent(), [{ action: 'open', id: 'ses_old' }], 'restore the last session after connecting');
  receive('error', 'request');
  receive('sessions', [session('ses_old')]);
  assert.deepEqual(sent(), [], 'restore only once');
  receive('history', { id: 'ses_old', messages: [message('user', 'one'), message('assistant', 'two')] });

  // Bis 1.8.4 öffnete jede Liste wieder die alte Session, mitten im Senden eines neuen Chats.
  $('chat-new').onclick();
  assert.equal(store['lildashboard-chat-session'], undefined, 'a new chat must survive a reload');
  assert.deepEqual(sent(), [{ action: 'close' }], 'the server must stop sending the old chat');
  $('chat-text').value = 'hello';
  $('chat-send').onclick();
  receive('sessions', [session('ses_old'), session('ses_new')]);
  receive('started', { id: 'ses_new', text: 'hello', own: true });
  assert.deepEqual(sent().map(function (c) { return c.action + c.id; }), ['send'], 'no second command while sending');
  assert.equal($('chat-text').value, '');

  const status = function () { return $('chat-thinking').lastChild.textContent; };
  const soon = new Date(); soon.setHours(23, 59, 0, 0);
  receive('retry', { reason: 'limit', next: +soon });
  assert.equal(status(), 'chat.limit next ' + clock(soon));
  receive('retry', { reason: 'down', next: +soon + 86400000 });
  assert.equal(status(), 'chat.down next ' + dayMonth(+soon + 86400000) + ' ' + clock(soon));
  receive('retry', {});
  assert.equal(status(), 'chat.retry');
  receive('part', { id: 'p', type: 'text', text: 'Hel' });
  assert.equal(status(), 'code.running', 'the retry ends with the next text');

  // Wer weiter oben liest, bleibt am Ende der Antwort dort.
  Object.assign(feed, { scrollHeight: 1000, clientHeight: 100, scrollTop: 50 });
  receive('history', { id: 'ses_new', messages: [message('user', 'hello'), message('assistant', 'Hello')] });
  assert.equal(feed.scrollTop, 50);
  receive('history', { id: 'ses_old', messages: [message('user', 'one'), message('assistant', 'two')] });
  assert.equal(feed.scrollTop, 1000);

  const failed = { name: 'APIError', reason: 'gone' }, aborted = { name: 'MessageAbortedError' };
  receive('history', { id: 'ses_old', messages: [message('user', 'a'), message('assistant', ''), message('assistant', 'b'), message('assistant', ''),
    message('user', 'c'), message('assistant', '', failed), message('assistant', 'd', { name: 'APIError' }), message('user', 'e'), message('assistant', '', aborted)] });
  assert.deepEqual(shown(), ['a', 'b', 'chat.noAnswer', 'c', 'chat.gone', 'dchat.modelError', 'e', 'chat.aborted'].map(function (text, i) { return [0, 3, 6].includes(i) ? text : 'Free' + text; }));

  // Eine Verzweigung bekommt ihr Modell erst kurz vor dem Verlauf.
  const fork = session('ses_fork');
  delete fork.model;
  receive('sessions', [session('ses_old'), fork]);
  receive('sessionModel', { id: 'ses_fork', model: { id: 'free', providerID: 'opencode' } });
  receive('history', { id: 'ses_fork', messages: [message('user', 'a')] });
  $('chat-text').value = 'go on';
  $('chat-text').oninput();
  assert.equal($('chat-send').disabled, false, 'a fork keeps its model');
  receive('history', { id: 'ses_old', messages: [message('user', 'a')] });

  // Ein Fehler ohne Antwort steht nur in der Fehlerzeile, ein überstandener verschwindet.
  for (const [messages, want] of [[[message('user', 'a')], 'chat.tooLong'], [[message('user', 'a'), message('assistant', 'b')], '']]) {
    receive('error', 'tooLong');
    assert.equal($('chat-error').textContent, 'chat.tooLong');
    receive('history', { id: 'ses_old', messages: messages });
    assert.equal($('chat-error').textContent, want);
  }

  // ---- Mehrere Geräte
  // Die Nachricht kommt von einem anderen Gerät, der eigene Entwurf bleibt stehen.
  $('chat-text').value = 'my draft';
  receive('started', { id: 'ses_old', text: 'from the phone', yolo: true });
  assert.equal($('chat-text').value, 'my draft');
  assert.equal(shown().pop(), 'from the phone');
  assert.equal($('chat-yolo').textContent, 'YOLO chat.on', 'everyone sees that approvals are automatic');
  assert.equal($('chat-stop').hidden, false, 'every device can stop it');
  receive('part', { id: 'x', type: 'text', text: 'foreign' }, 'ses_new');
  receive('started', { id: 'ses_new', text: 'elsewhere' });
  assert.equal(shown().pop(), 'from the phone', 'output of another chat stays out');
  receive('part', { id: 'y', type: 'text', text: 'Hi' }, 'ses_old');
  receive('history', { id: 'ses_old', messages: [message('user', 'from the phone'), message('assistant', 'Hi')] });
  assert.equal($('chat-text').value, 'my draft');
  assert.equal($('chat-yolo').textContent, 'YOLO chat.off', 'only for that one message');

  // Mitten in einer Antwort dazugekommen: alles Bisherige, offene Rückfragen, danach geht es weiter.
  sent();
  const turn = { modelID: 'free', providerID: 'opencode' };
  receive('history', { id: 'ses_new', messages: [message('user', 'q', null, turn), message('assistant', 'Hel')],
    live: { yolo: false, asks: [{ id: 'ask_1', permission: 'bash', patterns: ['ls'] }] } });
  receive('delta', { id: 'Hel', text: 'lo' }, 'ses_new');
  receive('part', { id: 'z', type: 'text', text: 'more' }, 'ses_new');
  assert.deepEqual(shown(), ['q', 'FreeHellomore'], 'the same answer goes on');
  assert.equal(status(), 'chat.waiting');
  $('chat-asks').children[0].children[1].onclick();
  assert.deepEqual(sent(), [{ action: 'allow', id: 'ask_1', session: 'ses_new' }], 'an approval names its chat');
  receive('error', 'stale');
  assert.equal($('chat-error').textContent, 'chat.stale');
  receive('resolved', 'ask_1', 'ses_new');
  assert.equal($('chat-asks').childElementCount, 0);
  assert.equal(status(), 'code.running');

  // Markdown aus Verlauf und Stream, auch wenn mitten im Begrenzer getrennt wird.
  const code = 'x  = 1\n\tlong_name = "<b>"  ';
  const raw = ['## Überblick 😄', '- **Eins**', '- Zwei', '3. Drei', '> `Wert`',
    '| A | B |', '|:-|--:|', '| 1 | 2 |', '| 3 | 4 |', '', '```js', code, '```', '',
    '[Link](https://example.test/) [bad](javascript:alert()) <img src=x>'].join('\n');
  receive('history', { id: 'ses_new', messages: [message('user', raw, null, turn)], live: { asks: [] } });
  receive('part', { id: 'md', type: 'text', text: '' });
  for (const text of raw) receive('delta', { id: 'md', text });
  const formatted = $('chat-messages').querySelectorAll('.chat-markdown');
  assert.equal(formatted.length, 2);
  for (const body of formatted) {
    for (const tag of ['h2', 'strong', 'ul', 'ol', 'blockquote', 'table', 'pre', 'a']) assert.equal(body.querySelectorAll(tag).length, 1, tag);
    assert.equal(body.querySelectorAll('td').length, 4);
    assert.equal(body.querySelectorAll('pre')[0].textContent, code);
    assert.equal(body.querySelectorAll('a')[0].rel, 'noopener noreferrer');
    assert.equal(body.querySelectorAll('img').length, 0);
    assert.ok(body.textContent.includes('<img src=x>'));
  }
  assert.equal(formatted[0].textContent, formatted[1].textContent);
  receive('part', { id: 'md', type: 'text', text: 'updated' });
  assert.equal(formatted[1].textContent, 'updated');
  assert.equal(formatted[0].querySelectorAll('pre')[0].textContent, code);
  receive('started', { id: 'ses_new', text: 'again', model: { id: 'other', providerID: 'opencode' } });
  receive('part', { id: 'md', type: 'text', text: 'new' });
  assert.equal(formatted[1].textContent, 'updated', 'part IDs can recur in a later answer');
  assert.equal(shown().pop(), 'othernew', 'the model on the sending device owns this turn');

  // In einem anderen Chat wartet etwas.
  receive('state', { id: 'ses_old', state: 'waiting' });
  assert.equal($('chat-manage').className, 'waiting');
  receive('state', { id: 'ses_old', state: '' });
  assert.equal($('chat-manage').className, '');

  // Nach einem Abbruch ist eine offene Rückfrage gesperrt, bis der neue Stand da ist.
  $('chat-asks').querySelectorAll = function () { return this.children.flatMap(function (box) { return box.children.slice(1); }); };
  receive('history', { id: 'ses_old', messages: [message('user', 'a')], live: { asks: [{ id: 'ask_2', permission: 'bash', patterns: ['ls'] }] } });
  const buttons = $('chat-asks').querySelectorAll();
  assert.deepEqual(buttons.map(function (b) { return !!b.disabled; }), [false, false]);
  const gone = sockets.length;
  ws.onclose({ code: 1006 });
  assert.deepEqual(buttons.map(function (b) { return b.disabled; }), [true, true], 'an old request must not be answered blindly');
  while (sockets.length === gone) await new Promise(function (r) { setTimeout(r, 20); });
  ws = sockets[sockets.length - 1];
  receive('ready', { folder: '~', providers: [{ id: 'opencode', models: [{ id: 'free', name: 'Free', variants: [] }] }] });
  receive('sessions', [session('ses_old'), session('ses_new')]);
  assert.deepEqual(sent(), [{ action: 'open', id: 'ses_old' }]);

  // Die Verbindung reißt beim Senden ab. Ansicht und Entwurf bleiben, und kam die Nachricht
  // noch an, steht sie nicht zum zweiten Mal im Eingabefeld.
  receive('history', { id: 'ses_old', messages: [message('user', 'a')] });
  for (const [last, want] of [['lost?', ''], ['a', 'lost?']]) {
    $('chat-text').value = 'lost?';
    $('chat-send').onclick();
    ws.onclose({ code: 1006 });
    assert.equal($('chat-panel').hidden, false);
    assert.equal($('chat-link').textContent, 'connecting');
    assert.equal($('chat-send').disabled, true);
    const before = sockets.length;
    while (sockets.length === before) await new Promise(function (r) { setTimeout(r, 20); });
    ws = sockets[sockets.length - 1];
    receive('ready', { folder: '~', providers: [{ id: 'codex', models: [{ id: 'other', name: 'Other', variants: [] }] }, { id: 'opencode', models: [{ id: 'free', name: 'Free', variants: [] }] }] });
    assert.equal($('chat-link').textContent, '');
    assert.equal($('chat-model').title, 'OpenCode Zen · free', 'the selected model survives');
    receive('sessions', [session('ses_old'), session('ses_new')]);
    assert.deepEqual(sent(), [{ action: 'open', id: 'ses_old' }]);
    receive('history', { id: 'ses_old', messages: [message('user', 'a'), message('user', last)] });
    assert.equal($('chat-text').value, want);
  }

  $('chat-models').scrollTop = 500;
  $('chat-q').value = 'free';
  $('chat-q').oninput();
  assert.equal($('chat-models').scrollTop, 0, 'matches must not stay out of sight');

  // Lesbare Modellnamen, FREE-Schildchen, Alle/Free-Filter und Suche nach Name und ID.
  receive('ready', { folder: '~', providers: [
    { id: 'openrouter', models: [
      { id: 'google/gemma-4-31b-it:free', name: 'Gemma 4 31B', maker: 'Google', free: true, variants: [] },
      { id: 'google/gemma-4-31b-it', name: 'Gemma 4 31B', maker: 'Google', variants: [] }
    ] },
    { id: 'agy', models: [
      { id: 'gemini-4-neon', name: 'Neon 4', variants: ['low', 'high'] }
    ] }
  ] });
  assert.equal($('chat-model').textContent, 'Gemma 4 31Bchat.free', 'readable name and FREE tag on model button');
  assert.equal($('chat-model').title, 'OpenRouter · google/gemma-4-31b-it:free', 'real ID remains in title');
  $('chat-q').value = '';
  $('chat-free').onclick();
  assert.equal($('chat-models').children.length, 1, 'Free filter hides providers without free models');
  assert.equal($('chat-models').children[0].children.length, 2, 'group header + 1 free model');
  assert.equal($('chat-models').children[0].children[1].title, 'google/gemma-4-31b-it:free', 'real ID in row title');
  $('chat-all').onclick();
  assert.equal($('chat-models').children.length, 2, 'All filter restores every provider');
  $('chat-q').value = 'gemini-4-neon';
  $('chat-q').oninput();
  assert.equal($('chat-models').children.length, 1, 'search finds model by raw ID');
  $('chat-q').value = 'Neon 4';
  $('chat-q').oninput();
  assert.equal($('chat-models').children.length, 1, 'search finds model by readable name');
  // Modell wählen und echte ID beim Senden behalten.
  sent();
  $('chat-models').children[0].children[1].onclick();
  assert.equal($('chat-model').textContent, 'Neon 4');
  assert.equal($('chat-model').title, 'Gemini · agy · gemini-4-neon');
  assert.deepEqual(sent(), [{ action: 'close' }], 'switching agent closes previous session');
  $('chat-text').value = 'ping';

  // Das Handy übernimmt Auswahl und Entwurf und verwendet dieselben Freigaben.
  phone.set(true);
  assert.equal($('chat-model').parent, $('chat-sheet-model'));
  assert.equal($('chat-manage').parent, $('chat-sheet-chat'));
  assert.equal($('chat-send').parent, $('chat-panel').querySelector('.chat-line'));
  assert.deepEqual(['name', 'choice', 'effort', 'mode'].map(k => $('chat-' + k).textContent),
    ['Gemini · agy', 'Neon 4', ' · low', ' · YOLO chat.off']);
  globalThis.confirm = () => false;
  $('chat-yolo').onclick();
  assert.equal($('chat-mode').textContent, ' · YOLO chat.off');
  globalThis.confirm = () => true;
  $('chat-yolo').onclick();
  assert.equal($('chat-mode').textContent, ' · YOLO chat.on');
  $('chat-ask').onclick();
  $('chat-send').onclick();
  const command = sent()[0];
  assert.deepEqual([command.model, command.variant, command.text, command.yolo], ['gemini-4-neon', 'low', 'ping', false]);
  receive('started', { id: 'ses_agy', text: 'ping', own: true });
  assert.equal($('chat-stop').hidden, false);
  assert.equal($('chat-status').title, 'code.running');
  phone.set(false);
  assert.equal($('chat-stop').parent, $('chat-panel').querySelector('.chat-options'));
  assert.equal($('chat-yolo').textContent, 'YOLO chat.off');
  // Verlauf zeigt lesbare Namen und findet sowohl Name als auch rohe ID.
  receive('sessions', [{ id: 'ses_or', title: 'Chat OR', metadata: {}, time: { updated: 2, archived: 0 }, model: { id: 'google/gemma-4-31b-it:free', providerID: 'openrouter' } }]);
  $('chat-manage').onclick();
  assert.equal($('chat-list').children.length, 1);
  assert.ok($('chat-list').children[0].textContent.includes('Gemma 4 31B · Google'), 'history displays readable name and maker');
  assert.ok($('chat-list').children[0].textContent.includes('chat.free'), 'history displays FREE badge');
  $('chat-filter').value = 'gemma-4-31b-it:free';
  $('chat-filter').oninput();
  assert.equal($('chat-list').children.length, 1, 'history filter matches raw ID');
  $('chat-filter').value = 'Gemma 4 31B';
  $('chat-filter').oninput();
  assert.equal($('chat-list').children.length, 1, 'history filter matches readable name');

  // ---- Alle auf dem System
  const other = function (id, provider, more) { return Object.assign({ id, provider, title: 'T' + id, folder: '~/' + provider, updated: 1, size: 2048 }, more); };
  const stored = [other('a', 'codex'), other('b', 'codex', { locked: 'open' }), other('c', 'claude'), other('d', 'codex'), other('e', 'agy', { lilchat: true })];
  const list = () => $('chat-list').children.filter((n) => n.className === 'chat-found' && !n.hidden);
  const titles = () => list().map((n) => n.children[1].children[1].children[0].textContent);
  const inBulk = (tag) => $('chat-bulk').querySelectorAll(tag);
  const chip = (name) => $('chat-origins').children.find((n) => n.textContent.startsWith(name));
  let asked = [], answer = true;
  globalThis.confirm = (text) => { asked.push(text); return answer; };
  $('chat-manager').showModal = function () { this.open = true; };
  $('chat-manager').close = function () { this.open = false; };
  $('chat-text').value = 'draft';
  sent();
  $('chat-system').onclick();
  assert.deepEqual(sent(), [{ action: 'system' }]);
  $('chat-scan').onclick();
  assert.deepEqual(sent(), [], 'one listing at a time');
  receive('system', { sessions: stored, reasons: { opencode: 'nocli' } });
  assert.deepEqual(titles(), ['Ta', 'Tb', 'Tc', 'Td', 'Te']);
  assert.ok($('chat-origins').textContent.includes('Codex 3') && $('chat-origins').textContent.includes('OpenCode · chat.nocli'));
  assert.deepEqual(list().map((n) => n.children[0].disabled), [false, true, false, false, false], 'an open session has no checkbox');
  assert.equal(list()[1].children[2].disabled, true);
  assert.ok(list()[1].textContent.includes('chat.open') && list()[4].textContent.includes('LilChat'));
  $('chat-filter').value = '~/CLAUDE';
  $('chat-filter').oninput();
  assert.deepEqual(titles(), ['Tc'], 'search in the folder');
  inBulk('input')[0].checked = true;
  inBulk('input')[0].onchange();
  $('chat-filter').value = '';
  $('chat-filter').oninput();
  assert.deepEqual(list().map((n) => !!n.children[0].checked), [false, false, true, false, false], 'all visible');
  chip('Codex').onclick();
  assert.deepEqual(titles(), ['Ta', 'Tb', 'Td']);
  chip('chat.all').onclick();
  assert.deepEqual(list().map((n) => !!n.children[0].checked), [false, false, false, false, false], 'hidden rows lose their mark');

  // Alle eines Anbieters: erst die Rückfrage, dann nur was frei ist, und jedes Ergebnis einzeln.
  words['chat.systemAsk'] = 'delete {n}?';
  chip('Codex').onclick();
  answer = false;
  inBulk('button')[0].onclick();
  assert.deepEqual(sent(), []);
  assert.ok(asked[0].includes('delete 2?') && asked[0].includes('Codex: 2') && asked[0].includes('chat.systemFinal') && asked[0].includes('chat.systemKept'), asked[0]);
  answer = true;
  inBulk('button')[0].onclick();
  assert.deepEqual(sent(), [{ action: 'systemDelete', ids: ['a', 'd'] }]);
  receive('systemProgress', { done: 1, total: 2 });
  assert.ok($('chat-bulk').textContent.includes('1 / 2'));
  assert.ok(list().every((n) => n.children[0].disabled));
  receive('systemDeleted', [{ id: 'a', outcome: 'deleted' }, { id: 'd', outcome: 'failed', reason: 'forked' }]);
  assert.deepEqual(titles(), ['Tb', 'Td']);
  const told = $('chat-outcome').textContent;
  assert.ok(told.includes('Tdchat.failed · chat.forked') && told.includes('Tbchat.skipped · chat.open') && !told.includes('Ta'), told);

  // Nur lesen: kein Eingabefeld. Danach geht es im eigenen Chat mit dem Entwurf weiter.
  sent();
  receive('sessions', [session('ses_old')]);
  receive('history', { id: 'ses_old', messages: [message('user', 'mine')] });
  $('chat-text').value = 'draft';
  list()[1].children[1].onclick();
  assert.deepEqual(sent(), [{ action: 'systemOpen', id: 'd' }]);
  receive('systemHistory', { id: 'other', messages: [message('user', 'late')] });
  assert.deepEqual(shown(), ['connecting …'], 'an answer for another session comes too late');
  receive('systemHistory', { id: 'd', messages: [message('user', 'q'), message('assistant', 'r')], more: 3 });
  assert.deepEqual(shown(), ['chat.systemMore', 'q', 'Codexr']);
  assert.deepEqual([$('chat-entry').hidden, $('chat-viewer').hidden, $('chat-send').disabled, $('chat-text').disabled], [true, false, true, true]);
  assert.equal(store['lildashboard-chat-session'], 'ses_old', 'a reload opens the own chat again');
  receive('part', { id: 'x', type: 'text', text: 'foreign' }, 'ses_old');
  assert.equal(shown().length, 3);
  $('chat-viewer').children.at(-1).onclick();
  assert.deepEqual(sent(), [{ action: 'open', id: 'ses_old' }]);
  receive('history', { id: 'ses_old', messages: [message('user', 'mine')] });
  assert.deepEqual([shown(), $('chat-text').value, $('chat-entry').hidden], [['mine'], 'draft', false]);

  // Ein anderes Gerät hat die gezeigte Session gelöscht.
  $('chat-system').onclick();
  receive('system', { sessions: stored, reasons: {} });
  list()[2].children[1].onclick();
  receive('systemHistory', { id: 'c', error: 'systemUnread' });
  assert.deepEqual(shown(), ['chat.systemUnread']);
  assert.equal($('chat-viewer').children[3].disabled, false);
  $('chat-manage').onclick();
  receive('system', { sessions: stored.map((s) => s.id === 'c' ? other('c', 'claude', { locked: 'recent' }) : s), reasons: {} });
  assert.equal($('chat-viewer').children[3].disabled, true, 'the lock of the shown session follows the listing');
  sent();
  receive('systemGone', ['c']);
  assert.deepEqual([sent(), $('chat-viewer').hidden], [[{ action: 'open', id: 'ses_old' }], true]);

  // Erst sichtbare Bildkarten abrufen. Auch nach dem Abgleich bleibt
  // der laufende Player im DOM. Alle anderen Karten warten auf einen Klick.
  const media = message('user', 'files');
  media.files = ['image/jpeg', 'video/mp4', 'audio/wav', 'application/pdf', 'text/plain', 'application/octet-stream']
    .map((mime, i) => ({ id: String(i), name: 'file' + i, size: 10, mime }));
  const files = () => receive('history', { id: 'ses_or', messages: [media] });
  files();
  const cards = $('chat-messages').querySelectorAll('.chat-file');
  const img = cards[0].querySelectorAll('img')[0];
  assert.equal(img.src, undefined);
  intersect([{ target: img, isIntersecting: true, intersectionRatio: 1 }]);
  assert.equal(img.src, '/api/chat/files/0/thumbnail');
  assert.equal(img.parent.href, '/api/chat/files/0/preview');
  for (const tag of ['audio', 'video', 'iframe', 'pre']) assert.equal($('chat-messages').querySelectorAll(tag).length, 0);
  assert.equal(cards[5].querySelectorAll('button').length, 0);
  assert.equal(cards[5].querySelectorAll('a')[0].href, '/api/chat/files/5/download');
  cards[1].querySelectorAll('button')[0].onclick();
  const video = cards[1].firstChild;
  assert.equal(video.src, '/api/chat/files/1/preview');
  assert.ok(video.playing);
  files();
  assert.equal($('chat-messages').querySelectorAll('img')[0], img);
  assert.equal($('chat-messages').querySelectorAll('video')[0], video);

  // Von einem anderen Gerät abgemeldet: Nichts vom Chat bleibt auf der Seite.
  ws.onclose({ code: 4007 });
  assert.equal($('chat-panel').hidden, true);
  assert.equal($('chat-notice').textContent, 'devices.revoked');
  assert.deepEqual([shown(), $('chat-recent').children, $('chat-text').value, store], [[], [], '', {}]);
  assert.deepEqual([$('chat-origins').children, $('chat-list').children, $('chat-outcome').children], [[], [], []]);
})().catch(function (e) { console.error(e); process.exit(1); });
