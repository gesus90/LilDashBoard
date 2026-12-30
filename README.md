![LilDashBoard: your Linux server at a glance](brand/lildashboard-banner.svg)

# LilDashBoard

![Version: v1.2.1](https://img.shields.io/badge/Version-v1.2.1-178260?style=flat)
![Go 1.22+](https://img.shields.io/badge/Go-1.22%2B-00add8?style=flat)
![Platform: Linux](https://img.shields.io/badge/Platform-Linux-0f5c43?style=flat)
![Dependencies: none](https://img.shields.io/badge/Dependencies-none-2ed573?style=flat)
![UI: German](https://img.shields.io/badge/UI-German-4b5d86?style=flat)

LilDashBoard is a small dashboard for your Linux server. It is a single program that serves one web page for desktop, tablet and phone.

- CPU, RAM, disks, temperature, network and uptime
- Status of your own services
- AI usage of Codex, Claude, Gemini and OpenRouter
- Light and dark theme

## Build

You need [Go](https://go.dev/dl/) 1.22 or newer.

```bash
git clone https://github.com/gesus90/LilDashBoard.git
cd LilDashBoard
go build -o lildashboard .
```

Building for another machine, for example a Raspberry Pi with a 64-bit system:

```bash
GOOS=linux GOARCH=arm64 go build -o lildashboard .
```

## Run

```bash
./lildashboard
```

Open `http://<your-server>:6067` in the browser. That's it.

> [!WARNING]
> There is no login. Anyone who can reach the page can see your server data. Use it only in your home network or VPN.

## Run as a service

This starts LilDashBoard automatically with systemd. Run it inside the project folder:

```bash
mkdir -p ~/.local/bin ~/.config/systemd/user
install lildashboard ~/.local/bin/

cat > ~/.config/systemd/user/lildashboard.service <<'UNIT'
[Unit]
Description=LilDashBoard

[Service]
ExecStart=%h/.local/bin/lildashboard
Restart=on-failure

[Install]
WantedBy=default.target
UNIT

systemctl --user daemon-reload
systemctl --user enable --now lildashboard
loginctl enable-linger
```

The last line keeps it running after you log out.

To update:

```bash
git pull
go build -o lildashboard .
install lildashboard ~/.local/bin/
systemctl --user restart lildashboard
```

## Add your services

Create a file `services.json`:

```json
[
  { "name": "Nextcloud", "url": "https://cloud.example.lan" },
  { "name": "Pi-hole", "url": "http://pihole.example.lan/admin" }
]
```

```bash
./lildashboard -services services.json
```

`url` opens when you click the service. If a different address should be tested, add it as `"check"`. Restart LilDashBoard after changing the file.

When it runs as a service, put the full path into `ExecStart`, for example `ExecStart=%h/.local/bin/lildashboard -services %h/services.json`. Then run `systemctl --user daemon-reload` and restart it.

## AI usage

LilDashBoard uses the logins that already exist on your server. Set up only what you use:

| Provider | What you need |
|---|---|
| Codex | `codex` installed and signed in |
| Claude | Claude Code installed and signed in |
| Gemini | `agy` (Antigravity CLI) installed and signed in |
| OpenRouter | your API key in `~/.config/lildashboard/openrouter.key` (`chmod 600`) |

Turn a provider off with `off`, for example `-codex off`. Values a provider does not report show as `—`.

## Options

| Option | Default | Meaning |
|---|---|---|
| `-addr` | `:6067` | Address and port, for example `:8080` |
| `-services` | none | File with your services |
| `-cert`, `-key` | none | TLS certificate and key (PEM) for HTTPS, always both |
| `-agy`, `-codex` | `agy`, `codex` | Name or path of the program |
| `-claude` | `~/.claude/.credentials.json` | Claude Code login, read only |
| `-openrouter` | `~/.config/lildashboard/openrouter.key` | File with your OpenRouter key |
| `-version` | none | Print the version and exit |
