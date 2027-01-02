![LilDashBoard: your Linux server at a glance](brand/lildashboard-banner.svg)

# LilDashBoard

**[Live demo](https://lildashboard-demo.pages.dev/)** · **[Documentation](docs/README.md)**

![Version: v1.10.1](https://img.shields.io/badge/Version-v1.10.1-178260?style=flat)
![Go 1.25+](https://img.shields.io/badge/Go-1.25%2B-00add8?style=flat)
![Platform: Linux](https://img.shields.io/badge/Platform-Linux-0f5c43?style=flat)
![Go dependencies: 3](https://img.shields.io/badge/Go_dependencies-3-2ed573?style=flat)
![UI: 8 languages](https://img.shields.io/badge/UI-8_languages-4b5d86?style=flat)

LilDashBoard is a small dashboard for your Linux server. It is a single program that serves one web page for desktop, tablet and phone. It runs without root.

<picture>
  <source media="(prefers-color-scheme: light)" srcset="docs/images/dashboard-light.png">
  <img alt="Dashboard with CPU, RAM, disks, temperature, network and storage, showing made-up demo values" src="docs/images/dashboard-dark.png">
</picture>

## Features

- **[Dashboard](docs/dashboard.md):** CPU, RAM, disks, temperature, network, uptime and the status of your own services
- **[System](docs/dashboard.md#system):** load, clock and temperature per core, RAM breakdown, modules and timings
- **[Processes](docs/dashboard.md#processes):** sortable and searchable, read only
- **[Drives](docs/dashboard.md#drives):** Linux RAID, SMART health, temperature, wear and space per file type
- **[AI usage](docs/dashboard.md#ai-usage):** limits and spending of Codex, Claude, Gemini, Z.AI and OpenRouter
- **[Web terminal](docs/terminal.md)** (optional): local SSH login in the browser
- **[LilChat](docs/lilchat.md)** (optional): chat and exchange files with OpenCode, Codex, Claude Code and Antigravity (agy), with tool approvals
- Chats and terminal sessions shared live between all your [signed-in devices](docs/security.md#logins-and-devices)
- Three [themes](docs/dashboard.md#settings) with light, dark and system modes, eight languages

## Install and run

You need Linux and [Go](https://go.dev/dl/) 1.25 or newer.

```bash
git clone https://github.com/gesus90/LilDashBoard.git
cd LilDashBoard
go build -o lildashboard .
./lildashboard
```

Open `http://<server-ip>:6067` in the browser. That's it.

To start it automatically, [run it as a service](docs/installation.md#run-as-a-service). To show your own services, [add a small JSON file](docs/installation.md#add-your-services). `./lildashboard -h` lists all [options](docs/options.md).

## Security

> [!WARNING]
> The dashboard has no login. Anyone who can reach the page can see your server data, including process names and users. On your private network they can also change the shared language and appearance. Use it only on a trusted network or VPN and never publish the port.

The web terminal and LilChat are off by default and have their own logins. Both give access to a user account on the server, so use them only over HTTPS or a direct Tailscale connection. Read [Security and privacy](docs/security.md) first.

## Documentation

| Page | Content |
|---|---|
| [Installation](docs/installation.md) | Build, service, updates, HTTPS, your own services |
| [Dashboard](docs/dashboard.md) | All views, where the values come from, settings |
| [Web terminal](docs/terminal.md) | Requirements, sessions, keys |
| [LilChat](docs/lilchat.md) | Setup, agents and their approvals |
| [Security and privacy](docs/security.md) | Access rules, logins and devices, activity log, outgoing connections |
| [Options](docs/options.md) | Start options, environment variables, files |
| [Development](docs/development.md) | Code layout, tests, translations, demo |

Optional helpers that run as root: [SMART timer](contrib/smart/README.md) and [RAM timings](contrib/spd/README.md).

## License

[MIT](LICENSE). Bundled fonts and libraries keep [their own licenses](docs/development.md#licenses).
