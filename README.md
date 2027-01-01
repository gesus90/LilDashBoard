![LilDashBoard: your Linux server at a glance](brand/lildashboard-banner.svg)

# LilDashBoard

**[Live demo](https://lildashboard-demo.pages.dev/)** · made-up values, no real server

![Version: v1.8.5](https://img.shields.io/badge/Version-v1.8.5-178260?style=flat)
![Go 1.25+](https://img.shields.io/badge/Go-1.25%2B-00add8?style=flat)
![Platform: Linux](https://img.shields.io/badge/Platform-Linux-0f5c43?style=flat)
![Go dependencies: 3](https://img.shields.io/badge/Go_dependencies-3-2ed573?style=flat)
![UI: 8 languages](https://img.shields.io/badge/UI-8_languages-4b5d86?style=flat)

LilDashBoard is a small dashboard for your Linux server. It is a single program that serves one web page for desktop, tablet and phone.

- CPU, RAM, disks, temperature, network and uptime
- System view: load, clock and temperature per core, CPU details, RAM breakdown, modules and timings
- Process view: all processes with CPU, RAM, status, threads and uptime, sortable and searchable
- Linux RAID groups and individual drives with SMART health, sector counts, temperature, wear and firmware
- Space per file type on each drive: media, programs, archives, source code, documents and databases
- Status of your own services
- Optional web terminal with a local SSH login
- LilChat with OpenCode, Codex, Claude Code and agy, live model selection and tool approvals
- AI usage of Codex, Claude, Gemini, Z.AI and OpenRouter
- Light and dark theme
- Eight languages

## Tested on

LilDashBoard v1.3.0 ran in Docker on Debian 13, Ubuntu 26.04 LTS, Fedora 45, Rocky Linux 10.3, openSUSE Tumbleweed and Alpine 3.25 (native amd64 and emulated arm64 with QEMU). We also tested Arch Linux on amd64.

Containers share the host kernel. Hardware readings depend on what the host exposes through `/proc` and `/sys`.

## Build

You need [Go](https://go.dev/dl/) 1.25 or newer. Go downloads the pinned libraries in `go.mod`. The browser assets are included in the repository.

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

If an update is slow or fails, a yellow dot marks the delay. After 15 seconds without a successful update, the dashboard dims the readings and shows their age. It checks again as soon as you return to the tab or reconnect.

> [!WARNING]
> The dashboard itself has no login. Anyone who can reach the page can see your server data, including process names, users and the space per file type, run a firmware check and change the shared schedule. Use it only on a trusted network or VPN.

## Web terminal

The terminal is off by default. Start with `-terminal` on a trusted private network. You need OpenSSH with password login on IPv4 loopback, a readable public host key and a PTY. Enter your Linux username, then type your password at the SSH prompt. SSH verifies the host key and handles login. LilDashBoard relays the bytes without storing, checking or logging passwords. Your account's usual `sudo` rules apply.

> [!WARNING]
> HTTP sends passwords and commands in plain text over the LAN. Use HTTPS (`-cert` and `-key`) or a direct Tailscale connection. Keep the port private. Never publish it through a proxy or tunnel. Requests with forwarding or Cloudflare headers are blocked, but a relay that removes every sign of forwarding can look local.

Connect directly to the listening IP or use `localhost` on the server. Only loopback, private addresses and the [shared address range used by Tailscale](https://tailscale.com/docs/concepts/tailscale-ip-addresses) qualify. SSH sees a local connection, so check your loopback login policy. The limit is two sessions per address and four in total. Each start permits one password attempt. Five starts per address and 30 total are allowed in five minutes, including successful logins.

Use Ctrl+Shift+C/V or the clipboard buttons. The buttons may need HTTPS and browser permission. On touchscreens, tap Ctrl before a letter. Reloading, switching views, closing the browser or dropping the connection keeps the SSH session running server-side with a bounded output buffer (512 KiB in RAM), and the logged-in browser reconnects automatically. Active and detached sessions stay visible and can be ended individually; logout ends all of them. They share LilChat's configurable sliding session duration (default 5 days, 1–365 days or `0` for unlimited). A service restart ends SSH sessions, so you have to enter your password again.

## LilChat

LilChat appears in the navigation even when disabled. To enable it, install [OpenCode](https://opencode.ai/), [Codex](https://developers.openai.com/codex/cli/), [Claude Code](https://code.claude.com/docs/) or [Antigravity CLI](https://antigravity.google/docs/ide/extensions/acp/) on the server and start `./lildashboard -chat` in the directory you want to work in. One of them is enough. The model picker says why a provider is missing. Use HTTPS or Tailscale. The terminal's direct network, host, origin and login attempt restrictions apply. As the dashboard user, read the single-use code locally or over SSH with `cat ~/.local/share/lildashboard/chat/login` and enter it in LilChat.

**The agents run with the dashboard user's permissions.** Only approve commands and file access you trust. YOLO is off by default and applies to one message. It answers the same approval requests automatically and never turns them off in the CLI. The selected provider receives your prompt and may receive file contents and tool output. One chat connection is allowed at a time. After signing in with the single-use code, a random token stored server-side only as a SHA-256 hash (`~/.local/share/lildashboard/auth/sessions.json`, mode `0600`) keeps your login in an `HttpOnly`, `SameSite=Strict` cookie (`Secure` over HTTPS). It survives reloads, view switches, browser restarts and service restarts until you disconnect/log out or it expires. The sliding duration is configurable while signed in (default 5 days, 1–365 days or `0` for unlimited); shortening applies immediately. Closing a tab stops running agent processes while keeping the login valid. Disconnecting revokes the token server-side, ends linked SSH sessions and renews the one-time code.

Choose a model below the message box. Models and effort levels come from the CLIs. The provider and model appear above the session list, or in the chat header on smaller screens. Opening a session restores its saved selection. A session stays with its agent, so picking a model of another agent starts a new chat. If the saved model is missing or unavailable, choose a model before sending. When a provider reports a limit, an outage or a retired model, LilChat says so and shows the time of the next attempt.

- **OpenCode** runs as a password-protected loopback `opencode serve` with its own data per working directory under `~/.local/share/lildashboard/chat/`. It offers the free models of OpenCode Zen without an account, plus OpenRouter and Z.AI Coding Plan. The last two use the existing key files below via the child environment. Free models are listed first. Your own OpenCode configuration, `~/.opencode` and login are left alone. OpenCode does not ask about shell commands without a program, such as `> file`, so LilChat refuses them. If other settings, for example in `/etc/opencode`, would skip approvals, OpenCode stays off in LilChat.
- **Codex** runs as `codex app-server` with your existing Codex login. Every command and file change asks first. Approved commands stay in the Codex sandbox, which can write to the working directory but has no network access and cannot read the login files. Codex may ask to run a command outside it. Web search, MCP servers, hooks, plugins, subagents and project instructions are off. If you have your own rules in `~/.codex/rules`, Codex stays off in LilChat because they could skip approvals. Sessions are stored with your other Codex sessions.
- **Claude Code** runs as `claude -p` with your existing login and a private configuration folder per working directory. Every tool call asks first, including reading files. Approved commands have no sandbox. Your settings, MCP servers, hooks, plugins and `CLAUDE.md` are not loaded, and subagents are off.
- **agy** uses `agy acp` with a private profile per working directory and a link to your existing Google login. Models and effort levels come from `agy models`. The lowest available effort is preselected. Strict permissions ask even for reads. Approved commands may run outside the sandbox. Slash commands are disabled. Project hooks, plugins or MCP configurations keep agy off in LilChat.

LilChat only lists, changes and deletes the sessions it created itself. Titles, pins and the archive for Codex, Claude and agy exist only in LilChat. Codex keeps a session until its forks are deleted. Tested with OpenCode 1.19.5, Codex 0.180.0, Claude Code 2.1.322 and agy 1.6.7.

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

## System view

Everything is read without root from `/proc`, `/sys` and the udev database. What your server does not report shows as `—`:

- Temperature per core needs the Intel `coretemp` sensor. AMD, ARM and most virtual machines report no temperature per core.
- RAM modules come from the firmware tables that udev reads at boot. They are often missing in virtual machines and containers. Mixed modules show every value, for example `5600 / 4800 MT/s`.
- RAM voltage is often missing: udev rounds both 1.1 V and 1.2 V to `1`, so LilDashBoard shows `—` instead.
- Channels are counted only if the firmware names them.
- RAM timings need an [optional helper](contrib/spd/) that runs as root. It reads the active timings from the memory controller of some Intel CPUs through `/dev/mem`, or the JEDEC profile stored in the modules. The page labels them “active” or “SPD profile”. Read the security notes before installing it.

Serial numbers, asset tags and part numbers of the modules are never sent to the browser.

## Process view

Like a task manager, but read only: LilDashBoard cannot stop or change a process.

- CPU is the share of the whole CPU: 100% means all CPU threads are busy, one busy thread out of 16 shows as 6.3%. `top` counts per thread and would show 100% there.
- RAM is the resident memory (RSS). It includes shared memory, so the sum can be higher than the RAM in use.
- Only the short process name (up to 15 characters, longer for kernel threads) and the user are sent to the browser. Command lines, environment, paths and open files are never read.
- Processes are only measured while someone has the view open.

If your system hides the processes of other users (`hidepid`), they are missing or show as `—`.

## Drives

**Drives** groups disks by Linux md array. Expand an array for its members or a disk for its measurements and their age. The dashboard links to warnings about degraded arrays, rebuilds, failed SMART checks, sector errors and temperatures of 55 °C or higher.

Both views share a one-minute cache. The unprivileged server reads sysfs, `/proc/mdstat`, udev and matching smartd attribute logs. It never opens disk devices. Serial numbers stay on the server.

For the SATA health verdict, including SATA behind a SAS HBA, install the [optional SMART timer](contrib/smart/). Attribute logs alone can supply sector counts. Missing measurements show as `—`. Check the age of the last reading, especially during standby.

### Firmware checks

**Check now** compares your NVMe drives with the firmware catalog of the [Linux Vendor Firmware Service](https://fwupd.org/) (LVFS). You do not need `fwupdmgr`. LilDashBoard never downloads or flashes firmware.

- **Network:** The only source is `https://cdn.fwupd.org/downloads/firmware.xml.zst` with its signature file, about 2 MB. Nothing is loaded until you start or schedule a check. The request names LilDashBoard and its version, but sends no drive data or serial numbers. An unchanged catalog comes from `~/.cache/lildashboard/lvfs.json`. Start with `-firmware off` to disable the check.
- **Signature:** The catalog only counts if its RSA signature leads to the built-in LVFS certificate and it is not older than the last one.
- **Results:** “Update found”, “No update in the catalog” or “Cannot determine”. None of them proves that your firmware is the latest. Most entries are for drives that Dell and Lenovo ship in their own computers, so retail drives are usually missing.
- **Limits:** SATA drives are not in the catalog. Dell drives carry an identifier that only root can read, so they stay “Cannot determine”, just like entries with conditions that LilDashBoard cannot check.

The check reads what the kernel already knows about NVMe drives. It does not touch HDDs, so they stay asleep.

Under **Settings**, choose off (default), daily at 09:00, a custom daily time, selected weekdays or a monthly day from 1 to 28. Times follow the server clock. A skipped clock time runs at the first valid minute and a repeated time runs once. Missed checks catch up once. All checks share a one-hour cooldown. The server stores the schedule and cached result in `~/.config/lildashboard/settings.json`.

### Shared settings and activity log

Language, appearance, process sorting/kernel toggle, terminal font (`Dots`/`Mono`), firmware schedule and session duration are stored together in `~/.config/lildashboard/settings.json` (mode `0600`, atomic writes with file locking, preserving unknown fields and never overwriting a corrupt file). Existing browser values and the v1.8.2 session duration in `sessions.json` migrate automatically while the server file does not yet have those keys. Tab-specific restore state (`sessionStorage` IDs for the last open LilChat conversation and SSH session) stays local in each browser tab.

When `-chat` or `-terminal` is enabled, LilDashBoard appends logins, failed attempts, logouts, expirations and setting changes to `~/.local/share/lildashboard/log/events.jsonl` (mode `0600`, rotated at 256 KiB with up to 3 backups). Passwords, tokens, one-time codes, keys, usernames and chat or terminal contents are never logged. The log viewer under **Settings** is only accessible while signed in (with `-chat` enabled, a LilChat login is required).

### File types

Each drive shows how much space media, programs, archives, source code, documents, databases and everything else use. This is an estimate based on file extension, size and execute permission. LilDashBoard never opens a file. The browser only gets the total size and number of files per group, no names, paths or extensions.

Counting starts when someone opens Drives. It runs in the background with low priority and at most once a day, the result is kept in `~/.cache/lildashboard/filetypes.json`. “Not readable” is used space that LilDashBoard cannot reach without root, plus file system overhead. Btrfs subvolumes only count if they are mounted themselves, because they could be snapshots.

Network drives are never counted. HDDs and unknown drive types are left alone so they can stay asleep. Start with `-filetypes all` to count them too. Many virtual machines report their disk as an HDD and need this option as well.

## AI usage

LilDashBoard uses the logins that already exist on your server. Set up only what you use:

| Provider | What you need |
|---|---|
| Codex | `codex` installed and signed in |
| Claude | Claude Code installed and signed in |
| Gemini | `agy` (Antigravity CLI) installed and signed in |
| Z.AI | your GLM Personal Coding Plan key in `~/.config/lildashboard/zai.key` (`chmod 600`) |
| OpenRouter | your API key in `~/.config/lildashboard/openrouter.key` (`chmod 600`) |

LilDashBoard reads your Z.AI plan, five-hour and weekly usage, and reset times from an unofficial endpoint. Team plans may return no limits.

Turn a provider off with `off`, for example `-codex off`. Values a provider does not report show as `—`.

## Languages

English, German, Chinese (simplified), Japanese, Spanish, French, Portuguese and Italian. The page follows the language of your browser and falls back to English. You can also choose one under Settings; the choice is saved on the server in `settings.json` and shared across your devices.

The texts are in `lang/`. After changing Chinese or Japanese texts, `go test` tells you if characters are missing in the dot font and `fonts/update.go` explains how to add them.

## Demo

```bash
./lildashboard -demo demo
```

This writes a static demo to the folder `demo`. It runs on any web host and loops an invented three-minute recording. Type `help` in the simulated terminal to try nine commands. They run entirely in the browser with made-up results and no shell connection. LilChat simulates conversations and tool requests for all agents in memory. The demo reads no server data and saves no preferences.

## Options

| Option | Default | Meaning |
|---|---|---|
| `-addr` | `:6067` | Address and port, for example `:8080` |
| `-services` | none | File with your services |
| `-cert`, `-key` | none | TLS certificate and key (PEM) for HTTPS, always both |
| `-chat` | off | Enable private LilChat with OpenCode, Codex, Claude Code and agy |
| `-terminal` | off | Enable the private web terminal |
| `-terminal-port` | `22` | SSH port on IPv4 loopback |
| `-terminal-host-key` | `/etc/ssh/ssh_host_ed25519_key.pub` | Trusted public host key, read at startup |
| `-terminal-host` | none | Also allow one exact, trusted DNS name for direct terminal and chat access |
| `-agy`, `-codex` | `agy`, `codex` | Name or path of the program. Both flags also apply to LilChat |
| `-claude` | `~/.claude/.credentials.json` | Claude Code login. The AI usage only reads it, LilChat lets the CLI use it |
| `-zai` | `~/.config/lildashboard/zai.key` | Path to the Z.AI key file or `off`. You can also set `LILDASHBOARD_ZAI` |
| `-openrouter` | `~/.config/lildashboard/openrouter.key` | File with your OpenRouter key |
| `-filetypes` | `ssd` | Count file types on `ssd` drives only, on `all` local drives (wakes sleeping HDDs) or `off` |
| `-firmware` | `lvfs` | Firmware check against the LVFS catalog or `off` |
| `-demo` | none | Write the static demo to this folder and exit |
| `-version` | none | Print the version and exit |

## Licenses

LilDashBoard is released under the [MIT License](LICENSE). The parts below keep their own licenses.

The Chinese and Japanese characters are a subset of [Fusion Pixel Font](https://github.com/TakWolf/fusion-pixel-font), licensed under the [SIL Open Font License 1.1](fonts/OFL.txt).

Include [licenses/](licenses/) when distributing binaries. It covers [klauspost/compress](https://github.com/klauspost/compress), [creack/pty](https://github.com/creack/pty), [gorilla/websocket](https://github.com/gorilla/websocket) and the bundled [xterm.js](https://github.com/xtermjs/xterm.js) packages (`@xterm/xterm` 6.0.0 and `@xterm/addon-fit` 0.11.0). The certificate in `lvfs/` comes from [fwupd](https://github.com/fwupd/fwupd).
