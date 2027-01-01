    var login = $('term-login'), user = $('term-user'), message = $('term-message');
    var socket, notice;
    $('term-warning').hidden = location.protocol === 'https:';
    function show() {
      setText(message, notice ? t(notice) : '');
    }
    function end(key) {
      notice = key;
      if (socket) {
        socket.onclose = socket.onmessage = socket.onopen = null;
        socket.close();
        socket = null;
      }
      dispose();
      login.hidden = false;
      show();
    }
    function leave() {
      end('');
      user.value = '';
    }
    $('term-close').addEventListener('click', function () { end('term.ended'); });
    $('term-form').addEventListener('submit', function (e) {
      e.preventDefault();
      if (!session.hidden) return;
      if (!/^[a-zA-Z_][a-zA-Z0-9_.-]{0,63}$/.test(user.value)) {
        notice = 'term.invalid';
        show();
        user.focus();
        return;
      }
      login.hidden = true;
      session.hidden = false;
      status('connecting');
      if (screen.contentWindow.Terminal) open();
      else screen.contentWindow.location.replace('/terminal.html');
    });
    function open() {
      if (session.hidden || term) return;
      if (!screen.contentWindow.Terminal) { end('term.error'); return; }
      mount(screen.contentWindow, screen.contentDocument.body).catch(function () { end('term.error'); });
    }
    screen.addEventListener('load', open);

    function start(tty) {
      var ws = socket = new WebSocket((location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + '/api/terminal');
      ws.binaryType = 'arraybuffer';
      function send(bytes) {
        if (ws.readyState !== WebSocket.OPEN) return;
        for (var i = 0; i < bytes.length; i += 16384) ws.send(bytes.subarray(i, i + 16384));
      }
      ws.onopen = function () {
        ws.send(JSON.stringify({ user: user.value, cols: tty.cols, rows: tty.rows }));
        status('term.ssh');
      };
      ws.onmessage = function (e) {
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
        var reason = { 1000: 'term.ended', 1013: 'term.limit', 4001: 'term.idle' };
        end(reason[e.code] || 'term.error');
      };
      tty.onResize(function (size) {
        if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify(size));
      });
      tty.onBinary(function (s) { send(Uint8Array.from(s, function (ch) { return ch.charCodeAt(0); })); });
      var encoder = new TextEncoder();
      return function (data) { send(encoder.encode(data)); };
    }
