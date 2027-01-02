    // Nur bekannte Elemente und Textknoten erzeugen. HTML bleibt Text und
    // auch eine Markdown-Grafik lädt keine fremden Inhalte. Die Demo bleibt offline.
    function chatLink(address, text) {
      if (demo) return el('span', 'chat-url', text);
      var link = el('a', 'chat-url', text);
      link.href = address;
      if (!['http:', 'https:'].includes(link.protocol) || !link.hostname) return text;
      link.target = '_blank';
      link.rel = 'noopener noreferrer';
      link.title = address;
      return link;
    }
    function inline(node, text) {
      var tokens = /`([^`\n]+)`|\*\*([^*\n]+)\*\*|\[([^\[\]\n]+)\]\((https?:\/\/[^\s<>"'`)]+)\)|https?:\/\/[^\s<>"'`]+/gi;
      var at = 0;
      for (var m of text.matchAll(tokens)) {
        if (m.index > at) node.append(text.slice(at, m.index));
        at = m.index + m[0].length;
        if (m[1]) node.append(el('code', '', m[1]));
        else if (m[2]) node.append(el('strong', '', m[2]));
        else if (m[3]) node.append(chatLink(m[4], m[3]));
        else {
          var end = m[0].length;
          while (end && '.,;:!?)]'.includes(m[0][end - 1])) end--;
          var address = m[0].slice(0, end);
          node.append(chatLink(address, address));
          at = m.index + address.length;
        }
      }
      if (at < text.length) node.append(text.slice(at));
    }
    function cells(line) {
      var row = line.trim();
      if (row.startsWith('|')) row = row.slice(1);
      if (row.endsWith('|')) row = row.slice(0, -1);
      return row.split(/(?<!\\)\|/).map(function (v) { return v.trim().replace(/\\\|/g, '|'); });
    }
    function tableHead(line, separator) {
      if (!line.includes('|') || !separator || !separator.includes('|')) return null;
      var markers = cells(separator);
      if (!markers.every(function (v) { return /^:?-+:?$/.test(v); })) return null;
      var values = cells(line);
      return values.length === markers.length ? values : null;
    }
    function tableRow(table, values, tag) {
      var tr = el('tr');
      values.forEach(function (value) {
        var cell = el(tag);
        inline(cell, value);
        tr.append(cell);
      });
      table.append(tr);
    }

    // Beim Streaming bleiben abgeschlossene Blöcke stehen. Nur der letzte
    // kann sich noch ändern, etwa vom Absatz zur Tabelle. Innerhalb eines
    // offenen Codeblocks lassen sich auch sehr lange Ausgaben direkt anhängen.
    function markdown(body, source) {
      var fence = /^ {0,3}(`{3,}|~{3,})/, heading = /^ {0,3}(#{1,6})[ \t]+(.*)/;
      var item = /^ {0,3}(?:[-+*]|(\d{1,9})[.)])[ \t]+(.*)/, quote = /^ {0,3}> ?/;
      var tail = '', replace = 0, open = '', plain = false;
      body.className = 'chat-markdown';
      body.replaceChildren();
      function render(text) {
        var lines = text.split(/\r?\n/), i = 0, from = 0;
        while (i < lines.length) {
          var line = lines[i], m, block;
          if (!line.trim()) { i++; continue; }
          var start = i++;
          // Die letzte, noch unvollständige Zeile kann auch zum vorigen
          // Block gehören (Tabellentrenner, weitere Listenzeile).
          if (i < lines.length) { from = start; replace = 0; }
          replace++;
          open = '';
          plain = false;
          if ((m = fence.exec(line))) {
            for (; i < lines.length; i++) {
              var close = fence.exec(lines[i]);
              if (close && close[1].startsWith(m[1]) && !lines[i].slice(close[0].length).trim()) break;
            }
            block = el('pre');
            block.append(el('code', '', lines.slice(start + 1, i).join('\n')));
            if (i < lines.length) i++;
            else if (i > start + 1) open = m[1][0];
          } else if ((m = heading.exec(line))) {
            block = el('h' + m[1].length);
            inline(block, m[2]);
          } else if ((m = item.exec(line))) {
            var ordered = !!m[1];
            block = el(ordered ? 'ol' : 'ul');
            if (ordered) block.start = Number(m[1]);
            for (i = start; i < lines.length; i++) {
              m = item.exec(lines[i]);
              if (!m || !!m[1] !== ordered) break;
              var li = el('li');
              inline(li, m[2]);
              block.append(li);
            }
          } else if (quote.test(line)) {
            while (i < lines.length && quote.test(lines[i])) i++;
            block = el('blockquote');
            inline(block, lines.slice(start, i).map(function (v) { return v.replace(quote, ''); }).join('\n'));
          } else if ((m = tableHead(line, lines[i]))) {
            var table = el('table');
            block = el('div', 'chat-table');
            block.append(table);
            tableRow(table, m, 'th');
            i++;
            while (i < lines.length && lines[i].includes('|')) tableRow(table, cells(lines[i++]), 'td');
          } else {
            block = el('p');
            while (i < lines.length && lines[i].trim() && !fence.test(lines[i]) && !heading.test(lines[i]) &&
                   !item.test(lines[i]) && !quote.test(lines[i]) && !lines[i].includes('|')) i++;
            inline(block, lines.slice(start, i).join('\n'));
            // Ein angefangener Listenpunkt oder Link kann beim nächsten
            // Stück noch zu Markdown werden.
            var last = lines[i - 1];
            plain = i === lines.length && !/^ *(?:$|[#>*+`~-]|\d{1,9}[.)]?$)/.test(last) && !last.includes(':');
          }
          body.append(block);
        }
        tail = lines.slice(from).join('\n');
      }
      render(source);
      // Eine ganz ausgewählte Nachricht ergibt den ursprünglichen Markdown-Text.
      // Für Ausschnitte und Code bleibt die native Auswahl des Browsers erhalten.
      body.oncopy = function (e) {
        var selection = getSelection();
        if (!e.clipboardData || selection.rangeCount !== 1 || selection.isCollapsed) return;
        var range = selection.getRangeAt(0);
        if (!body.contains(range.commonAncestorContainer) || range.toString() !== body.textContent ||
            body.firstChild === body.lastChild && body.firstChild.matches('pre')) return;
        e.clipboardData.setData('text/plain', source);
        e.preventDefault();
      };
      return function (delta) {
        if (!delta) return;
        source += delta;
        tail += delta;
        if (open && !delta.includes(open)) {
          body.lastChild.firstChild.append(delta);
        } else if (plain && !/[\n\r`*|:()]/.test(delta)) {
          body.lastChild.append(delta);
        } else {
          while (replace > 0) { body.lastChild.remove(); replace--; }
          render(tail);
        }
      };
    }
