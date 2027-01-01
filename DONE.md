# DONE

## 2026-12-29 – Erstbau LilDashBoard (Claude)

- Go-Dashboard in `main.go` nach Penpot-Seite "Dotted HUD", Port 6067, Commit `725cada`.
- Abnahme: gofmt, go vet, go build ohne Befund; Start auf 6067 (HTTP 200); Desktop hell/dunkel, Tablet, Handy im Headless-Browser gegen Penpot verglichen.
- Offen: nicht gepusht/deployt; nicht auf echtem Handy/Tablet getestet; Work Sans lokal nicht installiert.

## 2026-12-29 – Umbau auf Design "Dotted 3D" (Claude)

- Oberfläche in `main.go` neu: Canvas-Punktschichten, 3D-Ringe, CPU/RAM-Gelände, verwobene Wellen, Speicherzylinder, stufenlose Auslastungsfarbe.
- `/api/status` liefert zusätzlich `history.ram` (gemessener RAM-Verlauf in Prozent), sonst unverändert.
- Abnahme: gofmt, go vet, go build ohne Befund; Desktop, Tablet und Handy hell/dunkel im Headless-Browser gegen die PNG-Entwürfe verglichen, Konsole ohne Fehler.
- Offen: nicht gepusht/deployt; Penpot war nicht verbunden, Maße stammen aus den PNG-Exporten; nicht auf echten Geräten getestet.

## 2026-12-29 – Deployment "Dotted 3D" (Mokona)

- Neues Binary nach `~/.local/bin/lildashboard` gebaut (vorherige Version: `lildashboard.bak`), Dienst `lildashboard` neu gestartet.
- Abnahme: gofmt, go vet, go build ohne Befund; HTTP 200 auf Port 6067 (LAN und Tailscale), Screenshot des laufenden Dienstes geprüft, Konsole ohne Meldungen.
- Offen: nicht gepusht. Nächstes: Radar-Logo (Radar über einer Punktschicht), Entwurf noch nicht begonnen.

## 2026-12-29 – Radar-Logo und Favicon (Claude, Deployment Mokona)

- Abgenommenes Radar-Logo (`logoSVG` in `main.go`) im Kopfbereich und als Favicon, Commit `d766b99`.
- Neues Binary nach `~/.local/bin/lildashboard` gebaut (vorherige Version: `lildashboard.bak`), Dienst `lildashboard` neu gestartet.
- Abnahme: gofmt, go vet, go build ohne Befund; Screenshots Desktop/Tablet/Handy hell/dunkel geprüft; HTTP 200 auf Port 6067, ausgeliefertes Favicon identisch mit dem abgenommenen SVG.
- Offen: nicht gepusht; nicht auf echten Geräten getestet.

## 2026-12-29 – Glasring-Tacho als Logo und Favicon (Claude, Deployment Mokona)

- Entwurf C "Glasring" in `main.go` mit je einer Palette für Hell und Dunkel, ersetzt das Radar-Logo, Commit `348b6b9`.
- Neues Binary nach `~/.local/bin/lildashboard` gebaut (vorherige Version: `lildashboard.bak`), Dienst `lildashboard` neu gestartet.
- Abnahme: gofmt, go vet, go build ohne Befund; Screenshots Desktop/Handy hell/dunkel und Favicon mit dem Entwurf verglichen; HTTP 200 auf Port 6067.
- Offen: nicht gepusht; nur in Chromium geprüft, nicht auf echten Geräten; bei 16 px ist der Zeiger nur ein kurzer Stummel.

## 2026-12-29 – Punktschrift und grüne Akzente (Claude, Deployment Mokona)

- Titel und große Zahlen als eckige Dot-Matrix (SVG, zwei Punktreihen pro Strich), Akzente in Hell und Dunkel grün, Commit `73743dc`.
- Neues Binary nach `~/.local/bin/lildashboard` gebaut (vorherige Version: `lildashboard.bak`), Dienst `lildashboard` neu gestartet.
- Abnahme: gofmt, go vet, go build ohne Befund; Screenshots Desktop/Handy hell/dunkel geprüft; HTTP 200 auf Port 6067.
- Offen: nicht gepusht; nur in Chromium geprüft, nicht auf echten Geräten.

## 2026-12-29 – Alles in Punktschrift, passende Punkt-Icons (Claude)

- Eigene einreihige Punktschrift (Webfont, beim Start aus Punktrastern in `main.go` gebaut) für allen Text außer Titel und großen Zahlen; je Karte und Navigation ein thematisches Punkt-Icon, Commit `17de907`.
- Doto verglichen und verworfen: kein ↓/↑, unklares %, Punkte nicht aufs Pixelraster zu legen.
- Abnahme: gofmt, go vet, go build ohne Befund; 320 bis 1920 px hell/dunkel bei 1x und 2x (dazu Stichproben 1,1x bis 3x) im Headless-Browser auf Überlauf, Überlappung und Schrift geprüft, Konsole ohne Fehler.
- Offen: nicht gepusht/deployt; nur in Chromium/Chrome geprüft, nicht auf echten Geräten; nicht-lateinische Schrift und Emojis in Dienstnamen erscheinen in der Systemschrift.
- Deployment (Mokona): neues Binary nach `~/.local/bin/lildashboard` gebaut (vorherige Version: `lildashboard.bak`), Dienst `lildashboard` neu gestartet, HTTP 200 auf Port 6067; weiterhin nicht gepusht.

## 2026-12-29 – Version 1.0.0 (Mokona)

- Versionierung: `var version` in `main.go` (per `-ldflags` überschreibbar), Flag `-version`, "v1.0.0" in der Overview-Zeile, README-Abschnitt "Versioning" (SemVer, Tags `vX.Y.Z`).
- Deployment nach `~/.local/bin/lildashboard` (vorherige Version: `lildashboard.bak`).
- Historie für das Release auf einen Commit zusammengefasst, Tag `v1.0.0`; alte Historie als Bundle in `~/Agents/reports/lildashboard-pre-v1.bundle`.
- Offen: nicht auf echten Geräten getestet.

## 2026-12-30 – KI-Usage, Version 1.1.0 (Claude)

- Neue Ansicht "KI-Usage" (`#usage`): Verbrauch und Reset von agy (Gemini), Codex, Claude und OpenRouter, serverseitig alle 5 Minuten abgefragt; Pfade per Flag oder `LILDASHBOARD_*`, `off` schaltet einen Anbieter ab.
- Alle Icons in Karten und Navigation einheitlich 11 x 11 Punkte, Anbieterlogos 24 x 24 Punkte; Abstände unter den Kartentiteln angeglichen.
- OpenRouter-Key liegt mit 0600 in `~/.config/lildashboard/openrouter.key`.
- Abnahme: gofmt, go vet, go build ohne Befund; Start mit minimalem PATH und als systemd-User-Dienst, Werte mit den Quellen verglichen; 320 bis 2560 px hell/dunkel ohne Überlauf, Konsole fehlerfrei.
- Deployment: neues Binary nach `~/.local/bin/lildashboard` gebaut (vorherige Version: `lildashboard.bak`), Dienst `lildashboard` neu gestartet; HTTP 200 auf Port 6067.
- Demo auf Cloudflare Pages: https://lildashboard-demo.pages.dev/ (HTTP 200, Inhalt identisch mit dem Export), in der README verlinkt.
- Offen: nur in Chrome geprüft. Claude meldet derzeit kein 5-Stunden-Fenster, Codex nur die Woche.
- Deployment (Mokona): neues Binary nach `~/.local/bin/lildashboard` gebaut (vorherige Version: `lildashboard.bak`), Dienst `lildashboard` neu gestartet; HTTP 200 auf Port 6067, alle vier Anbieter liefern echte Werte (Claude ohne 5-Stunden-Fenster); weiterhin nicht gepusht.

## 2026-12-30 – Navigation, Kurzform und Abos, Version 1.2.0 (Claude)

