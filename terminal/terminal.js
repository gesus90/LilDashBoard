  function buildTerminal() {
    var box = $('terminal'), screen = $('term-screen'), session = $('term-session');
    var font = $('term-font'), expand = $('term-expand'), pref = MONO_KEY;
    var mono = monoChoice, term, fit, palette, revision = 0, state;
    // grid ist die Größe, die gerade ein anderes Gerät vorgibt. fitted erfährt, was hier Platz hat.
    var grid = null, gridKey = '', fitted = null, windows = 1;
    var paste = $('term-paste'), copy = $('term-copy'), ctrl = $('term-ctrl');
    var durationBtn = $('term-duration-btn'), durationDialog = $('term-duration-dialog');
    var sessionState = { authenticated: false, days: 5, expiresAt: 0, canEditDuration: true, hasChat: false, hasTerminal: true };
    var control = false;
    function formatDuration(days) {
      return days === 0 ? '∞' : t('chat.dayShort', { n: days });
    }
    function renderDuration() {
      var days = typeof sessionState.days === 'number' ? sessionState.days : 5;
      var text = formatDuration(days);
      setText(durationBtn, text);
      durationBtn.title = t('chat.duration') + ' · ' + (days === 0 ? t('chat.unlimited') : text);
      var canEdit = demo || !!sessionState.canEditDuration;
      $('term-days').disabled = $('term-days-save').disabled = !canEdit;
      $('term-presets').querySelectorAll('button').forEach(function (b) {
        var d = Number(b.dataset.days);
        setText(b, d === 0 ? '0 (∞)' : t('chat.dayShort', { n: d }));
        b.disabled = !canEdit;
        b.classList.toggle('term-on', d === days);
      });
      var exp = $('term-duration-expiry');
      exp.textContent = days === 0 ? t('chat.unlimited') : sessionState.expiresAt ? t('chat.expires', { time: new Date(sessionState.expiresAt).toLocaleString(LOCALE) }) : '';
      if (!canEdit && sessionState.hasChat) $('term-duration-note').textContent = t('term.durationChat');
    }
    function setSessionInfo(d) {
      if (!d) return;
      sessionState = {
        authenticated: !!d.authenticated,
        days: typeof d.days === 'number' ? d.days : sessionState.days,
        expiresAt: d.expiresAt || 0,
        canEditDuration: !!d.canEditDuration,
        hasChat: !!d.hasChat,
        hasTerminal: d.hasTerminal !== false,
        users: d.users || []
      };
      renderDuration();
    }
    function openDurationDialog() {
      $('term-days').value = String(typeof sessionState.days === 'number' ? sessionState.days : 5);
      $('term-duration-note').textContent = '';
      renderDuration();
      durationDialog.showModal();
      if (!$('term-days').disabled) $('term-days').focus();
    }
    [0, 1, 5, 30, 365].forEach(function (d) {
      var b = el('button', '', d === 0 ? '0 (∞)' : t('chat.dayShort', { n: d }));
      b.type = 'button';
      b.dataset.days = String(d);
      b.onclick = function () {
        $('term-days').value = String(d);
        $('term-days-form').requestSubmit();
      };
      $('term-presets').append(b);
    });
    durationBtn.addEventListener('click', openDurationDialog);
    $('term-days-form').addEventListener('submit', async function (e) {
      e.preventDefault();
      var raw = $('term-days').value.trim(), out = $('term-duration-note');
      if (!/^(0|[1-9][0-9]{0,2})$/.test(raw) || Number(raw) > 365) {
        out.textContent = t('chat.durationInvalid');
        return;
      }
      var res = await saveDuration(Number(raw));
      out.textContent = res.ok ? (res.demo ? t('settings.demo') : t('chat.durationSaved')) :
        res.forbidden ? t('term.durationChat') : (res.expired ? '' : t('chat.error'));
    });
    function modifier(on) {
      control = on;
      ctrl.setAttribute('aria-pressed', String(on));
    }
    function status(key) {
      state = key;
      var extra = key !== 'term.ssh' ? '' : grid ? t('term.follow') : windows > 1 ? t('term.shared', { n: windows }) : '';
      setText($('term-state'), t(key) + (extra && ' · ' + extra));
    }
    function full(on) {
      root.classList.toggle('term-full', on);
      expand.setAttribute('aria-pressed', String(on));
    }
    function theme() {
      var dark = root.dataset.theme === 'dark';
      return {
        background: dark ? '#0e0e0e' : '#ffffff', foreground: dark ? '#f2f5f4' : '#121738',
        cursor: dark ? '#3fd6a0' : '#0f7a55', cursorAccent: dark ? '#04180f' : '#ffffff',
        selectionBackground: dark ? '#235342' : '#bfead4',
        black: dark ? '#252525' : '#171933', red: dark ? '#ff687c' : '#b90c30',
        green: dark ? '#3fd6a0' : '#08754b', yellow: dark ? '#ffd65e' : '#936400',
        blue: dark ? '#7ba6ff' : '#264ac2', magenta: dark ? '#d291ff' : '#922798',
        cyan: dark ? '#5eead4' : '#0b6d84', white: dark ? '#eeeeee' : '#cdd2df',
        brightBlack: dark ? '#a9afb8' : '#606882', brightRed: dark ? '#ff8291' : '#d02d48',
        brightGreen: dark ? '#86ebae' : '#087947', brightYellow: dark ? '#ffe390' : '#9a5900',
        brightBlue: dark ? '#a5bfff' : '#125dde', brightMagenta: dark ? '#f1b3ff' : '#a73897',
        brightCyan: dark ? '#96fff4' : '#027783', brightWhite: dark ? '#ffffff' : '#ffffff'
      };
    }
    function resize() {
      if (!term || session.hidden || view !== 'terminal') return;
      var family = (mono ? '' : 'LilTTY, ') + 'ui-monospace, "DejaVu Sans Mono", monospace';
      var size = mono ? (mode() === 'm' ? 14 : 16) : Math.min(10 * P, mode() === 'm' ? 17 : 20);
      if (term.options.fontFamily !== family) term.options.fontFamily = family;
      if (!grid && term.options.fontSize !== size) term.options.fontSize = size;
      if (palette !== root.dataset.theme) {
        palette = root.dataset.theme;
        term.options.theme = theme();
      }
      if (!demo) screen.contentDocument.body.style.backgroundColor = term.options.theme.background;
      if (grid) follow(size);
      else {
        fit.fit();
        if (fitted) fitted({ cols: term.cols, rows: term.rows });
      }
      setText($('term-size'), term.cols + ' × ' + term.rows);
    }
    // Zeigt das Raster des führenden Geräts, bei Bedarf in kleinerer Schrift.
    function follow(size) {
      var key = [screen.clientWidth, screen.clientHeight, term.options.fontFamily, size, grid.cols, grid.rows].join();
      if (key === gridKey) return;
      gridKey = key;
      term.options.fontSize = size;
      var room = fit.proposeDimensions();
      if (!room) { gridKey = ''; return; }
      if (fitted) fitted(room);
      function tight() {
        var now = fit.proposeDimensions();
        return now && (now.cols < grid.cols || now.rows < grid.rows);
      }
      size = Math.max(4, Math.floor(2 * size * Math.min(1, room.cols / grid.cols, room.rows / grid.rows)) / 2);
      term.options.fontSize = size;
      while (size > 4 && tight()) term.options.fontSize = size -= 0.5;
      term.resize(grid.cols, grid.rows);
    }
    function setGrid(next) {
      grid = next;
      gridKey = '';
      resize();
    }
    function viewport() {
      if (window.visualViewport) box.style.setProperty('--tty-height', Math.round(visualViewport.height) + 'px');
      resize();
    }
    new ResizeObserver(resize).observe(screen);
    if (window.visualViewport) visualViewport.addEventListener('resize', viewport);
    font.addEventListener('click', function () {
      mono = !mono;
      monoChoice = mono;
      store(pref, mono ? '1' : '0');
      savePrefs({ terminal: { mono: mono } });
      draw();
      if (term) term.focus();
    });
    expand.addEventListener('click', function () {
      full(!root.classList.contains('term-full'));
      viewport();
      if (term) term.focus();
    });

    async function mount(win, target) {
      var id = ++revision;
      await win.document.fonts.load('20px LilTTY');
      if (id !== revision || view !== 'terminal' || session.hidden) return;
      palette = root.dataset.theme;
      term = new win.Terminal({
        theme: theme(), cursorBlink: true, disableStdin: !demo, scrollback: 3000,
        fontFamily: 'LilTTY, monospace', fontSize: 10 * P, lineHeight: 1.12,
        linkHandler: { activate: function () {} }, rightClickSelectsWord: true
      });
      fit = new win.FitAddon.FitAddon();
      term.loadAddon(fit);
      term.open(target);
      term.textarea.setAttribute('aria-label', t('terminal'));
      term.textarea.autocomplete = 'off';
      viewport();
      bindInput(term, start(term));
    }
    function bindInput(tty, write) {
      tty.onData(function (data) {
        if (control && data.length === 1) {
          modifier(false);
          var c = data.toUpperCase().charCodeAt(0);
          if (c >= 64 && c <= 95) data = String.fromCharCode(c - 64);
        }
        write(data);
      });
      tty.onSelectionChange(function () { copy.disabled = !tty.hasSelection(); });
      tty.attachCustomKeyEventHandler(function (e) {
        if (e.ctrlKey && e.shiftKey && !e.altKey) {
          if (e.code === 'KeyV') return false; // natives Einfüge-Ereignis, auch über HTTP
          if (e.code === 'KeyC') {
            if (e.type === 'keydown') { e.preventDefault(); copy.click(); }
            return false;
          }
        }
        return true;
      });
    }
    function dispose() {
      revision++;
      modifier(false);
      copy.disabled = paste.disabled = true;
      if (term) term.dispose();
      term = fit = grid = fitted = null;
      windows = 1;
      full(false);
      session.hidden = true;
    }
    function draw() {
      font.setAttribute('aria-pressed', String(mono));
      if (state) status(state);
      if (term) term.textarea.setAttribute('aria-label', t('terminal'));
      renderDuration();
      show();
      resize();
    }

    // Den Fokus für die Bildschirmtastatur behalten. Anwendungstasten nutzen
    // wie die Hardware-Pfeile den vom Programm gewählten Cursormodus.
    $('term-keys').addEventListener('pointerdown', function (e) { e.preventDefault(); });
    $('term-keys').addEventListener('click', function (e) {
      var key = e.target.dataset.key;
      if (!term || !key || term.options.disableStdin) return;
      if (key === 'ctrl') modifier(!control);
      else {
        var data = { esc: '\x1b', tab: '\t' }[key] || (term.modes.applicationCursorKeysMode ? '\x1bO' : '\x1b[') + key;
        term.input(data, true);
      }
      term.focus();
    });
    copy.addEventListener('click', async function () {
      var tty = term;
      if (!tty || !tty.hasSelection()) return;
      tty.focus();
      try {
        if (navigator.clipboard) await navigator.clipboard.writeText(tty.getSelection());
        else if (!(screen.contentDocument || document).execCommand('copy')) throw new Error();
        if (term === tty) status(demo ? 'term.demo' : 'term.ssh');
      } catch (_) { if (term === tty) status('term.clip'); }
    });
    paste.addEventListener('click', async function () {
      var tty = term;
      if (!tty) return;
      tty.focus();
      try {
        var text = await navigator.clipboard.readText();
        if (term === tty) { tty.paste(text); status(demo ? 'term.demo' : 'term.ssh'); }
      } catch (_) { if (term === tty) status('term.clip'); }
    });

    /*SESSION*/
    return { draw: draw, leave: leave, hide: hide, setMono: function (v) { mono = !!v; draw(); } };
  }
