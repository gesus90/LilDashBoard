# Installation

[Documentation](README.md) · [Build](#build) · [Run](#run) · [Service](#run-as-a-service) · [Update](#update) · [HTTPS](#https) · [Your services](#add-your-services) · [Uninstall](#uninstall) · [Tested on](#tested-on)

## Build

You need Linux and [Go](https://go.dev/dl/) 1.25 or newer. Go downloads the three pinned libraries in `go.mod`. The browser assets are included in the repository.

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

Open `http://<server-ip>:6067` in the browser. Use `-addr` for a different port or address, for example `-addr :8080`. All start options are in [Options](options.md).

Use the IP address rather than a host name. With a name, shared settings, the web terminal and LilChat stay blocked until you allow it with [`-terminal-host`](security.md#direct-private-connections).

Root is not needed. Run LilDashBoard as your normal user.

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

Add start options to `ExecStart` with full paths (`%h` is your home directory), then run `systemctl --user daemon-reload` and `systemctl --user restart lildashboard`. LilChat needs [a few more lines](lilchat.md#as-a-service).

The log shows the address and any problems:

```bash
journalctl --user -u lildashboard
```

## Update

Run this in the project folder:

```bash
git pull
go build -o lildashboard .
install lildashboard ~/.local/bin/
systemctl --user restart lildashboard
```

A restart ends running terminal sessions and LilChat requests. Your devices stay signed in.

Browsers that used only the web terminal up to v1.8.8 have to sign in once more. Reload pages that were open during the update.

Up to v1.8.5, LilDashBoard could check drive firmware online. Start commands with `-firmware` still work, the option is ignored. You can delete the old cache `~/.cache/lildashboard/lvfs.json`.

## HTTPS

Pass a certificate and its key as PEM files, always both:

```bash
./lildashboard -cert server.crt -key server.key
```

The files are read at startup, so restart LilDashBoard after renewing the certificate. Use HTTPS or a direct Tailscale connection for the [web terminal](terminal.md) and [LilChat](lilchat.md). A reverse proxy is no replacement: both [refuse forwarded requests](security.md#direct-private-connections).

## Add your services

LilDashBoard can show whether your own web services respond. Create a file `services.json`:

```json
[
  { "name": "Nextcloud", "url": "https://cloud.example.lan" },
  { "name": "Pi-hole", "url": "http://pihole.example.lan/admin" }
]
```

```bash
./lildashboard -services services.json
```

| Field | Meaning |
|---|---|
| `name` | Name on the dashboard |
| `url` | Opens when you click the service. Everyone on the page can see it, so it must not contain credentials |
| `check` | Optional address to test instead of `url`. It stays on the server |

Every 30 seconds LilDashBoard requests the address and waits up to five seconds. Redirects and login pages (401 and 403) count as running. An invalid certificate counts as an error, so use an `http://` address in `check` for self-signed certificates if the service offers one.

Restart LilDashBoard after changing the file. In a service, use for example `ExecStart=%h/.local/bin/lildashboard -services %h/services.json`.

## Uninstall

```bash
systemctl --user disable --now lildashboard
rm ~/.config/systemd/user/lildashboard.service ~/.local/bin/lildashboard
systemctl --user daemon-reload
```

Settings, keys and LilChat data remain in the [folders listed here](options.md#files). If you installed a root helper, follow its own instructions: [SMART timer](../contrib/smart/README.md#uninstall), [RAM timings](../contrib/spd/README.md#uninstall).

## Tested on

LilDashBoard v1.3.0 ran in Docker on Debian 13, Ubuntu 26.04 LTS, Fedora 45, Rocky Linux 10.3, openSUSE Tumbleweed and Alpine 3.25 (native amd64 and emulated arm64 with QEMU), and on Arch Linux on amd64.

Containers share the host kernel. Hardware readings depend on what the host exposes through `/proc` and `/sys`.
