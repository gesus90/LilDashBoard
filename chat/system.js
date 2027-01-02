    // Die Ansicht "Alle auf dem System" im Dialog der Sessions: alles, was Codex, Claude Code, OpenCode
    // und agy gespeichert haben, nur zum Lesen und Löschen. Der Server versteht dabei nur Kennungen
    // aus seiner letzten Auflistung.
    var origins = ['codex', 'claude', 'opencode', 'agy'];
    var everything = false, found = [], rows = new Map(), rowsLang, unread = {}, origin = '';
    // scanning: Die Liste wird gelesen. removing zählt ein laufendes Löschen, outcome nennt danach jedes Ergebnis.
    var scanning = false, removing = null, outcome = null;
    // Der gezeigte fremde Verlauf, dazu Chat und Entwurf, zu denen es danach zurückgeht.
    var viewing = null;

    function scan() {
      if (scanning || removing) return;
      scanning = true;
      send({ action: 'system' });
      drawSystem();
    }
    function details(s) {
      return [agent(s.provider), s.lilchat ? 'LilChat' : '', s.folder, bytes(s.size).join(' '), s.agents ? t('chat.systemAgents', { n: s.agents }) : ''].filter(Boolean).join(' · ');
    }
    function buildRows() {
      var marked = visible().filter(function (r) { return r.check.checked; }).map(function (r) { return r.s.id; });
      rows.clear();
      rowsLang = lang;
      found.forEach(function (s) {
        var node = el('div', 'chat-found'), check = el('input'), line = el('span'), sub = el('small', '', details(s));
        var open = button('', function () { showSystem(s); }, 'chat-session');
        var del = button(label('delete'), function () { removeSystem([s]); }, 'chat-danger');
        check.type = 'checkbox';
        check.checked = !s.locked && marked.includes(s.id);
        check.setAttribute('aria-label', s.title || label('unknown'));
        del.setAttribute('aria-label', label('delete') + ' · ' + (s.title || label('unknown')));
        check.onchange = systemBulk;
        sub.append(el('span', 'chat-date', dateTime(s.updated)));
        line.append(el('b', '', s.title || label('unknown')), sub);
        if (s.locked) line.append(el('small', 'chat-locked', label(s.locked)));
        open.title = [s.title, s.folder].filter(Boolean).join(' · ');
        open.append(logo(s.provider), line);
        node.append(check, open, del);
        rows.set(s.id, { s: s, node: node, check: check, del: del });
      });
    }
    function visible() { return Array.from(rows.values()).filter(function (r) { return !r.node.hidden; }); }
    // Ein Häkchen gilt nur, solange seine Zeile zu sehen ist. Es löscht also nie etwas Verborgenes.
    function sift() {
      var q = $('chat-filter').value.trim().toLowerCase(), list = $('chat-list');
      rows.forEach(function (r) {
        var s = r.s;
        r.node.hidden = !!origin && s.provider !== origin || ![s.title, details(s)].join(' ').toLowerCase().includes(q);
        if (r.node.hidden) r.check.checked = false;
        r.check.disabled = r.del.disabled = !!s.locked || !!removing;
      });
      if (list.lastChild && list.lastChild.className === 'chat-hint') list.lastChild.remove();
      if (!visible().length) list.append(el('small', 'chat-hint', scanning && !found.length ? t('connecting') + ' …' : t('task.none')));
      systemBulk();
    }
    function drawSystem() {
      var chips = $('chat-origins');
      chips.replaceChildren();
      [''].concat(origins).forEach(function (id) {
        var chip = button('', function () {
          origin = id;
          drawSystem();
          chips.querySelector('[aria-pressed=true]').focus();
        });
        var n = found.filter(function (s) { return !id || s.provider === id; }).length;
        if (id) chip.append(logo(id));
        chip.append(el('span', '', (id ? agent(id) : label('all')) + ' ' + n));
        chip.setAttribute('aria-pressed', String(origin === id));
        chips.append(chip);
      });
      origins.forEach(function (id) {
        if (unread[id]) chips.append(el('small', '', agent(id) + ' · ' + offline({ id: id, reason: unread[id] })));
      });
      $('chat-scan').disabled = scanning || !!removing;
      if (rowsLang !== lang) buildRows();
      var nodes = Array.from(rows.values(), function (r) { return r.node; }), list = $('chat-list');
      if (list.firstChild !== nodes[0] || list.childElementCount < nodes.length) list.replaceChildren.apply(list, nodes);
      sift();
      drawOutcome();
    }
    function systemBulk() {
      var bar = $('chat-bulk');
      bar.replaceChildren();
      if (removing) {
        bar.append(el('small', '', label('delete') + ' · ' + removing.done + ' / ' + removing.total));
        return;
      }
      var free = visible().filter(function (r) { return !r.s.locked; }), marked = free.filter(function (r) { return r.check.checked; });
      var every = el('label', 'chat-every'), check = el('input');
      check.type = 'checkbox';
      check.disabled = !free.length;
      check.checked = !!marked.length && marked.length === free.length;
      check.indeterminate = !!marked.length && !check.checked;
      check.onchange = function () {
        free.forEach(function (r) { r.check.checked = check.checked; });
        systemBulk();
        bar.querySelector('input').focus();
      };
      every.append(check, el('span', '', label('systemAll') + ' (' + free.length + ')'));
      bar.append(every);
      if (marked.length) {
        bar.append(button(label('delete') + ' (' + marked.length + ')', function () {
          removeSystem(marked.map(function (r) { return r.s; }));
        }, 'chat-danger'));
      }
      // Das gilt auch für Zeilen, die eine Suche gerade ausblendet. Die Zahl und die Rückfrage nennen alle.
      var own = found.filter(function (s) { return s.provider === origin; }), n = own.filter(function (s) { return !s.locked; }).length;
      if (n) bar.append(button(t('chat.systemOf', { cli: agent(origin) }) + ' (' + n + ')', function () { removeSystem(own); }, 'chat-danger'));
    }
    function removeSystem(list) {
      var free = list.filter(function (s) { return !s.locked; }), kept = list.filter(function (s) { return s.locked; });
      if (removing || !free.length) return;
      var lines = origins.map(function (id) {
        var n = free.filter(function (s) { return s.provider === id; }).length;
        return n && agent(id) + ': ' + n;
      }).filter(Boolean);
      if (free.length === 1) lines.push(free[0].title);
      var text = [t('chat.systemAsk', { n: free.length }), lines.join('\n'), label('systemFinal')];
      if (kept.length) text.push(t('chat.systemKept', { n: kept.length }));
      if (!confirm(text.join('\n\n'))) return;
      removing = { done: 0, total: free.length, skipped: kept.map(function (s) { return { s: s, outcome: 'skipped', reason: s.locked }; }) };
      outcome = null;
      send({ action: 'systemDelete', ids: free.map(function (s) { return s.id; }) });
      if (everything) drawSystem();
      controls();
    }
    function drawOutcome() {
      var box = $('chat-outcome');
      box.hidden = !outcome;
      box.replaceChildren();
      if (!outcome) return;
      var head = el('div', 'chat-search'), close = button('×', function () { outcome = null; drawOutcome(); }, 'chat-x');
      close.setAttribute('aria-label', label('close'));
      head.append(el('b', '', t('chat.systemDone', { n: outcome.deleted })), close);
      box.append(head);
      outcome.rest.forEach(function (r) {
        var line = el('p'), text = el('span', '', r.s ? r.s.title || label('unknown') : label('unknown'));
        text.append(el('small', '', label(r.outcome) + (r.reason ? ' · ' + offline({ id: r.s && r.s.provider, reason: r.reason }) : '')));
        if (r.s) line.append(logo(r.s.provider));
        line.append(text);
        box.append(line);
      });
    }
    function dropFound(ids) {
      found = found.filter(function (s) { return !ids.includes(s.id); });
      buildRows();
      if (viewing && ids.includes(viewing.s.id)) closeSystem();
    }

    // showSystem verlässt den Chat wie ein Wechsel zu einer anderen Session. Dort wird weitergearbeitet.
    function showSystem(s) {
      var next = { s: s, back: viewing ? viewing.back : current, draft: viewing ? viewing.draft : input.value };
      manager.close();
      clearChat(true);
      viewing = next;
      messages.append(el('small', 'chat-hint', t('connecting') + ' …'));
      send({ action: 'systemOpen', id: s.id });
      recent();
      controls();
    }
    function closeSystem() {
      var was = viewing;
      clearChat(true);
      input.value = was.draft;
      if (byID(was.back)) {
        current = was.back;
        send({ action: 'open', id: current });
      } else send({ action: 'close' });
      recent();
      controls();
    }
    // Statt des Eingabefelds, denn hier geht es nicht weiter.
    function viewer() {
      var bar = $('chat-viewer'), s = viewing && viewing.s;
      bar.hidden = !s;
      $('chat-entry').hidden = !!s;
      bar.replaceChildren();
      if (!s) return;
      var line = el('span'), del = button(label('delete'), function () { removeSystem([s]); }, 'chat-danger');
      line.append(el('b', '', s.title || label('unknown')), el('small', '', label('systemRead') + ' · ' + details(s)));
      if (s.locked) line.append(el('small', 'chat-locked', label(s.locked)));
      del.disabled = !!s.locked || !!removing;
      bar.append(logo(s.provider), line, button(label('sessions'), function () { showSessions(true, true); }), del, button(label('close'), closeSystem, 'chat-on'));
    }
    function receiveSystem(type, d) {
      switch (type) {
        case 'system':
          scanning = false;
          found = d.sessions;
          unread = d.reasons;
          // Vielleicht ist die gezeigte Session inzwischen frei oder gerade geöffnet.
          if (viewing) viewing.s = found.find(function (s) { return s.id === viewing.s.id; }) || viewing.s;
          buildRows();
          break;
        case 'systemHistory':
          if (!viewing || viewing.s.id !== d.id) return;
          viewing.loaded = true;
          messages.replaceChildren();
          if (d.more) messages.append(el('small', 'chat-hint', t('chat.systemMore', { n: d.more })));
          if (d.error || !d.messages.length) messages.append(el('small', 'chat-hint', d.error ? label(d.error) : t('task.none')));
          else showMessages(d.messages, null, { id: '', name: agent(viewing.s.provider) });
          controls();
          feed.scrollTop = feed.scrollHeight;
          return;
        case 'systemProgress':
          if (!removing) return;
          removing.done = d.done;
          if (everything && manager.open) systemBulk();
          return;
        case 'systemDeleted':
          var gone = d.filter(function (r) { return r.outcome === 'deleted'; }).map(function (r) { return r.id; });
          outcome = { deleted: gone.length, rest: d.filter(function (r) { return r.outcome !== 'deleted'; }).map(function (r) {
            return { s: found.find(function (s) { return s.id === r.id; }), outcome: r.outcome, reason: r.reason };
          }).concat(removing ? removing.skipped : []) };
          removing = null;
          dropFound(gone);
          if (!manager.open && outcome.rest.length) { showSessions(true, true); return; }
          break;
        case 'systemGone': dropFound(d); break;
      }
      if (everything && manager.open) drawSystem();
      controls();
    }
    // Ohne Verbindung kommt keine Antwort mehr. Danach gilt nur, was eine neue Auflistung zeigt.
    function resumeSystem() {
      scanning = false;
      removing = null;
      if (everything && manager.open) scan();
      if (viewing && !viewing.loaded) send({ action: 'systemOpen', id: viewing.s.id });
    }
    function forgetSystem() {
      found = [];
      unread = {};
      rows.clear();
      everything = scanning = false;
      removing = outcome = null;
      origin = '';
      ['origins', 'outcome', 'viewer'].forEach(function (id) { $('chat-' + id).replaceChildren(); });
    }
    // keep lässt Suche und Filter stehen, für den Rückweg aus einem Verlauf.
    function showSessions(system, keep) {
      everything = system;
      archive = false;
      if (!keep) $('chat-filter').value = origin = '';
      manage();
      if (!manager.open) manager.showModal();
      if (system) scan();
    }
    $('chat-mine').onclick = function () { showSessions(false); };
    $('chat-system').onclick = function () { showSessions(true); };
    $('chat-scan').onclick = function () { outcome = null; scan(); };
