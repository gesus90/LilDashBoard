    // Nur Speicher im Browser. Eigene Beispieldaten, keine Live-Modelle.
    var records = new Map(), serial = 0;
    function remember() {}
    function hide() {}
    function checkSession() {}
    function signOut() {}
    function logout() {
      leaveChat(false);
      location.replace('#dashboard');
    }
    var sampleText = 'LilDashBoard · Demo\nCPU 12%   RAM 34%   SSD 62%';
    var sampleFile = { id: 'report', name: 'status.txt', size: sampleText.length + 1, mime: 'text/plain', mode: 'native' };
    var plot = el('canvas');
    plot.width = 288; plot.height = 84;
    var pen = plot.getContext('2d');
    pen.fillStyle = '#0c2524';
    pen.fillRect(0, 0, plot.width, plot.height);
    for (var x = 6; x < plot.width; x += 8) {
      for (var y = 6; y < plot.height; y += 8) {
        pen.fillStyle = y > 32 + 22 * Math.sin(x / 30) ? '#50dfb3' : '#27514d';
        pen.beginPath();
        pen.arc(x, y, 2.5, 0, 2 * Math.PI);
        pen.fill();
      }
    }
    var sampleImage = { id: 'chart', name: 'cpu.png', size: Math.floor(plot.toDataURL().split(',')[1].length * .75), mime: 'image/png' };
    function fileURL(f) { return f.id === 'chart' ? plot.toDataURL() : 'data:text/plain;charset=utf-8,' + encodeURIComponent(sampleText); }
    function previewText() { return sampleText; }
    function upload(d, f, progress, done) { setTimeout(function () { done(f); }, 300); }
    function discard() {}
    function sample(title, selection, age) {
      var s = { id: String(++serial), title: title, metadata: { pinned: false },
        time: { updated: Date.now() - age }, model: selection, history: [], state: '' };
      records.set(s.id, s);
      return s;
    }
    function entry(role, text, files, model, at) {
      return { files: files, info: { role: role, model: model, time: { created: at || Date.now() } }, parts: [{ type: 'text', id: String(++serial), text: text }] };
    }
    function listing() {
      records.forEach(function (s) { s.state = s.ask ? 'waiting' : s.state; });
      receive('sessions', Array.from(records.values()));
    }
    function open(s) {
      var asks = s.ask ? [{ id: s.id, permission: s.ask[0], patterns: [s.ask[1]] }] : [];
      receive('history', { id: s.id, messages: s.history, live: s.state ? { asks: asks } : null });
    }
    // Alles auf dem System: die Chats von oben und erfundene Sessions aus dem Terminal.
    var others = [];
    function stored(provider, title, folder, hours, size, more) {
      var s = { id: 'other' + others.length, provider: provider, title: title, folder: folder, updated: Date.now() - hours * 3600000, size: size };
      others.push(Object.assign(s, more));
    }
    function onSystem() {
      return Array.from(records.values(), function (s) {
        var id = s.model.providerID, cli = origins.includes(id) ? id : 'opencode';
        return { id: s.id, provider: cli, title: s.title, folder: '~/Repo/LilDashBoard', updated: s.time.updated, size: 4096 + 977 * s.id, lilchat: true, locked: s.state ? 'open' : '' };
      }).concat(others).sort(function (a, b) { return b.updated - a.updated; });
    }
    function systemDemo(cmd) {
      var all = onSystem();
      if (cmd.action === 'system') setTimeout(function () { receive('system', { sessions: onSystem(), reasons: {} }); }, 200);
      if (cmd.action === 'systemOpen') {
        var s = all.find(function (o) { return o.id === cmd.id; }), own = records.get(cmd.id);
        receive('systemHistory', { id: cmd.id, messages: own ? own.history : [entry('user', s.title), entry('assistant', label('demo'))], more: own ? 0 : s.more || 0 });
      }
      if (cmd.action !== 'systemDelete') return;
      var results = cmd.ids.map(function (id) { return { id: id, outcome: 'deleted' }; });
      (function step(done) {
        receive('systemProgress', { done: done, total: results.length });
        if (done < results.length) { setTimeout(step, 120, done + 1); return; }
        cmd.ids.forEach(function (id) { records.delete(id); });
        others = others.filter(function (o) { return !cmd.ids.includes(o.id); });
        listing();
        receive('systemDeleted', results);
      })(0);
    }
    function send(cmd) {
      if (cmd.action.startsWith('system')) {
        systemDemo(cmd);
        return;
      }
      if (cmd.ids) {
        cmd.ids.forEach(function (id) { send({ action: cmd.action, id: id }); });
        return;
      }
      var s = records.get(cmd.id || current);
      if (cmd.action === 'send') {
        var files = cmd.files.map(function () { return sampleFile; });
        var selection = { id: cmd.model, providerID: cmd.provider, variant: cmd.variant };
        if (!s) s = sample(cmd.text.slice(0, 60) || sampleFile.name, selection, 0);
        else s.model = selection;
        s.time.updated = Date.now();
        s.history.push(entry('user', cmd.text, files, selection));
        s.state = 'running';
        listing();
        receive('started', { id: s.id, text: cmd.text, model: selection, files: files, yolo: cmd.yolo, own: true });
        s.timer = setTimeout(function () {
          s.state = '';
          s.history.push(entry('assistant', label('demo'), files.length ? [sampleImage] : undefined));
          listing();
          if (current === s.id) open(s);
        }, 1000);
        return;
      }
      if (!s) return;
      switch (cmd.action) {
        case 'open': open(s); return;
        case 'allow': case 'reject': case 'abort':
          clearTimeout(s.timer);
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
    var samples = [
      { id: 'opencode', models: [
        { id: 'demo-zen-spark-free', name: 'Spark', free: true, variants: ['low', 'medium', 'high'] },
        { id: 'demo-zen-breeze-free', name: 'Breeze', free: true, variants: [] },
        { id: 'demo-zen-atlas-2', name: 'Atlas 2', variants: ['low', 'high'] }
      ] },
      { id: 'zai-coding-plan', models: [
        { id: 'demo-glm-2-flash', name: 'GLM 2 Flash', variants: ['low', 'high'] },
        { id: 'demo-glm-2-pro', name: 'GLM 2 Pro', variants: ['low', 'medium', 'high'] }
      ] },
      { id: 'openrouter', models: [
        { id: 'acme/prism-4-24b-it:free', name: 'Prism 4 24B', maker: 'Acme', free: true, variants: ['low', 'medium', 'high'] },
        { id: 'lumen/kestrel-3-8b-reasoning:free', name: 'Kestrel 3 8B', maker: 'Lumen', detail: 'Reasoning', free: true, variants: ['low', 'high'] },
        { id: 'acme/prism-4-24b-it', name: 'Prism 4 24B', maker: 'Acme', variants: ['low', 'medium', 'high'] },
        { id: 'acme/prism-4-24b-it:tee', name: 'Prism 4 24B', maker: 'Acme', detail: 'TEE', variants: ['low', 'medium', 'high'] },
        { id: 'nord/fjord-2-70b', name: 'Fjord 2 70B', maker: 'Nord', variants: ['low', 'medium', 'high'] }
      ] },
      { id: 'codex', models: [
        { id: 'demo-codex-2-mini', name: 'Codex 2 Mini', variants: ['low', 'medium', 'high'] },
        { id: 'demo-codex-2-pro', name: 'Codex 2 Pro', variants: ['low', 'medium', 'high'] }
      ] },
      { id: 'claude', models: [
        { id: 'demo-claude-swift-2-1', name: 'Swift 2.1', variants: ['low', 'medium', 'high'] },
        { id: 'demo-claude-quill-2-5', name: 'Quill 2.5', variants: ['low', 'medium', 'high'] }
      ] },
      { id: 'agy', models: [
        { id: 'demo-gemini-4-cobalt', name: 'Cobalt 4', variants: ['low', 'medium', 'high'] },
        { id: 'demo-gemini-quartz', name: 'Quartz', variants: ['low', 'medium', 'high'] },
        { id: 'demo-gemini-4-amber', name: 'Amber 4', variants: ['low', 'medium', 'high'] }
      ] }
    ];
    setSessionInfo(demo.session(5));
    receive('ready', { providers: samples, folder: '~/Repo/LilDashBoard' });
    var first = sample(label('example'), { id: 'demo-zen-spark-free', providerID: 'opencode' }, 60000);
    first.history = [entry('user', label('example'), [sampleFile], first.model, first.time.updated - 60000), entry('assistant', label('check'), [sampleImage], null, first.time.updated)];
    first.history[1].parts.push({ type: 'tool', id: 'demo', tool: 'bash', state: {
      input: { command: 'hostname' }, status: 'completed', output: data && data.host || 'demo' } });
    first.ask = ['bash', 'systemctl --user is-active lildashboard'];
    // Dieselben erfundenen Füllstände wie in der Speicherplatzkarte.
    var space = sample(t('storage'), first.model, 0);
    var bars = 'Media   ▮▮▮▮▮▮▮▱▱▱ 66%\nBackup  ▮▮▮▱▱▱▱▱▱▱ 31%\nSSD     ▮▮▮▮▱▱▱▱▱▱ 42%';
    space.history = [entry('user', label('space'), null, space.model, space.time.updated - 60000), entry('assistant', label('spaceReply') + '\n\n```\n' + bars + '\n```')];
    // Nur die Beispielbalken bekommen Masken. Kopieren liefert immer den Originaltext.
    var example;
    space.history[1].parts[0].decorate = function (node) {
      example = node;
      drawExample();
    };
    function drawExample() {
      if (!example || !example.isConnected || example.dataset.look === design + lang) return;
      example.dataset.look = design + lang;
      var question = example.closest('.chat-turn').previousElementSibling.querySelector('.chat-markdown');
      markdown(question, label('space'));
      markdown(example, label('spaceReply') + '\n\n```\n' + bars + '\n```');
      var exampleCode = example.querySelector('pre code');
      if (design === 'classic') return;
      if (design === 'synchro') {
        var words = label('spaceReply').split(/(5[.,]1 T[Bo])/);
        if (words.length === 3) example.firstChild.replaceChildren(words[0], el('strong', '', words[1]), words[2]);
        exampleCode.replaceChildren();
        bars.split('\n').forEach(function (line) {
          var fields = line.split(/ +/), share = parseInt(fields[2], 10) / 100;
          var row = el('span', 'demo-meter'), meter = el('i');
          row.style.setProperty('--level', share >= .65 ? 'var(--g1)' : 'var(--g0)');
          meter.style.setProperty('--on', lit(share, 20) * 5 + '%');
          row.append(el('span', '', fields[0]), meter, el('b', '', fields[2]));
          exampleCode.append(row);
        });
        return;
      }
      exampleCode.replaceChildren.apply(exampleCode, bars.split(/(▮+|▱+)/).map(function (run) {
        if (run[0] === '▮') return el('span', 'demo-on', run);
        if (run[0] === '▱') return el('span', 'demo-off', run);
        return run;
      }));
    }
    var waiting = { codex: ['bash', 'ps aux --sort=-%cpu'], claude: ['Read', '/etc/os-release'], agy: ['execute', 'uptime'] };
    ['drives', 'usage', 'processes', 'system', 'uptime'].forEach(function (key, i) {
      var p = samples[(i + 1) % samples.length];
      var s = sample(t(key), { id: p.models[0].id, providerID: p.id }, (i + 1) * 27000000);
      s.history.push(entry('user', t(key), null, s.model, s.time.updated - 60000), entry('assistant', label('demo'), null, null, s.time.updated));
      s.ask = waiting[p.id];
    });
    stored('claude', t('processes'), '~/Repo/LilDashBoard', 0, 2411724, { locked: 'open', agents: 2 });
    stored('codex', t('usage'), '~/Projects/weather', 0.04, 188416, { locked: 'recent' });
    stored('codex', t('drives'), '~/Projects/weather', 20, 734003);
    stored('codex', t('storage'), '/srv/media', 51, 96256, { agents: 1 });
    stored('claude', t('cpuram'), '~/Repo/notes', 74, 5452595, { more: 340 });
    stored('claude', t('uptime'), '~/Repo/notes', 99, 61440);
    stored('opencode', t('types'), '~/Projects/photos', 120, 284672);
    stored('agy', t('system'), '~/Projects/photos', 170, 43008);
    listing();
    open(space);