- Navigation nur noch Dashboard, AI Usage und Settings (`#dashboard`, `#usage`, `#settings`); Hell/Dunkel/System und Version stehen in Settings.
- Zahl und Ring überlappen nicht mehr: Die Zahl bekommt den Platz links vom Ring abzüglich 14 px, bei Bedarf in kleinerer Schrift.
- Dashboard endet mit einer AI-Usage-Kurzform je Anbieter, die zu den Details führt. Dort neu: Abo, manuelle Resets (nur gelesen, nie eingelöst) und Codex-Credits.
- Abnahme: gofmt, go vet, go build ohne Befund; Start mit minimalem PATH und als systemd-User-Dienst; 320 bis 1440 px hell/dunkel bei 1x und 3x ohne Überlauf, Konsole fehlerfrei, kleinster Abstand Zahl zu Ring 14,5 px.
- Deployment: neues Binary nach `~/.local/bin/lildashboard` gebaut (vorherige Version: `lildashboard.bak`), Dienst `lildashboard` neu gestartet; HTTP 200 auf Port 6067.
- Demo auf Cloudflare Pages: https://lildashboard-demo.pages.dev/ (HTTP 200, Inhalt identisch mit dem Export), in der README verlinkt.
- Offen: nur in Chrome geprüft. Anthropic nennt die Claude-Resets nur eigenen Programmen (`ineligible_reason: surface`), agy nennt kein Abo; beides erscheint als "—".
- Deployment (Mokona): neues Binary nach `~/.local/bin/lildashboard` gebaut (vorherige Version: `lildashboard.bak`), Dienst `lildashboard` neu gestartet; HTTP 200 auf Port 6067, alle vier Anbieter melden "ok"; weiterhin nicht gepusht.

## 2026-12-30 – Punkt-Tacho als Logo und Favicon, Version 1.2.1 (Claude, Deployment Mokona)

- Logo und Favicon in `main.go` sind der Punkt-Tacho (Variante A, drei Punktringe), Glasring-Code entfernt, Commit `d5be900`. Favicon mit um Faktor 1,4 größeren Punkten.
- Abnahme: gofmt, go vet, go build ohne Befund; Screenshots Desktop/Handy hell/dunkel, Logo und Favicon geprüft.
- Deployment: neues Binary nach `~/.local/bin/lildashboard` gebaut (vorherige Version: `lildashboard.bak`), Dienst `lildashboard` neu gestartet; HTTP 200 auf Port 6067, Screenshot geprüft.
- Offen: nicht gepusht; Favicon nicht in echtem Browser-Tab und nicht auf echten Geräten geprüft.

## 2026-12-30 – Mehrsprachigkeit und statische Demo, Version 1.3.0 (Claude)

- Oberfläche in acht Sprachen (`lang/*.json`): Standard ist die Browsersprache, sonst Englisch; in den Einstellungen wählbar, Wechsel ohne Neuladen. Der Server liefert Codes statt Sätzen, Programmausgaben sind englisch.
- Chinesisch und Japanisch in Punktschrift: nur die gebrauchten Zeichen aus Fusion Pixel Font 12px (SIL OFL, `fonts/OFL.txt`, auf der Seite verlinkt), erzeugt mit `fonts/update.go`. `go test` prüft Vollständigkeit der Texte und Zeichen.
- `-demo <Ordner>` schreibt eine statische Demo mit erfundenen Werten (`demo.go`), byteweise reproduzierbar.
- Deutsche Begriffe vereinheitlicht: "Einstellungen", "KI-Nutzung", "Netzwerk", "Speicherplatz", "Kerne", "Laufzeit" statt der englischen.
- Behoben: Große Zahlen in einreihiger Schrift passten sich nach einem Wechsel der Fensterbreite nicht an.
- Abnahme: gofmt, go vet, go build, go test ohne Befund; alle Sprachen und Ansichten von 320 bis 2560 px bei 1x bis 3x ohne Überlauf, Konsole fehlerfrei; Demo über einen statischen Server geprüft, ohne echte Daten.
- Deployment: neues Binary nach `~/.local/bin/lildashboard` gebaut (vorherige Version: `lildashboard.bak`), Dienst `lildashboard` neu gestartet; HTTP 200 auf Port 6067.
- Demo auf Cloudflare Pages: https://lildashboard-demo.pages.dev/ (HTTP 200, Inhalt identisch mit dem Export), in der README verlinkt.
- Offen: nur in Chrome geprüft, nicht auf echten Geräten; Übersetzungen nicht von Muttersprachlern gelesen.

Nachbesserung vor Veröffentlichung, weiterhin Version 1.3.0:

- Demo (`demo.go`): erfundene Aufnahme von drei Minuten in Schleife (Download, Rechenjob, Upload, Ruhe) mit 24 Kernen, 128 GB RAM und sieben Laufwerken. Alle Kurven sind periodisch, KI-Nutzung und Laufzeit folgen der echten Uhr.
- Speicherplatz: Passen die Zylinder nicht nebeneinander, wird die Karte breiter und die Dienste rücken darunter; reicht auch das nicht, werden es Zeilen mit liegenden Zylindern.
- Behoben: Bei Netzwerk und Disk I/O brachen die Werte um und drückten die Kurven flach. Die Einheit der Skala steht jetzt an der Achse statt im Titel, die Kurvenhöhe ist fest. Nur auf schmalen Handys stehen die Werte bei Bedarf unter dem Titel, unabhängig von den aktuellen Zahlen.
- Load ab 10 mit einer Nachkommastelle, Größen ab 100 TiB ebenso.
- Abnahme: gofmt, go vet, go build, go test ohne Befund; acht Sprachen von 320 bis 2560 px bei 1x bis 3x und 0 bis 25 Laufwerke ohne Überlauf oder Überlappung, Schleife samt Grenze abgespielt, Konsole fehlerfrei.
- Deployment (Mokona): Demo neu auf Cloudflare Pages (HTTP 200, identisch mit dem Export); Binary nach `~/.local/bin/lildashboard` gebaut (vorherige Version: `lildashboard.bak`), Dienst neu gestartet, HTTP 200 auf Port 6067. In den Commit und Tag v1.3.0 zusammengeführt und per Force-with-Lease gepusht.
- Offen: nur in Chrome geprüft, nicht auf echten Geräten.

## 2026-12-30 – Linux-Distributionstests für 1.3.0 (Codex, Abschluss Mokona)

- Debian 13.8, Ubuntu 26.04.1, Fedora 45, Rocky 10.3, Arch, openSUSE Tumbleweed und Alpine 3.25.1: 28 von 28 Läufen bestanden (arm64 nur per QEMU, Arch arm64 im amd64-Image).
- Behoben: Einzeldatei-Bind-Mounts wie `/etc/hosts` erschienen als Laufwerk; Regressionstest und README ergänzt, Commit `112757d`.
- Abnahme: gofmt, go vet, go test ohne Befund; keine Testcontainer übrig.
- Offen: nicht gepusht, nicht deployt, nicht in v1.3.0 zusammengeführt.

## 2026-12-31 – v1.4-Konzept "System" in Penpot (Claude, Abschluss Mokona)

- Neue Penpot-Seite "v1.4 Konzept" (16 Boards): CPU, Kerne/Threads mit Last und Temperatur, RAM; Desktop und Handy, hell und dunkel.
- Nur Konzept, nichts in die App eingebaut. Exporte und Bericht: `~/.openclaw/workspace-mokona/tasks/lildashboard-v14-concept/`.
- Offen: Abnahme durch gesus90.

## 2026-12-31 – v1.4.0 Ansicht "System" (Claude)

- Neue Ansicht "System" nach dem Penpot-Konzept v1.4: CPU-Angaben, Last und Takt je Thread, Temperatur je physischem Kern, RAM-Aufteilung, Swap, Module, zwei Verläufe. Navigation: Dashboard, System, AI Usage, Settings. Die Dashboard-Karte "System" heißt jetzt "Server".
- Messung ohne root in `hardware.go`, Tests mit nachgebauten `/proc`- und `/sys`-Bäumen (Hybrid, zwei Sockel, AMD, ohne HT, VM, ARM). Keine Serien- oder Inventarnummern in der API.
- Temperaturachse im CPU-Verlauf steht rechts statt links, damit die Lastkurve sie nicht überdeckt.
- Acht Sprachen, Glyphen für Chinesisch und Japanisch ergänzt, statische Demo mit erfundenen Werten für 24 Kerne.
- Geprüft: gofmt, go vet, go test, Build amd64 und arm64, Headless-Chrome, Werte gegen lscpu, coretemp und /proc.
- Deployment (Mokona): Binary nach `~/.local/bin/lildashboard` gebaut (vorherige Version: `lildashboard.bak`), Dienst neu gestartet, HTTP 200 auf Port 6067; Demo auf Cloudflare Pages aktualisiert (HTTP 200, identisch mit dem Export, ohne echte Serverdaten). Commit mit Tag v1.4.0 nach origin/main gepusht.
- Offen: ARM, AMD und VM nur mit nachgebauten Daten getestet; Firefox, Safari und echte Handys ungeprüft.

## 2026-12-31 – v1.4.1 Bessere Texte (Claude)

