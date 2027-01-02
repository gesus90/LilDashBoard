  function buildChat() {
    var panel = $('chat-panel'), feed = $('chat-feed'), messages = $('chat-messages'), asks = $('chat-asks');
    var input = $('chat-text'), manager = $('chat-manager'), picker = $('chat-picker'), info = $('chat-right');
    var headers = panel.querySelectorAll('.chat-provider');
    var providers = [], provider, model, level = '', yolo = false, sessions = [], current = '', archive = false, freeOnly = false;
    // busy gilt für den gerade gezeigten Chat. In anderen kann gleichzeitig gearbeitet werden.
    var parts = new Map(), busy = false, sending = false, linked = true, retry = null, locale, usageStamp, host;
    var sessionState = { days: 5, expiresAt: 0, hasTerminal: false, canEditDuration: true };
    var names = { opencode: 'OpenCode Zen', 'zai-coding-plan': 'Z.AI', openrouter: 'OpenRouter', codex: 'OpenAI Codex', claude: 'Anthropic Claude', agy: 'Gemini · agy' };
    function label(key) { return t('chat.' + key); }
    function offline(p) { return t('chat.' + p.reason, { cli: agent(p.id) }); }
    function providerName(id) {
      return Object.hasOwn(names, id) ? names[id] : label('unknown');
    }
    // Das Programm hinter einem Anbieter. Eine Session bleibt immer bei ihrem.
    function agent(id) { return id === 'codex' ? 'Codex' : id === 'claude' ? 'Claude Code' : id === 'agy' ? 'agy' : 'OpenCode'; }
    var logos = {};
    function logo(id) {
      if (!Object.hasOwn(names, id)) return icon('/*bubble*/', 'ic chat-unknown');
      if (!logos[id]) {
        var i = el('span');
        // Nur die eingebetteten, statischen SVGs einsetzen.
        i.innerHTML = PROVIDERS[id === 'zai-coding-plan' ? 'zai' : id][1];
        if (id === 'openrouter') i.firstChild.classList.add('chat-router');
        logos[id] = i.firstChild;
      }
      return logos[id].cloneNode(true);
    }
    function byID(id) { return sessions.find(function (s) { return s.id === id; }); }
    function selected() { return byID(current); }
    function modelSub(m) { return [m && m.maker, m && m.detail].filter(Boolean).join(' · '); }
    function modelLabel(m, fallbackID) { return (m && m.name) || fallbackID || ''; }
    function needsMaker(p, m) {
      return !!(p && m && m.maker && p.models.some(function (o) {
        return o !== m && o.name === m.name && (o.detail || '') === (m.detail || '') && !!o.free === !!m.free;
      }));
    }
    function modelCompact(p, m, fallbackID) {
      if (!m) return fallbackID || '';
      return [m.name || fallbackID, m.detail, needsMaker(p, m) ? m.maker : ''].filter(Boolean).join(' · ');
    }
    function freeBadge() { return el('span', 'chat-free', label('free')); }
    function sessionModelView(s, turn) {
      // OpenCode nennt das Modell pro Nachricht, andere Verläufe nur pro Session.
      var saved = s && s.model, choice = turn && (turn.modelID || turn.id) ? turn : saved;
      var id = choice && (choice.modelID || choice.id);
      if (!id) return null;
      var p = providers.find(function (x) { return x.id === choice.providerID; });
      var live = p && p.models.find(function (m) { return m.id === id; });
      var same = saved && saved.id === id && saved.providerID === choice.providerID;
      return live || (same && s.modelInfo) || { id: id, name: id };
    }
    function providerHeader(session) {
      // Auch nicht mehr angebotene Modelle in alten Sessions benennen.
      var saved = session && session.model;
      var id = viewing ? viewing.s.provider : provider ? provider.id : saved && saved.providerID;
      var info = viewing ? { name: label('systemRead') } : model || sessionModelView(session);
      var name = viewing ? agent(id) : providerName(id), rawID = viewing ? label('systemRead') : model ? model.id : saved && saved.id;
      var choice = info ? [modelLabel(info, rawID), modelSub(info)].filter(Boolean).join(' · ') : label('model');
      var free = !!(info && info.free);
      var title = name + ' · ' + (rawID || label('model'));
      if (phone.matches || root.dataset.design === 'synchro') phoneHeader(name, title, info);
      var key = title + '|' + choice + '|' + free + '|' + lang;
      headers.forEach(function (head) {
        if (head.dataset.key === key) return;
        head.dataset.key = key;
        var line = el('span'), sub = el('small');
        sub.append(el('span', '', choice));
        if (free) sub.append(freeBadge());
        line.append(el('b', '', name), sub);
        head.replaceChildren(logo(id), line);
        head.title = title;
      });
    }
    /*FILES*/
    function controls() {
      var session = selected(), readOnly = !!viewing || !!(session && session.time.archived);
      providerHeader(session);
      viewer();
      $('chat-send').hidden = busy;
      $('chat-stop').hidden = !busy;
      input.disabled = readOnly;
      if (phone.matches && input.value && !input.style.height && !viewing) fitDraft();
      $('chat-send').disabled = !sendable();
      add.disabled = readOnly || sending || !linked;
      add.title = label('attach');
      tray.querySelectorAll('.chat-x').forEach(function (b) { b.disabled = sending || readOnly; });
      setText($('chat-link'), linked ? '' : t('connecting'));
      $('chat-new').disabled = $('chat-manage').disabled = sending;
      $('chat-model').disabled = $('chat-level').disabled = busy && !demo || sending || readOnly;
      $('chat-ask').disabled = $('chat-yolo').disabled = busy || sending || readOnly;
      $('chat-model').replaceChildren();
      if (model) $('chat-model').append(logo(provider.id));
      $('chat-model').append(el('span', 'chat-model-name', model ? modelCompact(provider, model, model.id) : label('model')));
      if (model && model.free) $('chat-model').append(freeBadge());
      $('chat-model').title = model ? names[provider.id] + ' · ' + model.id : label('model');
      $('chat-level').hidden = !model || !model.variants.length;
      setText($('chat-level'), level || label('default'));
      $('chat-level').setAttribute('aria-label', label('effort') + ' · ' + $('chat-level').textContent);
      $('chat-ask').setAttribute('aria-pressed', String(!yolo));
      $('chat-yolo').setAttribute('aria-pressed', String(yolo));
      setText($('chat-yolo'), phone.matches ? 'YOLO' : yoloText());
      input.placeholder = readOnly ? label('archive') : label('message') + ' …';
      $('chat-empty').hidden = !!messages.childElementCount || busy;
      var choices = $('chat-choices');
      if (!$('chat-empty').hidden) {
        choices.replaceChildren();
        providers.forEach(function (p) {
          var b = button('', function () { showModels(p); }, provider === p ? 'chat-on' : '');
          b.append(logo(p.id), el('span', '', names[p.id]), el('small', '', p.models.length));
          choices.append(b);
          if (p.reason) choices.append(el('small', '', names[p.id] + ' · ' + offline(p)));
        });
      }
      var thinking = $('chat-thinking'), waiting = asks.childElementCount || retry;
      thinking.hidden = !busy;
      thinking.lastChild.className = waiting ? '' : 'sr';
      setText(thinking.lastChild, asks.childElementCount ? label('waiting') : retry ? retryText() : t('code.running'));
    }
    // Ein ausgeschöpftes Tageskontingent kann erst Stunden später weitergehen.
    function retryText() {
      var at = retry.next, when = at && (new Date(at).toDateString() === new Date().toDateString() ? '' : dayMonth(at) + ' ') + clock(at, true);
      return [retry.reason && label(retry.reason), at ? t('chat.retryAt', { time: when }) : label('retry')].filter(Boolean).join(' ');
    }

    // Modell- und Varianten-IDs kommen ausschließlich aus der Serverantwort.
    function variants() {
      var box = $('chat-variants');
      box.hidden = !model || !model.variants.length;
      box.replaceChildren();
      if (box.hidden) return;
      box.append(el('small', '', label('effort')));
      var levels = provider.id === 'agy' ? model.variants : [''].concat(model.variants);
      levels.forEach(function (v) {
        box.append(button(v || label('default'), function () {
          level = v;
          controls();
          if (phone.matches) picker.close();
          else variants();
        }, level === v ? 'chat-on' : ''));
      });
    }
    // agy models listet nur konkrete Stufen. Die niedrigste vorauswählen.
    function initialLevel(p, m) {
      return p && p.id === 'agy' && m && m.variants[0] || '';
    }
    function models() {
      var q = $('chat-q').value.trim().toLowerCase(), rail = $('chat-rail'), list = $('chat-models');
      $('chat-all').setAttribute('aria-pressed', String(!freeOnly));
      $('chat-free').setAttribute('aria-pressed', String(freeOnly));
      rail.replaceChildren();
      list.replaceChildren();
      providers.forEach(function (p) {
        var matches = p.models.filter(function (m) {
          if (freeOnly && !m.free) return false;
          if (!q) return true;
          return [names[p.id], agent(p.id), m.name, m.maker, m.detail, m.id, m.free ? 'free ' + label('free') : ''].join(' ').toLowerCase().includes(q);
        });
        var group = el('div'), head = el('div', 'chat-group');
        var link = button('', function () {
          if (!matches.length && !p.reason) {
            if (q && p.models.some(function (m) { return !freeOnly || m.free; })) $('chat-q').value = '';
            else { $('chat-q').value = ''; freeOnly = false; }
            models();
            rail.children[providers.indexOf(p)].click();
            return;
          }
          group.scrollIntoView({ block: 'start' });
        }, provider === p ? 'chat-on' : '');
        link.title = names[p.id];
        link.setAttribute('aria-label', names[p.id]);
        link.append(logo(p.id), el('span', '', names[p.id]), el('small', '', matches.length));
        rail.append(link);
        if (!matches.length && (!p.reason || freeOnly)) return;
        head.append(logo(p.id), el('span', '', names[p.id]), el('small', '', agent(p.id)));
        group.append(head);
        if (p.reason) group.append(el('p', '', offline(p)));
        matches.forEach(function (m) {
          var b = button('', function () {
            if (m !== model) level = initialLevel(p, m);
            var session = selected();
            if (session && agent(p.id) !== agent((session.model || {}).providerID)) leaveChat(true);
            provider = p;
            model = m;
            controls();
            picker.close();
          }, 'chat-model-row' + (model === m ? ' chat-on' : ''));
          var text = el('span', 'chat-model-text'), sub = modelSub(m);
          text.append(el('b', '', modelLabel(m, m.id)));
          if (sub) text.append(el('small', '', sub));
          b.append(logo(p.id), text);
          if (m.free) b.append(freeBadge());
          b.title = m.id;
          group.append(b);
        });
        list.append(group);
      });
      if (!list.childElementCount) list.append(el('p', '', t('task.none')));
      variants();
    }
    function showModels(group, effort) {
      $('chat-q').value = group ? names[group.id] : '';
      freeOnly = false;
      models();
      picker.autofocus = phone.matches;
      picker.showModal();
      var active = $('chat-models').querySelector('.chat-on');
      if (active) active.scrollIntoView({ block: 'center' });
      if (!phone.matches) $('chat-q').select();
      else if (effort) $('chat-variants').querySelector('.chat-on')?.focus();
      else if (active) active.focus({ preventScroll: true });
    }
    $('chat-model').onclick = $('chat-level').onclick = function () { showModels(null, this === $('chat-level')); };
    $('chat-all').onclick = function () { freeOnly = false; models(); $('chat-models').scrollTop = 0; };
    $('chat-free').onclick = function () { freeOnly = true; models(); $('chat-models').scrollTop = 0; };
    $('chat-refresh').hidden = !!demo;
    $('chat-refresh').onclick = function () {
      picker.close();
      send({ action: 'refresh' });
    };
    $('chat-q').oninput = function () {
      models();
      $('chat-models').scrollTop = 0;
    };
    function yoloText() { return 'YOLO ' + (yolo ? label('on') : label('off')); }
    $('chat-ask').onclick = function () {
      yolo = false;
      controls();
    };
    $('chat-yolo').onclick = function () {
      if (phone.matches && yolo) return;
      yolo = !yolo && confirm(label('confirm'));
      controls();
    };

    // Links die zuletzt benutzten Chats, im Dialog auch Archiv und Aktionen.
    function sessionButton(s, detail) {
      // Auch auf einem anderen Gerät begonnene Aufträge sind hier zu sehen.
      var b = button('', function () {
        manager.close();
        send({ action: 'open', id: s.id });
      }, 'chat-session' + (s.id === current ? ' current' : '') + (s.state ? ' ' + s.state : ''));
      var line = el('span'), saved = s.model || {}, info = sessionModelView(s);
      b.disabled = sending;
      var name = providerName(saved.providerID);
      var modelText = info ? [modelLabel(info, saved.id), modelSub(info)].filter(Boolean).join(' · ') : saved.id;
      b.title = [s.title, name, saved.id].filter(Boolean).join(' · ');
      var sub = el('small', '', [stateText(s), name, detail ? modelText : host].filter(Boolean).join(' · '));
      if (detail && info && info.free) sub.append(' ', freeBadge());
      if (detail) sub.append(el('span', 'chat-date', dateTime(s.time.updated)));
      line.append(el('b', '', s.title), sub);
      b.append(logo(saved.providerID), line);
      return b;
    }
    function stateText(s) { return s.state === 'waiting' ? label('waiting') : s.state ? t('code.running') : ''; }
    function recent() {
      var box = $('chat-recent'), last = '', today = new Date().toDateString();
      var elsewhere = sessions.filter(function (s) { return s.state && s.id !== current; });
      // Auf dem Handy steht die Liste hinter diesem Knopf.
      $('chat-manage').className = elsewhere.some(function (s) { return s.state === 'waiting'; }) ? 'waiting' : elsewhere.length ? 'running' : '';
      box.replaceChildren();
      sessions.forEach(function (s) {
        if (s.time.archived) return;
        var date = new Date(s.time.updated);
        var name = s.metadata.pinned ? label('pinned') : date.toDateString() === today ? t('today') : date.toLocaleDateString(LOCALE);
        if (last !== name) box.append(el('small', '', name));
        last = name;
        box.append(sessionButton(s, false));
      });
    }
    function bulk() {
      var ids = Array.from($('chat-list').querySelectorAll('input:checked'), function (box) { return box.value; });
      var bar = $('chat-bulk');
      bar.replaceChildren();
      if (!ids.length) return;
      var count = t('chat.selected', { n: ids.length });
      bar.append(el('small', '', count), button(label(archive ? 'restore' : 'archiveOne'), function () {
        send({ action: archive ? 'restore' : 'archive', ids: ids });
      }), button(label('delete'), function () {
        if (confirm(label('delete') + ' · ' + count + '?')) send({ action: 'delete', ids: ids });
      }, 'chat-danger'));
    }
    function manage() {
      $('chat-mine').setAttribute('aria-pressed', String(!everything));
      $('chat-system').setAttribute('aria-pressed', String(everything));
      $('chat-active').hidden = $('chat-archive').hidden = everything;
      $('chat-scan').hidden = $('chat-origins').hidden = !everything;
      $('chat-outcome').hidden = !everything || !outcome;
      if (everything) {
        drawSystem();
        return;
      }
      var list = $('chat-list'), query = $('chat-filter').value.toLowerCase();
      // Ändert sich die Liste auf einem anderen Gerät, bleiben Auswahl und offene Aktionen.
      var marked = Array.from(list.querySelectorAll('input:checked'), function (box) { return box.value; });
      var unfolded = Array.from(list.querySelectorAll('.chat-menu[aria-expanded=true]'), function (b) { return b.dataset.id; });
      list.replaceChildren();
      var archived = sessions.filter(function (s) { return s.time.archived; }).length;
      setText($('chat-active'), label('active') + ' ' + (sessions.length - archived));
      setText($('chat-archive'), label('archive') + ' ' + archived);
      $('chat-active').setAttribute('aria-pressed', String(!archive));
      $('chat-archive').setAttribute('aria-pressed', String(archive));
      sessions.forEach(function (s) {
        var saved = s.model || {}, info = sessionModelView(s);
        var hay = [s.title, providerName(saved.providerID), info && info.name, info && info.maker, info && info.detail, info && info.free ? 'free ' + label('free') : '', saved.id].join(' ').toLowerCase();
        if (!!s.time.archived !== archive || !hay.includes(query)) return;
        var row = el('div'), actions = el('div', 'chat-actions');
        var check = el('input'), menu = button('···', function () {
          actions.hidden = !actions.hidden;
          menu.setAttribute('aria-expanded', String(!actions.hidden));
        }, 'chat-menu');
        menu.dataset.id = s.id;
        menu.setAttribute('aria-label', label('actions'));
        menu.setAttribute('aria-expanded', String(unfolded.includes(s.id)));
        actions.hidden = !unfolded.includes(s.id);
        check.type = 'checkbox';
        check.value = s.id;
        check.checked = marked.includes(s.id);
        check.setAttribute('aria-label', s.title);
        check.onchange = bulk;
        row.append(check, sessionButton(s, true), menu, actions);
        [s.metadata.pinned ? 'unpin' : 'pin', 'rename', 'fork', archive ? 'restore' : 'archiveOne', 'delete'].forEach(function (key) {
          actions.append(button(label(key), function () {
            var cmd = { action: key === 'archiveOne' ? 'archive' : key, id: s.id };
            if (key === 'rename') {
              cmd.text = prompt(label(key), s.title);
              if (!cmd.text || !cmd.text.trim()) return;
            }
            if (key === 'delete' && !confirm(label('delete') + ' · ' + s.title + '?')) return;
            if (key === 'fork') manager.close();
            send(cmd);
          }, key === 'delete' ? 'chat-danger' : ''));
        });
        list.append(row);
      });
      if (!list.childElementCount) list.append(el('small', '', t('task.none')));
      bulk();
    }
    $('chat-manage').onclick = function () { showSessions(!!viewing, !!viewing); };
    $('chat-filter').oninput = function () { if (everything) sift(); else manage(); };
    $('chat-archive').onclick = function () { archive = true; manage(); };
    $('chat-active').onclick = function () { archive = false; manage(); };
    $('chat-info').onclick = function () {
      if (phone.matches) stats.showModal();
      else info.classList.toggle('open');
    };
    function renderSessionInfo() {
      var days = sessionState.days;
      duration.draw(sessionState);
      durationButton($('chat-session'), days);
      if (phone.matches) $('chat-session').append(' ' + label('keep'));
      $('chat-session-card').replaceChildren(el('b', '', durationText(days, true)));
      if (days && sessionState.expiresAt) $('chat-session-card').append(el('small', '', expiryText(sessionState)));
    }
    function setSessionInfo(d) {
      sessionState.hasTerminal = !!d.hasTerminal;
      if (typeof d.days !== 'number') return; // nicht angemeldet
      Object.assign(sessionState, { days: d.days, expiresAt: d.expiresAt, canEditDuration: !!d.canEditDuration });
      renderSessionInfo();
    }
    var duration = durationDialog('chat', setSessionInfo, function () { signOut(label('expired')); });
    $('chat-session').onclick = $('chat-session-card').onclick = duration.open;
    [manager, picker].forEach(closable);
    function clearChat(keep, reuse) {
      if (!keep) forgetFiles(false);
      current = '';
      busy = sending = yolo = false;
      retry = liveReply = liveModel = viewing = null;
      parts.clear();
      if (!reuse) {
        forgetImages(messages);
        messages.replaceChildren();
      }
      asks.replaceChildren();
      $('chat-error').textContent = input.value = '';
      input.style.height = '';
    }
    // Ein laufender Auftrag arbeitet weiter, nur diese Ansicht verlässt ihn. Der Entwurf bleibt beim
    // Wechsel zu einer anderen CLI, sie können Sessions nicht voneinander übernehmen.
    function leaveChat(keep) {
      var draft = keep ? input.value : '';
      clearChat(keep);
      remember('');
      send({ action: 'close' });
      input.value = draft;
      recent();
      controls();
    }
    $('chat-new').onclick = $('chat-create').onclick = function () {
      manager.close();
      leaveChat(false);
      input.focus();
    };

    /*SYSTEM*/
    // Chattext, Werkzeugausgabe und Fragen sind nicht vertrauenswürdig.
    /*MARKDOWN*/
    // Die Hülle bleibt beim Designwechsel erhalten, ebenso Anhänge und laufende Antworten.
    function appendMessage(body, time) {
      var turn = el('div', 'chat-turn');
      turn.at = time && (time.created || time.completed);
      turn.append(body);
      messages.append(turn);
      if (root.dataset.design === 'synchro') stamp(turn);
    }
    function stamp(turn) {
      var body = turn.lastChild, mine = body.className === 'chat-me', at = turn.at;
      var head = el('div', 'chat-stamp'), date = new Date(at);
      if (mine) head.append(el('b', '', label('you')));
      else {
        var author = body.firstChild;
        head.append(el('i'), el('b', '', author.textContent));
        head.title = author.title || '';
      }
      while (turn.firstChild !== body) turn.firstChild.remove();
      turn.prepend(head);
      if (!(at > 0) || !Number.isFinite(date.getTime())) return;
      var prev = turn.previousElementSibling;
      if (!prev || new Date(prev.at).toDateString() !== date.toDateString()) {
        turn.prepend(el('div', 'chat-day', date.toDateString() === new Date().toDateString() ? t('today') : date.toLocaleDateString(LOCALE)));
      }
      var when = el('time', '', clock(at));
      when.dateTime = date.toISOString();
      head.append(when);
    }
    function userMessage(text, list, time) {
      var body = el('div', 'chat-me');
      if (text) {
        var node = el('div');
        markdown(node, text);
        body.append(node);
      }
      appendMessage(body, time);
      showFiles(body, list);
    }
    function reply(time) {
      var body = el('div', 'chat-reply');
      var name = el('div', 'chat-author', modelLabel(liveModel, label('unknown')));
      if (liveModel) name.title = liveModel.id;
      body.append(name);
      appendMessage(body, time);
      return body;
    }
    function renderPart(p, body) {
      // Kennungen gelten nur innerhalb der laufenden Antwort. Alte Texte
      // dürfen auch dann stehen bleiben, wenn eine CLI dieselbe ID vergibt.
      var part = body === liveReply && parts.get(p.id);
      if (!part) {
        part = { node: el('div') };
        body.append(part.node);
        if (body === liveReply) parts.set(p.id, part);
      }
      var node = part.node;
      if (p.type === 'text') {
        part.append = markdown(node, p.text || '');
        if (demo && p.decorate) p.decorate(node);
        return;
      }
      var s = p.state, title = el('div'), arg = s.input || {};
      node.className = 'chat-box chat-tool';
      title.append(el('span', '', arg.command ? '$ ' + arg.command : p.tool + ' ' + (arg.filePath || arg.pattern || s.title || '')),
        el('b', '', s.status === 'completed' ? label('done') : s.status === 'error' ? label('failed') : s.status === 'rejected' ? label('rejected') : s.status === 'pending' ? label('waiting') : t('code.running')));
      node.replaceChildren(title);
      if (s.output || s.error) node.append(el('pre', '', s.output || s.error));
    }
    function request(r) {
      var box = el('div', 'chat-box chat-request'), fields = [];
      box.dataset.id = r.id;
      // Es gilt die erste Antwort, egal von welchem Gerät. Sie nennt den Chat, zu dem sie gehört.
      function decide(action, answers) {
        lock(true);
        send({ action: action, id: r.id, session: current, answers: answers });
      }
      if (r.questions) {
        r.questions.forEach(function (q, i) {
          var field = el('fieldset');
          field.append(el('legend', '', q.question));
          q.options.forEach(function (option) {
            var row = el('label'), check = el('input');
            check.type = q.multiple ? 'checkbox' : 'radio';
            check.name = r.id + '-' + i;
            check.value = option.label;
            row.append(check, el('span', '', option.label), el('small', '', ' · ' + option.description));
            field.append(row);
          });
          if (q.custom !== false) {
            var custom = el('input');
            custom.type = 'text';
            custom.placeholder = label('answer');
            field.append(custom);
          }
          fields.push(field);
          box.append(field);
        });
        box.append(button(label('answer'), function () {
          var answers = fields.map(function (field) {
            var extra = field.querySelector('input[type=text]');
            if (extra && extra.value.trim()) return [extra.value.trim()];
            return Array.from(field.querySelectorAll(':checked'), function (ch) { return ch.value; });
          });
          if (answers.every(function (a) { return a.length; })) decide('answer', answers);
        }, 'chat-on'));
      } else {
        var text = el('div', '', agent(((selected() || {}).model || {}).providerID) + ' · ' + r.permission);
        text.append(el('code', '', (r.patterns || []).join('\n')));
        box.append(text, button(label('allow'), function () { decide('allow'); }, 'chat-on'));
      }
      box.append(button(label('reject'), function () { decide('reject'); }));
      asks.append(box);
      controls();
    }
    function lock(on) {
      asks.querySelectorAll('button').forEach(function (b) { b.disabled = on; });
    }
    function history(d) {
      var same = current === d.id, last = d.messages[d.messages.length - 1];
      var draft = same ? input.value : '', error = same ? $('chat-error').textContent : '';
      // Brach die Verbindung beim Senden ab, zeigt der Verlauf, ob die Nachricht noch ankam.
      var asked = d.messages.filter(function (m) { return m.info.role === 'user'; }).pop();
      if (unsure && asked && textOf(asked) === draft) {
        draft = '';
        forgetFiles(true);
      }
      unsure = false;
      var previous = same ? Array.from(messages.children) : [];
      if (same) messages.querySelectorAll('.chat-files').forEach(function (g) { fileGroups.set(g.dataset.files, g); });
      clearChat(same, same);
      // Ohne Antwort steht der Fehler nicht im Verlauf.
      if (!last || last.info.role === 'user') $('chat-error').textContent = error;
      current = d.id;
      input.value = draft;
      var s = selected(), saved = s && s.model;
      provider = saved && providers.find(function (p) { return p.id === saved.providerID; });
      model = provider && provider.models.find(function (m) { return m.id === saved.id; });
      level = model && model.variants.includes(saved.variant) ? saved.variant : initialLevel(provider, model);
      showMessages(d.messages, s, null, d.live);
      fileGroups.clear();
      previous.forEach(function (row) { forgetImages(row); row.remove(); });
      if (same && root.dataset.design === 'synchro' && messages.firstChild) stamp(messages.firstChild);
      // Hier wird gerade gearbeitet, vielleicht auf einem anderen Gerät begonnen.
      if (d.live) {
        busy = true;
        yolo = !!d.live.yolo;
        retry = d.live.retry || null;
        d.live.asks.forEach(request);
      }
      controls();
      recent();
    }
    // name steht über den Antworten, solange der Verlauf kein Modell nennt.
    function showMessages(list, s, name, live) {
      liveModel = sessionModelView(s) || name;
      list.forEach(function (m, i) {
        var next = list[i + 1], failed = m.info.error, hint = '';
        if (m.info.role === 'user') {
          liveModel = sessionModelView(s, m.info.model) || name;
          userMessage(textOf(m), m.files, m.info.time);
          return;
        }
        // Ein Auftrag kann aus mehreren Antworten bestehen. Nur die letzte darf nicht leer sein.
        if (failed) hint = failed.name === 'MessageAbortedError' ? 'aborted' : failed.reason || 'modelError';
        else if (!m.parts.length && !m.files && (!next || next.info.role === 'user')) hint = 'noAnswer';
        if (!m.parts.length && !hint && !m.files && !m.fileError) return;
        var body = reply(m.info.time);
        if (live && !next) liveReply = body;
        m.parts.forEach(function (p) { renderPart(p, body); });
        showFiles(body, m.files);
        if (m.fileError) body.append(el('small', '', label('fileError')));
        if (hint) body.append(el('small', '', label(hint)));
      });
    }
    function textOf(m) { return m.parts.map(function (p) { return p.text; }).join('\n'); }
    var liveReply, liveModel, unsure = false;
    function receive(type, d, session) {
      if (session && session !== current) return; // von einem Chat, den diese Ansicht schon verlassen hat
      var bottom = feed.scrollHeight - feed.scrollTop - feed.clientHeight < 60;
      switch (type) {
        case 'ready':
          // Nach einem Neuverbinden bleibt die Auswahl, solange es das Modell noch gibt.
          var was = model && model.id, by = provider && provider.id;
          providers = d.providers;
          if (d.limits) limits = d.limits;
          provider = providers.find(function (p) { return p.id === by; });
          model = provider && provider.models.find(function (m) { return m.id === was; });
          if (!model) {
            provider = providers.find(function (p) { return p.models.length; });
            model = provider && provider.models[0];
            level = initialLevel(provider, model);
          } else if (!model.variants.includes(level)) level = initialLevel(provider, model);
          linked = true;
          $('chat-folder').textContent = d.folder;
          if (!demo) $('chat-login').hidden = true;
          panel.hidden = false;
          draw();
          controls();
          resumeSystem();
          break;
        case 'session':
          setSessionInfo(d);
          break;
        case 'sessions':
          sessions = d.sort(function (a, b) { return b.metadata.pinned - a.metadata.pinned || b.time.updated - a.time.updated; });
          if (current && !selected()) { // vielleicht auf einem anderen Gerät gelöscht
            var draft = input.value;
            clearChat(true);
            remember('');
            input.value = draft;
          }
          recent();
          if (manager.open) manage();
          controls();
          break;
        case 'state':
          var busyOne = byID(d.id);
          if (busyOne && busyOne.state !== d.state) {
            busyOne.state = d.state;
            recent();
            if (manager.open) manage();
          }
          break;
        case 'history':
          // Wer während der Antwort weiter oben liest, bleibt dort.
          var top = feed.scrollTop;
          bottom = bottom || current !== d.id;
          remember(d.id);
          history(d);
          feed.scrollTop = top;
          break;
        case 'sessionModel':
          var changed = byID(d.id);
          if (changed) {
            changed.model = d.model;
            changed.modelInfo = d.modelInfo;
            recent();
            if (manager.open) manage();
            if (current === d.id) controls();
          }
          break;
        case 'started':
          // Kommt die Nachricht von einem anderen Gerät, bleibt der eigene Entwurf stehen.
          if (d.own) {
            forgetFiles(true);
            current = d.id;
            remember(d.id);
            sending = input.readOnly = false;
            input.value = input.style.height = '';
          } else if (current !== d.id) break;
          busy = true;
          yolo = !!d.yolo;
          parts.clear();
          retry = liveReply = null;
          liveModel = sessionModelView(selected(), d.model) || model;
          userMessage(d.text, d.files, { created: d.created || Date.now() });
          $('chat-error').textContent = '';
          controls();
          recent();
          bottom = bottom || d.own;
          break;
        case 'part':
          if (retry) { retry = null; controls(); }
          if (!liveReply) liveReply = reply({ created: Date.now() });
          renderPart(d, liveReply);
          break;
        case 'delta':
          var part = parts.get(d.id);
          if (part && part.append) part.append(d.text);
          break;
        case 'ask': request(d); bottom = true; break;
        case 'resolved':
          Array.from(asks.children).forEach(function (box) { if (box.dataset.id === d) box.remove(); });
          controls();
          break;
        case 'retry': retry = d; controls(); break;
        case 'error':
          sending = input.readOnly = false;
          removing = null;
          lock(false);
          $('chat-error').textContent = label(d === 'model' ? 'modelError' : d === 'request' ? 'error' : d);
          manager.close();
          controls();
          break;
        default: receiveSystem(type, d); return;
      }
      if (bottom) {
        follow = true;
        feed.scrollTop = feed.scrollHeight;
      }
    }
    function fitDraft() {
      input.style.height = 'auto';
      input.style.height = input.scrollHeight + 'px';
    }
    input.oninput = function () {
      fitDraft();
      $('chat-send').disabled = !sendable();
    };
    input.onkeydown = function (e) {
      if (e.key === 'Enter' && !e.shiftKey && !e.isComposing && !busy) {
        e.preventDefault();
        $('chat-send').click();
      }
    };
    $('chat-send').onclick = function () {
      sending = input.readOnly = true;
      controls();
      send({ action: 'send', id: current, text: input.value, files: pending.map(function (d) { return d.file.id; }), provider: provider.id, model: model.id, variant: level, yolo: yolo });
    };
    $('chat-stop').onclick = function () { send({ action: 'abort' }); };

    // Vorzugsweise das Wochenfenster, sonst das tatsächlich verfügbare Fenster.
    // OpenRouter hat nur mit Betrag und Limit einen bestimmbaren Anteil.
    function usagePanel() {
      var rows = (data && data.usage || []).map(function (p) {
        var c = p.credit, w = [weekOf(p)].concat(p.windows).find(function (v) { return v && has(shareOf(v)); });
        var share = w ? shareOf(w) : c && c.limit > 0 && has(c.left) && !isOver(c) ? Math.max(0, 1 - c.left / c.limit) : null;
        return [PROVIDERS[p.id][0], w ? windowName(w.label, true) : c && has(share) && c.period ? t(c.period === 'day' ? 'today' : c.period) : '', share, p.state === 'old'];
      });
      var stamp = JSON.stringify([rows, root.dataset.theme, root.dataset.design, lang]);
      if (stamp === usageStamp) return;
      usageStamp = stamp;
      var box = $('chat-usage');
      box.replaceChildren();
      if (!rows.length) box.textContent = '—';
      rows.forEach(function (row) {
        var wrap = el('div'), head = el('p'), v = row[2], value = el('b', '', shareText(v));
        var color = !has(v) ? C.muted : v >= .95 ? C.g5 : v >= .8 ? C.g3 : C.g0;
        value.style.color = color;
        head.append(el('span', '', row[0]), el('small', '', row[1] + (row[3] ? ' · ' + label('old') : '')), value);
        var cv = el('canvas'), pen = cv.getContext('2d'), n = 44, on = lit(v, n);
        cv.width = 12 * n; cv.height = 42;
        for (var y = 0; y < 4; y++) {
          var outer = y === 0 || y === 3;
          pen.globalAlpha = outer ? .58 : 1;
          for (var x = outer ? 1 : 0; x < n - (outer ? 1 : 0); x++) {
            pen.fillStyle = x < on ? color : C.free;
            pen.beginPath();
            DESIGNS[design].mark(pen, 6 + x * 12, 6 + y * 10, outer ? 2.8 : 4.5);
            pen.fill();
          }
        }
        wrap.append(head, cv);
        box.append(wrap);
      });
    }
    var lastDesign;
    function draw() {
      if (demo) drawExample();
      else checkSession(false);
      if (panel.hidden) {
        if (!demo) $('chat-code').placeholder = label('code');
        return;
      }
      var nextHost = data && data.host || '—';
      if (locale !== lang || host !== nextHost || lastDesign !== root.dataset.design) {
        lastDesign = root.dataset.design;
        if (lastDesign === 'synchro') messages.querySelectorAll('.chat-turn').forEach(stamp);
        locale = lang;
        host = nextHost;
        setText($('chat-machine'), host);
        setText($('chat-host'), host);
        $('chat-q').placeholder = label('model') + ' …';
        $('chat-filter').placeholder = t('search') + ' …';
        renderSessionInfo();
        recent();
        controls();
        if (picker.open) models();
        if (manager.open) manage();
      }
      usagePanel();
    }
    function leave() {
      sheet.close();
      stats.close();
      picker.close();
      manager.close();
      duration.close();
      info.classList.remove('open');
    }
    $('chat-terminal').hidden = !$('terminal');
    $('chat-close').onclick = logout;
    /*PHONE*/
    /*ADAPTER*/
    return { draw: draw, leave: leave, hide: hide };
  }
