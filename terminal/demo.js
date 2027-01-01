    // Nur im statischen Export. Feste Antworten und Werte aus der erfundenen
    // Aufnahme. Kein Interpreter, keine Anmeldung, keine Verbindung zum Server.
    function hide() {}
    function saveDuration(days) {
      var info = { authenticated: true, hasChat: true, hasTerminal: true, days: days,
        expiresAt: days ? Date.now() + days * 86400000 : 0, canEditDuration: true };
      setSessionInfo(info);
      return Promise.resolve({ ok: true, demo: true, info: info });
    }
    durationDialog.querySelector('.term-x').onclick = function () { durationDialog.close(); };
    durationDialog.addEventListener('click', function (e) {
      var r = durationDialog.getBoundingClientRect();
      if (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom) durationDialog.close();
    });
    setSessionInfo({ authenticated: true, hasChat: true, hasTerminal: true, days: 5,
      expiresAt: Date.now() + 5 * 86400000, canEditDuration: true });
    function show() {
      if (!session.hidden) return;
      session.hidden = false;
      status('term.demo');
      mount(window, screen);
    }
    function start(tty) {
      var commands = ['help', 'ls', 'pwd', 'whoami', 'uname', 'df', 'free', 'uptime', 'clear'];
      var prompt = '\x1b[32mguest@demo\x1b[0m:\x1b[34m~\x1b[0m$ ';
      var clear = '\x1b[2J\x1b[H\x1b[3J', line = '', cursor = 0, history = [], index = 0;
      function answer(input) {
        var words = input.split(/\s+/), cmd = words.shift(), opts = words.join(' ');
        var d = data || demo.status(), gib = 1024 * 1024 * 1024;
        switch (cmd) {
          case 'help': return '\x1b[36m' + commands.slice(0, 4).join('  ') + '\r\n' + commands.slice(4, 7).join('  ') + '\r\n' + commands.slice(7).join('  ') + '\x1b[0m';
          case 'whoami': return 'guest';
          case 'pwd': return '/demo';
          case 'ls': return '\x1b[34marchive/ media/ src/\x1b[0m';
          case 'uname':
            if (opts === '-a') return 'Linux demo 6.12.0 #1 SMP x86_64 GNU/Linux';
            if (!opts) return 'Linux';
            return [opts.includes('s') && 'Linux', opts.includes('n') && 'demo',
              opts.includes('r') && '6.12.0', opts.includes('m') && 'x86_64'].filter(Boolean).join(' ') || 'Linux';
          case 'df': return 'FS Size Used Avail Use%\r\n/  916G 385G  531G  \x1b[32m42%\x1b[0m';
          case 'free':
            var used = Math.round(d.mem.used / gib);
            return '     total used avail\r\nMem:  128G  ' + used + 'G   ' + (128 - used) + 'G\r\nSwap:  16G   2G   14G';
          case 'uptime':
            return 'up ' + Math.floor(d.uptime / 86400) + ' days, 1 user\r\nload average: ' +
              d.load.map(function (v) { return v.toFixed(2); }).join(', ');
          case 'clear': return clear;
          default: return '\x1b[31m' + t('term.unknown') + '\x1b[0m';
        }
      }
      // Nur die aktuelle Eingabe und die letzten Demo-Befehle im Speicher halten.
      function redraw() {
        var width = Math.max(1, tty.cols - 15), first = Math.max(0, cursor - width);
        var visible = line.slice(first, first + width);
        tty.write('\r\x1b[K' + prompt + visible + '\x1b[' + (15 + cursor - first) + 'G');
      }
      function submit() {
        var input = line.trim();
        tty.write('\r\x1b[K' + prompt + line + '\r\n');
        if (input) {
          var reply = answer(input);
          tty.write(reply + (reply === clear ? '' : '\r\n'));
          if (commands.includes(input.split(/\s+/)[0])) {
            history.push(input);
            if (history.length > 32) history.shift();
          }
        }
        line = '';
        cursor = 0;
        index = history.length;
      }
      tty.write(prompt + 'ls\r\n' + answer('ls') + '\r\n\r\n' + prompt + 'help\r\n' + answer('help') + '\r\n\r\n');
      redraw();
      tty.onResize(redraw);
      paste.disabled = false;
      tty.focus();
      return function (keys) {
        if (keys === '\x1b[A' || keys === '\x1b[B') {
          index = Math.max(0, Math.min(history.length, index + (keys.endsWith('A') ? -1 : 1)));
          line = history[index] || '';
          cursor = line.length;
        } else if (keys === '\x1b[D') cursor = Math.max(0, cursor - 1);
        else if (keys === '\x1b[C') cursor = Math.min(line.length, cursor + 1);
        else if (keys === '\x1b[3~') line = line.slice(0, cursor) + line.slice(cursor + 1);
        else if (keys === '\x01' || keys === '\x1b[H') cursor = 0;
        else if (keys === '\x05' || keys === '\x1b[F') cursor = line.length;
        else if (keys === '\t') {
          var list = commands.filter(function (name) { return name.startsWith(line); });
          if (list.length === 1) { line = list[0]; cursor = line.length; }
        } else if (!keys.includes('\x1b')) {
          for (var ch of keys.slice(0, 2048)) {
            if (ch === '\r' || ch === '\n') submit();
            else if (ch === '\x0c') tty.write(clear);
            else if (ch === '\x03' || ch === '\x15') {
              if (ch === '\x03') tty.write('^C\r\n');
              line = ''; cursor = 0; index = history.length;
            } else if (ch === '\x7f' || ch === '\b') {
              if (cursor) { line = line.slice(0, cursor - 1) + line.slice(cursor); cursor--; }
            } else if (ch >= ' ' && ch <= '~' && line.length < 128) {
              line = line.slice(0, cursor) + ch + line.slice(cursor);
              cursor++;
            }
          }
        }
        redraw();
      };
    }
    function leave() { if (durationDialog.open) durationDialog.close(); dispose(); }