- Texte in allen acht Sprachen überarbeitet: "Load je Thread · Temp je Core" statt "Säule = Thread · Sockel = Temperatur", im Deutschen übliche Fachbegriffe auf Englisch (Cores, Threads, Load, Buffers, Uptime).
- "free" bei RAM ist weiterhin MemAvailable, MemFree heißt im Deutschen jetzt "Unused".
- Spalten der CPU-Angaben richten sich nach dem Inhalt, damit "24 · 48 Threads" in eine Zeile passt. Glyphen für Chinesisch und Japanisch neu erzeugt.
- Geprüft: gofmt, go vet, go test, go build; acht Sprachen von 320 bis 2560 px im Headless-Browser ohne Überlauf, Konsole fehlerfrei.
- Deployment (Mokona): Binary nach `~/.local/bin/lildashboard` gebaut (vorherige Version: `lildashboard.bak`), Dienst neu gestartet, HTTP 200 auf Port 6067; Demo auf Cloudflare Pages aktualisiert (HTTP 200, identisch mit dem Export, ohne echte Serverdaten). Commit mit Tag v1.4.1 für origin/main.
- Offen: Übersetzungen nicht von Muttersprachlern gelesen; nur in Chromium geprüft.

## 2026-12-31 – v1.5.0 Ansicht "Prozesse" (Claude)

- Neue Ansicht "Prozesse" (`#processes`): PID, Name, User, CPU, RAM (RSS und Anteil), Status, Threads, Uptime; je Spalte sortierbar, Suche nach Name, PID und User, Kernel-Threads ausblendbar, Zusammenfassung oben. Sortierung und Kernel-Auswahl merkt sich der Browser.
- Nur lesend. `/api/processes` liefert den kurzen Namen (comm) und den User, keine Befehlszeilen, Umgebungen, Pfade oder offenen Dateien; ein Test sichert die Felder ab.
- CPU-Anteil bezogen auf alle CPU-Threads zusammen, passend zur Gesamtlast im Dashboard. RSS aus `statm`, weil der Wert in `stat` ungenau ist.
- Gemessen wird nur auf Anfrage, für alle Betrachter zusammen höchstens alle 1,5 Sekunden. Im Browser stehen nur die Zeilen nahe am Bildschirm.
- Navigation mit fünf Einträgen: Auf schmalen Handys wird die Schrift der Namen feiner, bei 1x bleibt nur der aktuelle Name.
- Demo mit erfundenen Prozessen passend zur 3-Minuten-Schleife, acht Sprachen, Glyphen für Chinesisch und Japanisch ergänzt.
- Geprüft: gofmt, go vet, go test (auch mit `-race`), Build amd64 und arm64; Werte gegen `ps` und `top` (1346 Prozesse, auch unter Last); hidepid=1 und 2 in Testcontainern; acht Sprachen von 320 bis 2560 px im Headless-Chrome, Konsole fehlerfrei; übrige Ansichten unverändert gegenüber v1.4.1.
- Eigenverbrauch bei 1340 Prozessen: rund 0,5 % eines Threads ohne Betrachter, rund 2 % mit offener Ansicht.
- Offen: nicht gepusht, nicht deployt; arm64 nur gebaut, nicht gestartet; Firefox, Safari und echte Handys ungeprüft; Übersetzungen nicht von Muttersprachlern gelesen.
- Abnahme (Mokona): ein Commit auf v1.4.1, gofmt, go vet, go test und go build erneut fehlerfrei; API auf freiem Port geprüft (nur pid, name, user, cpu, rss, state, threads, age, kernel; POST und DELETE 405); Screenshots angesehen. Nicht deployt, nicht gepusht, Demo nicht aktualisiert.

## 2026-12-31 – v1.5.1 Z.AI in der KI-Nutzung (Codex)

- Z.AI (GLM Coding Plan) in KI-Nutzung und Dashboard-Kurzform: Abo, 5-Stunden- und Wochenfenster mit Verbrauch und Reset-Zeit, acht Sprachen.
- Key aus `~/.config/lildashboard/zai.key`, `-zai` / `LILDASHBOARD_ZAI` (auch `off`). Nur GET auf den inoffiziellen Endpunkt, keine Reset-Cards und keine MCP-Monatswerte.
- Geprüft: gofmt, go vet, go test (auch `-race`), Build amd64 und arm64 (Tests unter QEMU), Headless-Chromium; mit echtem Konto gelesen.
- Abnahme und Deployment (Mokona): ein Commit auf v1.5.0, Checks erneut fehlerfrei, Key weder in Repo, Historie, Logs, API noch Demo; Dienst auf Port 6067, Cloudflare-Demo und Tag v1.5.1 ausgerollt.
- Offen: Penpot-Seite "Live" nicht aktualisiert (keine verbundene Penpot-Instanz); Firefox, Safari und echte Handys ungeprüft.

## 2026-12-31 – v1.5.2 Ruhigere Verbindungsanzeige (Codex)

- Bei einem Fehler oder nach 3 Sekunden Wartezeit zeigt ein gelber Punkt „Verzögert“. Der Abruf hat 10 Sekunden Zeit. Nach einem Fehler folgt der nächste Versuch nach 1 Sekunde.
- Nach 15 Sekunden ohne Erfolg werden die Werte grau. Neben „Offline“ steht das Alter des letzten Stands, sofern bereits Daten vorliegen.
- Bei Rückkehr zum Tab oder ins Netz startet sofort ein neuer Abruf. Die Zeit im Hintergrund zählt nicht als Ausfall.
- Acht Sprachen, chinesische und japanische Punktzeichen ergänzt. Die statische Demo zeigt weiter „Demo“.
- gofmt, go vet, go test einschließlich Race-Check, Linux-Builds für amd64 und arm64, arm64 unter QEMU getestet. Headless-Chromium mit Verzögerung, Ausfällen, Serverneustart und Tabwechsel bei 320, 390 und 1440 px, hell und dunkel.
- Lokal geprüft. Echte Handys, Firefox und Safari blieben ungeprüft.
- Abnahme und Deployment (Mokona): ein Commit auf v1.5.1, gofmt, go vet, go test, go build erneut fehlerfrei, Diff und Screenshots geprüft; Dienst auf Port 6067, Cloudflare-Demo und Tag v1.5.2 ausgerollt.

## 2027-01-01 – v1.6.0 Laufwerke (Codex)

- Neue Ansicht mit Modell, Kapazität, Firmware, SMART-Zustand, Betriebswerten und Alter der Messung. Fehlerlog-Einträge zählen unabhängig von Medienfehlern.
- `GET /api/drives` liest beim Öffnen sysfs, udev und passende smartd-Protokolle im Hintergrund. Alle Besucher teilen sich einen Cache für eine Minute. Seriennummern bleiben lokal.
- Optionaler SMART-Timer unter `contrib/smart/` mit getrenntem Programm und systemd-Beispielen. Keine Installation oder Rechteänderung.
- Acht Sprachen, Punktzeichen ergänzt, Navigation ab 320 px. Die Demo zeigt sieben erfundene Laufwerke und speichert keine Einstellungen.
- Geprüft mit gofmt, go vet, go test einschließlich Race-Check, Builds für amd64 und arm64, arm64-Tests unter QEMU und Headless-Chromium in hell und dunkel. Beide lokalen NVMe-Laufwerke mit den Quellen abgeglichen.
- SATA und Standby mit Testdaten geprüft. Keine echte HDD, kein Lauf des root-Timers, kein Deployment.
- Abnahme und Deployment (Mokona): ein Commit auf v1.5.2, gofmt, go vet, go test -race, go build erneut fehlerfrei, Diff und Screenshots geprüft, Abgleich mit echten Seriennummern und Keys ohne Treffer; Dienst auf Port 6067, Cloudflare-Demo und Tag v1.6.0 ausgerollt.

## 2027-01-01 – v1.6.1 Firmware-Check mit Zeitplan (Codex)

- Laufwerke zeigen Firmware-Updates aus dem lokalen fwupd-Katalog. Abfragen laufen im Hintergrund und teilen sich einen Cache und eine Stunde Mindestabstand. Bei HDDs oder unklarer Rotation entfällt die Abfrage zum Schutz schlafender Platten.
- Der gemeinsame Zeitplan ist standardmäßig aus. Tägliche, wöchentliche und monatliche Termine folgen der Serverzeit, auch bei Zeitumstellungen. Verpasste Läufe werden einmal nachgeholt.
- Ohne Login können alle Besucher prüfen und den Zeitplan ändern. Feste JSON-Felder, Origin- und Host-Prüfung, Größenlimit und atomare Speicherung. Acht Sprachen, CJK-Zeichen und Demo ergänzt.
- gofmt, go vet, Race-Test, Builds für amd64 und arm64, arm64-Tests unter QEMU und Headless-Chromium bei 320, 390 und 1440 px in Hell und Dunkel bestanden.
- Lokal fehlt fwupdmgr. Katalogantworten, verzögerte Abfragen und HDD-Schutz mit Testdaten geprüft. Kein Deployment.
- Abnahme und Deployment (Mokona): Diff, Schreibroute, gofmt, go vet, go test -race und Build geprüft; Dienst auf Port 6067, Cloudflare-Demo und Tag v1.6.1 ausgerollt. Penpot-Abgleich läuft getrennt.

