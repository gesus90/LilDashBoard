    // Nur Dateikennungen und kleine Metadaten gehen über den WebSocket.
    var pending = [], limits = { perMessage: 12, fileMiB: 64 };
    var tray = $('chat-files'), add = $('chat-attach'), choose = $('chat-choose');
    function sendable() {
      return !sending && linked && model && !input.disabled && (input.value.trim() || pending.length) &&
        pending.every(function (d) { return d.file; });
    }
    // Erst bei Sichtbarkeit starten. Auch im Entwurf höchstens ein großes
    // Bild auf einmal dekodieren, unabhängig von laufenden Übertragungen.
    var imageJobs = new Map(), visibleImages = new Set(), loadingImages = 0, decoding = false;
    var imageObserver = new IntersectionObserver(function (entries) {
      entries.forEach(function (e) {
        if (e.isIntersecting && e.intersectionRatio > 0 && imageJobs.has(e.target)) visibleImages.add(e.target);
        else visibleImages.delete(e.target);
      });
      loadVisible();
    }, { threshold: .001 });
    function unwatch(img) {
      imageObserver.unobserve(img);
      imageJobs.delete(img);
      visibleImages.delete(img);
    }
    function loadVisible() {
      for (var img of visibleImages) {
        var job = imageJobs.get(img);
        if (!img.isConnected) { unwatch(img); continue; }
        if (job.local ? decoding : loadingImages >= 2) continue;
        unwatch(img);
        loadImage(img, job);
      }
    }
    async function loadImage(img, job) {
      if (job.local) decoding = true;
      else loadingImages++;
      try {
        var url = job.local ? await localThumbnail(job.local) : fileURL(job.file, 'thumbnail');
        if (!img.isConnected) return;
        img.src = url;
        await img.decode();
      } catch (_) {
        if (job.local) {
          // Ein Format, das dieser Browser nicht verkleinern kann, nach
          // dem Upload einmal vom Server versuchen.
          job.failed = true;
          if (job.file && img.isConnected) watchImage(img, { file: job.file });
        } else {
          if (img.isConnected) img.parentElement.replaceWith(el('small', '', label('noPreview')));
        }
      } finally {
        if (job.local) decoding = false;
        else loadingImages--;
        loadVisible();
      }
    }
    function watchImage(img, job) {
      imageJobs.set(img, job);
      imageObserver.observe(img);
    }
    function picture(name) {
      var img = el('img');
      img.alt = name;
      img.decoding = 'async';
      return img;
    }
    function forgetImages(node) {
      node.querySelectorAll('img').forEach(unwatch);
    }
    function fileCard(f, draft) {
      var box = el('div', 'chat-file'), title = el('div'), head = el('div');
      var size = bytes(f.size).join(' '), kind = f.mime.split('/')[0];
      if (kind === 'video' || kind === 'audio') size += ' · ' + f.mime;
      title.append(el('b', '', f.name), el('small', '', size + (f.mode ? ' · ' + label(f.mode === 'unavailable' ? 'fileUnavailable' : f.mode) : '')));
      head.append(title);
      box.append(head);
      if (kind === 'image') {
        var full = el('a', 'chat-picture'), img = draft && draft.img || picture(f.name);
        full.href = fileURL(f, 'preview');
        if (demo) full.download = f.name;
        else full.target = '_blank';
        full.rel = 'noopener noreferrer';
        full.append(img);
        box.prepend(full);
        if (!draft || !draft.img || draft.failed) watchImage(img, { file: f });
      } else if (kind === 'video' || kind === 'audio') {
        var play = button('▶ ' + label('play'), function () {
          var media = el(kind);
          media.controls = true;
          media.playsInline = true;
          media.preload = 'none';
          media.onerror = function () { media.replaceWith(el('small', '', label('noPreview'))); };
          media.src = fileURL(f, 'preview');
          play.remove();
          box.prepend(media);
          media.play().catch(function () {});
        });
        head.append(play);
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
    // Beim Abgleich des Verlaufs bleiben Bilder, offene PDFs und laufende
    // Wiedergabe erhalten. Jede Gruppe nur einmal wiederverwenden (Demo).
    var fileGroups = new Map();
    function showFiles(body, list) {
      if (!list || !list.length) return;
      var key = JSON.stringify([lang, list]), group = fileGroups.get(key);
      if (group) {
        fileGroups.delete(key);
        if (body.moveBefore) body.moveBefore(group, null);
        else body.append(group);
        return;
      }
      group = el('div', 'chat-files');
      group.dataset.files = key;
      list.forEach(function (f) { group.append(fileCard(f)); });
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
      messages.append(body);
      showFiles(body, list);
    }
    function forgetFiles(sent) {
      var old = pending;
      pending = [];
      if (!sent) old.forEach(discard);
      forgetImages(tray);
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
        var d = {}, remove = button('×', function () {
          if (sending) return;
          pending.splice(pending.indexOf(d), 1);
          discard(d);
          forgetImages(node);
          node.remove();
          controls();
        }, 'chat-x');
        remove.setAttribute('aria-label', label('remove') + ' ' + file.name);
        var name = el('div', 'chat-upload', file.name);
        progress.max = file.size || 1;
        if (!demo && localImage(file)) {
          d.img = picture(file.name);
          d.local = file;
          name.prepend(d.img);
          watchImage(d.img, d);
        }
        name.append(progress);
        node.append(name, remove);
        tray.append(node);
        pending.push(d);
        upload(d, file, progress, function (f, error) {
          if (!pending.includes(d)) return;
          if (f) {
            d.file = f;
            if (d.img && !f.mime.startsWith('image/')) unwatch(d.img);
            name.replaceWith(fileCard(f, d));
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
