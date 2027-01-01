    var socket, login = $('chat-auth'), code = $('chat-code'), note = $('chat-notice');
    $('chat-warning').hidden = location.protocol === 'https:';
    function send(cmd) {
      if (socket && socket.readyState === WebSocket.OPEN) socket.send(JSON.stringify(cmd));
    }
    function disconnect() {
      if (socket) socket.close();
      socket = null;
      clearChat();
      providers = sessions = [];
      provider = model = liveReply = null;
      headers.forEach(function (head) {
        head.replaceChildren();
        head.title = '';
      });
      $('chat-model').title = '';
      ['choices', 'recent', 'list', 'bulk', 'rail', 'models', 'variants', 'folder', 'model'].forEach(function (id) {
        $('chat-' + id).replaceChildren();
      });
      panel.hidden = true;
      $('chat-login').hidden = false;
      code.value = note.textContent = $('chat-filter').value = $('chat-q').value = '';
      login.querySelector('button').disabled = code.disabled = input.readOnly = false;
    }
    login.onsubmit = function (e) {
      e.preventDefault();
      if (socket || !code.value.trim()) return;
      var ws = new WebSocket((location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + '/api/chat');
      socket = ws;
      login.querySelector('button').disabled = code.disabled = true;
      note.textContent = t('connecting');
      ws.onopen = function () {
        if (socket !== ws) return;
        ws.send(code.value.trim());
        code.value = '';
      };
      ws.onmessage = function (e) {
        if (socket !== ws) return;
        var msg = JSON.parse(e.data);
        receive(msg.type, msg.data);
      };
      ws.onclose = function (e) {
        if (socket !== ws) return;
        leave();
        note.textContent = t(({ 1008: 'chat.invalid', 1013: 'term.limit', 4001: 'term.idle', 4002: 'chat.start' })[e.code] || 'term.ended');
      };
    };
