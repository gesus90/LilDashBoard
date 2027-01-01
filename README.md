![LilDashBoard: your Linux server at a glance](brand/lildashboard-banner.svg)

# LilDashBoard

**[Live demo](https://lildashboard-demo.pages.dev/)** · made-up values, no real server

![Version: v1.6.6](https://img.shields.io/badge/Version-v1.6.6-178260?style=flat)
![Go 1.25+](https://img.shields.io/badge/Go-1.25%2B-00add8?style=flat)
![Platform: Linux](https://img.shields.io/badge/Platform-Linux-0f5c43?style=flat)
![Dependencies: 1](https://img.shields.io/badge/Dependencies-1-2ed573?style=flat)
![UI: 8 languages](https://img.shields.io/badge/UI-8_languages-4b5d86?style=flat)

LilDashBoard is a small dashboard for your Linux server. It is a single program that serves one web page for desktop, tablet and phone.

- CPU, RAM, disks, temperature, network and uptime
- System view: load, clock and temperature per core, CPU details, RAM breakdown, modules and timings
- Process view: all processes with CPU, RAM, status, threads and uptime, sortable and searchable
- Linux RAID groups and individual drives with SMART health, sector counts, temperature, wear and firmware
- Space per file type on each drive: media, programs, archives, source code, documents and databases
- Status of your own services
- AI usage of Codex, Claude, Gemini, Z.AI and OpenRouter
- Light and dark theme
- Eight languages

## Tested on

LilDashBoard v1.3.0 ran in Docker on Debian 13, Ubuntu 26.04 LTS, Fedora 45, Rocky Linux 10.3, openSUSE Tumbleweed and Alpine 3.25 (native amd64 and emulated arm64 with QEMU). We also tested Arch Linux on amd64.

Containers share the host kernel. Hardware readings depend on what the host exposes through `/proc` and `/sys`.

## Build

You need [Go](https://go.dev/dl/) 1.25 or newer. The build downloads one pinned library, [klauspost/compress](https://github.com/klauspost/compress), to unpack the firmware catalog.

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
> There is no login. Anyone who can reach the page can see your server data, including process names, users and the space per file type, run a firmware check and change the shared schedule. Use it only on a trusted network or VPN.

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

English, German, Chinese (simplified), Japanese, Spanish, French, Portuguese and Italian. The page follows the language of your browser and falls back to English. You can also choose one under Settings, the choice is stored in the browser.

The texts are in `lang/`. After changing Chinese or Japanese texts, `go test` tells you if characters are missing in the dot font and `fonts/update.go` explains how to add them.

## Demo

```bash
./lildashboard -demo demo
```

This writes a static demo to the folder `demo`. It runs on any web host and loops an invented three-minute recording. The demo reads no server data and saves no preferences.

## Options

| Option | Default | Meaning |
|---|---|---|
| `-addr` | `:6067` | Address and port, for example `:8080` |
| `-services` | none | File with your services |
| `-cert`, `-key` | none | TLS certificate and key (PEM) for HTTPS, always both |
| `-agy`, `-codex` | `agy`, `codex` | Name or path of the program |
| `-claude` | `~/.claude/.credentials.json` | Claude Code login, read only |
| `-zai` | `~/.config/lildashboard/zai.key` | Path to the Z.AI key file or `off`. You can also set `LILDASHBOARD_ZAI` |
| `-openrouter` | `~/.config/lildashboard/openrouter.key` | File with your OpenRouter key |
| `-filetypes` | `ssd` | Count file types on `ssd` drives only, on `all` local drives (wakes sleeping HDDs) or `off` |
| `-firmware` | `lvfs` | Firmware check against the LVFS catalog or `off` |
| `-demo` | none | Write the static demo to this folder and exit |
| `-version` | none | Print the version and exit |

## Licenses

LilDashBoard is released under the [MIT License](LICENSE). The parts below keep their own licenses.

The Chinese and Japanese characters are a subset of [Fusion Pixel Font](https://github.com/TakWolf/fusion-pixel-font), licensed under the [SIL Open Font License 1.1](fonts/OFL.txt).

The program contains [klauspost/compress](https://github.com/klauspost/compress) under its [BSD, Apache and MIT licenses](licenses/klauspost-compress.txt). Include that file if you pass on a binary. The certificate in `lvfs/` comes from [fwupd](https://github.com/fwupd/fwupd).
