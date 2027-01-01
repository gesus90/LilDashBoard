    // Nur Speicher im Browser. Eigene Beispieldaten, keine Live-Modelle.
    var records = new Map(), serial = 0, timer;
    function remember() {}
    function hide() {}
    function checkSession() {}
    function logout() {}
    function saveDuration(days) {
      var info = { authenticated: true, chat: true, hasChat: true, hasTerminal: true, days: days,
        expiresAt: days ? Date.now() + days * 86400000 : 0, canEditDuration: true };
      setSessionInfo(info);
      return Promise.resolve({ ok: true, demo: true, info: info });
    }
    function sample(title, selection, age) {
      var s = { id: String(++serial), title: title, metadata: { pinned: false },
        time: { updated: Date.now() - age }, model: selection, history: [], state: '' };
      records.set(s.id, s);
      return s;
    }
    function entry(role, text) {
      return { info: { role: role }, parts: [{ type: 'text', id: String(++serial), text: text }] };
    }
    function listing() {
      records.forEach(function (s) { s.state = s.ask ? 'waiting' : s.state; });
      receive('sessions', Array.from(records.values()));
    }
    function open(s) {
      var asks = s.ask ? [{ id: s.id, permission: s.ask[0], patterns: [s.ask[1]] }] : [];
      receive('history', { id: s.id, messages: s.history, live: s.state ? { asks: asks } : null });
    }
    function send(cmd) {
      if (cmd.ids) {
        cmd.ids.forEach(function (id) { send({ action: cmd.action, id: id }); });
        return;
      }
      var s = records.get(cmd.id || current);
      if (cmd.action === 'send') {
        var selection = { id: cmd.model, providerID: cmd.provider, variant: cmd.variant };
        if (!s) s = sample(cmd.text.slice(0, 60), selection, 0);
        else s.model = selection;
        s.time.updated = Date.now();
        s.history.push(entry('user', cmd.text));
        s.state = 'running';
        listing();
        receive('started', { id: s.id, text: cmd.text, yolo: cmd.yolo, own: true });
        timer = setTimeout(function () {
          s.state = '';
          s.history.push(entry('assistant', label('demo')));
          listing();
          if (current === s.id) open(s);
        }, 1000);
        return;
      }
      if (!s) return;
      switch (cmd.action) {
        case 'open': open(s); return;
        case 'allow': case 'reject': case 'abort':
          clearTimeout(timer);
          s.ask = null;
          s.state = '';
          s.history.push(entry('assistant', label(cmd.action === 'allow' ? 'demo' : 'aborted')));
          listing();
          open(s);
          return;
        case 'pin': case 'unpin': s.metadata.pinned = cmd.action === 'pin'; break;
        case 'rename': s.title = cmd.text; break;
        case 'archive': case 'restore': s.time.archived = cmd.action === 'archive' ? Date.now() : 0; break;
        case 'delete': records.delete(s.id); break;
        case 'fork':
          var fork = sample(s.title + ' (2)', s.model, 0);
          fork.history = s.history.slice();
          listing();
          open(fork);
          return;
        default: return;
      }
      listing();
    }
    var samples = Object.keys(names).map(function (id, index) {
      return { id: id, models: ['mini', 'flash', 'pro'].map(function (size) {
        return { id: 'demo-' + size + '-' + (index + 1), name: 'Demo', variants: ['low', 'medium', 'high'] };
      }) };
    });
    setSessionInfo({ authenticated: true, chat: true, hasChat: true, hasTerminal: true, days: 5,
      expiresAt: Date.now() + 5 * 86400000, canEditDuration: true });
    receive('ready', { providers: samples, folder: '~/Repo/LilDashBoard' });
    var first = sample(label('example'), { id: 'demo-mini-1', providerID: 'opencode' }, 0);
    first.history = [entry('user', label('example')), entry('assistant', label('check'))];
    first.history[1].parts.push({ type: 'tool', id: 'demo', tool: 'bash', state: {
      input: { command: 'hostname' }, status: 'completed', output: data && data.host || 'demo' } });
    first.ask = ['bash', 'systemctl --user is-active lildashboard'];
    var waiting = { codex: ['bash', 'ps aux --sort=-%cpu'], claude: ['Read', '/etc/os-release'], agy: ['execute', 'uptime'] };
    ['drives', 'usage', 'processes', 'system', 'uptime'].forEach(function (key, i) {
      var p = samples[(i + 1) % samples.length];
      var s = sample(t(key), { id: p.models[1].id, providerID: p.id }, (i + 1) * 27000000);
      s.history.push(entry('user', t(key)), entry('assistant', label('demo')));
      s.ask = waiting[p.id];
    });
    listing();
    open(first);
