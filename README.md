# LilDashBoard

Kleines Server-Dashboard für Linux: ein Programm, eine Webseite für Desktop, Tablet und Handy. Alles steckt in `main.go`, ohne Abhängigkeiten außer der Go-Standardbibliothek und ohne Dateien aus dem Netz.

Angezeigt werden CPU, RAM, Speicher je Dateisystem, Temperatur, Netzwerk, Disk-I/O, Uptime, Load, Prozesse, laufende Container und auf Wunsch eigene Dienste. Was das System nicht hergibt, erscheint als „—“.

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

## Gut zu wissen

- **Verlauf:** Vorn steht die CPU, dahinter der RAM. Der Verlauf liegt nur im Arbeitsspeicher und beginnt beim Start. Der gezeigte Zeitraum wächst von 4 Minuten auf bis zu eine Stunde.
- **Container:** Gezählt wird über den Docker- oder Podman-Socket. Dafür braucht der Benutzer Zugriff auf den Socket, bei Docker also meist die Gruppe `docker`. Diese Gruppe entspricht praktisch Root-Rechten.
- **Speicher:** Gezeigt werden Dateisysteme auf lokalen Blockgeräten. Netzlaufwerke und ZFS fehlen.
- **Netzwerk:** Gezählt werden nur physische Schnittstellen, sonst die der Standardroute.
- **Netzwerk und Disk-I/O:** Beide Wellen teilen sich eine Skala. Den Messwert zeigen die großen Punkte vorn, die feinen dahinter sind nur Tiefenwirkung. Genaue Werte stehen oben rechts und beim Überfahren.
- **Schrift:** Die ganze Oberfläche nutzt eine eigene Punktschrift. Zeichen und Icons stehen als Punktraster in `main.go` (`dotChars`, `dotAccents`, `dotIcons`), das Programm baut daraus beim Start eine Webfont. Enthalten sind lateinische Buchstaben samt Umlauten und Akzenten, Ziffern und Satzzeichen. Andere Schriftsysteme und Emojis in Dienstnamen zeigt der Browser in seiner Systemschrift.

## Sicherheit

Die Seite hat keine Anmeldung. Wer sie erreicht, sieht Hostname, Einhängepunkte, Auslastung und die Dienste samt Adressen. Sie gehört deshalb nur ins eigene Netz. Es gibt ausschließlich zwei lesende Endpunkte (`/` und `/api/status`), keine Befehle und keine vom Browser wählbaren Prüfziele.
