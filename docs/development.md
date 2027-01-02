# Development

[Documentation](README.md) · [Code layout](#code-layout) · [Checks](#checks) · [Translations](#translations) · [Demo](#demo) · [Version](#version) · [Licenses](#licenses)

LilDashBoard is one Go program without a separate frontend build. Everything the browser needs is embedded in the binary. Comments in the code are in German.

## Code layout

| Path | Content |
|---|---|
| `main.go` | Start options |
| `collect.go`, `services.go`, `usage.go` | Measurements, your own services, AI usage |
| `server.go`, `files.go` | Routes and compression of the HTTP server, private files and strict JSON |
| `page.go`, `dotfont.go`, `web/` | The page with its HTML, CSS and JavaScript, logos and dot font |
| `hardware.go`, `processes.go` | System and process views |
| `drives.go`, `raid.go`, `filetypes.go` | Drives, Linux RAID and file types |
| `settings.go`, `auth.go`, `devices.go`, `audit.go` | Shared settings, logins, signed-in devices, activity log |
| `terminal.go`, `terminal_session.go`, `terminal_ui.go`, `terminal/` | Web terminal with xterm.js, sessions shared between browsers |
| `chat.go`, `chat_hub.go`, `chat_models.go`, `chat_session.go`, `chat_ui.go`, `chat/` | LilChat: logins, connected browsers, model formatting, chats and interface |
| `chat_system.go`, `chat_stores.go` | All sessions on the system: listing, locks and deletion, and where each agent keeps them |
| `chat_files.go`, `chat_thumbnail.go`, `chat_input.go`, `chat_output.go` | Private storage, transfers, agent inputs and files in replies |
| `agent.go`, `opencode.go`, `codex.go`, `claude.go`, `agy.go`, `agy_acp.go` | LilChat agents |
| `demo.go`, `web/demo.js` | Static demo |
| `lang.go`, `lang/`, `fonts/` | Translations, dot characters, icons and provider logos |
| `contrib/smart/`, `contrib/spd/`, `internal/` | Optional root helpers and the code they share with the server |
| `DONE.md` | Work log |

At startup, `page.go` puts the page together from `web/`, `chat/` and `terminal/`. Names like `/*chip*/` in these files are placeholders for icons, logos, fonts and data. Comments and indentation are left out of the delivered page.

### Themes

The existing `theme` setting selects `light`, `dark` or `system`. The independent `design` setting selects `classic`, `gravity` or `synchro`. Older settings files open in Classic. The direct page includes the saved choices on the HTML element so the browser can apply them before the first paint. The static demo uses the same controls and keeps changes in memory.

`web/themes.css` contains the shared theme controls and Gravity styles. `web/synchro.css` and `web/synchro.js` define the Synchro layout, icons, gauges and charts. `DESIGNS` in `web/base.js` ties the names to the canvas drawing functions in `web/draw.js`. Charts, previews and the terminal read their colors from CSS. When comparing Classic or Gravity with an earlier build, use the same demo time, language, viewport and device pixel ratio.

The Synchro time selector reads the existing `history` in `/api/status`. The client selects server buckets by timestamp and averages the available values in each display column. Empty columns break the curve. The highlighted endpoint shows the latest reading from the same snapshot as the legend. `TestSynchroHistory` checks the chart code against `buildHistory` output when Node.js is available.

## Checks

```bash
gofmt -l .
go vet ./...
go test ./...
go test -race ./...
go build -o lildashboard .
```

`gofmt -l .` must print nothing.

To try a build next to a running service, use another port and home directory. Otherwise both share settings and logins:

```bash
HOME=$(mktemp -d) ./lildashboard -addr 127.0.0.1:6068
```

## Translations

Each language is a file `lang/<code>.json`, and all files have the same keys. `{name}` is a placeholder. In `one|many`, the form before the `|` is for exactly one.

After changing Chinese or Japanese texts, `go test` tells you if characters are missing in the dot font. To add them, download the 12px proportional BDF files from the [Fusion Pixel Font releases](https://github.com/TakWolf/fusion-pixel-font/releases), unpack them and run:

```bash
go run fonts/update.go <folder>
```

## Demo

```bash
./lildashboard -demo demo
```

This writes a static demo to the folder `demo`. It runs on any web host, or directly from the disk, and loops an invented three-minute recording. The three Synchro ranges replay that same recording up to the current frame. The [live demo](https://lildashboard-demo.pages.dev/) is made this way.

Type `help` in the simulated terminal to see its nine commands. LilChat simulates conversations, attachments and tool requests of all agents. Its attachment button uses a sample file. Everything runs in the browser. The demo reads no server data, opens no connections and saves no preferences.

The screenshots in `docs/images/` show the demo. Never use pictures of a real server.

## Version

The version is in `main.go` and in the badge of the [project page](../README.md). You can override it in a build with `-ldflags "-X main.version=1.2.3"`.

## Licenses

LilDashBoard is released under the [MIT License](../LICENSE). These parts keep their own licenses:

- The Chinese and Japanese characters are a subset of [Fusion Pixel Font](https://github.com/TakWolf/fusion-pixel-font), licensed under the [SIL Open Font License 1.1](../fonts/OFL.txt).
- The folder [licenses/](../licenses/) covers [creack/pty](https://github.com/creack/pty), [gorilla/websocket](https://github.com/gorilla/websocket), [golang.org/x/image](https://pkg.go.dev/golang.org/x/image) and the bundled [xterm.js](https://github.com/xtermjs/xterm.js) packages (`@xterm/xterm` 6.0.0 and `@xterm/addon-fit` 0.11.0).

Include `licenses/` when you distribute binaries.
