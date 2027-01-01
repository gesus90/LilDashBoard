    var login = $('term-login'), user = $('term-user'), message = $('term-message');
    var sessionsBtn = $('term-sessions-btn'), sessionsDialog = $('term-sessions-dialog');
    var socket, notice, activeId = '', pendingStart = null, list = [], choosing = false, autoAttachNext = true, retryTimer = null, retryDelay = 1000, closing = false;
    var lastKey = 'lildashboard-term-session', restoreId = '';
    try { restoreId = sessionStorage.getItem(lastKey) || ''; } catch (_) {}
    $('term-warning').hidden = location.protocol === 'https:';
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
    function show() {
      setText(message, notice ? t(notice) : '');
      renderMeta();
      renderLists();
      if (!demo && view === 'terminal' && session.hidden && !pendingStart && !socket) {
        var auto = autoAttachNext;
        autoAttachNext = false;
        refresh(auto);
      }
    }
    function renderMeta() {
      var meta = $('term-meta'), showMeta = !!sessionState.authenticated;
      meta.hidden = !showMeta;
      if (showMeta) {
        var text = formatDuration(sessionState.days);
        setText($('term-login-duration'), text);
        $('term-login-duration').title = t('chat.duration') + ' · ' + (sessionState.days === 0 ? t('chat.unlimited') : text);
      }
      var detached = list.filter(function (s) { return !s.attached && s.id !== activeId; }).length;
      setText(sessionsBtn, list.length + (detached ? ' (' + detached + ')' : ''));
      sessionsBtn.title = t('chat.sessions');
      sessionsBtn.setAttribute('aria-label', t('chat.sessions') + ': ' + list.length);
      sessionsBtn.classList.toggle('term-warn', detached > 0);
    }
    function fillList(box) {
      box.replaceChildren();
      list.forEach(function (s) {
        var row = el('div', 'term-row'), info = el('div', 'term-row-info');
        var statusText = t(s.attached ? 'term.attached' : 'term.detached');
        var age = new Date(s.lastUsed).toLocaleString(LOCALE);
        info.append(el('b', '', s.user), el('small', '', statusText + ' · ' + s.cols + ' × ' + s.rows + ' · ' + age));
        var join = el('button', 'term-join', t(s.id === activeId ? 'term.active' : 'term.reconnect'));
        join.type = 'button';
        join.disabled = s.id === activeId && !!socket;
        join.onclick = function () {
          sessionsDialog.close();
          attach(s.id);
        };
        var kill = el('button', 'term-danger', t('term.end'));
        kill.type = 'button';
        kill.onclick = function () { endRemote(s.id); };
        row.append(info, join, kill);
        box.append(row);
      });
    }
    function renderLists() {
      var wrap = $('term-list-wrap');
      wrap.hidden = !list.length;
      fillList($('term-list'));
      fillList($('term-dialog-list'));
      $('term-new').disabled = list.length >= 4;
    }
    function detach(key) {
      stopRetry();
      notice = key;
      if (socket) {
        var old = socket;
        socket = null;
        old.onclose = old.onmessage = old.onopen = null;
        old.close();
      }
      dispose();
      login.hidden = false;
      setText(message, notice ? t(notice) : '');
      renderMeta();
      renderLists();
    }
    function leave() {
      if (sessionsDialog.open) sessionsDialog.close();
      if (durationDialog.open) durationDialog.close();
      // Ansichtswechsel löst nur die Browserverbindung; SSH läuft serverseitig weiter.
      detach('');
      pendingStart = null;
      activeId = '';
      autoAttachNext = !choosing;
    }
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
    var refreshing = false;
    async function refresh(autoAttach) {
      if (refreshing || closing) return;
      refreshing = true;
      try {
        var res = await fetch('/api/session', { credentials: 'same-origin', cache: 'no-store' });
        if (!res.ok) return;
        var info = await res.json();
        setSessionInfo(info);
        if (!info.authenticated) {
          list = [];
          if (activeId) { activeId = ''; remember(''); }
          renderMeta();
          renderLists();
          return;
        }
        var sres = await fetch('/api/terminal/sessions', { credentials: 'same-origin', cache: 'no-store' });
        if (!sres.ok) { list = []; renderMeta(); renderLists(); return; }
        var body = await sres.json();
        list = body.sessions || [];
        renderMeta();
        renderLists();
        if (autoAttach && !choosing && session.hidden && !pendingStart && view === 'terminal') {
          var target = list.find(function (s) { return s.id === restoreId; }) || (list.length === 1 ? list[0] : null);
          if (target) attach(target.id);
        }
      } catch (_) {} finally { refreshing = false; }
    }
    async function endRemote(id) {
      try {
        var res = await fetch('/api/terminal/sessions/' + encodeURIComponent(id), {
          method: 'DELETE',
          credentials: 'same-origin',
          cache: 'no-store',
          headers: { 'Content-Type': 'application/json' },
          body: '{}'
        });
        if (!res.ok && res.status !== 404) { notice = 'term.error'; show(); return; }
      } catch (_) { return; }
      if (id === activeId) {
        activeId = '';
        remember('');
        autoAttachNext = false;
        detach('term.ended');
      }
      await refresh(false);
    }
    async function logoutAll() {
      stopRetry();
      remember('');
      activeId = '';
      pendingStart = null;
      list = [];
      try {
        await fetch('/api/logout', {
          method: 'POST',
          credentials: 'same-origin',
          cache: 'no-store',
          headers: { 'Content-Type': 'application/json' },
          body: '{}'
        });
      } catch (_) {}
      setSessionInfo({ authenticated: false, days: sessionState.days, hasChat: sessionState.hasChat, hasTerminal: sessionState.hasTerminal });
      if (sessionsDialog.open) sessionsDialog.close();
      if (durationDialog.open) durationDialog.close();
      detach('term.ended');
      user.value = '';
      choosing = false;
      autoAttachNext = false;
      dispatchEvent(new Event('lilsession'));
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
          activeId = ''; remember(''); list = [];
          setSessionInfo({ authenticated: false, days: sessionState.days, hasChat: sessionState.hasChat, hasTerminal: sessionState.hasTerminal });
          detach('chat.expired');
          return { ok: false, expired: true };
        }
        if (res.status === 403) return { ok: false, forbidden: true };
        if (!res.ok) return { ok: false };
        var info = await res.json();
        if (!info.authenticated) {
          activeId = ''; remember(''); list = [];
          setSessionInfo(info);
          detach('chat.expired');
          return { ok: false, expired: true };
        }
        setSessionInfo(info);
        renderMeta();
        dispatchEvent(new Event('lilsession'));
        return { ok: true, info: info };
      }).catch(function () { return { ok: false }; });
    }
    function attach(id) {
      if (socket) {
        var old = socket;
        socket = null;
        old.onclose = old.onmessage = old.onopen = null;
        old.close();
      }
      dispose();
      choosing = false;
      pendingStart = null;
      activeId = id;
      remember(id);
      login.hidden = true;
      session.hidden = false;
      notice = '';
      status('connecting');
      if (screen.contentWindow.Terminal) open();
      else screen.contentWindow.location.replace('/terminal.html');
    }
    $('term-end').addEventListener('click', function () {
      if (activeId) endRemote(activeId);
      else detach('term.ended');
    });
    $('term-logout').addEventListener('click', logoutAll);
    $('term-login-logout').addEventListener('click', logoutAll);
    $('term-login-duration').addEventListener('click', openDurationDialog);
    sessionsBtn.addEventListener('click', function () {
      refresh(false);
      sessionsDialog.showModal();
    });
    $('term-new').addEventListener('click', function () {
      sessionsDialog.close();
      choosing = true;
      autoAttachNext = false;
      activeId = '';
      detach('');
      user.focus();
    });
    [sessionsDialog, durationDialog].forEach(function (d) {
      d.querySelector('.term-x').onclick = function () { d.close(); };
      d.addEventListener('click', function (e) {
        var r = d.getBoundingClientRect();
        if (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom) d.close();
      });
    });
    $('term-form').addEventListener('submit', function (e) {
      e.preventDefault();
      if (!session.hidden) return;
      if (!/^[a-zA-Z_][a-zA-Z0-9_.-]{0,63}$/.test(user.value)) {
        notice = 'term.invalid';
        show();
        user.focus();
        return;
      }
      choosing = false;
      activeId = '';
      pendingStart = user.value;
      login.hidden = true;
      session.hidden = false;
      notice = '';
      status('connecting');
      if (screen.contentWindow.Terminal) open();
      else screen.contentWindow.location.replace('/terminal.html');
    });
    function open() {
      if (session.hidden || term) return;
      if (!screen.contentWindow.Terminal) { detach('term.error'); return; }
      mount(screen.contentWindow, screen.contentDocument.body).catch(function () { detach('term.error'); });
    }
    screen.addEventListener('load', open);

    function start(tty) {
      var ws = null, dead = false, encoder = new TextEncoder();
      function send(bytes) {
        if (!ws || ws.readyState !== WebSocket.OPEN) return;
        for (var i = 0; i < bytes.length; i += 16384) ws.send(bytes.subarray(i, i + 16384));
      }
      function connectWS(id) {
        if (dead || closing || session.hidden || view !== 'terminal') return;
        ws = socket = new WebSocket((location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + '/api/terminal');
        ws.binaryType = 'arraybuffer';
        ws.onopen = function () {
          if (socket !== ws) return;
          retryDelay = 1000;
          ws.send(JSON.stringify({ attach: id, cols: tty.cols, rows: tty.rows }));
          status('term.ssh');
        };
        ws.onmessage = function (e) {
          if (socket !== ws) return;
          if (typeof e.data === 'string') {
            if (tty.options.disableStdin) {
              tty.options.disableStdin = false;
              paste.disabled = false;
              tty.focus();
            }
            refresh(false);
            return;
          }
          if (tty.options.disableStdin) {
            tty.options.disableStdin = false;
            paste.disabled = false;
            tty.focus();
          }
          tty.write(new Uint8Array(e.data), function () {
            if (ws.readyState === WebSocket.OPEN) ws.send('ack');
          });
        };
        ws.onclose = function (e) {
          if (socket !== ws) return;
          socket = null;
          if (closing || dead) return;
          if (e.code === 4004) {
            activeId = '';
            autoAttachNext = false;
            detach('term.replaced');
            return;
          }
          if (e.code === 4001) {
            activeId = ''; remember('');
            autoAttachNext = false;
            detach('chat.expired');
            refresh(false);
            return;
          }
          if (e.code === 1000 || e.code === 4000) {
            activeId = ''; remember('');
            autoAttachNext = false;
            detach('term.ended');
            refresh(false);
            return;
          }
          if (e.code === 1011) {
            activeId = ''; remember('');
            autoAttachNext = false;
            detach('term.error');
            refresh(false);
            return;
          }
          // Netzabbruch: SSH läuft serverseitig weiter, automatisch wiederverbinden.
          status('connecting');
          var wait = retryDelay;
          retryDelay = Math.min(5000, retryDelay * 2);
          retryTimer = setTimeout(function () {
            retryTimer = null;
            if (!closing && !dead && session.hidden === false && view === 'terminal' && activeId) {
              fetch('/api/terminal/sessions', { credentials: 'same-origin', cache: 'no-store' })
                .then(function (r) { return r.ok ? r.json() : null; })
                .then(function (body) {
                  if (!body || !(body.sessions || []).some(function (s) { return s.id === activeId; })) {
                    activeId = ''; remember('');
                    detach('term.ended');
                    refresh(false);
                    return;
                  }
                  connectWS(activeId);
                })
                .catch(function () {
                  if (!closing && !dead && view === 'terminal' && activeId) {
                    retryTimer = setTimeout(function () { connectWS(activeId); }, retryDelay);
                  }
                });
            }
          }, wait);
        };
      }
      tty.onResize(function (size) {
        if (ws && ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify(size));
      });
      tty.onBinary(function (s) { send(Uint8Array.from(s, function (ch) { return ch.charCodeAt(0); })); });
      if (pendingStart) {
        var who = pendingStart;
        pendingStart = null;
        fetch('/api/terminal/sessions', {
          method: 'POST',
          credentials: 'same-origin',
          cache: 'no-store',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ user: who, cols: tty.cols, rows: tty.rows })
        }).then(async function (res) {
          if (dead || closing) return;
          if (res.status === 429) { detach('term.limit'); return; }
          if (!res.ok) { detach(res.status === 400 ? 'term.invalid' : 'term.error'); return; }
          var created = await res.json();
          activeId = created.id;
          remember(activeId);
          dispatchEvent(new Event('lilsession'));
          await refresh(false);
          connectWS(activeId);
        }).catch(function () { if (!dead) detach('term.error'); });
      } else if (activeId) {
        connectWS(activeId);
      }
      return function (data) { send(encoder.encode(data)); };
    }
    addEventListener('lilsession', function () {
      if (!closing) refresh(false);
    });
    addEventListener('pageshow', function (e) {
      if (e.persisted) { closing = false; if (view === 'terminal') refresh(true); }
    });
    refresh(true);
