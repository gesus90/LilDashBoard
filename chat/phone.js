    // Auf dem Handy wandern dieselben Bedienelemente ins Menü. So bleiben auch
    // bei einer Drehung des Geräts Auswahl, Entwurf und laufende Anfragen erhalten.
    var phone = matchMedia('(max-width:699px)'), sheet = $('chat-sheet'), stats = $('chat-stats');
    var more = $('chat-more'), viewport = window.visualViewport;
    function phoneHeader(name, title, info) {
      var led = $('chat-status'), waiting = asks.childElementCount || retry, available = model || viewing;
      var state = busy ? t('code.running') : available ? t('online') : label('unavailable');
      if (waiting) state = retry ? retryText() : label('waiting');
      if (!linked) state = t('connecting');
      led.className = 'led' + (!linked ? ' wait' : waiting ? ' delayed' : available ? '' : ' off');
      led.title = state;
      led.setAttribute('aria-label', state);
      var sync = root.dataset.design === 'synchro';
      setText($('chat-name'), sync ? t('chat') : name);
      $('chat-title').title = title;
      setText($('chat-choice'), (sync ? name + ' · ' : '') + (info ? modelCompact(provider, info, info.id) : label('selection')));
      if (sync) {
        var caption = $('chat-caption');
        setText(caption.firstChild, viewing ? label('systemRead') : [model && model.variants.length && (level || label('default')), yoloText()].filter(Boolean).join(' · '));
        setText(caption.lastChild, demo ? 'Demo' : host || '');
      }
      setText($('chat-effort'), !viewing && model && model.variants.length ? ' · ' + (level || label('default')) : '');
      setText($('chat-mode'), viewing ? '' : ' · ' + yoloText());
    }
    function phoneLayout() {
      info.classList.remove('open');
      $('chat-close').hidden = !!demo && !phone.matches;
      if (phone.matches) {
        $('chat-sheet-model').append($('chat-model'), $('chat-level'));
        $('chat-sheet-approval').append($('chat-yolo'));
        $('chat-sheet-chat').append($('chat-manage'), $('chat-info'), $('chat-terminal'), $('chat-session'));
        $('chat-sheet-dashboard').append($('chat-close'));
        panel.querySelector('.chat-line').append($('chat-send'), $('chat-stop'));
        stats.append(info);
        fitViewport();
      } else {
        sheet.close();
        stats.close();
        panel.append(info);
        panel.querySelector('.chat-links').append($('chat-manage'), $('chat-info'), $('chat-session'), $('chat-terminal'), $('chat-close'));
        panel.querySelector('.chat-options').append($('chat-model'), $('chat-level'), $('chat-yolo'), $('chat-host'), $('chat-send'), $('chat-stop'));
      }
      if (!panel.hidden) {
        renderSessionInfo();
        controls();
      }
    }

    // Die Tastatur kann den sichtbaren Ausschnitt verkleinern UND verschieben,
    // ohne dass sich die Größe des Layout-Viewports (oder 100dvh) ändert.
    function fitViewport() {
      if (!phone.matches || !viewport || viewport.scale !== 1) return;
      panel.style.setProperty('--chat-height', viewport.height + 'px');
      panel.style.setProperty('--chat-top', viewport.offsetTop + 'px');
    }
    if (viewport) {
      viewport.addEventListener('resize', fitViewport);
      viewport.addEventListener('scroll', fitViewport);
    }
    // Auch beim Wachsen der Eingabe unten bleiben, außer beim Lesen weiter oben.
    var follow = true, feedWidth = 0;
    feed.addEventListener('scroll', function () {
      follow = feed.scrollHeight - feed.scrollTop - feed.clientHeight < 60;
    });
    new ResizeObserver(function () {
      if (!feed.clientHeight) return;
      if (phone.matches && feedWidth !== feed.clientWidth && input.value) fitDraft();
      feedWidth = feed.clientWidth;
      if (phone.matches && follow) feed.scrollTop = feed.scrollHeight;
    }).observe(feed);

    // Ein Eintrag für das Menü mitsamt dem daraus geöffneten Dialog. Zurück
    // schließt ihn, ohne zum vorherigen Anker oder von der Seite zu wechseln.
    var returning = false;
    function menuEntry() { return window.history.state && window.history.state.chatSheet; }
    more.onclick = function () {
      loadSettings();
      more.focus({ preventScroll: true });
      if (!menuEntry()) window.history.pushState({ chatSheet: true }, '');
      sheet.showModal();
      sheet.scrollTop = 0;
    };
    addEventListener('popstate', function () {
      var closed = returning;
      returning = false;
      if (!phone.matches || panel.hidden || location.hash !== '#chat') return;
      if (menuEntry() || closed && sheet.open) { more.click(); return; }
      if (!closed && !panel.querySelector('dialog[open]')) return;
      leave();
      // Beim ersten Zurück kann der Browser den Fokus nach popstate noch zurücksetzen.
      requestAnimationFrame(function () {
        if (document.activeElement === document.body && !panel.hidden && view === 'chat') more.focus({ preventScroll: true });
      });
    });
    panel.addEventListener('close', function () {
      // Zwei close-Ereignisse können noch vor demselben popstate eintreffen.
      if (!returning && menuEntry() && !panel.querySelector('dialog[open]')) {
        returning = true;
        window.history.back();
      }
    }, true);
    panel.addEventListener('click', function (e) {
      var link = e.target.closest('a[href^="#"]');
      if (link && menuEntry()) {
        e.preventDefault();
        location.replace(link.hash);
      }
    });
    // Vor dem Folgedialog den Fokus an ⋯ zurückgeben. Beim Schließen
    // kehrt er dann auch aus der Modellwahl oder den Sessions dorthin zurück.
    sheet.addEventListener('click', function (e) {
      if (e.target.closest('#chat-model,#chat-level,#chat-manage,#chat-info,#chat-session,#chat-close')) sheet.close();
    }, true);
    $('chat-session-card').addEventListener('click', function () { stats.close(); }, true);
    stats.append(info);
    [sheet, stats].forEach(closable);
    info.querySelector('button').onclick = function () {
      if (stats.open) stats.close();
      else info.classList.remove('open');
    };
    phone.addEventListener('change', phoneLayout);
    phoneLayout();