## 2027-01-01 – v1.6.2 Dateitypen und SATA-Werte hinter SAS-HBAs (Claude)

- Jedes Laufwerk zeigt, wie viel Platz Medien (Bilder, Audio, Video), Programme/Binärdaten, Archive, Quelltext, Dokumente, Datenbanken und Sonstiges belegen, dazu "Nicht lesbar". Näherung nach Endung, Größe und Ausführungsrecht, ohne root und ohne Dateien zu öffnen. An den Browser gehen nur Summe und Anzahl je Gruppe.
- Gezählt wird erst, wenn jemand die Laufwerke öffnet: im Hintergrund, ein Lauf gleichzeitig, höchstens einmal täglich, auch nach einem Neustart (Cache `~/.cache/lildashboard/filetypes.json`). Nice 10 statt 19, weil der Server unter Volllast sonst bis zu eine Sekunde auf den gebremsten Thread wartet.
- Netzlaufwerke nie, auch nicht iSCSI, NVMe-oF und lokale Platten unterhalb einer Freigabe. HDDs und unbekannte Bauart nur mit `-filetypes all`, `off` schaltet ab. Bind-Mounts und Hardlinks zählen nicht doppelt. Btrfs-Subvolumes ohne eigenen Mount zählen zu "Nicht lesbar", es könnten Snapshots sein.
- Behoben: SATA-Laufwerke ohne Betriebswerte, wenn sysfs und udev nur 16 Zeichen des Modells kennen (gemeldet von einem NAS mit SAS-HBA). Die Seriennummer muss genau passen, `ID_SCSI_SERIAL` geht vor. Ist das Modell gekürzt, genügt dessen Anfang, bei mehreren Treffern wird nichts zugeordnet. Der volle Modellname erscheint, wenn er aus dem Protokollnamen sicher hervorgeht. "SMART" bleibt bei SATA ohne den optionalen Timer "—", das Protokoll enthält kein Gesamturteil.
- Acht Sprachen, Glyphen für Chinesisch und Japanisch ergänzt, Demo mit erfundenen Werten. Farben auch bei Rot-Grün-Schwäche unterscheidbar.
- Gemessen: 638.000 Dateien in 1,7 s, 1,7 s CPU, rund 2 MiB mehr RAM, alles im Cache des Systems. Summen und Dateizahl stimmen mit `du`, `df` und `find` überein.
- Geprüft: gofmt, go vet, go test -race, auch mit Go 1.22, Builds für amd64 und arm64, arm64-Tests unter QEMU. In einer VM mit echten Dateisystemen: Btrfs-Layouts samt openSUSE, Btrfs über SSD und HDD, Bind-Mounts, hängender NFS-Server, vertauschte Gerätenamen nach einem Neustart. Headless-Chrome in acht Sprachen von 320 bis 2560 px, übrige Ansichten bildgleich mit v1.6.1.
- Offen: nicht gepusht, nicht deployt. Der SATA-Fix ist in der VM mit nachgebildeten Laufwerken geprüft, nicht auf dem NAS. Ein ganz kalter Lauf und eine echte HDD sind nicht gemessen. Firefox, Safari und echte Handys ungeprüft.
- Abnahme und Deployment (Mokona): Diff, gofmt, go vet, go test -race, Build und Screenshots geprüft. Ausrollen von v1.6.2 (Dienst, Tag, Demo, NAS) im Anschluss, ersetzt den Punkt "nicht gepusht, nicht deployt" oben.

## 2027-01-01 – v1.6.3 RAM-Details (Claude)

- Karte "Module" in der Ansicht System: oben Größe, Typ und laufender Takt, darunter die Timings. Einzelheiten: Module, Bauform, Takt, max. Takt, Hersteller, Spannung, Ranks, Kanäle, Steckplätze. Gemischte Module zeigen alle Werte, auch fehlende. Ohne Angaben überall "—".
- Quelle ist weiter `/run/udev/data/+dmi:id`, ohne root und ohne fremdes Programm. `/api/status` liefert je Modul zusätzlich `ranks` und `volt`, dazu `board` (Steckplätze, Kanäle, Timings). Seriennummern, Inventarnummern und Teilenummern bleiben auf dem Server.
- Gelesen wird einmal und dann gecacht. Nur in den ersten fünf Minuten nach dem Start sucht der Server alle zehn Sekunden nach Angaben, die noch fehlen.
- Spannung: udev rundet glatte Zehntel auf eine Ziffer, aus 1,1 und 1,2 V wird "1". Solche Werte erscheinen als "—". Kanäle zählen nur, wenn das BIOS sie beim Namen nennt.
- Timings nur mit dem optionalen Helfer `contrib/spd` (root ohne Capabilities, kein Netz, `/sys` nur lesend, kein Zugriff auf `/dev/i2c-*`). Er liest je Modul die ersten 128 Byte aus den Kerneltreibern ee1004 (DDR4) und spd5118 (DDR5) und gibt das JEDEC-Profil weiter, kein XMP oder EXPO. Die Seite kennzeichnet es als Profilwert. Passen Zahl oder Typ der Module nicht, bleibt "—".
- DDR4 prüft die Prüfsumme. Bei DDR5 gilt sie für alle Seiten des Speichers, dafür müsste der Treiber über den Bus umblättern. Dort gelten Plausibilitätsprüfungen.
- Geprüft: gofmt, go vet, go test -race, Builds für amd64 und arm64. 40 echte DDR4-SPD aus coreboot ergeben dieselben Timings wie decode-dimms. Helfer und Server liefen in einer Sandbox mit nachgestelltem udev und SPD. Headless-Chrome in acht Sprachen von 320 bis 2560 px, auch gemischt und ohne Angaben, übrige Ansichten bildgleich mit v1.6.2.
- Offen: nicht gepusht, nicht deployt. Helfer nie auf echter Hardware gelaufen (hier LPDDR5 ohne SPD-Treiber), DDR5 nur mit nachgebauten Daten geprüft. Firefox, Safari und echte Handys ungeprüft.
- Abnahme und Deployment (Mokona): Diff, gofmt, go vet, go test -race, Build und Screenshots geprüft. Ausrollen von v1.6.3 (Dienst, Tag, Demo, NAS) im Anschluss, ersetzt den Punkt "nicht gepusht, nicht deployt" oben. Helfer contrib/spd nirgends installiert.

## 2027-01-01 – v1.6.4 RAID-Gruppen und SATA-SMART (Codex)

- Laufwerke nach Linux-md-Array gruppiert, Probleme zuerst und aufgeklappt. Mitglieder, Ausfälle, Reserve, Wiederaufbau, Prüfung, Mountpunkte und Belegung aus sysfs, mdstat und den vorhandenen Dateisystemwerten.
- Das Dashboard zeigt einen kurzen Link bei Warnungen. Beide Ansichten teilen sich einen Minutencache. Die Dateizählung startet erst in der Laufwerksansicht.
- Der optionale Timer liest SATA über SAT auch hinter SAS-HBAs. Bei Standby bleiben Messwerte und Zeitstempel erhalten. Ein neueres smartd-Protokoll verdrängt das Gesamturteil nicht mehr. Die Ansicht zeigt die Sektorzähler 5, 197 und 198 und warnt ab 55 °C.
- Systemd-Sandbox und englische Anleitung ergänzt. Demo mit erfundenem degradiertem RAID, acht Sprachen und neue CJK-Punktzeichen.
- gofmt, go vet, go test -race, Tests mit Go 1.22, Builds für amd64 und arm64, arm64-Tests unter QEMU, lokale API und Headless-Chromium bei 320, 390 und 1440 px in Hell und Dunkel geprüft.
- smartctl 7.4 aus Ubuntu 24.04 mit simuliertem SAT-Gerät geprüft. Kein echter SAS-HBA, kein Betrieb des Timers als root, kein Deployment.
- Abnahme und Deployment (Mokona): Diff, gofmt, go vet, go test -race, Build und Screenshots geprüft. Ausrollen von v1.6.4 (Dienst, Tag, Demo, NAS samt SMART-Timer) im Anschluss, ersetzt "kein Deployment" oben.

## 2027-01-01 – v1.6.5 Firmware-Check ohne fwupd (Claude)

