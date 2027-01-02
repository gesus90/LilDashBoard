    var socket, login = $('chat-auth'), code = $('chat-code'), note = $('chat-notice'), reconnectBtn = $('chat-reconnect'), consoleBtn = $('chat-console');
    var checked = false, checking = false, authed = false, closing = false, halted = false, retryTimer = null, retryDelay = 1000;
    var lastChat = lastShown('lildashboard-chat-session'), remember = lastChat.keep, restore = false;
    $('chat-warning').hidden = location.protocol === 'https:';
    function stopRetry() {
      clearTimeout(retryTimer);
      retryTimer = null;
    }
    function send(cmd) {
      if (socket && socket.readyState === WebSocket.OPEN) socket.send(JSON.stringify(cmd));
    }
    function drop() {
      hangUp(socket);
      socket = null;
    }
    // Zurück zur Anmeldung. Danach ist nichts vom Chat mehr auf der Seite.
    function signOut(text) {
      stopRetry();
      drop();
      leave();
      clearChat();
      forgetSystem();
      remember('');
      providers = sessions = [];
      provider = model = liveReply = null;
      freeOnly = false;
      headers.forEach(function (head) {
        head.replaceChildren();
        head.title = '';
        head.dataset.key = '';
      });
      $('chat-model').title = '';
      $('chat-title').title = '';
      ['choices', 'recent', 'list', 'bulk', 'rail', 'models', 'variants', 'folder', 'model', 'name', 'choice', 'effort', 'mode'].forEach(function (id) {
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
          var last = viewing ? '' : current || lastChat.id;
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
        var res = await call('/api/session');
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
    async function logout() {
      stopRetry();
      try {
        await call('/api/logout', 'POST');
      } catch (_) {}
      signOut('');
      dispatchEvent(new Event('lilsession'));
    }
    // Terminal und Einstellungen derselben Seite können die Anmeldung geändert haben.
    addEventListener('lilsession', function () {
      if (closing) return;
      call('/api/session')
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
        var res = await call(path, 'POST', body);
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
    // Nur Rasterformate mit lesbarer Größe lokal öffnen. Weder Dateiendung
    // noch der vom Betriebssystem gemeldete Typ garantieren den Inhalt.
    function localImage(file) {
      return !/\.(svgz?|html?|xhtml|mhtml|xml)$/i.test(file.name) &&
        (/^image\/(jpeg|png|gif|webp|bmp)$/.test(file.type) || !file.type && /\.(jpe?g|png|gif|webp|bmp)$/i.test(file.name));
    }
    function rasterSize(b) {
      var tag = function (at, n) { return String.fromCharCode.apply(null, new Uint8Array(b.buffer, at, n)); };
      if (tag(0, 3) === 'GIF') return [b.getUint16(6, true), b.getUint16(8, true)];
      if (tag(1, 3) === 'PNG') return [b.getUint32(16), b.getUint32(20)];
      if (tag(0, 2) === 'BM') return [b.getInt32(18, true), Math.abs(b.getInt32(22, true))];
      if (tag(0, 4) === 'RIFF' && tag(8, 4) === 'WEBP') {
        switch (tag(12, 4)) {
          case 'VP8 ': return [b.getUint16(26, true) & 16383, b.getUint16(28, true) & 16383];
          case 'VP8L':
            var bits = b.getUint32(21, true);
            return [(bits & 16383) + 1, (bits >>> 14 & 16383) + 1];
          case 'VP8X': return [(b.getUint32(24, true) & 16777215) + 1, (b.getUint32(27, true) & 16777215) + 1];
        }
      }
      if (b.getUint16(0) === 0xffd8) {
        for (var i = 2; i + 9 <= b.byteLength && b.getUint8(i) === 255;) {
          var marker = b.getUint8(i + 1);
          if (marker >= 192 && marker <= 195) return [b.getUint16(i + 7), b.getUint16(i + 5)];
          if (marker === 218 || marker === 217) break;
          i += 2 + b.getUint16(i + 2);
        }
      }
      throw new Error();
    }
    async function localThumbnail(file) {
      if (file.size > 64 * 1048576) throw new Error();
      var size = rasterSize(new DataView(await file.slice(0, 131072).arrayBuffer()));
      if (Math.min(...size) < 1 || Math.max(...size) > 32768 || size[0] * size[1] > 24000000) throw new Error();
      var bitmap = await createImageBitmap(file, { imageOrientation: 'from-image' });
      var canvas = el('canvas');
      try {
        var scale = Math.min(1, 320 / Math.max(bitmap.width, bitmap.height));
        canvas.width = Math.max(1, Math.round(bitmap.width * scale));
        canvas.height = Math.max(1, Math.round(bitmap.height * scale));
        canvas.getContext('2d').drawImage(bitmap, 0, 0, canvas.width, canvas.height);
      } finally {
        bitmap.close();
      }
      return canvas.toDataURL('image/webp', .75);
    }
    function fileURL(f, mode) { return '/api/chat/files/' + encodeURIComponent(f.id) + '/' + mode; }
    async function previewText(f) {
      if (!f.size) return '';
      var res = await fetch(fileURL(f, 'preview'), { headers: { Range: 'bytes=0-4095' } });
      if (!res.ok) throw new Error();
      return await res.text() + (f.size > 4096 ? '\n…' : '');
    }
    // Plätze für weitere Vorschauen und die übrigen Anfragen freihalten.
    var uploading = 0;
    function nextUpload() {
      var d = pending.find(function (item) { return item.start; });
      if (!d || uploading >= 2) return;
      uploading++;
      d.start();
      d.start = null;
    }
    function upload(d, file, progress, done) {
      d.start = function () { transfer(d, file, progress, done); };
      nextUpload();
    }
    function transfer(d, file, progress, done) {
      var xhr = d.upload = new XMLHttpRequest();
      xhr.open('POST', '/api/chat/files');
      xhr.setRequestHeader('Content-Type', 'application/octet-stream');
      xhr.setRequestHeader('X-LilChat-Name', encodeURIComponent(file.name));
      xhr.responseType = 'json';
      xhr.upload.onprogress = function (e) { progress.value = e.loaded; };
      xhr.onloadend = function () {
        uploading--;
        nextUpload();
        done(xhr.status === 201 && xhr.response, xhr.status === 413 ? 'fileLimit' : 'fileError');
      };
      xhr.send(file);
    }
    function discard(d) {
      if (d.file) fetch('/api/chat/files/' + d.file.id, { method: 'DELETE' }).catch(function () {});
      else if (d.upload) d.upload.abort();
    }
