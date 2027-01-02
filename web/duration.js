// ---- Sitzungsdauer

function durationText(days, long) { return days === 0 ? long ? t('chat.unlimited') : '∞' : t('chat.dayShort', { n: days }); }
function expiryText(info) { return info.days === 0 ? t('chat.unlimited') : info.expiresAt ? t('chat.expires', { time: dateTime(info.expiresAt) }) : ''; }
// Beschriftet einen Knopf, der den Dialog öffnet.
function durationButton(btn, days) {
  setText(btn, durationText(days));
  btn.title = t('chat.duration') + ' · ' + durationText(days, true);
}
// Der Dialog, den LilChat und Terminal je einmal haben, id ist die Vorsilbe seiner Elemente.
// update bekommt die Anmeldung nach dem Speichern, expired läuft, wenn sie inzwischen endete.
function durationDialog(id, update, expired) {
  var dialog = $(id + '-duration-dialog'), days = $(id + '-days'), note = $(id + '-duration-note'), info;
  var presets = [0, 1, 5, 30, 365].map(function (d) {
    return $(id + '-presets').appendChild(button('', function () {
      days.value = d;
      $(id + '-days-form').requestSubmit();
    }));
  });
  function draw(now) {
    info = now;
    days.disabled = $(id + '-days-save').disabled = !info.canEditDuration;
    presets.forEach(function (b, i) {
      var d = [0, 1, 5, 30, 365][i];
      setText(b, d ? durationText(d) : '0 (∞)');
      b.disabled = days.disabled;
      b.classList.toggle(id + '-on', d === info.days);
    });
    setText($(id + '-duration-expiry'), expiryText(info));
    $(id + '-restart-note').hidden = !info.hasTerminal;
    if (days.disabled && info.hasChat) note.textContent = t('term.durationChat');
  }
  // Speichert die Tage und liefert den Text für die Zeile darunter.
  async function save(n) {
    if (demo) {
      update(demo.session(n));
      return 'settings.demo';
    }
    try {
      var res = await call(API.session + '/duration', 'PUT', { days: n });
      if (res.status === 403) return 'term.durationChat';
      if (!res.ok && res.status !== 401) return 'chat.error';
      var next = res.ok ? await res.json() : {};
      if (!next.authenticated) {
        expired();
        return '';
      }
      update(next);
      dispatchEvent(new Event('lilsession'));
      return 'chat.durationSaved';
    } catch (_) { return 'chat.error'; }
  }
  $(id + '-days-form').onsubmit = async function (e) {
    e.preventDefault();
    var raw = days.value.trim(), ok = /^(0|[1-9][0-9]{0,2})$/.test(raw) && Number(raw) <= 365;
    var text = ok ? await save(Number(raw)) : 'chat.durationInvalid';
    note.textContent = text && t(text);
  };
  closable(dialog);
  return {
    draw: draw,
    open: function () {
      days.value = info.days;
      note.textContent = '';
      draw(info);
      dialog.showModal();
      if (!days.disabled) days.focus();
    },
    close: function () { dialog.close(); }
  };
}

