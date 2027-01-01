// Prüft die Abläufe aus chat/chat.js und chat/live.js mit Node statt im Browser:
// node testdata/chat.js <Skript mit buildChat>. Aufgerufen von TestChatClient.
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
  replaceChildren(...nodes) { this.nodes = []; this.append(...nodes); }
  remove() { this.parent.nodes.splice(this.parent.nodes.indexOf(this), 1); }
  querySelector(name) { return (this.found = this.found || {})[name] = this.found[name] || new Element(name); }
  querySelectorAll() { return []; }
  getContext() { return { beginPath() {}, arc() {}, fill() {} }; }
}
for (const name of ['setAttribute', 'addEventListener', 'focus', 'select', 'showModal', 'close', 'scrollIntoView']) Element.prototype[name] = function () {};

const page = {}, sockets = [], store = { 'lildashboard-chat-session': 'ses_old' };
const words = { 'chat.retryAt': 'next {time}' };
Object.assign(globalThis, {
  $: function (id) { return page[id] = page[id] || new Element(id); },
  el: function (tag, cls, text) { const n = new Element(tag); n.className = cls || ''; if (text !== undefined) n.textContent = text; return n; },
  t: function (key, v) { return (words[key] || key).replace(/\{(\w+)\}/g, function (_, k) { return v[k]; }); },
  setText: function (n, text) { n.textContent = text; },
  clock: function (ms) { return new Date(ms).toISOString().slice(11, 19); },
  dayMonth: function (ms) { return new Date(ms).toISOString().slice(5, 10); },
  PROVIDERS: new Proxy({}, { get: function () { return ['', '<svg/>']; } }),
  LOCALE: 'en', lang: 'en', demo: null, data: null, view: 'chat', root: { dataset: {} },
  location: { protocol: 'https:', host: 'test' },
  sessionStorage: { getItem: (k) => store[k] || null, setItem: (k, v) => { store[k] = v; }, removeItem: (k) => { delete store[k]; } },
  addEventListener: function () {}, dispatchEvent: function () {},
  fetch: async function () { return { ok: true, json: async () => ({ authenticated: true, chat: true, days: 5 }) }; },
  WebSocket: class { constructor() { this.readyState = 1; this.sent = []; sockets.push(this); } send(raw) { this.sent.push(JSON.parse(raw)); } close() {} },
});
WebSocket.OPEN = 1;
$('chat-panel').hidden = true;
$('chat-thinking').append(new Element('span'));
const chat = (0, eval)('(function () {\n' + require('node:fs').readFileSync(process.argv[2], 'utf8') + '\nreturn buildChat();\n})()');

(async function () {
  chat.draw();
  await new Promise(setImmediate);
  const ws = sockets[0], feed = $('chat-feed');
  const receive = function (type, data) { ws.onmessage({ data: JSON.stringify({ type: type, data: data }) }); };
  const session = function (id) { return { id: id, title: id, metadata: {}, time: { updated: 1, archived: 0 }, model: { id: 'free', providerID: 'opencode' } }; };
  const message = function (role, text, error) { return { info: { role: role, error: error }, parts: text ? [{ id: text, type: 'text', text: text }] : [] }; };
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
  $('chat-text').value = 'hello';
  $('chat-send').onclick();
  receive('sessions', [session('ses_old'), session('ses_new')]);
  receive('started', 'ses_new');
  assert.deepEqual(sent().map(function (c) { return c.action + c.id; }), ['send'], 'no second command while sending');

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
  assert.deepEqual(shown(), ['a', 'b', 'chat.noAnswer', 'c', 'chat.gone', 'dchat.modelError', 'e', 'chat.aborted'].map(function (text, i) { return [0, 3, 6].includes(i) ? text : '/*bubble*/' + text; }));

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

  $('chat-models').scrollTop = 500;
  $('chat-q').value = 'free';
  $('chat-q').oninput();
  assert.equal($('chat-models').scrollTop, 0, 'matches must not stay out of sight');
})().catch(function (e) { console.error(e); process.exit(1); });