- Der Server lädt den LVFS-Katalog selbst (`https://cdn.fwupd.org/downloads/firmware.xml.zst`), prüft dessen Signatur und gleicht NVMe-Laufwerke lokal ab. `fwupdmgr` entfällt ganz. Firmware wird nie geladen oder geflasht.
- Netz nur nach Klick oder Zeitplan, höchstens einmal je Stunde, mit ETag und Cache `~/.cache/lildashboard/lvfs.json`. Limits: 16 MiB gepackt, 128 MiB entpackt, 2 Minuten. Gesendet werden Programmname und Version, keine Laufwerksdaten. `-firmware off` schaltet ab.
- Signatur: RSA mit SHA-256 bis zum eingebetteten LVFS-Stammzertifikat, ältere Kataloge als der letzte werden abgelehnt. Die zweite Signatur (ML-DSA-87) bleibt ungeprüft, `crypto/mldsa` gibt es in Go 1.25 nicht.
- Abgleich nach den Regeln von fwupd 2.1.10: GUIDs aus Modell, PCI-Kennung und Seriennummer-Ende, Rechnerkennung (CHID), Versionsformat, Bedingungen. Unklare Bedingungen ergeben "Nicht feststellbar", ebenso mögliche Dell-Laufwerke, weil deren Kennung nur root lesen kann.
- HDDs werden nicht angefasst, SSDs daneben jetzt geprüft. SATA steht nicht im Katalog und bleibt "Nicht feststellbar".
- Erste Abhängigkeit: `github.com/klauspost/compress` v1.21.0 (Lizenz in `licenses/`), dadurch Go 1.25 statt 1.22.
- Kopfzeile zeigt die Version hinter dem Gerätenamen, auch in der Demo, aus derselben Variable wie `-version`.
- Gemessen: Check in 0,8 s, rund 0,5 s CPU, Spitze 42 MB RAM statt 20 MB, danach wieder 20 MB.
- Geprüft: gofmt, go vet, go test -race, auch mit Go 1.25, Builds für amd64 und arm64, arm64-Tests unter QEMU, echter Katalogabruf, Headless-Chrome in acht Sprachen von 320 bis 1440 px.
- Offen: nicht gepusht, nicht deployt. Kein Vergleich mit einem laufenden fwupd und kein echtes Laufwerk mit Treffer. Firefox, Safari und echte Handys ungeprüft.
- Abnahme und Deployment (Mokona): Diff, gofmt, go vet, go test -race, Build und Screenshots geprüft. Ausrollen von v1.6.5 (Dienst, Tag, Demo, NAS) im Anschluss, ersetzt den Punkt "nicht gepusht, nicht deployt" oben.

## 2027-01-01 – v1.6.6 Aktive RAM-Timings (Claude)

- Der Helfer in `contrib/spd` kann jetzt auch die aktiven Timings lesen (`lildashboard-spd active`, eigener Dienst `lildashboard-timings`): MCHBAR aus der PCI-Konfiguration, dann ein fester Satz Register über `/dev/mem`, alles O_RDONLY und PROT_READ. Ausgabe nur Zahlen nach `/run/lildashboard-timings/active.json`. Der SPD-Dienst behält seine Rechte (keine Capabilities, keine Geräte).
- Unterstützt: Coffee Lake (Core 8./9. Generation, DDR4) nach Intel 337345 und Raptor Lake (Core 13./14. Generation, Core 200H) nach Intel 743844, 743846 und 764981, erkannt an der Kennung der Host Bridge. Andere CPUs lehnt der Helfer ab.
- Mobile CPUs wechseln im Betrieb Speichertakt und Timings (5200 und 2400 MT/s gemessen). Der Helfer misst drei Sekunden, wertet nur zweimal gleich gelesene Register und nimmt den höchsten Takt.
- Die Seite zeigt "aktiv" vor "SPD-Profil", aber nur wenn Typ und Takt zum BIOS passen. Abweichende Kanäle stehen einzeln da. LPDDR5 zählt in WCK-Takten, das steht dabei.
- Gemessen: homenas 18-22-22-42 bei 2666 MT/s (beide Kanäle), testserver 60-48-48-112 WCK-Takte bei 5200 MT/s (alle vier Kanäle).
- Geprüft: gofmt, go vet, go test -race, auch mit Go 1.25, Builds für amd64 und arm64, Tests mit den gemessenen Registern, auch im Systemaufruf-Filter des Dienstes. Headless-Chrome in acht Sprachen von 320 bis 2560 px, übrige Ansichten bildgleich mit v1.6.5.
- Offen: nicht gepusht, nicht deployt, Dienst nirgends installiert. Mit sudo lief je Rechner einmal ein temporäres Lesebinary mit demselben Zugriff, nicht der fertige Dienst. DDR5, DDR4 und LPDDR4x auf Raptor Lake sind nur nach Datenblatt umgesetzt. Firefox, Safari und echte Handys ungeprüft.
- Abnahme und Deployment (Mokona): Diff (nur lesender /dev/mem-Zugriff, feste Register, keine Geheimnisse), gofmt, go vet, go test -race, Build und Screenshots geprüft. Ausrollen von v1.6.6 (Dienst, Tag, Demo, NAS, Timing-Dienst) im Anschluss, ersetzt den Punkt "nicht gepusht, nicht deployt" oben.

## 2027-01-01 – v1.7.0 Web-Terminal (Codex)

- Optional mit `-terminal`. OpenSSH verbindet die PTY mit dem lokalen SSH-Daemon. Der Client prüft den öffentlichen Hostschlüssel und verwendet weder Dienstschlüssel noch Agent oder SSH-Konfiguration. Passwörter bleiben im normalen Terminaldatenstrom.
- Zugriff nur direkt aus privaten Netzen, dem Tailscale-Adressbereich oder über Loopback. Prüfung von Zieladresse, Port und WebSocket-Origin, Sperre bei Proxy-Hinweisen. Höchstens zwei Sitzungen je Adresse und vier insgesamt. Fünf Starts je Adresse und 30 insgesamt in fünf Minuten, ein Passwortversuch je Start. Trennung nach 15 Minuten ohne Eingabe oder beim Verlassen der Ansicht.
- creack/pty v1.1.25, gorilla/websocket v1.5.3, xterm.js 6.0.0 und FitAddon 0.11.0 mit Lizenzen. Lokale Einbettung, Punkt- und Monospace-Schrift, Vollbild, Zwischenablage, mobile Tasten, HTTP-Warnung und acht Sprachen. Die statische Demo beantwortet neun Befehle im Browser ohne Serververbindung.
- Geprüft mit gofmt, go vet und go test -race unter Go 1.25.0 und 1.27.5, Linux-Builds für amd64 und arm64. Headless-Chrome bei 1440, 390 und 320 px in Hell und Dunkel. Alle Demo-Befehle, SSH-Passwortabfrage, Ablehnung eines falschen Hostschlüssels und Prozessende geprüft.
- Separater Test-sshd ohne Root. Für die Sitzung nach der Anmeldung kam ein eigener Testclient mit temporärem Schlüssel zum Einsatz. Resize, UTF-8, Strg-Tasten, Vim und htop geprüft. NoNewPrivs beim Dashboard und SSH-Client 1, in der vom sshd gestarteten Sitzung 0. Kein echtes Nutzerpasswort, kein sudo, kein Test auf physischen Mobilgeräten. Kein Push, Tag oder Deployment.
- Abnahme und Deployment (Mokona): Diff (Zugriffssperren, Origin-Prüfung, feste SSH-Optionen, xterm-Dateien bytegleich zum npm-Paket, Demo ohne Netz), gofmt, go vet, go test -race, govulncheck, Builds und Screenshots geprüft. Ausrollen von v1.7.0 (Dienst, Tag, Demo, NAS) im Anschluss, Terminal dort ausgeschaltet; ersetzt den Punkt "Kein Push, Tag oder Deployment" oben.

## 2027-01-01 – v1.8.0 LilChat mit OpenCode (Codex)

