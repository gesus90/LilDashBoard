    var socket, login = $('chat-auth'), code = $('chat-code'), note = $('chat-notice'), reconnectBtn = $('chat-reconnect');
    var checked = false, checking = false, authed = false, closing = false, retryTimer = null, retryDelay = 1000;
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
    function resetUI() {
      clearChat();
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
      panel.hidden = true;
      $('chat-login').hidden = false;
      login.hidden = false;
      code.value = $('chat-filter').value = $('chat-q').value = '';
      login.querySelector('button').disabled = code.disabled = input.readOnly = false;
    }
    function disconnect(keepAuth) {
      stopRetry();
      if (socket) {
        var old = socket;
        socket = null;
        old.onclose = old.onmessage = old.onopen = null;
        old.close();
      }
      resetUI();
      if (!keepAuth) {
        authed = false;
        checked = true;
        login.hidden = false;
        reconnectBtn.hidden = true;
        note.textContent = '';
      }
    }
    function openSocket() {
      if (socket || closing) return;
      stopRetry();
      var ws = new WebSocket((location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + '/api/chat');
      socket = ws;
      login.querySelector('button').disabled = code.disabled = true;
      reconnectBtn.hidden = true;
      note.textContent = t('connecting');
      ws.onopen = function () {
        if (socket !== ws) return;
        retryDelay = 1000;
        note.textContent = '';
      };
      ws.onmessage = function (e) {
        if (socket !== ws) return;
        var msg = JSON.parse(e.data);
        receive(msg.type, msg.data);
        // Nur einmal nach dem Verbinden. Später wäre ein neuer Chat noch ohne Session.
        if (msg.type === 'ready') restore = true;
        if (msg.type === 'sessions' && restore) {
          restore = false;
          if (sessions.some(function (s) { return s.id === restoreId; })) send({ action: 'open', id: restoreId });
        }
      };
      ws.onclose = function (e) {
        if (socket !== ws) return;
        socket = null;
        if (closing) return;
        if (e.code === 4004) {
          resetUI();
          login.hidden = true;
          reconnectBtn.hidden = false;
          note.textContent = label('replaced');
          return;
        }
        if (e.code === 4001 || e.code === 1008) {
          remember('');
          disconnect(false);
          note.textContent = t(e.code === 4001 ? 'chat.expired' : 'chat.invalid');
          return;
        }
        if (e.code === 1013 || e.code === 4002) {
          resetUI();
          login.hidden = e.code === 4002;
          reconnectBtn.hidden = !authed;
          note.textContent = t(e.code === 1013 ? 'term.limit' : 'chat.start');
          return;
        }
        // Dienst-Neustart oder Netzabbruch: Sitzung bleibt bestehen, erneut verbinden.
        if (authed) {
          resetUI();
          login.hidden = true;
          reconnectBtn.hidden = false;
          note.textContent = t('connecting');
          var wait = retryDelay;
          retryDelay = Math.min(5000, retryDelay * 2);
          retryTimer = setTimeout(function () {
            retryTimer = null;
            if (!closing && authed && view === 'chat') checkSession(true);
          }, wait);
          return;
        }
        disconnect(false);
        note.textContent = t('term.ended');
      };
    }
    async function checkSession(force) {
      if (checking || socket || closing) return;
      if (checked && !force) return;
      checking = true;
      try {
        var res = await fetch('/api/session', { credentials: 'same-origin', cache: 'no-store' });
        if (!res.ok) throw new Error('status');
        var info = await res.json();
        checked = true;
        authed = !!(info.authenticated && info.chat);
        setSessionInfo(info);
        if (authed) {
          openSocket();
        } else {
          login.hidden = false;
          reconnectBtn.hidden = true;
          login.querySelector('button').disabled = code.disabled = false;
        }
      } catch (_) {
        if (authed) {
          login.hidden = true;
          reconnectBtn.hidden = false;
          note.textContent = t('connecting');
          var wait = retryDelay;
          retryDelay = Math.min(5000, retryDelay * 2);
          retryTimer = setTimeout(function () {
            retryTimer = null;
            if (!closing && authed && view === 'chat') checkSession(true);
          }, wait);
        }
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
        if (res.status === 401) {
          remember('');
          disconnect(false);
          note.textContent = label('expired');
          return { ok: false, expired: true };
        }
        if (!res.ok) return { ok: false };
        var info = await res.json();
        if (!info.authenticated) {
          remember('');
          disconnect(false);
          note.textContent = label('expired');
          return { ok: false, expired: true };
        }
        setSessionInfo(info);
        dispatchEvent(new Event('lilsession'));
        return { ok: true, info: info };
      }).catch(function () { return { ok: false }; });
    }
    async function logout() {
      stopRetry();
      remember('');
      try {
        await fetch('/api/logout', {
          method: 'POST',
          credentials: 'same-origin',
          cache: 'no-store',
          headers: { 'Content-Type': 'application/json' },
          body: '{}'
        });
      } catch (_) {}
      leave();
      disconnect(false);
      dispatchEvent(new Event('lilsession'));
    }
    addEventListener('lilsession', function () {
      if (closing) return;
      if (!authed && !socket) return;
      fetch('/api/session', { credentials: 'same-origin', cache: 'no-store' })
        .then(function (r) { return r.ok ? r.json() : null; })
        .then(function (info) {
          if (!info) return;
          setSessionInfo(info);
          if (!info.authenticated || !info.chat) {
            remember('');
            leave();
            disconnect(false);
          }
        }).catch(function () {});
    });
    addEventListener('pageshow', function (e) {
      if (e.persisted) { closing = false; checked = false; if (view === 'chat') checkSession(true); }
    });
    function hide() {
      closing = true;
      stopRetry();
      if (socket) {
        var old = socket;
        socket = null;
        old.onclose = old.onmessage = old.onopen = null;
        old.close();
      }
    }
    reconnectBtn.onclick = function () {
      retryDelay = 1000;
      checkSession(true);
    };
    login.onsubmit = async function (e) {
      e.preventDefault();
      var value = code.value.trim();
      if (socket || !value) return;
      login.querySelector('button').disabled = code.disabled = true;
      note.textContent = t('connecting');
      try {
        var res = await fetch('/api/chat/login', {
          method: 'POST',
          credentials: 'same-origin',
          cache: 'no-store',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ code: value })
        });
        code.value = '';
        if (!res.ok) {
          login.querySelector('button').disabled = code.disabled = false;
          note.textContent = t(res.status === 429 ? 'term.limit' : 'chat.invalid');
          return;
        }
        var info = await res.json();
        checked = true;
        authed = true;
        setSessionInfo(info);
        dispatchEvent(new Event('lilsession'));
        openSocket();
      } catch (_) {
        code.value = '';
        login.querySelector('button').disabled = code.disabled = false;
        note.textContent = label('error');
      }
    };
