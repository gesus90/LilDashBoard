    var socket, login = $('chat-auth'), code = $('chat-code'), note = $('chat-notice'), reconnectBtn = $('chat-reconnect'), consoleBtn = $('chat-console');
    var checked = false, checking = false, authed = false, closing = false, halted = false, retryTimer = null, retryDelay = 1000;
    // Nur die Kennung des zuletzt gezeigten Chats, keine Anmeldung und kein Inhalt.
    var lastKey = 'lildashboard-chat-session', restoreId = '', restore = false;
    $('chat-warning').hidden = location.protocol === 'https:';
    try { restoreId = sessionStorage.getItem(lastKey) || ''; } catch (_) {}
    function remember(id) {
      restoreId = id || '';
      try {
        if (restoreId) sessionStorage.setItem(lastKey, restoreId);
        else sessionStorage.removeItem(lastKey);
      } catch (_) {}
    }
    function stopRetry() {
      if (retryTimer) { clearTimeout(retryTimer); retryTimer = null; }
    }
    function send(cmd) {
      if (socket && socket.readyState === WebSocket.OPEN) socket.send(JSON.stringify(cmd));
    }
    function drop() {
      if (!socket) return;
      var old = socket;
      socket = null;
      old.onclose = old.onmessage = old.onopen = null;
      old.close();
    }
    // Zurück zur Anmeldung. Danach ist nichts vom Chat mehr auf der Seite.
    function signOut(text) {
      stopRetry();
      drop();
      leave();
      clearChat();
      remember('');
      providers = sessions = [];
      provider = model = liveReply = null;
      headers.forEach(function (head) {
        head.replaceChildren();
        head.title = '';
      });
      $('chat-model').title = '';
      ['choices', 'recent', 'list', 'bulk', 'rail', 'models', 'variants', 'folder', 'model'].forEach(function (id) {
        $('chat-' + id).replaceChildren();
      });
      code.value = $('chat-filter').value = $('chat-q').value = '';
      authed = false;
      checked = true;
      form(true, text);
    }
    // form zeigt die Anmeldeseite, ready oder nur den Knopf zum Neuverbinden.
    function form(ready, text) {
      panel.hidden = true;
      $('chat-login').hidden = false;
      login.hidden = !ready;
      reconnectBtn.hidden = ready;
      login.querySelector('button').disabled = code.disabled = input.readOnly = false;
      note.textContent = text || '';
    }
    // Netzabbruch, Dienst-Neustart oder neues Token: Der Chat bleibt stehen und verbindet sich neu.
    // Der Entwurf und die Ansicht gehen dabei nicht verloren.
    function retryLater(wait) {
      linked = false;
      unsure = unsure || sending;
      sending = input.readOnly = false;
      lock(true); // Der neue Stand ersetzt sie, vielleicht ist inzwischen etwas anderes gefragt.
      if (panel.hidden) form(false, t('connecting'));
      else controls();
      stopRetry();
      retryTimer = setTimeout(function () {
        retryTimer = null;
        if (!closing && authed && view === 'chat') checkSession(true);
      }, wait);
    }
    function backOff() {
      var wait = retryDelay;
      retryDelay = Math.min(5000, retryDelay * 2);
      return wait;
    }
    function openSocket() {
      if (socket || closing) return;
      stopRetry();
      var ws = new WebSocket((location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + '/api/chat');
      socket = ws;
      login.querySelector('button').disabled = code.disabled = true;
      reconnectBtn.hidden = true;
      if (panel.hidden) note.textContent = t('connecting');
      ws.onopen = function () {
        if (socket === ws) note.textContent = '';
      };
      ws.onmessage = function (e) {
        if (socket !== ws) return;
        var msg = JSON.parse(e.data);
        // Nur einmal nach dem Verbinden. Später wäre ein neuer Chat noch ohne Session.
        if (msg.type === 'ready') { restore = true; retryDelay = 1000; }
        if (msg.type === 'sessions' && restore) {
          restore = false;
          var last = current || restoreId;
          receive(msg.type, msg.data);
          if (byID(last)) send({ action: 'open', id: last });
          return;
        }
        receive(msg.type, msg.data, msg.session);
      };
      ws.onclose = function (e) {
        if (socket !== ws) return;
        socket = null;
        if (closing) return;
        switch (e.code) {
          case 4001: signOut(label('expired')); return;
          case 4007: signOut(t('devices.revoked')); return;
          case 1008: signOut(label('invalid')); return;
          case 1013: case 4002:
            halted = true; // erst wieder auf Knopfdruck
            form(false, t(e.code === 1013 ? 'term.limit' : 'chat.start'));
            return;
          // Neues Token dieses Browsers oder neu gestartete Agenten: gleich weiter.
          case 4005: case 4006: retryLater(50); return;
        }
        retryLater(backOff());
      };
    }
    async function checkSession(force) {
      if (checking || socket || closing || retryTimer) return;
      if (!force && checked && (!authed || halted)) return;
      checking = true;
      halted = false;
      try {
        var res = await fetch('/api/session', { credentials: 'same-origin', cache: 'no-store' });
        if (!res.ok) throw new Error('status');
        var info = await res.json(), was = authed;
        checked = true;
        authed = !!(info.authenticated && info.chat);
        setSessionInfo(info);
        consoleBtn.hidden = !info.canChat;
        if (authed) openSocket();
        else if (was) signOut(label('expired'));
        else form(true, note.textContent);
      } catch (_) {
        if (authed) retryLater(backOff());
      } finally {
        checking = false;
      }
    }
    function saveDuration(days) {
      return fetch('/api/session/duration', {
        method: 'PUT',
        credentials: 'same-origin',
        cache: 'no-store',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ days: days })
      }).then(async function (res) {
        var info = res.ok ? await res.json() : null;
        if (res.status === 401 || info && !info.authenticated) {
          signOut(label('expired'));
          return { ok: false, expired: true };
        }
        if (!info) return { ok: false };
        setSessionInfo(info);
        dispatchEvent(new Event('lilsession'));
        return { ok: true, info: info };
      }).catch(function () { return { ok: false }; });
    }
    async function logout() {
      stopRetry();
      try {
        await fetch('/api/logout', {
          method: 'POST',
          credentials: 'same-origin',
          cache: 'no-store',
          headers: { 'Content-Type': 'application/json' },
          body: '{}'
        });
      } catch (_) {}
      signOut('');
      dispatchEvent(new Event('lilsession'));
    }
    // Terminal und Einstellungen derselben Seite können die Anmeldung geändert haben.
    addEventListener('lilsession', function () {
      if (closing) return;
      fetch('/api/session', { credentials: 'same-origin', cache: 'no-store' })
        .then(function (r) { return r.ok ? r.json() : null; })
        .then(function (info) {
          if (!info) return;
          setSessionInfo(info);
          consoleBtn.hidden = !info.canChat;
          if (authed && !(info.authenticated && info.chat)) signOut('');
          else if (!authed && info.chat) { checked = false; if (view === 'chat') checkSession(true); }
        }).catch(function () {});
    });
    // Zurück am Handy oder im Netz nicht erst auf den nächsten Versuch warten.
    function wake() {
      if (document.hidden || closing || !authed || socket || view !== 'chat' || !retryTimer) return;
      stopRetry();
      retryDelay = 1000;
      checkSession(true);
    }
    document.addEventListener('visibilitychange', wake);
    addEventListener('online', wake);
    addEventListener('pageshow', function (e) {
      if (e.persisted) { closing = false; checked = false; if (view === 'chat') checkSession(true); }
    });
    function hide() {
      closing = true;
      stopRetry();
      drop();
    }
    reconnectBtn.onclick = function () {
      retryDelay = 1000;
      checkSession(true);
    };
    async function signIn(path, body) {
      login.querySelector('button').disabled = code.disabled = consoleBtn.disabled = true;
      note.textContent = t('connecting');
      try {
        var res = await fetch(path, {
          method: 'POST',
          credentials: 'same-origin',
          cache: 'no-store',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(body)
        });
        if (!res.ok) {
          form(true, t(res.status === 429 ? 'term.limit' : res.status === 409 ? 'devices.full' : 'chat.invalid'));
          return;
        }
        var info = await res.json();
        checked = authed = true;
        consoleBtn.hidden = true;
        setSessionInfo(info);
        dispatchEvent(new Event('lilsession'));
        openSocket();
      } catch (_) {
        form(true, label('error'));
      } finally {
        code.value = '';
        consoleBtn.disabled = false;
      }
    }
    login.onsubmit = function (e) {
      e.preventDefault();
      var value = code.value.trim();
      if (!socket && value) signIn('/api/chat/login', { code: value });
    };
    consoleBtn.onclick = function () {
      if (!socket) signIn('/api/chat/console', {});
    };