- Eigene Ansicht in der vorhandenen Navigation, beide Themes und acht Sprachen. Ohne `-chat` zeigt sie den Startbefehl. Die statische Demo simuliert Chats, Werkzeuge und Freigaben nur im Browser.
- OpenCode als Kindprozess auf Loopback mit Zufallspasswort und getrennten Daten je Arbeitsordner. Live-Modelle und Denkstufen von OpenCode Zen, OpenRouter und Z.AI Coding Plan. Die beiden Schlüssel gehen nur über die Umgebung an OpenCode.
- Anbieterlogo, Name und Modell folgen der Modellwahl und der geöffneten Session. Auf dem Desktop stehen sie über dem Verlauf, auf Tablet und Handy im Chat- und Sessionkopf. Die Agentenleiste entfällt auch in der Demo. Die Liste zeigt den von OpenCode gemeldeten Anbieter je Session. Bei unbekanntem Anbieter erscheint eine neutrale Sprechblase.
- Ein gemeinsamer WebSocket für Befehle und Stream mit den Zugriffsprüfungen und Anmeldelimits des Terminals. Lokaler Einmalcode für das Dienstkonto, eine Chatverbindung, Trennung beim Verlassen oder nach 15 Minuten ohne Eingabe. Freigaben gelten einmal, YOLO höchstens für die nächste Nachricht.
- Verlauf, Suche, Anheften, Umbenennen, Verzweigen, Archiv und Mehrfachauswahl. Werkzeugausgaben, Rückfragen und Abbruch. Verbrauch aus der vorhandenen Abfrage mit vier Punktreihen, ab 80 Prozent gelb und ab 95 Prozent rot. Fehlende Anteile erscheinen als „—“.
- Geprüft mit gofmt, go vet, go test, go test -race und go build unter Go 1.27.5. Headless-Chromium bei 390, 834 und 1440 px in Hell und Dunkel ohne Konsolenfehler. Alle acht Sprachen zusätzlich bis 320 px. Beim ersten Durchlauf hat OpenCode 1.19.5 je einen echten Chat pro Anbieter beantwortet. Werkzeuge und Freigaben mit lokalem Testanbieter geprüft.
- Die zweite Abnahme prüfte die automatische Anbieteranzeige mit isolierten OpenCode-Sessions, auch bei unbekanntem Anbieter, fehlendem Modell, Verzweigung und Archiv. Beim Senden bestätigte OpenCode den Wechsel noch während der lokalen Testantwort. Alle Testsitzungen gelöscht.
- Offen bleiben weitere Agenten sowie Tests in Firefox, Safari und auf echten Mobilgeräten. Kein Push, Tag oder Deployment.

## 2027-01-01 – v1.8.1 LilChat auch mit Codex und Claude (Claude)

- Codex über `codex app-server` und Claude Code über `claude -p` mit stream-json in beide Richtungen, beide mit der vorhandenen Anmeldung des Dienstkontos. Modelle und Denkstufen kommen live von den CLIs. Streaming, Werkzeugaufrufe, Erlauben und Ablehnen, Abbrechen, Verlauf, Verzweigen und Löschen wie bei OpenCode.
- Die normale Codex- und Claude-Konfiguration kann Freigaben abschalten. LilChat setzt sie je Session ausdrücklich an und beginnt keinen Auftrag, wenn die CLI etwas anderes meldet. Keine Bypass-Optionen, YOLO beantwortet nur die Rückfragen einer Nachricht. Unbekannte Rückfragen werden abgelehnt. Hooks, Plugins, MCP-Server, Unteragenten und Projektanweisungen sind aus.
- Codex arbeitet auch nach einer Freigabe in seiner Sandbox, ohne Netz und ohne Zugriff auf die Anmeldedateien. Mit eigenen Regeln in `~/.codex/rules` bleibt Codex in LilChat aus, weil sie Rückfragen umgehen könnten. Codex trägt Arbeitsordner sonst selbst als vertrauenswürdig in `config.toml` ein, das wird je Session verhindert.
- Eine eigene Liste je Arbeitsordner nennt die selbst angelegten Sessions, nur diese lassen sich öffnen, ändern oder löschen. Vor dem Löschen muss auch Codex den Thread als eigenen führen. Claude hat einen eigenen Konfigurationsordner, nur die Anmeldung ist gemeinsam.
- Fehlt eine CLI oder ihre Anmeldung, nennt die Modellauswahl den Grund, und die anderen bleiben nutzbar. Auch ohne OpenCode startet LilChat.
- Nach dem Trennen enden auch Werkzeuge, die eine eigene Sitzung geöffnet haben. Behoben: Der Kernel konnte eine CLI beenden, sobald das Dashboard den Thread aufgab, der sie gestartet hatte. Das betraf auch OpenCode in v1.8.0.
- Geprüft: gofmt, go vet, go test, go test -race, go build. Tests mit nachgestellten CLIs für Freigaben, fremde Sessions, geteilte Token im Stream, fehlende Anmeldung und Prozessende. Echte kurze Chats mit gpt-5.6-luna und claude-haiku-5-5 samt erlaubten und abgelehnten Werkzeugen, Abbruch und Verzweigung. Headless-Chrome bei 390, 834 und 1440 px in Hell und Dunkel, Demo in acht Sprachen ab 320 px, Konsole fehlerfrei. Alle Testsitzungen gelöscht, Konfiguration und Anmeldedateien beider CLIs unverändert.
- Offen: Firefox, Safari und echte Mobilgeräte. Kein Push, Tag oder Deployment.

## 2027-01-01 – v1.8.2 Persistente Anmeldung für LilChat und Web-Terminal (Gemini)

- Gemeinsamer Sitzungsspeicher in `auth.go` (`~/.local/share/lildashboard/auth/sessions.json`, Modus `0600` in `0700`-Ordner mit `flock`). Zufälliges 256-Bit-Token nur als SHA-256-Hash gespeichert, im Browser als `HttpOnly; SameSite=Strict`-Cookie unter `Path=/api` (`Secure` bei HTTPS, kein HTTP-Downgrade). Host-, Origin-, Proxy- und Netzprüfungen gelten unverändert für alle HTTP-Endpunkte und WebSockets.
- LilChat wechselt auf `POST /api/chat/login` (Einmalcode bleibt einmalig) und `GET /api/chat` per Cookie. Anmeldung übersteht Neuladen, Tab-/Browser-Schließen, Ansichtswechsel und Dienst-Neustart bis Abmelden oder Ablauf. Gleiche Sitzung übernimmt den WebSocket sauber (`4004`), Tab-Schließen stoppt laufende Agenten ohne Abmeldung.
- Serverseitig gespeicherte Dauer für beide Ansichten einstellbar: Standard 5 Tage, ganze Tage 1–365, `0` = unbegrenzt, gleitend ab letzter Nutzung. Verkürzen wirkt sofort auf aktive Verbindungen und getrennte SSH-Sitzungen. Bei aktiviertem `-chat` darf nur eine LilChat-Anmeldung die Dauer ändern. Demo bildet die Einstellung in beiden Ansichten im Speicher nach.
- Web-Terminal startet SSH über `POST /api/terminal/sessions` und verbindet/trennt per WebSocket mit `{"attach": id}`. Neuladen, Ansichtswechsel, Browser-Schließen und Netzabbruch halten die SSH-PTY serverseitig mit 512-KiB-Ringpuffer (nur RAM). Die 15-Minuten-Leerlaufgrenze entfällt zugunsten der Dauer; bestehende Limits (2/IP, 4 gesamt, 5 Starts/IP und 30/5 min) bleiben. Getrennte Sitzungen sind sichtbar, wiederverbindbar und einzeln beendbar; Abmelden beendet alle zugehörigen SSH-Sitzungen.
- Kein SSH-Passwort gespeichert, keine Schlüssel erzeugt, `authorized_keys`/SSH-Konfiguration unberührt. Dienst-Neustarts beenden SSH-Sitzungen (Passwort erneut nötig), in UI, README und Bericht offen benannt. Neues `∞`-Punktzeichen in `LilDots`, alle acht Sprachen aktualisiert.
- Geprüft: `gofmt`, `go vet ./...`, `go test ./...`, `go test -race ./...`, `go build` (Go 1.27.5). Neue Tests für Hashing, `0600`, `Secure`, Ablauf, `0`, gleitenden Ablauf, sofortiges Verkürzen, Widerruf, Neustart, Token-Rotation, Eigentümertrennung, Grenzwerte und Ringpuffer-Umbruch inkl. UTF-8. Headless-Chrome auf Testport 46182 (390/834/1440 px, hell/dunkel) inkl. Reload, Ansichtswechsel, getrenntem SSH-Prompt, echtem Dienst-Neustart, Logout und Demo in acht Sprachen ab 320 px; keine unerwarteten Konsolenfehler.
- Offen: Keine echte SSH-Passwortanmeldung (nur Passwortabfrage von lokalem `sshd`), keine Modellaufrufe, Firefox/Safari/echte Mobilgeräte ungeprüft. Kein Push, Tag oder Deployment.

## 2027-01-01 – v1.8.3 Serverseitige Einstellungen und JSONL-Protokoll (Gemini)

