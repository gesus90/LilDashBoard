# LilDashBoard

Kleines Server-Dashboard für Linux: ein Programm, eine Webseite für Desktop, Tablet und Handy. Alles steckt in `main.go`, ohne Abhängigkeiten außer der Go-Standardbibliothek und ohne Dateien aus dem Netz.

Angezeigt werden CPU, RAM, Speicher je Dateisystem, Temperatur, Netzwerk, Disk-I/O, Uptime, Load, Prozesse, laufende Container und auf Wunsch eigene Dienste. Eine zweite Ansicht, „KI-Usage“, zeigt Verbrauch und Reset von agy (Gemini), Codex, Claude und OpenRouter. Was das System nicht hergibt, erscheint als „—“.

Die Oberfläche besteht aus Punkten in mehreren Tiefenschichten. Bei CPU, RAM, Speicher und Temperatur folgt die Farbe stufenlos der Auslastung: grün, gelb, orange, rot. 0 bis 100 °C entsprechen dabei 0 bis 100 %.

## Starten

```sh
go build -o lildashboard .
./lildashboard
```

Danach ist die Seite unter `http://<server>:6067` im ganzen Netz erreichbar.

| Option | Standard | Bedeutung |
|---|---|---|
| `-addr` | `:6067` | Adresse und Port, z. B. `:8080` oder `127.0.0.1:6067` |
| `-services` | – | JSON-Datei mit Diensten |
| `-cert`, `-key` | – | TLS-Zertifikat und Schlüssel (PEM), nur zusammen; schaltet auf HTTPS um |
| `-agy`, `-codex` | `agy`, `codex` | Programme für die KI-Usage, Name oder Pfad |
| `-claude` | `~/.claude/.credentials.json` | Anmeldung von Claude Code, wird nur gelesen |
| `-openrouter` | `~/.config/lildashboard/openrouter.key` | Datei mit dem OpenRouter-Key |
| `-version` | – | Version ausgeben und beenden |

## Versioning

LilDashBoard folgt [SemVer](https://semver.org/lang/de/); Releases sind Git-Tags im Format `vX.Y.Z`. Die Version steht in `main.go`, erscheint im Dashboard neben „Overview“ und lässt sich beim Bauen überschreiben:

```sh
go build -ldflags "-X main.version=1.2.3" -o lildashboard .
```

## Dienste

```sh
./lildashboard -services services.json
```

```json
[
  { "name": "Nextcloud", "url": "https://cloud.example.lan" },
  {
    "name": "Pi-hole",
    "url": "http://pihole.example.lan/admin",
    "check": "http://192.168.1.2/admin/login"
  }
]
```

- `name`: Beschriftung der Kachel
- `url`: Ziel beim Anklicken, `http` oder `https`
- `check` (optional): Adresse für die Prüfung, falls sie von `url` abweicht. Sie wird nicht an den Browser geschickt.

Der Server ruft jede Adresse alle 30 Sekunden per GET ab. Als „Running“ gilt eine Antwort mit Status 2xx, 3xx, 401 oder 403. Weiterleitungen werden nicht verfolgt. Die Punktgrafik zeigt die Antwortzeiten, „58/60 ok“ zählt die erfolgreichen Prüfungen der letzten Stunde. Bei selbstsignierten Zertifikaten erscheint „TLS-Fehler“; dann hilft eine `http`-Adresse in `check`. Änderungen an der Datei gelten nach einem Neustart.

## KI-Usage

| Anbieter | Quelle | Angezeigt |
|---|---|---|
| agy | `agy usage`, nur Gemini | 5 Stunden, Woche |
| Codex | `codex app-server`, `account/rateLimits/read` | die Fenster, die Codex meldet |
| Claude | dieselbe Adresse wie `/usage` in Claude Code | 5 Stunden, 7 Tage |
| OpenRouter | `GET /api/v1/key` | Ausgaben in USD, Limit, falls gesetzt |

- **Abfrage:** alle 5 Minuten im Hintergrund, egal wie oft die Seite offen ist. Es läuft kein Modell, die Abfragen verbrauchen also kein Kontingent. Fällt eine Quelle kurz aus, bleiben die letzten Werte bis zu eine Stunde mit ihrer Uhrzeit stehen.
- **Einrichten:** Programme sucht LilDashBoard im `PATH`, in `~/.local/bin`, `/usr/local/bin` und bei nvm. Die vier Optionen gibt es auch als Umgebungsvariablen `LILDASHBOARD_AGY`, `LILDASHBOARD_CODEX`, `LILDASHBOARD_CLAUDE` und `LILDASHBOARD_OPENROUTER`. Der Wert `off` schaltet einen Anbieter ab; sind alle aus, verschwindet die Ansicht.
- **Claude:** LilDashBoard erneuert die Anmeldung nie. Steht dort „Anmeldung abgelaufen“, genügt es, Claude Code einmal zu benutzen.
- **OpenRouter:** Der Key gehört allein in die Datei, am besten mit `chmod 600`. Tag, Woche und Monat beginnen dort um 0 Uhr UTC.

## Gut zu wissen

- **Verlauf:** Vorn steht die CPU, dahinter der RAM. Der Verlauf liegt nur im Arbeitsspeicher und beginnt beim Start. Der gezeigte Zeitraum wächst von 4 Minuten auf bis zu eine Stunde.
- **Container:** Gezählt wird über den Docker- oder Podman-Socket. Dafür braucht der Benutzer Zugriff auf den Socket, bei Docker also meist die Gruppe `docker`. Diese Gruppe entspricht praktisch Root-Rechten.
- **Speicher:** Gezeigt werden Dateisysteme auf lokalen Blockgeräten. Netzlaufwerke und ZFS fehlen.
- **Netzwerk:** Gezählt werden nur physische Schnittstellen, sonst die der Standardroute.
- **Netzwerk und Disk-I/O:** Beide Wellen teilen sich eine Skala. Den Messwert zeigen die großen Punkte vorn, die feinen dahinter sind nur Tiefenwirkung. Genaue Werte stehen oben rechts und beim Überfahren.
- **Schrift:** Die ganze Oberfläche nutzt eine eigene Punktschrift. Zeichen und Icons stehen als Punktraster in `main.go` (`dotChars`, `dotAccents`, `dotIcons`), das Programm baut daraus beim Start eine Webfont. Die Icons haben alle 11 × 11 Punkte, die Anbieterlogos (`dotLogos`) 24 × 24. Enthalten sind lateinische Buchstaben samt Umlauten und Akzenten, Ziffern und Satzzeichen. Andere Schriftsysteme und Emojis in Dienstnamen zeigt der Browser in seiner Systemschrift.

## Sicherheit

Die Seite hat keine Anmeldung. Wer sie erreicht, sieht Hostname, Einhängepunkte, Auslastung, die Dienste samt Adressen und den Verbrauch der KI-Anbieter (nur Prozente, Beträge und Zeiten, keine Konten oder Keys). Sie gehört deshalb nur ins eigene Netz. Es gibt ausschließlich zwei lesende Endpunkte (`/` und `/api/status`), keine Befehle und keine vom Browser wählbaren Prüfziele.
