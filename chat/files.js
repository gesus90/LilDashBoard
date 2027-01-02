    // Nur Dateikennungen und kleine Metadaten gehen über den WebSocket.
    var pending = [], limits = { perMessage: 12, fileMiB: 64 };
    var tray = $('chat-files'), add = $('chat-attach'), choose = $('chat-choose');
    function sendable() {
      return !sending && linked && model && !input.disabled && (input.value.trim() || pending.length) &&
        pending.every(function (d) { return d.file; });
    }
    function fileCard(f, draft) {
      var box = el('div', 'chat-file'), title = el('div'), head = el('div');
      var size = bytes(f.size).join(' '), kind = f.mime.split('/')[0];
      title.append(el('b', '', f.name), el('small', '', size + (f.mode ? ' · ' + label(f.mode === 'unavailable' ? 'fileUnavailable' : f.mode) : '')));
      head.append(title);
      box.append(head);
      if (['image', 'video', 'audio'].includes(kind)) {
        var media = el(kind === 'image' ? 'img' : kind);
        if (kind === 'image') {
          media.alt = f.name;
          media.loading = 'lazy';
        } else {
          media.controls = true;
          media.preload = 'metadata';
        }
        media.onerror = function () { media.replaceWith(el('small', '', label('noPreview'))); };
        media.src = fileURL(f, 'preview');
        box.prepend(media);
      } else if (f.mime === 'application/pdf' || f.mime === 'text/plain') {
        var view = button(label('preview'), async function () {
          if (box.lastChild !== head) { box.lastChild.remove(); return; }
          if (f.mime === 'application/pdf') {
            var frame = el('iframe');
            frame.title = f.name;
            frame.src = fileURL(f, 'preview');
            box.append(frame);
          } else {
            var pre = el('pre', '', '…');
            box.append(pre);
            try { pre.textContent = await previewText(f); }
            catch (_) { pre.textContent = label('noPreview'); }
          }
        });
        head.append(view);
      }
      if (!draft) {
        var link = el('a', '', '↓');
        link.title = label('download');
        link.setAttribute('aria-label', link.title + ' ' + f.name);
        link.href = fileURL(f, 'download');
        link.download = f.name;
        head.append(link);
      }
      return box;
    }
    function showFiles(body, list) {
      if (!list || !list.length) return;
      var group = el('div', 'chat-files');
      list.forEach(function (f) { group.append(fileCard(f, false)); });
      body.append(group);
    }
    // Externe Adressen nur auf ausdrücklichen Klick öffnen.
    function setMessageText(body, text) {
      body.replaceChildren();
      if (demo) { body.textContent = text; return; }
      var at = 0;
      for (var match of text.matchAll(/https?:\/\/[^\s<>"'`]+/gi)) {
        var address = match[0].replace(/[.,;:!?)\]]+$/, '');
        var link = el('a', 'chat-url', address);
        link.href = address;
        if (!['http:', 'https:'].includes(link.protocol) || !link.hostname) continue;
        link.target = '_blank';
        link.rel = 'noopener noreferrer';
        body.append(text.slice(at, match.index), link);
        at = match.index + address.length;
      }
      body.append(text.slice(at));
    }
    function userMessage(text, list) {
      var body = el('div', 'chat-me');
      setMessageText(body, text);
      showFiles(body, list);
      messages.append(body);
    }
    function forgetFiles(sent) {
      pending.forEach(function (d) { if (!sent) discard(d); });
      pending = [];
      tray.replaceChildren();
    }
    function attach(files) {
      if (add.disabled) return;
      $('chat-error').textContent = '';
      Array.from(files).forEach(function (file) {
        if (pending.length >= limits.perMessage || file.size > limits.fileMiB * 1048576) {
          $('chat-error').textContent = label('fileLimit') + ' ' + limits.perMessage + ' × ' + limits.fileMiB + ' MiB';
          return;
        }
        var node = el('div', 'chat-draft'), progress = el('progress');
        var d = { node: node }, remove = button('×', function () {
          if (sending) return;
          pending.splice(pending.indexOf(d), 1);
          discard(d);
          node.remove();
          controls();
        }, 'chat-x');
        remove.setAttribute('aria-label', label('remove') + ' ' + file.name);
        var name = el('div', 'chat-upload', file.name);
        progress.max = file.size || 1;
        name.append(progress);
        node.append(name, remove);
        tray.append(node);
        pending.push(d);
        upload(d, file, progress, function (f, error) {
          if (!pending.includes(d)) return;
          if (f) {
            d.file = f;
            name.replaceWith(fileCard(f, true));
          } else {
            progress.replaceWith(el('small', 'chat-danger', label(error)));
          }
          controls();
        });
      });
      controls();
    }
    choose.onchange = function () { attach(choose.files); choose.value = ''; };
    add.onclick = function () { if (demo) attach([sampleFile]); else choose.click(); };
    input.onpaste = function (e) {
      if (e.clipboardData && e.clipboardData.files.length) {
        e.preventDefault();
        attach(demo ? [sampleFile] : e.clipboardData.files);
      }
    };
    panel.ondragover = function (e) {
      if (!e.dataTransfer.types.includes('Files')) return;
      e.preventDefault();
      panel.classList.toggle('drag', !add.disabled);
    };
    panel.ondragleave = function (e) {
      if (!panel.contains(e.relatedTarget)) panel.classList.remove('drag');
    };
    panel.ondrop = function (e) {
      panel.classList.remove('drag');
      if (!e.dataTransfer.files.length) return;
      e.preventDefault();
      attach(demo ? [sampleFile] : e.dataTransfer.files);
    };