- Vorhandene `~/.config/lildashboard/settings.json` in `settings.go` erweitert: neben Firmware-Prüfplan und Cache liegen dort jetzt Sprache, Darstellung, Prozess-Sortierung inkl. Kernel-Anzeige, Terminalschrift (`Dots`/`Mono`) und Sitzungsdauer (Migration aus `~/.local/share/lildashboard/auth/sessions.json`). Atomares Schreiben (`0600`), Sperre per Mutex + Ordner-`flock`, parallele Schreiber verlieren keine Felder, unbekannte Felder bleiben erhalten, defekte Dateien/Symlinks werden nicht überschrieben.
- Bestehende Browserwerte (`localStorage`) werden beim Umstieg übernommen, solange der Server die jeweiligen Felder noch nicht gespeichert hat; gesetzte Serverwerte haben Vorrang auf allen Geräten. Tab-gebundene Wiederherstellungs-IDs (`sessionStorage` für LilChat und SSH-Terminal) sowie flüchtige Ansichts-/Suchzustände bleiben begründet lokal.
- Fortlaufendes JSONL-Protokoll in `audit.go` unter `~/.local/share/lildashboard/log/events.jsonl` (`0600` in `0700`-Ordner): Anmeldungen, Fehlversuche, Abmeldungen und Ablauf für LilChat und Terminal sowie Einstellungsänderungen. Begrenzt auf 256 KiB je Datei mit bis zu 3 Rotationen. Keine Passwörter, Tokens, Einmalcodes, Schlüssel, Benutzernamen, Chat- oder Terminalinhalte.
- Sicherheit: `PUT /api/settings` und `GET /api/settings` erzwingen `peer()` (Loopback/privat/Tailscale, keine Proxy-Header, Schutz vor DNS-Rebinding via Host/Port/`-terminal-host`), `sameOrigin()`, striktes JSON (512 B) und strenge Feldvalidierung; `sessionDays` und interne Felder sind dort gesperrt bzw. ausgeblendet. `GET /api/log` ist nur angemeldet erreichbar (`401` ohne Sitzung, `403` für reine Terminal-Sitzung bei aktiviertem `-chat`). Die Demo speichert nichts, ruft kein Netz auf und zeigt nachgestellte Einträge.
- Neue Protokoll-Karte unter Einstellungen in allen acht Sprachen (`en`, `de`, `es`, `fr`, `it`, `ja`, `pt`, `zh`) mit vorhandenen Punktzeichen (`LilDots`, `LilDotsZH`, `LilDotsJA`), responsiv bis 320 px.
- Geprüft: `gofmt`, `go vet ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`, `go build` (Go 1.27.5). Headless-Chrome auf freiem Testport mit isoliertem `HOME` (390/834/1440 px, hell/dunkel): Migration, gesperrtes Protokoll ohne `/api/log`-Abruf, Zwei-Profil-Synchronisierung, entsperrtes Protokoll nach LilChat-Anmeldung (`0600`, ohne Geheimnisse), Demo in acht Sprachen bis 320 px, Konsole ohne unerwartete Fehler. Fehlende Schriftbindung auf `#log-refresh` (`zh`/`ja`) gefunden, behoben und erneut geprüft.
- Offen: Keine Modellaufrufe, keine echte SSH-Passwortanmeldung im Browser; Firefox, Safari und echte Mobilgeräte ungeprüft. Kein Push, Tag oder Deployment; laufender Dienst und `~/.local/bin/lildashboard` unberührt.

## 2027-01-01 – v1.8.4 agy in LilChat (Codex)

- Antigravity CLI 1.6.7 über `agy acp` neben OpenCode, Codex und Claude Code. `agy models` liefert die Modelle und Denkstufen für die vorhandene Auswahl. Logo, Modell und Denkstufe folgen der Session. Die Verbrauchsanzeige verwendet weiter die gemeldeten Kontingente von `agy usage`.
- Eigener Ordner je Arbeitsverzeichnis mit Verweis auf die vorhandene Anmeldung. Nur die in LilChat angelegten Sessions lassen sich öffnen, fortsetzen, verzweigen und löschen. Titel, Anheften und Archiv bleiben lokal. `-agy off` gilt auch für LilChat.
- Strikte Freigaben auch für Lesezugriffe. Vor jeder Nachricht werden Modus, Modell, Denkstufe und private Regeln geprüft. Einmalige Freigaben im Browser, YOLO standardmäßig aus und auf eine Nachricht begrenzt. Keine Slash-Befehle, keine dauerhaften Freigaben. Eigene Hooks, Plugins oder MCP-Konfiguration im Projekt sperren agy.
- Alle acht Sprachen und Offline-Demo ergänzt. Headless-Chrome bei 390, 834 und 1440 px in Hell und Dunkel ohne Konsolenfehler. Demo zusätzlich bei 320 px und in allen Sprachen ohne Netzzugriff oder gespeicherte Einstellungen.
- Geprüft: gofmt, go vet, go test, go test -race, go build. Gleichzeitigen Zugriff auf den Werkzeugstatus im ersten Race-Test behoben. Alle 23 Kombinationen von `agy models` per ACP bestätigt. Mit `gemini-helium-low` einen Befehl abgelehnt, eine Testdatei zum Lesen freigegeben, Streaming, Verlauf, Verzweigung und Mehrfachlöschen geprüft. Eigene Testsessions gelöscht, globale agy-Einstellungen unverändert.
- Offen: Abbruch und YOLO mit nachgestellter CLI geprüft. Firefox, Safari und echte Mobilgeräte ungeprüft. Kein Push, Tag oder Deployment.

## 2027-01-01 – v1.8.5 LilChat mit kostenlosen Modellen geprüft (Claude)

- „chat: closed after an OpenCode error“ um 15:08 Uhr unter v1.8.2 kam von einer Websuche. OpenCode 1.19.5 kann die Liste offener Freigaben nicht ausgeben, sobald ein Werkzeug eine Angabe weglässt. Auch `glob`, `grep` und `webfetch` beendeten so den Chat. LilChat nimmt Freigaben jetzt aus dem Ereignis selbst und zeigt den ganzen Befehl und bei Dateien die Änderung. Das Log nennt künftig den gescheiterten Aufruf.
- Weitere Abbrüche behoben: ungewöhnliche Angaben eines Modells, gelesene PDFs ab etwa 6 MB und fast eine Minute Stillstand nach dem ersten Start in einem neuen Ordner. Die npm-Installation von OpenCode, die ihn auslöste, entfällt dort.
- Freigaben abgesichert: `~/.opencode/opencode.json` konnte sie abschalten, und Befehle ohne Programm wie `> datei` liefen ohne Rückfrage. LilChat liest diesen Ordner nicht mehr, prüft die wirksamen Regeln beim Start und lässt die Shell nur freigegebene Befehle ausführen. YOLO erlaubt keine Dateiänderungen abgebrochener Aufträge mehr.
- Verständliche Hinweise in acht Sprachen für Limit, Störung, entferntes Modell, Guthaben, Zugang, Datenschutzeinstellung, Inhaltsfilter, zu langen Chat, fehlende Werkzeuge und leere Antwort. Beim Warten steht die Uhrzeit des nächsten Versuchs. Die Texte der Anbieter bleiben auf dem Server.
- Die Modellliste ist beim Öffnen aktuell und stellt nur kostenlose Modelle nach oben. Ein neuer Chat öffnet nicht mehr die alte Session, Verzweigungen behalten ihr Modell, Suchtreffer bleiben sichtbar, und die Ansicht springt am Ende einer Antwort nicht mehr nach unten.
- Geprüft im Headless-Chrome mit allen 23 angebotenen Modellen, die bei den Anbietern live Preis 0 haben (10 OpenCode Zen, 13 OpenRouter): 19 bestanden Streaming, Erlauben, Ablehnen und Abbrechen, die übrigen vier scheitern beim Anbieter. 46 von 47 Denkstufen antworteten, bei der letzten war das Limit von OpenCode Zen erreicht. Der OpenRouter-Verbrauch blieb unverändert. Fehlerfälle zusätzlich mit nachgestelltem Anbieter, Demo in acht Sprachen ab 320 px, 390, 834 und 1440 px in Hell und Dunkel, Konsole fehlerfrei. gofmt, go vet, go test, go test -race und go build bestanden. Alle Testsitzungen gelöscht.
- Offen: Firefox, Safari und echte Mobilgeräte. Codex, Claude und agy nur mit nachgestellten CLIs geprüft. Kein Push, Tag oder Deployment.

## 2027-01-01 – v1.8.6 Firmware-Prüfung der Laufwerke entfernt (Claude)

- Auf Wunsch des Nutzers entfallen Prüfung, Update-Hinweise, Zeitplan, LVFS-Download mit Cache und Signaturprüfung, die Routen `/api/firmware*`, Demo, Texte, Tests und die Abhängigkeit `klauspost/compress`. Die installierte Firmwareversion steht weiter bei jedem Laufwerk.
- Bestehende Installationen: `-firmware` wird angenommen und ignoriert. Die alten Schlüssel in `settings.json` bleiben unverändert stehen und werden nicht mehr geprüft. Alte Protokolleinträge zum Zeitplan werden nicht mehr angezeigt, die Datei bleibt. Der Cache `lvfs.json` wird nicht gelöscht.
- LilChat und Web-Terminal nutzten drei Texte der Firmwarekarte mit („Speichern“, „Aus“, Demo-Hinweis). Sie haben jetzt eigene Schlüssel. Am Handy hat „Darstellung“ den Abstand zum Seitentitel zurück.
- Geprüft: gofmt, go vet, go test, go test -race, go build (Go 1.27.5). Umstieg von v1.8.5 mit gespeichertem Zeitplan und `-firmware off`. Headless-Chrome auf freiem Port mit isoliertem `HOME` bei 390, 834 und 1440 px in Hell und Dunkel, Demo in acht Sprachen ab 320 px, Konsole ohne Meldungen. Dashboard, System, Prozesse, KI-Verbrauch und LilChat der Demo pixelgleich mit v1.8.5.
- Offen: Firefox, Safari und echte Mobilgeräte. Kein Push, Tag oder Deployment.

