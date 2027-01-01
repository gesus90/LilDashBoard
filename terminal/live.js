    var login = $('term-login'), user = $('term-user'), message = $('term-message');
    var sessionsBtn = $('term-sessions-btn'), sessionsDialog = $('term-sessions-dialog');
    var socket, notice, activeId = '', pendingStart = null, list = [], choosing = false, autoAttachNext = true, retryTimer = null, retryDelay = 1000, closing = false;
    // Nur die Kennung der zuletzt gezeigten Sitzung, sie nützt ohne Anmeldung nichts.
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
      } else if ((sessionState.authenticated || activeId) && Date.now() - refreshed > 10000) {
        refresh(false); // Sitzungen anderer Geräte kommen und gehen
      }
    }
    function renderMeta() {
      var meta = $('term-meta'), showMeta = !!sessionState.authenticated, names = sessionState.users || [];
      meta.hidden = !showMeta;
      setText($('term-who'), showMeta && names.length ? t('term.signedIn', { user: names.join(', ') }) : '');
      if (showMeta) {
        if (!user.value && names.length && document.activeElement !== user) user.value = names[names.length - 1];
        var text = formatDuration(sessionState.days);
        setText($('term-login-duration'), text);
        $('term-login-duration').title = t('chat.duration') + ' · ' + (sessionState.days === 0 ? t('chat.unlimited') : text);
      }
      // Auch Sitzungen, die auf einem anderen Gerät laufen.
      if (!sessionsBtn.firstChild) sessionsBtn.append(el('span'), el('b'));
      setText(sessionsBtn.firstChild, t('chat.sessions'));
      setText(sessionsBtn.lastChild, String(list.length));
      sessionsBtn.title = t('chat.sessions');
      sessionsBtn.setAttribute('aria-label', t('chat.sessions') + ': ' + list.length);
      sessionsBtn.classList.toggle('term-warn', list.some(function (s) { return s.id !== activeId; }));
    }
    function fillList(box) {
      // Nur bei Änderungen neu bauen, sonst ginge ein Klick daneben.
      var key = JSON.stringify([list, activeId, !!socket, lang]);
      if (box.listKey === key) return;
      box.listKey = key;
      box.replaceChildren();
      list.forEach(function (s) {
        var row = el('div', 'term-row'), info = el('div', 'term-row-info');
        var from = s.own ? t('devices.this') : t('term.from', { device: s.device || t('chat.unknown') });
        var what = s.waiting ? t('term.waiting') : s.clients > 1 ? t('term.shared', { n: s.clients }) : t(s.attached ? 'term.attached' : 'term.detached');
        info.append(el('b', '', s.user), el('small', '', [from, what, s.cols + ' × ' + s.rows, new Date(s.lastUsed).toLocaleString(LOCALE)].join(' · ')));
        var join = el('button', 'term-join', t(s.id === activeId ? 'term.active' : 'term.open'));
        join.type = 'button';
        join.disabled = s.id === activeId && !!socket;
        join.onclick = function () {
          sessionsDialog.close();
          attach(s.id);
        };
        var kill = el('button', 'term-danger', t('term.end'));
        kill.type = 'button';
        kill.onclick = function () { end(s.id); };
        row.append(info, join, kill);
        box.append(row);
      });
    }
    function renderLists() {
      var wrap = $('term-list-wrap');
      wrap.hidden = !list.length;
      fillList($('term-list'));
      fillList($('term-dialog-list'));
      $('term-new').disabled = list.length >= 10;
    }
    // Beenden gilt für alle, Trennen oder Abmelden nur für dieses Gerät.
    function end(id) {
      var s = list.find(function (v) { return v.id === id; });
      if (s && s.clients > (id === activeId && socket ? 1 : 0) && !confirm(t('term.endShared'))) return;
      endRemote(id);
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
    var refreshing = false, refreshed = 0;
    async function refresh(autoAttach) {
      if (refreshing || closing) return;
      refreshing = true;
      refreshed = Date.now();
      try {
        var res = await fetch('/api/session', { credentials: 'same-origin', cache: 'no-store' });
        if (!res.ok) return;
        var info = await res.json();
        setSessionInfo(info);
        if (!info.authenticated && !info.pending) {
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
          // Von selbst nur zur eigenen Sitzung. Die der anderen Geräte stehen zur Auswahl.
          var own = list.filter(function (s) { return s.own; });
          var target = there(body, restoreId) ? restoreId : own.length === 1 ? own[0].id : '';
          if (target) attach(target);
        }
      } catch (_) {} finally { refreshing = false; }
    }
    // Eine Passwortabfrage steht nicht in der Liste. Nur die Seite, die sie gestartet hat, kennt ihre
    // Kennung. So kann niemand jemandem eine fremde unterschieben.
    function there(body, id) {
      return !!id && (body.waiting || body.sessions.some(function (s) { return s.id === id; }));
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
      detach('devices.revoked'); // die SSH-Sitzungen laufen auf anderen Geräten vielleicht weiter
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
      if (activeId) end(activeId);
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
      var ws = null, encoder = new TextEncoder(), lead = false, room = { cols: tty.cols, rows: tty.rows }, told = '';
      function send(bytes) {
        if (!ws || ws.readyState !== WebSocket.OPEN) return;
        for (var i = 0; i < bytes.length; i += 16384) ws.send(bytes.subarray(i, i + 16384));
      }
      // Der Server merkt sich, was hier Platz hat. claim übernimmt die Größe für alle.
      function measure(claim) {
        var msg = JSON.stringify({ cols: room.cols, rows: room.rows, claim: claim });
        if (!ws || ws.readyState !== WebSocket.OPEN || !claim && msg === told) return;
        told = JSON.stringify({ cols: room.cols, rows: room.rows, claim: false });
        ws.send(msg);
      }
      fitted = function (size) { room = size; measure(false); };
      function claim() { if (!lead && !tty.options.disableStdin) measure(true); }
      tty.textarea.addEventListener('focus', claim);
      // Am Handy behält das Feld den Fokus, mit der Maus würde eine Auswahl verrutschen.
      tty.element.addEventListener('pointerdown', function (e) { if (e.pointerType === 'touch') claim(); });
      // Fragt ein Programm nach Eigenschaften des Terminals, antwortet nur das führende Gerät.
      // Sonst stünde die Antwort mehrfach in der Eingabe.
      function quiet() { return !lead; }
      [{ final: 'c' }, { prefix: '>', final: 'c' }, { prefix: '=', final: 'c' }, { prefix: '>', final: 'q' }, { final: 'n' }, { prefix: '?', final: 'n' },
        { intermediates: '$', final: 'p' }, { prefix: '?', intermediates: '$', final: 'p' }].forEach(function (id) { tty.parser.registerCsiHandler(id, quiet); });
      tty.parser.registerDcsHandler({ intermediates: '$', final: 'q' }, quiet);
      [4, 10, 11, 12].forEach(function (id) { tty.parser.registerOscHandler(id, function (data) { return !lead && data.includes('?'); }); });

      // Größe und Führung gelten ab genau dieser Stelle der Ausgabe.
      function apply(next) {
        if (next.attached) {
          // Es folgt die letzte Ausgabe in der Größe, in der sie entstand. Dabei nichts beantworten.
          tty.options.disableStdin = true;
          tty.reset();
          lead = false;
        } else {
          lead = next.lead;
          if (tty.options.disableStdin) {
            tty.options.disableStdin = false;
            paste.disabled = false;
            if (document.hasFocus()) tty.focus();
          }
        }
        var others = windows !== next.clients;
        windows = next.clients;
        setGrid(lead ? null : { cols: next.cols, rows: next.rows });
        status('term.ssh');
        if (next.login) dispatchEvent(new Event('lilsession'));
        else if (others && !next.attached) refresh(false);
      }
      function connectWS(id, watch) {
        if (closing || session.hidden || view !== 'terminal') return;
        ws = socket = new WebSocket((location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + '/api/terminal');
        ws.binaryType = 'arraybuffer';
        ws.onopen = function () {
          if (socket !== ws) return;
          told = JSON.stringify({ cols: room.cols, rows: room.rows, claim: false });
          ws.send(JSON.stringify({ attach: id, cols: room.cols, rows: room.rows, watch: watch }));
        };
        ws.onmessage = function (e) {
          if (socket !== ws) return;
          if (typeof e.data === 'string') {
            var next = JSON.parse(e.data);
            retryDelay = 1000;
            tty.write('', function () { if (socket === ws && term === tty) apply(next); });
            return;
          }
          tty.write(new Uint8Array(e.data), function () {
            if (ws.readyState === WebSocket.OPEN) ws.send('ack');
          });
        };
        ws.onclose = function (e) {
          if (socket !== ws) return;
          socket = null;
          if (closing) return;
          var why = { 1000: 'term.ended', 4000: 'term.ended', 4001: 'chat.expired', 4007: 'devices.revoked', 1011: 'term.error', 1008: 'term.error', 1013: 'term.limit' }[e.code];
          if (why) {
            activeId = '';
            remember('');
            autoAttachNext = false;
            detach(why);
            refresh(false);
            if (e.code === 4001 || e.code === 4007) dispatchEvent(new Event('lilsession'));
            return;
          }
          // Netzabbruch oder neues Token: SSH läuft serverseitig weiter, automatisch wiederverbinden.
          again(e.code === 4005 ? 50 : 0);
        };
      }
      function again(wait) {
        status('connecting');
        if (!wait) {
          wait = retryDelay;
          retryDelay = Math.min(5000, retryDelay * 2);
        }
        stopRetry();
        retryTimer = setTimeout(async function () {
          retryTimer = null;
          if (closing || session.hidden || view !== 'terminal' || !activeId || term !== tty) return;
          try {
            var res = await fetch('/api/terminal/sessions', { credentials: 'same-origin', cache: 'no-store' });
            if (term !== tty || socket || !activeId) return;
            if (!res.ok || !there(await res.json(), activeId)) {
              activeId = '';
              remember('');
              detach('term.ended');
              refresh(false);
              return;
            }
            // Im Hintergrund niemandem die Größe nehmen.
            connectWS(activeId, document.hidden || !document.hasFocus());
          } catch (_) {
            if (term === tty && activeId) again(0);
          }
        }, wait);
      }
      wake = function () {
        if (document.hidden || socket || !retryTimer || term !== tty) return;
        retryDelay = 1000;
        again(1);
      };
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
          if (closing || term !== tty) return;
          if (!res.ok) { detach({ 400: 'term.invalid', 409: 'devices.full', 429: 'term.limit' }[res.status] || 'term.error'); return; }
          activeId = (await res.json()).id;
          remember(activeId);
          dispatchEvent(new Event('lilsession'));
          connectWS(activeId, false);
        }).catch(function () { if (term === tty) detach('term.error'); });
      } else if (activeId) {
        connectWS(activeId, false);
      }
      return function (data) { send(encoder.encode(data)); };
    }
    // Zurück am Handy oder im Netz nicht erst auf den nächsten Versuch warten.
    var wake = function () {};
    document.addEventListener('visibilitychange', function () { wake(); });
    addEventListener('online', function () { wake(); });
    addEventListener('lilsession', function () {
      if (!closing) refresh(false);
    });
    addEventListener('pageshow', function (e) {
      if (e.persisted) { closing = false; if (view === 'terminal') refresh(true); }
    });
    refresh(true);