## 2027-01-01 – v1.8.7 OpenCode-Icon im Dot-Stil (Codex)

- Das eigene Inline-SVG aus `brand/opencode.svg` ersetzt das bisherige Schriftzeichen in LilChat und der Offline-Demo. Der Chatkopf zeigt 8 × 10 Punkte mit zweireihigem Rahmen. In der Modellwahl, der Anbieterübersicht und den Sitzungen bei 18 bis 22 px sind es 4 × 5 Punkte. Beide Raster folgen dem hellen und dunklen Farbschema.
- Punktpositionen, Radien und Farbflächen mit dem abgenommenen Entwurf verglichen. Die fünf anderen Anbieter-SVGs sind bytegleich mit v1.8.6. Keine Fremdgrafik übernommen, keine Änderung der Lizenzangaben erforderlich.
- Geprüft mit Go 1.27.5 und Headless-Chrome bei 390, 834 und 1440 px in Hell und Dunkel. gofmt, go vet, go test, go test -race und go build bestanden. Angemeldeter Chat mit nachgestelltem OpenCode auf freiem Loopback-Port und isoliertem `HOME` sowie Offline-Demo ohne Konsolenfehler oder Warnungen.
- Offen bleiben Firefox, Safari und echte Mobilgeräte. Keine externen Modellaufrufe, kein Push, Tag oder Deployment.

## 2027-01-01 – v1.8.8 Kompakte README und Dokumentation in docs/ (Claude)

- README von 2833 auf 421 Wörter gekürzt: Kurzbeschreibung, ein Screenshot (hell und dunkel), Funktionen, Installation, Sicherheitshinweis, Links, Lizenz. Die Details stehen auf Englisch in `docs/`: Installation, Dashboard, Web-Terminal, LilChat, Sicherheit, Optionen und Entwicklung mit einem Index. Sieben Screenshots aus der Demo in `docs/images/`.
- Aussagen gegen Code und `-h` geprüft und berichtigt: Das Protokoll erfasst Einstellungen auch ohne `-chat` und `-terminal` und nennt die IP-Adresse. Gemeinsame Einstellungen, Terminal und LilChat brauchen die IP-Adresse oder `-terminal-host`. Neu beschrieben sind `WorkingDirectory` und `PATH` für LilChat als Dienst, Umgebungsvariablen, Dateien, ausgehende Verbindungen und Deinstallation. Der entfernte Firmware-Check steht nur noch als Hinweis zum Update da.
- Geprüft: gofmt, go vet, go test, go build (Go 1.27.5). Alle relativen Links, Anker, Bilder und externen Adressen erreichbar, Optionsliste deckungsgleich mit `-h`. Zugriffsregeln mit einem Testserver und isoliertem `HOME` geprüft, Codex-Freigaben mit Codex 0.180.0 gegen ein lokales Testmodell. Im Programm änderte sich nur die Versionsnummer.
- Offen: Darstellung auf GitHub erst nach dem Push sichtbar. Kein Push, Tag oder Deployment.

## 2027-01-01 – v1.8.9 Mehrere Geräte gleichzeitig für LilChat und Terminal (Claude)

- Ursachen bis v1.8.8: LilChat nahm genau eine Verbindung an, und solange ein Chat offen war, gab es keinen Einmalcode für ein zweites Gerät. Eine SSH-Sitzung gehörte dem Token des Browsers, der sie gestartet hatte, und zeigte sich in genau einem Fenster. Eine reine Terminal-Anmeldung endete mit der letzten SSH-Sitzung oder dem Dienst, und ab 32 Einträgen fiel still das älteste Gerät heraus.
- Jeder Browser meldet sich selbst an und hat ein eigenes Token, von dem nur der Hash gespeichert wird (`0600`). Bis zu zehn Geräte, ein neues verdrängt keines. Anmelden und Abmelden betreffen nur das eigene. Alle Anmeldungen überstehen einen Neustart bis zur Sitzungsdauer. Neue Karte „Angemeldete Geräte“ in den Einstellungen mit Fernabmeldung und Code für ein weiteres Gerät.
- LilChat: Alle Geräte teilen sich dieselben Agenten. Wer einen Chat mitten in der Antwort öffnet, bekommt den bisherigen Stand und den Rest live. Je Chat läuft ein Auftrag, insgesamt bis zu vier gleichzeitig. Von mehreren Antworten auf eine Rückfrage gilt genau die erste. Neuladen bricht keinen Auftrag mehr ab, 30 Sekunden ohne Browser schon. Meldet sich ein Gerät ab, arbeitet sein Auftrag weiter, solange ein anderes angemeldet ist.
- Terminal: Eine Sitzung ist auf mehreren Geräten zugleich offen, alle sehen dieselbe Ausgabe und dürfen tippen. Das zuletzt benutzte Gerät bestimmt die Größe, die anderen zeigen dasselbe Raster verkleinert. Ein hängendes Gerät bremst die anderen nicht. Sitzungen laufen weiter, solange ein Gerät desselben Linux-Benutzers angemeldet ist.
- Sicherheit: Als Anmeldung am Terminal zählt erst das von SSH angenommene Passwort, erkennbar am `LocalCommand` des eigenen `ssh`-Prozesses. Vorher sieht ein Gerät nur seine Passwortabfrage und kann anders als bisher weder das Protokoll lesen noch die Dauer ändern. Fremde Passwortabfragen und Sitzungen anderer Linux-Benutzer bleiben unsichtbar, und eine Konsolen-Anmeldung gilt nur für den SSH-Server, der das Passwort geprüft hat. Das Token wechselt bei jedem Zuwachs an Rechten. Solange Agenten laufen, liegt weiterhin kein Code auf der Festplatte, der Code für ein weiteres Gerät steht nur im Arbeitsspeicher (einmalig, zehn Minuten).
- Dashboard: Die KI-Nutzung zeigt je Anbieter den Wochenwert, bei OpenRouter den Betrag der Woche. Ohne Wochenwert steht der vorhandene Wert unter seinem Namen mit dem Zusatz „kein Wochenwert“.
- Ein unabhängiges Review vor dem Commit fand sieben Fehler, alle behoben und mit Tests abgesichert. Die zwei schwersten: Mit einem untergeschobenen Cookie hätte sich ein fremdes Terminal von selbst mit der Passwortabfrage eines Angreifers verbunden, und ohne Anmeldung ließ sich der Arbeitsspeicher füllen. Auch eine alte Codex-Rückfrage kann nach einem Neustart der Agenten keinen neuen Befehl mehr erlauben.
- Nicht neustartfest: Laufende SSH-Verbindungen und Aufträge der Agenten enden mit dem Dienst, weil sie ihm gehören. Die Geräte bleiben angemeldet, Chats samt Verlauf erhalten. Reine Terminal-Anmeldungen aus v1.8.8 gelten nicht weiter, ihr Passwort wurde nie geprüft.
- Geprüft: gofmt, go vet, go test, go test -race, go build (Go 1.27.5). Headless-Chrome auf freiem Port mit isoliertem `HOME` und zwei bis drei getrennten Profilen gleichzeitig: LilChat mit echtem OpenCode und nachgestelltem Anbieter, Terminal mit echter SSH-Passwortanmeldung an einem Testserver im Container, dazu Token-Wechsel, Fernabmeldung, Dienst-Neustart, HTTPS, nur LilChat, nur Terminal und der Umstieg von v1.8.8 und zurück. Codex, Claude und agy mit günstigen Modellen in je zwei Chats gleichzeitig, Testsitzungen gelöscht. 390, 834 und 1440 px in Hell und Dunkel, Demo in acht Sprachen und 14 Breiten ab 320 px, Konsole fehlerfrei. Unveränderte Ansichten der Demo pixelgleich mit v1.8.8.
- Offen: Firefox, Safari und echte Mobilgeräte. Sehr selten kann eine verspätete Statusantwort beim Anmelden das neue Cookie überschreiben, dann ist eine zweite Anmeldung nötig. Kein Push, Tag oder Deployment.
