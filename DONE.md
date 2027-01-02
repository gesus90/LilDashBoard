# DONE

## 2026-12-29 – Initial build of LilDashBoard (Claude)

- Go dashboard in `main.go` based on the Penpot page "Dotted HUD", port 6067, commit `725cada`.
- Acceptance: gofmt, go vet, go build with no findings; started on 6067 (HTTP 200); desktop light/dark, tablet, phone compared against Penpot in a headless browser.
- Open: not pushed/deployed; not tested on a real phone/tablet; Work Sans not installed locally.

## 2026-12-29 – Rebuild to the "Dotted 3D" design (Claude)

- New interface in `main.go`: canvas dot layers, 3D rings, CPU/RAM terrain, interwoven waves, storage cylinders, continuous load colour.
- `/api/status` additionally returns `history.ram` (measured RAM history in percent), otherwise unchanged.
- Acceptance: gofmt, go vet, go build with no findings; desktop, tablet and phone light/dark compared against the PNG drafts in a headless browser, console without errors.
- Open: not pushed/deployed; Penpot was not connected, dimensions come from the PNG exports; not tested on real devices.

## 2026-12-29 – Deployment "Dotted 3D" (Mokona)

- Built new binary to `~/.local/bin/lildashboard` (previous version: `lildashboard.bak`), restarted service `lildashboard`.
- Acceptance: gofmt, go vet, go build with no findings; HTTP 200 on port 6067 (LAN and Tailscale), screenshot of the running service checked, console without messages.
- Open: not pushed. Next: radar logo (radar over a dot layer), draft not yet started.

## 2026-12-29 – Radar logo and favicon (Claude, deployment Mokona)

- Approved radar logo (`logoSVG` in `main.go`) in the header and as favicon, commit `d766b99`.
- Built new binary to `~/.local/bin/lildashboard` (previous version: `lildashboard.bak`), restarted service `lildashboard`.
- Acceptance: gofmt, go vet, go build with no findings; screenshots desktop/tablet/phone light/dark checked; HTTP 200 on port 6067, served favicon identical to the approved SVG.
- Open: not pushed; not tested on real devices.

## 2026-12-29 – Glass-ring gauge as logo and favicon (Claude, deployment Mokona)

- Draft C "Glass ring" in `main.go` with one palette each for light and dark, replaces the radar logo, commit `348b6b9`.
- Built new binary to `~/.local/bin/lildashboard` (previous version: `lildashboard.bak`), restarted service `lildashboard`.
- Acceptance: gofmt, go vet, go build with no findings; screenshots desktop/phone light/dark and favicon compared with the draft; HTTP 200 on port 6067.
- Open: not pushed; only checked in Chromium, not on real devices; at 16 px the needle is only a short stub.

## 2026-12-29 – Dot font and green accents (Claude, deployment Mokona)

- Title and large numbers as angular dot matrix (SVG, two dot rows per stroke), accents in light and dark green, commit `73743dc`.
- Built new binary to `~/.local/bin/lildashboard` (previous version: `lildashboard.bak`), restarted service `lildashboard`.
- Acceptance: gofmt, go vet, go build with no findings; screenshots desktop/phone light/dark checked; HTTP 200 on port 6067.
- Open: not pushed; only checked in Chromium, not on real devices.

## 2026-12-29 – Everything in dot font, matching dot icons (Claude)

- Custom single-row dot font (webfont, built at startup from dot grids in `main.go`) for all text except the title and large numbers; a thematic dot icon for each card and navigation item, commit `17de907`.
- Doto compared and rejected: no ↓/↑, unclear %, dots cannot be aligned to the pixel grid.
- Acceptance: gofmt, go vet, go build with no findings; 320 to 1920 px light/dark at 1x and 2x (plus spot checks from 1.1x to 3x) checked in a headless browser for overflow, overlap and font, console without errors.
- Open: not pushed/deployed; only checked in Chromium/Chrome, not on real devices; non-Latin script and emojis in service names appear in the system font.
- Deployment (Mokona): built new binary to `~/.local/bin/lildashboard` (previous version: `lildashboard.bak`), restarted service `lildashboard`, HTTP 200 on port 6067; still not pushed.

## 2026-12-29 – Version 1.0.0 (Mokona)

- Versioning: `var version` in `main.go` (overridable via `-ldflags`), flag `-version`, "v1.0.0" in the overview line, README section "Versioning" (SemVer, tags `vX.Y.Z`).
- Deployment to `~/.local/bin/lildashboard` (previous version: `lildashboard.bak`).
- History squashed into one commit for the release, tag `v1.0.0`; old history as a bundle in `~/Agents/reports/lildashboard-pre-v1.bundle`.
- Open: not tested on real devices.

## 2026-12-30 – AI usage, version 1.1.0 (Claude)

- New view "AI usage" (`#usage`): consumption and reset of agy (Gemini), Codex, Claude and OpenRouter, queried server-side every 5 minutes; paths via flag or `LILDASHBOARD_*`, `off` disables a provider.
- All icons in cards and navigation uniformly 11 x 11 dots, provider logos 24 x 24 dots; spacing below the card titles aligned.
- OpenRouter key is stored with 0600 in `~/.config/lildashboard/openrouter.key`.
- Acceptance: gofmt, go vet, go build with no findings; started with minimal PATH and as a systemd user service, values compared with the sources; 320 to 2560 px light/dark without overflow, console error-free.
- Deployment: built new binary to `~/.local/bin/lildashboard` (previous version: `lildashboard.bak`), restarted service `lildashboard`; HTTP 200 on port 6067.
- Demo on Cloudflare Pages: https://lildashboard-demo.pages.dev/ (HTTP 200, content identical to the export), linked in the README.
- Open: only checked in Chrome. Claude currently reports no 5-hour window, Codex only the week.
- Deployment (Mokona): built new binary to `~/.local/bin/lildashboard` (previous version: `lildashboard.bak`), restarted service `lildashboard`; HTTP 200 on port 6067, all four providers return real values (Claude without 5-hour window); still not pushed.

## 2026-12-30 – Navigation, short form and subscriptions, version 1.2.0 (Claude)

- Navigation now only Dashboard, AI Usage and Settings (`#dashboard`, `#usage`, `#settings`); light/dark/system and version are in Settings.
- Number and ring no longer overlap: the number gets the space to the left of the ring minus 14 px, in a smaller font if needed.
- Dashboard ends with a short AI usage summary per provider that links to the details. New there: subscription, manual resets (only read, never redeemed) and Codex credits.
- Acceptance: gofmt, go vet, go build with no findings; started with minimal PATH and as a systemd user service; 320 to 1440 px light/dark at 1x and 3x without overflow, console error-free, smallest gap between number and ring 14.5 px.
- Deployment: built new binary to `~/.local/bin/lildashboard` (previous version: `lildashboard.bak`), restarted service `lildashboard`; HTTP 200 on port 6067.
- Demo on Cloudflare Pages: https://lildashboard-demo.pages.dev/ (HTTP 200, content identical to the export), linked in the README.
- Open: only checked in Chrome. Anthropic only reveals the Claude resets to its own programs (`ineligible_reason: surface`), agy does not reveal a subscription; both appear as "—".
- Deployment (Mokona): built new binary to `~/.local/bin/lildashboard` (previous version: `lildashboard.bak`), restarted service `lildashboard`; HTTP 200 on port 6067, all four providers report "ok"; still not pushed.

## 2026-12-30 – Dot gauge as logo and favicon, version 1.2.1 (Claude, deployment Mokona)

- Logo and favicon in `main.go` are the dot gauge (variant A, three dot rings), glass-ring code removed, commit `d5be900`. Favicon with dots larger by a factor of 1.4.
- Acceptance: gofmt, go vet, go build with no findings; screenshots desktop/phone light/dark, logo and favicon checked.
- Deployment: built new binary to `~/.local/bin/lildashboard` (previous version: `lildashboard.bak`), restarted service `lildashboard`; HTTP 200 on port 6067, screenshot checked.
- Open: not pushed; favicon not checked in a real browser tab and not on real devices.

## 2026-12-30 – Multilingual support and static demo, version 1.3.0 (Claude)

- Interface in eight languages (`lang/*.json`): default is the browser language, otherwise English; selectable in the settings, switching without reload. The server delivers codes instead of sentences, program output is in English.
- Chinese and Japanese in dot font: only the needed characters from Fusion Pixel Font 12px (SIL OFL, `fonts/OFL.txt`, linked on the page), generated with `fonts/update.go`. `go test` checks completeness of texts and characters.
- `-demo <folder>` writes a static demo with invented values (`demo.go`), byte-for-byte reproducible.
- German terms unified: "Einstellungen", "KI-Nutzung", "Netzwerk", "Speicherplatz", "Kerne", "Laufzeit" instead of the English ones.
- Fixed: large numbers in single-row font did not adapt after a change of window width.
- Acceptance: gofmt, go vet, go build, go test with no findings; all languages and views from 320 to 2560 px at 1x to 3x without overflow, console error-free; demo checked via a static server, without real data.
- Deployment: built new binary to `~/.local/bin/lildashboard` (previous version: `lildashboard.bak`), restarted service `lildashboard`; HTTP 200 on port 6067.
- Demo on Cloudflare Pages: https://lildashboard-demo.pages.dev/ (HTTP 200, content identical to the export), linked in the README.
- Open: only checked in Chrome, not on real devices; translations not read by native speakers.

Improvements before release, still version 1.3.0:

- Demo (`demo.go`): invented three-minute recording in a loop (download, compute job, upload, idle) with 24 cores, 128 GB RAM and seven drives. All curves are periodic, AI usage and uptime follow the real clock.
- Storage: if the cylinders do not fit side by side, the card becomes wider and the services move below it; if that is not enough either, it becomes rows with horizontal cylinders.
- Fixed: for network and disk I/O the values wrapped and pushed the curves flat. The unit of the scale is now at the axis instead of in the title, the curve height is fixed. Only on narrow phones the values sit below the title if needed, independent of the current numbers.
- Load from 10 with one decimal place, sizes from 100 TiB likewise.
- Acceptance: gofmt, go vet, go build, go test with no findings; eight languages from 320 to 2560 px at 1x to 3x and 0 to 25 drives without overflow or overlap, loop played including its boundary, console error-free.
- Deployment (Mokona): demo redeployed to Cloudflare Pages (HTTP 200, identical to the export); binary built to `~/.local/bin/lildashboard` (previous version: `lildashboard.bak`), service restarted, HTTP 200 on port 6067. Merged into the commit and tag v1.3.0 and pushed with force-with-lease.
- Open: only checked in Chrome, not on real devices.

## 2026-12-30 – Linux distribution tests for 1.3.0 (Codex, completed by Mokona)

- Debian 13.8, Ubuntu 26.04.1, Fedora 45, Rocky 10.3, Arch, openSUSE Tumbleweed and Alpine 3.25.1: 28 of 28 runs passed (arm64 only via QEMU, Arch arm64 in the amd64 image).
- Fixed: single-file bind mounts such as `/etc/hosts` appeared as a drive; regression test and README added, commit `112757d`.
- Acceptance: gofmt, go vet, go test with no findings; no test containers left over.
- Open: not pushed, not deployed, not merged into v1.3.0.

## 2026-12-31 – v1.4 concept "System" in Penpot (Claude, completed by Mokona)

- New Penpot page "v1.4 Concept" (16 boards): CPU, cores/threads with load and temperature, RAM; desktop and phone, light and dark.
- Concept only, nothing built into the app. Exports and report: `~/.openclaw/workspace-mokona/tasks/lildashboard-v14-concept/`.
- Open: acceptance by gesus90.

## 2026-12-31 – v1.4.0 "System" view (Claude)

- New view "System" based on the Penpot concept v1.4: CPU details, load and clock per thread, temperature per physical core, RAM breakdown, swap, modules, two history charts. Navigation: Dashboard, System, AI Usage, Settings. The dashboard card "System" is now called "Server".
- Measurement without root in `hardware.go`, tests with reconstructed `/proc` and `/sys` trees (hybrid, two sockets, AMD, without HT, VM, ARM). No serial or inventory numbers in the API.
- The temperature axis in the CPU history is on the right instead of the left, so the load curve does not cover it.
- Eight languages, glyphs for Chinese and Japanese added, static demo with invented values for 24 cores.
- Checked: gofmt, go vet, go test, build amd64 and arm64, headless Chrome, values against lscpu, coretemp and /proc.
- Deployment (Mokona): binary built to `~/.local/bin/lildashboard` (previous version: `lildashboard.bak`), service restarted, HTTP 200 on port 6067; demo on Cloudflare Pages updated (HTTP 200, identical to the export, without real server data). Commit with tag v1.4.0 pushed to origin/main.
- Open: ARM, AMD and VM only tested with reconstructed data; Firefox, Safari and real phones unchecked.

## 2026-12-31 – v1.4.1 Better texts (Claude)

- Texts revised in all eight languages: "Load per thread · Temp per core" instead of "Bar = thread · Socket = temperature", in German the common technical terms in English (Cores, Threads, Load, Buffers, Uptime).
- "free" for RAM is still MemAvailable, MemFree is now called "Unused" in German.
- Columns of the CPU details adapt to the content so that "24 · 48 Threads" fits on one line. Glyphs for Chinese and Japanese regenerated.
- Checked: gofmt, go vet, go test, go build; eight languages from 320 to 2560 px in a headless browser without overflow, console error-free.
- Deployment (Mokona): binary built to `~/.local/bin/lildashboard` (previous version: `lildashboard.bak`), service restarted, HTTP 200 on port 6067; demo on Cloudflare Pages updated (HTTP 200, identical to the export, without real server data). Commit with tag v1.4.1 for origin/main.
- Open: translations not read by native speakers; only checked in Chromium.

## 2026-12-31 – v1.5.0 "Processes" view (Claude)

- New view "Processes" (`#processes`): PID, name, user, CPU, RAM (RSS and share), state, threads, uptime; sortable per column, search by name, PID and user, kernel threads can be hidden, summary at the top. The browser remembers the sorting and the kernel selection.
- Read-only. `/api/processes` returns the short name (comm) and the user, no command lines, environments, paths or open files; a test safeguards the fields.
- CPU share relative to all CPU threads combined, matching the total load in the dashboard. RSS from `statm`, because the value in `stat` is inaccurate.
- Measurement only on request, at most every 1.5 seconds for all viewers together. In the browser only the rows near the screen are present.
- Navigation with five entries: on narrow phones the font of the names gets finer, at 1x only the current name remains.
- Demo with invented processes matching the 3-minute loop, eight languages, glyphs for Chinese and Japanese added.
- Checked: gofmt, go vet, go test (also with `-race`), build amd64 and arm64; values against `ps` and `top` (1346 processes, also under load); hidepid=1 and 2 in test containers; eight languages from 320 to 2560 px in headless Chrome, console error-free; other views unchanged compared with v1.4.1.
- Own overhead with 1340 processes: about 0.5 % of one thread without viewers, about 2 % with the view open.
- Open: not pushed, not deployed; arm64 only built, not started; Firefox, Safari and real phones unchecked; translations not read by native speakers.
- Acceptance (Mokona): one commit on v1.4.1, gofmt, go vet, go test and go build again error-free; API checked on a free port (only pid, name, user, cpu, rss, state, threads, age, kernel; POST and DELETE 405); screenshots viewed. Not deployed, not pushed, demo not updated.

## 2026-12-31 – v1.5.1 Z.AI in AI usage (Codex)

- Z.AI (GLM Coding Plan) in AI usage and the dashboard short form: subscription, 5-hour and weekly window with consumption and reset time, eight languages.
- Key from `~/.config/lildashboard/zai.key`, `-zai` / `LILDASHBOARD_ZAI` (also `off`). Only GET to the unofficial endpoint, no reset cards and no MCP monthly values.
- Checked: gofmt, go vet, go test (also `-race`), build amd64 and arm64 (tests under QEMU), headless Chromium; read with a real account.
- Acceptance and deployment (Mokona): one commit on v1.5.0, checks again error-free, key neither in repo, history, logs, API nor demo; service on port 6067, Cloudflare demo and tag v1.5.1 rolled out.
- Open: Penpot page "Live" not updated (no connected Penpot instance); Firefox, Safari and real phones unchecked.

## 2026-12-31 – v1.5.2 Calmer connection indicator (Codex)

- On an error or after 3 seconds of waiting, a yellow dot shows "Delayed". The request has 10 seconds. After an error the next attempt follows after 1 second.
- After 15 seconds without success the values turn grey. Next to "Offline" the age of the last state is shown, if data is already available.
- On returning to the tab or to the network a new request starts immediately. Time spent in the background does not count as an outage.
- Eight languages, Chinese and Japanese dot characters added. The static demo continues to show "Demo".
- gofmt, go vet, go test including race check, Linux builds for amd64 and arm64, arm64 tested under QEMU. Headless Chromium with delay, outages, server restart and tab switching at 320, 390 and 1440 px, light and dark.
- Checked locally. Real phones, Firefox and Safari remained unchecked.
- Acceptance and deployment (Mokona): one commit on v1.5.1, gofmt, go vet, go test, go build again error-free, diff and screenshots checked; service on port 6067, Cloudflare demo and tag v1.5.2 rolled out.

## 2027-01-01 – v1.6.0 Drives (Codex)

- New view with model, capacity, firmware, SMART state, operating values and age of the measurement. Error log entries count independently of media errors.
- `GET /api/drives` reads sysfs, udev and matching smartd logs in the background when opened. All visitors share a cache for one minute. Serial numbers stay local.
- Optional SMART timer under `contrib/smart/` with a separate program and systemd examples. No installation or permission change.
- Eight languages, dot characters added, navigation from 320 px. The demo shows seven invented drives and does not save settings.
- Checked with gofmt, go vet, go test including race check, builds for amd64 and arm64, arm64 tests under QEMU and headless Chromium in light and dark. Both local NVMe drives compared with the sources.
- SATA and standby checked with test data. No real HDD, no run of the root timer, no deployment.
- Acceptance and deployment (Mokona): one commit on v1.5.2, gofmt, go vet, go test -race, go build again error-free, diff and screenshots checked, comparison with real serial numbers and keys without hits; service on port 6067, Cloudflare demo and tag v1.6.0 rolled out.

## 2027-01-01 – v1.6.1 Firmware check with schedule (Codex)

- Drives show firmware updates from the local fwupd catalogue. Queries run in the background and share a cache and a minimum interval of one hour. For HDDs or unclear rotation the query is skipped to protect sleeping disks.
- The shared schedule is off by default. Daily, weekly and monthly appointments follow server time, including at clock changes. Missed runs are made up once.
- Without login all visitors can check and change the schedule. Fixed JSON fields, origin and host check, size limit and atomic saving. Eight languages, CJK characters and demo added.
- gofmt, go vet, race test, builds for amd64 and arm64, arm64 tests under QEMU and headless Chromium at 320, 390 and 1440 px in light and dark passed.
- fwupdmgr is missing locally. Catalogue responses, delayed queries and HDD protection checked with test data. No deployment.
- Acceptance and deployment (Mokona): diff, write route, gofmt, go vet, go test -race and build checked; service on port 6067, Cloudflare demo and tag v1.6.1 rolled out. Penpot comparison runs separately.

## 2027-01-01 – v1.6.2 File types and SATA values behind SAS HBAs (Claude)

- Each drive shows how much space media (images, audio, video), programs/binaries, archives, source code, documents, databases and other files occupy, plus "Unreadable". Approximation by extension, size and execute permission, without root and without opening files. Only the total and count per group go to the browser.
- Counting only happens once someone opens the drives: in the background, one run at a time, at most once daily, also after a restart (cache `~/.cache/lildashboard/filetypes.json`). Nice 10 instead of 19, because under full load the server otherwise waits up to one second for the throttled thread.
- Network drives never, also not iSCSI, NVMe-oF and local disks below a share. HDDs and unknown type only with `-filetypes all`, `off` disables. Bind mounts and hardlinks are not counted twice. Btrfs subvolumes without their own mount count as "Unreadable", they could be snapshots.
- Fixed: SATA drives without operating values when sysfs and udev only know 16 characters of the model (reported by a NAS with SAS HBA). The serial number must match exactly, `ID_SCSI_SERIAL` takes precedence. If the model is truncated, its beginning suffices; with multiple matches nothing is assigned. The full model name appears when it can be reliably derived from the log name. "SMART" stays "—" for SATA without the optional timer, the log contains no overall verdict.
- Eight languages, glyphs for Chinese and Japanese added, demo with invented values. Colours distinguishable even with red-green colour blindness.
- Measured: 638,000 files in 1.7 s, 1.7 s CPU, about 2 MiB more RAM, all in the system cache. Totals and file count match `du`, `df` and `find`.
- Checked: gofmt, go vet, go test -race, also with Go 1.22, builds for amd64 and arm64, arm64 tests under QEMU. In a VM with real filesystems: Btrfs layouts including openSUSE, Btrfs over SSD and HDD, bind mounts, hanging NFS server, swapped device names after a reboot. Headless Chrome in eight languages from 320 to 2560 px, other views image-identical with v1.6.1.
- Open: not pushed, not deployed. The SATA fix was checked in the VM with simulated drives, not on the NAS. A completely cold run and a real HDD were not measured. Firefox, Safari and real phones unchecked.
- Acceptance and deployment (Mokona): diff, gofmt, go vet, go test -race, build and screenshots checked. Rollout of v1.6.2 (service, tag, demo, NAS) to follow, replaces the item "not pushed, not deployed" above.

## 2027-01-01 – v1.6.3 RAM details (Claude)

- Card "Modules" in the System view: size, type and running clock at the top, the timings below. Details: modules, form factor, clock, max. clock, manufacturer, voltage, ranks, channels, slots. Mixed modules show all values, including missing ones. Without data "—" everywhere.
- Source remains `/run/udev/data/+dmi:id`, without root and without a third-party program. `/api/status` additionally returns `ranks` and `volt` per module, plus `board` (slots, channels, timings). Serial numbers, inventory numbers and part numbers stay on the server.
- Read once and then cached. Only in the first five minutes after startup does the server look for still-missing data every ten seconds.
- Voltage: udev rounds even tenths to one digit, 1.1 and 1.2 V become "1". Such values appear as "—". Channels only count if the BIOS names them.
- Timings only with the optional helper `contrib/spd` (root without capabilities, no network, `/sys` read-only, no access to `/dev/i2c-*`). It reads the first 128 bytes per module from the kernel drivers ee1004 (DDR4) and spd5118 (DDR5) and passes on the JEDEC profile, not XMP or EXPO. The page marks it as a profile value. If the number or type of modules does not match, "—" remains.
- DDR4 verifies the checksum. For DDR5 it covers all pages of the memory, which would require the driver to page through over the bus. There, plausibility checks apply.
- Checked: gofmt, go vet, go test -race, builds for amd64 and arm64. 40 real DDR4 SPDs from coreboot yield the same timings as decode-dimms. Helper and server ran in a sandbox with simulated udev and SPD. Headless Chrome in eight languages from 320 to 2560 px, also mixed and without data, other views image-identical with v1.6.2.
- Open: not pushed, not deployed. Helper never ran on real hardware (here LPDDR5 without SPD driver), DDR5 only checked with reconstructed data. Firefox, Safari and real phones unchecked.
- Acceptance and deployment (Mokona): diff, gofmt, go vet, go test -race, build and screenshots checked. Rollout of v1.6.3 (service, tag, demo, NAS) to follow, replaces the item "not pushed, not deployed" above. Helper contrib/spd not installed anywhere.

## 2027-01-01 – v1.6.4 RAID groups and SATA SMART (Codex)

- Drives grouped by Linux md array, problems first and expanded. Members, failures, spare, rebuild, check, mount points and usage from sysfs, mdstat and the existing filesystem values.
- The dashboard shows a short link on warnings. Both views share a one-minute cache. File counting only starts in the drives view.
- The optional timer reads SATA via SAT, also behind SAS HBAs. On standby, measured values and timestamps are retained. A newer smartd log no longer displaces the overall verdict. The view shows the sector counters 5, 197 and 198 and warns from 55 °C.
- Systemd sandbox and English guide added. Demo with invented degraded RAID, eight languages and new CJK dot characters.
- gofmt, go vet, go test -race, tests with Go 1.22, builds for amd64 and arm64, arm64 tests under QEMU, local API and headless Chromium at 320, 390 and 1440 px in light and dark checked.
- smartctl 7.4 from Ubuntu 24.04 checked with a simulated SAT device. No real SAS HBA, no operation of the timer as root, no deployment.
- Acceptance and deployment (Mokona): diff, gofmt, go vet, go test -race, build and screenshots checked. Rollout of v1.6.4 (service, tag, demo, NAS including SMART timer) to follow, replaces "no deployment" above.

## 2027-01-01 – v1.6.5 Firmware check without fwupd (Claude)

- The server downloads the LVFS catalogue itself (`https://cdn.fwupd.org/downloads/firmware.xml.zst`), verifies its signature and matches NVMe drives locally. `fwupdmgr` is dropped entirely. Firmware is never downloaded or flashed.
- Network only on click or schedule, at most once per hour, with ETag and cache `~/.cache/lildashboard/lvfs.json`. Limits: 16 MiB compressed, 128 MiB decompressed, 2 minutes. Sent are the program name and version, no drive data. `-firmware off` disables.
- Signature: RSA with SHA-256 up to the embedded LVFS root certificate, catalogues older than the last one are rejected. The second signature (ML-DSA-87) remains unchecked, `crypto/mldsa` does not exist in Go 1.25.
- Matching per the rules of fwupd 2.1.10: GUIDs from model, PCI ID and end of serial number, machine ID (CHID), version format, conditions. Unclear conditions result in "Cannot be determined", as do possible Dell drives, because their ID can only be read by root.
- HDDs are not touched, SSDs beside them are now checked. SATA is not in the catalogue and remains "Cannot be determined".
- First dependency: `github.com/klauspost/compress` v1.21.0 (licence in `licenses/`), therefore Go 1.25 instead of 1.22.
- Header shows the version after the device name, also in the demo, from the same variable as `-version`.
- Measured: check in 0.8 s, about 0.5 s CPU, peak 42 MB RAM instead of 20 MB, afterwards back to 20 MB.
- Checked: gofmt, go vet, go test -race, also with Go 1.25, builds for amd64 and arm64, arm64 tests under QEMU, real catalogue download, headless Chrome in eight languages from 320 to 1440 px.
- Open: not pushed, not deployed. No comparison with a running fwupd and no real drive with a match. Firefox, Safari and real phones unchecked.
- Acceptance and deployment (Mokona): diff, gofmt, go vet, go test -race, build and screenshots checked. Rollout of v1.6.5 (service, tag, demo, NAS) to follow, replaces the item "not pushed, not deployed" above.

## 2027-01-01 – v1.6.6 Active RAM timings (Claude)

- The helper in `contrib/spd` can now also read the active timings (`lildashboard-spd active`, separate service `lildashboard-timings`): MCHBAR from the PCI configuration, then a fixed set of registers via `/dev/mem`, all O_RDONLY and PROT_READ. Output only numbers to `/run/lildashboard-timings/active.json`. The SPD service keeps its permissions (no capabilities, no devices).
- Supported: Coffee Lake (Core 8th/9th generation, DDR4) per Intel 337345 and Raptor Lake (Core 13th/14th generation, Core 200H) per Intel 743844, 743846 and 764981, detected by the host bridge ID. Other CPUs are rejected by the helper.
- Mobile CPUs change memory clock and timings during operation (5200 and 2400 MT/s measured). The helper measures for three seconds, only evaluates registers read identically twice and takes the highest clock.
- The page shows "active" before "SPD profile", but only if type and clock match the BIOS. Deviating channels are listed individually. LPDDR5 counts in WCK clocks, this is noted alongside.
- Measured: homenas 18-22-22-42 at 2666 MT/s (both channels), testserver 60-48-48-112 WCK clocks at 5200 MT/s (all four channels).
- Checked: gofmt, go vet, go test -race, also with Go 1.25, builds for amd64 and arm64, tests with the measured registers, also within the service's syscall filter. Headless Chrome in eight languages from 320 to 2560 px, other views image-identical with v1.6.5.
- Open: not pushed, not deployed, service not installed anywhere. With sudo a temporary read binary with the same access ran once on each machine, not the finished service. DDR5, DDR4 and LPDDR4x on Raptor Lake are implemented only per datasheet. Firefox, Safari and real phones unchecked.
- Acceptance and deployment (Mokona): diff (read-only /dev/mem access, fixed registers, no secrets), gofmt, go vet, go test -race, build and screenshots checked. Rollout of v1.6.6 (service, tag, demo, NAS, timing service) to follow, replaces the item "not pushed, not deployed" above.

## 2027-01-01 – v1.7.0 Web terminal (Codex)

- Optional with `-terminal`. OpenSSH connects the PTY to the local SSH daemon. The client verifies the public host key and uses neither service key nor agent nor SSH configuration. Passwords stay in the normal terminal data stream.
- Access only directly from private networks, the Tailscale address range or via loopback. Check of target address, port and WebSocket origin, block on proxy hints. At most two sessions per address and four in total. Five starts per address and 30 in total within five minutes, one password attempt per start. Disconnect after 15 minutes without input or on leaving the view.
- creack/pty v1.1.25, gorilla/websocket v1.5.3, xterm.js 6.0.0 and FitAddon 0.11.0 with licences. Local embedding, dot and monospace font, fullscreen, clipboard, mobile keys, HTTP warning and eight languages. The static demo answers nine commands in the browser without a server connection.
- Checked with gofmt, go vet and go test -race under Go 1.25.0 and 1.27.5, Linux builds for amd64 and arm64. Headless Chrome at 1440, 390 and 320 px in light and dark. All demo commands, SSH password prompt, rejection of a wrong host key and process end checked.
- Separate test sshd without root. For the session after login a custom test client with a temporary key was used. Resize, UTF-8, Ctrl keys, Vim and htop checked. NoNewPrivs 1 for the dashboard and SSH client, 0 in the session started by sshd. No real user password, no sudo, no test on physical mobile devices. No push, tag or deployment.
- Acceptance and deployment (Mokona): diff (access blocks, origin check, fixed SSH options, xterm files byte-identical to the npm package, demo without network), gofmt, go vet, go test -race, govulncheck, builds and screenshots checked. Rollout of v1.7.0 (service, tag, demo, NAS) to follow, terminal switched off there; replaces the item "No push, tag or deployment" above.

## 2027-01-01 – v1.8.0 LilChat with OpenCode (Codex)

- Own view in the existing navigation, both themes and eight languages. Without `-chat` it shows the start command. The static demo simulates chats, tools and approvals only in the browser.
- OpenCode as a child process on loopback with a random password and separate data per working folder. Live models and thinking levels from OpenCode Zen, OpenRouter and Z.AI Coding Plan. The two keys go to OpenCode only via the environment.
- Provider logo, name and model follow the model selection and the opened session. On desktop they sit above the history, on tablet and phone in the chat and session header. The agent bar is dropped, also in the demo. The list shows the provider reported by OpenCode for each session. For an unknown provider a neutral speech bubble appears.
- One shared WebSocket for commands and stream with the access checks and login limits of the terminal. Local one-time code for the service account, one chat connection, disconnect on leaving or after 15 minutes without input. Approvals apply once, YOLO at most for the next message.
- History, search, pinning, renaming, branching, archive and multi-select. Tool outputs, follow-up questions and abort. Usage from the existing query with four dot rows, yellow from 80 percent and red from 95 percent. Missing shares appear as "—".
- Checked with gofmt, go vet, go test, go test -race and go build under Go 1.27.5. Headless Chromium at 390, 834 and 1440 px in light and dark without console errors. All eight languages additionally down to 320 px. In the first run OpenCode 1.19.5 answered one real chat per provider. Tools and approvals checked with a local test provider.
- The second acceptance checked the automatic provider display with isolated OpenCode sessions, also with an unknown provider, missing model, branching and archive. When sending, OpenCode confirmed the switch even during the local test response. All test sessions deleted.
- Still open: further agents as well as tests in Firefox, Safari and on real mobile devices. No push, tag or deployment.

## 2027-01-01 – v1.8.1 LilChat also with Codex and Claude (Claude)

- Codex via `codex app-server` and Claude Code via `claude -p` with stream-json in both directions, both with the existing login of the service account. Models and thinking levels come live from the CLIs. Streaming, tool calls, allow and deny, abort, history, branching and deletion as with OpenCode.
- The normal Codex and Claude configuration can disable approvals. LilChat sets them explicitly per session and does not start a job if the CLI reports otherwise. No bypass options, YOLO only answers the follow-up questions of one message. Unknown follow-up questions are rejected. Hooks, plugins, MCP servers, subagents and project instructions are off.
- Even after an approval Codex works in its sandbox, without network and without access to the login files. With custom rules in `~/.codex/rules` Codex stays off in LilChat, because they could bypass follow-up questions. Codex otherwise registers working folders as trusted in `config.toml` on its own, which is prevented per session.
- A separate list per working folder names the self-created sessions, only these can be opened, changed or deleted. Before deleting, Codex must also recognise the thread as its own. Claude has its own configuration folder, only the login is shared.
- If a CLI or its login is missing, the model selection states the reason, and the others remain usable. LilChat also starts without OpenCode.
- After disconnecting, tools that opened their own session also end. Fixed: the kernel could terminate a CLI as soon as the dashboard abandoned the thread that had started it. This also affected OpenCode in v1.8.0.
- Checked: gofmt, go vet, go test, go test -race, go build. Tests with simulated CLIs for approvals, foreign sessions, split tokens in the stream, missing login and process end. Real short chats with gpt-5.6-luna and claude-haiku-5-5 including allowed and denied tools, abort and branching. Headless Chrome at 390, 834 and 1440 px in light and dark, demo in eight languages from 320 px, console error-free. All test sessions deleted, configuration and login files of both CLIs unchanged.
- Open: Firefox, Safari and real mobile devices. No push, tag or deployment.

## 2027-01-01 – v1.8.2 Persistent login for LilChat and web terminal (Gemini)

- Shared session store in `auth.go` (`~/.local/share/lildashboard/auth/sessions.json`, mode `0600` in a `0700` folder with `flock`). Random 256-bit token stored only as a SHA-256 hash, in the browser as an `HttpOnly; SameSite=Strict` cookie under `Path=/api` (`Secure` on HTTPS, no HTTP downgrade). Host, origin, proxy and network checks apply unchanged to all HTTP endpoints and WebSockets.
- LilChat switches to `POST /api/chat/login` (one-time code remains single-use) and `GET /api/chat` via cookie. Login survives reload, closing tab/browser, view switching and service restart until logout or expiry. The same session takes over the WebSocket cleanly (`4004`), closing a tab stops running agents without logging out.
- Server-side stored duration adjustable for both views: default 5 days, whole days 1–365, `0` = unlimited, sliding from last use. Shortening takes effect immediately on active connections and disconnected SSH sessions. With `-chat` enabled, only a LilChat login may change the duration. The demo emulates the setting in both views in memory.
- Web terminal starts SSH via `POST /api/terminal/sessions` and connects/disconnects via WebSocket with `{"attach": id}`. Reload, view switching, closing the browser and network loss keep the SSH PTY alive server-side with a 512 KiB ring buffer (RAM only). The 15-minute idle limit is dropped in favour of the duration; existing limits (2/IP, 4 total, 5 starts/IP and 30/5 min) remain. Disconnected sessions are visible, reconnectable and can be ended individually; logging out ends all associated SSH sessions.
- No SSH password stored, no keys generated, `authorized_keys`/SSH configuration untouched. Service restarts end SSH sessions (password needed again), stated openly in the UI, README and report. New `∞` dot character in `LilDots`, all eight languages updated.
- Checked: `gofmt`, `go vet ./...`, `go test ./...`, `go test -race ./...`, `go build` (Go 1.27.5). New tests for hashing, `0600`, `Secure`, expiry, `0`, sliding expiry, immediate shortening, revocation, restart, token rotation, owner separation, limits and ring buffer wrap-around including UTF-8. Headless Chrome on test port 46182 (390/834/1440 px, light/dark) including reload, view switching, disconnected SSH prompt, real service restart, logout and demo in eight languages from 320 px; no unexpected console errors.
- Open: No real SSH password login (only password prompt from local `sshd`), no model calls, Firefox/Safari/real mobile devices unchecked. No push, tag or deployment.

## 2027-01-01 – v1.8.3 Server-side settings and JSONL log (Gemini)

- Existing `~/.config/lildashboard/settings.json` extended in `settings.go`: besides firmware check schedule and cache it now holds language, appearance, process sorting including kernel display, terminal font (`Dots`/`Mono`) and session duration (migration from `~/.local/share/lildashboard/auth/sessions.json`). Atomic writing (`0600`), lock via mutex + folder `flock`, parallel writers do not lose fields, unknown fields are preserved, corrupt files/symlinks are not overwritten.
- Existing browser values (`localStorage`) are adopted on switching over, as long as the server has not yet stored the respective fields; set server values take precedence on all devices. Tab-bound restoration IDs (`sessionStorage` for LilChat and SSH terminal) as well as transient view/search states remain local for good reason.
- Continuous JSONL log in `audit.go` under `~/.local/share/lildashboard/log/events.jsonl` (`0600` in a `0700` folder): logins, failed attempts, logouts and expiry for LilChat and terminal as well as settings changes. Limited to 256 KiB per file with up to 3 rotations. No passwords, tokens, one-time codes, keys, user names, chat or terminal contents.
- Security: `PUT /api/settings` and `GET /api/settings` enforce `peer()` (loopback/private/Tailscale, no proxy headers, protection against DNS rebinding via host/port/`-terminal-host`), `sameOrigin()`, strict JSON (512 B) and strict field validation; `sessionDays` and internal fields are blocked or hidden there. `GET /api/log` is only reachable when logged in (`401` without session, `403` for a terminal-only session with `-chat` enabled). The demo saves nothing, makes no network calls and shows simulated entries.
- New log card under Settings in all eight languages (`en`, `de`, `es`, `fr`, `it`, `ja`, `pt`, `zh`) with existing dot characters (`LilDots`, `LilDotsZH`, `LilDotsJA`), responsive down to 320 px.
- Checked: `gofmt`, `go vet ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`, `go build` (Go 1.27.5). Headless Chrome on a free test port with isolated `HOME` (390/834/1440 px, light/dark): migration, locked log without `/api/log` request, two-profile synchronisation, unlocked log after LilChat login (`0600`, without secrets), demo in eight languages down to 320 px, console without unexpected errors. Missing font binding on `#log-refresh` (`zh`/`ja`) found, fixed and rechecked.
- Open: No model calls, no real SSH password login in the browser; Firefox, Safari and real mobile devices unchecked. No push, tag or deployment; running service and `~/.local/bin/lildashboard` untouched.

## 2027-01-01 – v1.8.4 agy in LilChat (Codex)

- Antigravity CLI 1.6.7 via `agy acp` alongside OpenCode, Codex and Claude Code. `agy models` provides the models and thinking levels for the existing selection. Logo, model and thinking level follow the session. The usage display continues to use the reported quotas from `agy usage`.
- Own folder per working directory with a reference to the existing login. Only sessions created in LilChat can be opened, continued, branched and deleted. Title, pinning and archive remain local. `-agy off` also applies to LilChat.
- Strict approvals even for read access. Before each message, mode, model, thinking level and private rules are checked. One-time approvals in the browser, YOLO off by default and limited to one message. No slash commands, no permanent approvals. Own hooks, plugins or MCP configuration in the project block agy.
- All eight languages and offline demo added. Headless Chrome at 390, 834 and 1440 px in light and dark without console errors. Demo additionally at 320 px and in all languages without network access or saved settings.
- Checked: gofmt, go vet, go test, go test -race, go build. Concurrent access to the tool status in the first race test fixed. All 23 combinations of `agy models` confirmed via ACP. With `gemini-helium-low` one command denied, one test file approved for reading, streaming, history, branching and multi-delete checked. Own test sessions deleted, global agy settings unchanged.
- Open: abort and YOLO checked with a simulated CLI. Firefox, Safari and real mobile devices unchecked. No push, tag or deployment.

## 2027-01-01 – v1.8.5 LilChat checked with free models (Claude)

- "chat: closed after an OpenCode error" at 15:08 under v1.8.2 came from a web search. OpenCode 1.19.5 cannot output the list of open approvals as soon as a tool omits a field. `glob`, `grep` and `webfetch` also ended the chat this way. LilChat now takes approvals from the event itself and shows the full command and, for files, the change. The log will in future name the failed call.
- Further aborts fixed: unusual fields from a model, PDFs read from about 6 MB, and almost a minute of standstill after the first start in a new folder. The npm installation of OpenCode that triggered it is dropped there.
- Approvals secured: `~/.opencode/opencode.json` could disable them, and commands without a program such as `> file` ran without a prompt. LilChat no longer reads this folder, checks the effective rules at startup and lets the shell run only approved commands. YOLO no longer allows file changes from aborted jobs.
- Understandable notices in eight languages for limit, outage, removed model, credit, access, privacy setting, content filter, chat too long, missing tools and empty response. While waiting, the time of the next attempt is shown. The providers' texts stay on the server.
- The model list is up to date on opening and only puts free models at the top. A new chat no longer opens the old session, branches keep their model, search hits remain visible, and the view no longer jumps down at the end of a response.
- Checked in headless Chrome with all 23 offered models that have a live price of 0 at the providers (10 OpenCode Zen, 13 OpenRouter): 19 passed streaming, allow, deny and abort, the other four fail at the provider. 46 of 47 thinking levels answered, for the last one the OpenCode Zen limit was reached. OpenRouter usage remained unchanged. Error cases additionally with a simulated provider, demo in eight languages from 320 px, 390, 834 and 1440 px in light and dark, console error-free. gofmt, go vet, go test, go test -race and go build passed. All test sessions deleted.
- Open: Firefox, Safari and real mobile devices. Codex, Claude and agy only checked with simulated CLIs. No push, tag or deployment.

## 2027-01-01 – v1.8.6 Firmware check of the drives removed (Claude)

- At the user's request the check, update notices, schedule, LVFS download with cache and signature verification, the routes `/api/firmware*`, demo, texts, tests and the dependency `klauspost/compress` are dropped. The installed firmware version is still shown for each drive.
- Existing installations: `-firmware` is accepted and ignored. The old keys in `settings.json` remain unchanged and are no longer evaluated. Old log entries about the schedule are no longer displayed, the file remains. The cache `lvfs.json` is not deleted.
- LilChat and web terminal shared three texts of the firmware card ("Save", "Off", demo notice). They now have their own keys. On the phone "Appearance" has its spacing to the page title back.
- Checked: gofmt, go vet, go test, go test -race, go build (Go 1.27.5). Upgrade from v1.8.5 with saved schedule and `-firmware off`. Headless Chrome on a free port with isolated `HOME` at 390, 834 and 1440 px in light and dark, demo in eight languages from 320 px, console without messages. Dashboard, System, Processes, AI usage and LilChat of the demo pixel-identical with v1.8.5.
- Open: Firefox, Safari and real mobile devices. No push, tag or deployment.

## 2027-01-01 – v1.8.7 OpenCode icon in dot style (Codex)

- The custom inline SVG from `brand/opencode.svg` replaces the previous font character in LilChat and the offline demo. The chat header shows 8 × 10 dots with a two-row frame. In the model selection, provider overview and sessions at 18 to 22 px it is 4 × 5 dots. Both grids follow the light and dark colour scheme.
- Dot positions, radii and colour areas compared with the approved draft. The five other provider SVGs are byte-identical with v1.8.6. No third-party graphic adopted, no change to the licence information required.
- Checked with Go 1.27.5 and headless Chrome at 390, 834 and 1440 px in light and dark. gofmt, go vet, go test, go test -race and go build passed. Logged-in chat with simulated OpenCode on a free loopback port and isolated `HOME` as well as offline demo without console errors or warnings.
- Still open: Firefox, Safari and real mobile devices. No external model calls, no push, tag or deployment.

## 2027-01-01 – v1.8.8 Compact README and documentation in docs/ (Claude)

- README cut from 2833 to 421 words: short description, one screenshot (light and dark), features, installation, security note, links, licence. The details are in English in `docs/`: installation, dashboard, web terminal, LilChat, security, options and development with an index. Seven screenshots from the demo in `docs/images/`.
- Statements checked against code and `-h` and corrected: the log records settings also without `-chat` and `-terminal` and names the IP address. Shared settings, terminal and LilChat require the IP address or `-terminal-host`. Newly described are `WorkingDirectory` and `PATH` for LilChat as a service, environment variables, files, outgoing connections and uninstallation. The removed firmware check remains only as a note on the update.
- Checked: gofmt, go vet, go test, go build (Go 1.27.5). All relative links, anchors, images and external addresses reachable, options list consistent with `-h`. Access rules checked with a test server and isolated `HOME`, Codex approvals with Codex 0.180.0 against a local test model. In the program only the version number changed.
- Open: rendering on GitHub only visible after the push. No push, tag or deployment.

## 2027-01-01 – v1.8.9 Multiple devices at the same time for LilChat and terminal (Claude)

- Causes up to v1.8.8: LilChat accepted exactly one connection, and as long as a chat was open there was no one-time code for a second device. An SSH session belonged to the token of the browser that had started it and appeared in exactly one window. A terminal-only login ended with the last SSH session or the service, and from 32 entries the oldest device silently dropped out.
- Each browser logs in on its own and has its own token, of which only the hash is stored (`0600`). Up to ten devices, a new one displaces none. Logging in and out affect only one's own. All logins survive a restart up to the session duration. New card "Logged-in devices" in the settings with remote logout and code for another device.
- LilChat: all devices share the same agents. Whoever opens a chat in the middle of a response gets the state so far and the rest live. One job runs per chat, up to four at once overall. Of several answers to a follow-up question exactly the first counts. Reloading no longer aborts a job, 30 seconds without a browser does. If a device logs out, its job keeps working as long as another one is logged in.
- Terminal: a session is open on several devices at once, all see the same output and may type. The most recently used device determines the size, the others show the same grid scaled down. A hanging device does not slow down the others. Sessions keep running as long as a device of the same Linux user is logged in.
- Security: only the password accepted by SSH counts as a login to the terminal, recognisable by the `LocalCommand` of the own `ssh` process. Before that, a device only sees its own password prompt and, unlike before, can neither read the log nor change the duration. Other people's password prompts and sessions of other Linux users remain invisible, and a console login only applies to the SSH server that verified the password. The token changes with every increase in privileges. While agents are running, still no code lies on the disk; the code for another device exists only in memory (single-use, ten minutes).
- Dashboard: AI usage shows the weekly value per provider, for OpenRouter the amount for the week. Without a weekly value the existing value is shown under its name with the note "no weekly value".
- An independent review before the commit found seven bugs, all fixed and secured with tests. The two most serious: with a planted cookie a foreign terminal would have connected itself to an attacker's password prompt, and without login the memory could be filled. Also an old Codex follow-up question can no longer allow a new command after an agent restart.
- Not restart-proof: running SSH connections and agent jobs end with the service, because they belong to it. The devices stay logged in, chats including history are preserved. Terminal-only logins from v1.8.8 no longer apply, their password was never verified.
- Checked: gofmt, go vet, go test, go test -race, go build (Go 1.27.5). Headless Chrome on a free port with isolated `HOME` and two to three separate profiles at once: LilChat with real OpenCode and simulated provider, terminal with real SSH password login to a test server in a container, plus token change, remote logout, service restart, HTTPS, LilChat only, terminal only and the upgrade from v1.8.8 and back. Codex, Claude and agy with inexpensive models in two chats each at once, test sessions deleted. 390, 834 and 1440 px in light and dark, demo in eight languages and 14 widths from 320 px, console error-free. Unchanged views of the demo pixel-identical with v1.8.8.
- Open: Firefox, Safari and real mobile devices. Very rarely a delayed status response during login can overwrite the new cookie, in which case a second login is needed. No push, tag or deployment.

## 2027-01-02 – Efficiency refactoring: less code, less data (Claude)

- `main.go` is split by topic (6074 lines before, 195 now). HTML, CSS, JavaScript and the dot tables are files in `web/` and `fonts/` instead of Go strings, the page script has one file per view. The layout is described in `docs/development.md`.
- Own production code 20,558 → 19,546 lines, tests 8,000 → 7,800. Private folders, atomic replacement of files, strict JSON, JSON answers, periodic work, requests, dialogs, icons and the session duration now exist once. LilChat and the terminal share one dialog, the shared preferences one table. Unused functions, results, markup, CSS classes and one text are gone.
- Data: the page, the terminal window, the status and the process list are compressed once and then served to every browser that accepts gzip. The page takes 168 KB instead of 599 KB, the terminal window 133 instead of 512, the status every two seconds about 6 instead of 17. Comments and indentation stay out of the delivered page, the texts list their keys once, the fonts are a fifth smaller. Opening a view asks for settings and devices only once. Answers that depend on a login stay uncompressed.
- Unchanged: routes, options, `settings.json` and all stored files, security checks, languages and the demo. Going from the previous build to this one and back with the same home directory works.
- Fixed along the way: a failed Codex request without any output broke the chat view.
- Found, not changed: with a limited OpenRouter key the AI usage view shows the reset time in place of the remaining amount, since v1.3.0.
- Checked: gofmt, go vet, go test, go test -race, go build (Go 1.27.5), coverage 79.7 → 80.4 %. Demo compared with the previous build in headless Chrome: 326 screenshots in eight languages, light and dark, 320 to 2560 px, pixel-identical except for the scroll position of one terminal picture that also varies without changes. LilChat with real OpenCode and a simulated provider, terminal with a real SSH password login in a container, several browser profiles, restart, remote logout, HTTPS, LilChat only, terminal only. Model lists of the real Codex and Claude CLIs unchanged, no message sent to a model.
- An independent review compared old and new with about 1,900 strict JSON bodies, both servers side by side and 45 steps in the browser. It found no security problem and six edge cases. Four are fixed and tested, for example a login code that no longer worked after its file could not be deleted. Two remain: a made-up language in the browser storage of another tab no longer switches to the system language, and a refused duration change in LilChat names the reason.
- The start takes about 0.1 s longer, because the fonts are packed tighter.
- Open: agy only with the simulated CLI. Firefox, Safari and real mobile devices. Deployed to both servers and the demo and pushed afterwards, without a new version or tag.

## 2027-01-02 – v1.9.0 Files and media in LilChat (Codex)

- Attach several files with the picker, drag and drop or paste. Progress, previews, removal and file-only messages work in both themes and eight languages. The offline demo simulates sending and receiving with sample data.
- Direct inputs follow the agent protocol, provider adapter and model capabilities. Other files get a private path for tools. Existing approvals still apply and YOLO starts off. Replies can include embedded media and copies of files named in the working directory.
- Signed-in devices share files across reloads and restarts. Downloads use random IDs, origin and login checks, type detection and safe disposition. HTML and SVG are downloads only. Path traversal, links and special files are blocked. Limits are configurable in `settings.json`. Deleting a chat keeps files still needed by forks and leaves project originals alone.
- Checked gofmt, go vet, go test, go test -race and go build with Go 1.27.5. Headless Chrome at 390, 834 and 1440 px in light and dark with separate browser profiles, reload, restart, previews, downloads and deletion. The final run had no console errors. The demo also passed at 320 px in all eight languages.
- Six live models across OpenCode Zen, OpenRouter and Z.AI returned byte-identical copies of PNG, PDF, TXT, BIN, HTML, SVG, MP4, WAV and ZIP files after tool approval. Only free Zen and OpenRouter models and GLM-5.3-Flash on the Z.AI Coding Plan were used. All test sessions deleted.
- Open: native video understanding and reliable audio recognition remain unconfirmed. Some free endpoints refused requests or were unavailable. Codex, Claude Code and agy tested with simulated CLIs only. Firefox, Safari and physical mobile devices untested. Deployed to the test server, the NAS and the online demo, then released as tag v1.9.0.

## 2027-01-02 – v1.9.1 Readable model selection and free tags in LilChat (Gemini)

- Dynamic model naming and conservative free-model detection in `chat_models.go`: readable model titles on the main line with maker and qualifiers (`Reasoning`, `TEE`) underneath, without a fixed model list or invented version numbers. Redundant provider family prefixes (`gemini-` under `agy`, `claude-` under `claude`) are stripped and leading versions reordered (`gemini-4-neon` → `Neon 4`, `gemini-4-hydrogen` → `Hydrogen 4`, `gemini-helium` → `Helium`). Per-provider disambiguation guarantees no two models share the same visible name, subtitle and free tag.
- Free models carry a visible `FREE` tag (localised across all eight languages using existing dot-font glyphs) and can be filtered with the **All / Free** toggle in the picker. Detection checks real price metadata (including cache and tier fields) before falling back to `:free` / `-free` suffixes; subscription plans (`zai-coding-plan`) and unpriced OpenRouter routers/endpoints are not marked free.
- Raw model IDs remain unchanged for requests and saved sessions, stay searchable alongside readable names and makers, and remain visible in tooltips across the picker, model button, chat headers and session history (including retired models via `modelInfo`). The offline demo shows fictional sample models, makers and free tags.
- Fixed along the way: `closable()` in `web/base.js` checked click coordinates without checking `e.target === dialog`, so keyboard activation (`Enter`/`Space`) or synthetic clicks on buttons inside a `<dialog>` could close it.
- Checked: `gofmt`, `go vet ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`, `go build` (Go 1.27.5). Unit tests in `chat_models_test.go` and client tests in `testdata/chat.js` cover free rules, dynamic naming, unknown models, collisions and search/filtering. Verified in headless Chrome on free port `46191` with isolated `HOME` against live model lists of all six providers (399 models, 23 free, no chat messages sent) and the static offline demo across all eight languages at 320, 390, 834 and 1440 px in light and dark themes, with zero console errors and zero horizontal overflow. Global CLI configurations untouched.
- Open: Firefox, Safari and physical mobile devices unchecked. Deployed to the test server, the NAS and the online demo, then released as tag v1.9.1.

## 2027-01-02 – v1.9.2 Faster media previews in LilChat (Codex)

- Visible draft pictures get a local preview while the original uploads. The chat requests small thumbnails on demand and reuses attachment cards on history updates. Tap an image for the original. Downloads and direct model inputs keep the original bytes.
- The server checks file access before serving even a cached thumbnail. It limits image dimensions before decoding, handles one conversion at a time and stores up to 60 KB per thumbnail with the attachment. EXIF orientation, transparency, GIF and WebP stills, older messages, agent replies and fork cleanup are covered. Added golang.org/x/image v0.45.0 and its license.
- Video and audio cards show metadata until Play, then support byte ranges. PDF and text open on demand. HTML and SVG stay download-only. Updated all eight languages and the dot font.
- Measured with a synthetic 4,201,195-byte JPEG in headless Chromium at 8 Mbit/s and 80 ms latency. First view took 210 ms for 35,654 bytes, down from 4,359 ms. The local draft appeared in 81 ms, down from 8,632 ms.
- Checked gofmt, go vet, go test, go test -race and go build with Go 1.27.5. Also ran focused tests with Go 1.25.0. Checked the chat, draft and offline demo at 390, 834 and 1440 px in both themes with simulated conversations and no provider calls.
- Firefox, Safari, physical phones and a real VPN remain untested. Deployed to the test server, the NAS and the online demo, then released as tag v1.9.2.

## 2027-01-02 – v1.9.3 Dotted conversations in LilChat (Codex)

- Green user bubbles on the right and purple replies on the left have dotted outlines, two-dot tails and a soft glow. Replies show the model name. The three typing dots respect reduced motion. The grid and shadows stay still.
- Messages and drafts use LilDots with Chinese, Japanese, system and emoji fallbacks. LilDotsMono keeps code aligned. The browser formats headings, lists, quotes, tables, links and code using text nodes and a small set of elements. Wide code and tables scroll inside their bubbles. Selecting a complete message preserves its Markdown, and selecting code preserves indentation.
- Live replies carry the model selection to other devices. Saved conversations use the session model when a per-message name is unavailable. The offline demo opens with a storage example in all eight languages and still offers the file and approval example.
- Checked gofmt, go vet, go test, go test -race and go build with Go 1.27.5. Headless Chrome covered 320, 390, 834 and 1440 px in both themes, all eight demo languages, a simulated agent over WebSocket, streaming, joining a running chat, copying, file previews, approvals and long messages. No console errors or page overflow in the final checks.
- No provider requests. Firefox, Safari and physical mobile devices remain untested. Deployed to the test server, the NAS and the online demo, then released as tag v1.9.3.

## 2027-01-02 – v1.9.4 All agent sessions on the system in LilChat (Claude)

- **Sessions → All on this system** lists every saved session of Codex, Claude Code, OpenCode and agy that belongs to the service user, from all working directories and also those started outside LilChat. Entries show agent, title, folder, size, date and subagents. Search, a filter per agent and a read-only view of the conversation (latest 200 messages).
- Sessions can be deleted one by one, by ticking them, with **All visible** and per agent. A confirmation names the number per agent. The server accepts only IDs from its last listing, checks each session again right before deleting it and reports every skipped or failed one. It never follows symbolic links.
- Codex, OpenCode and agy delete through their own interfaces. `claude purge` only works on whole projects including memory, so LilChat removes the files of the single session and its entries in the prompt history. agy leaves the transcript in `brain`, LilChat removes it afterwards, also in the normal session list.
- Locks: open files, process arguments and the registry of Claude Code. Claude Code and agy sessions stay locked for five minutes after the last change. An OpenCode database in use locks all its sessions. A Claude Code process missing from the registry locks its project.
- The message box no longer shows a solid green focus ring. Its dotted frame shows the focus, also for keyboard use.
- Known limits: Codex keeps prompt texts in `~/.codex/history.jsonl`. Sessions in containers, of other users or in private homes of other tools are not listed. agy folders need `sqlite3`.
- Checked gofmt, go vet, go test, go test -race and go build with Go 1.27.5. New tests cover listing, locks, deletion, forks, symbolic links, unknown IDs and missing programs per agent. The service ran with the real CLIs (Codex 0.180.0, OpenCode 1.19.5, agy 1.6.7) on generated data in an isolated home, including two tabs, a restart while reading and 3000 sessions. Headless Chrome covered 390, 834 and 1440 px in both themes and the demo in all eight languages from 320 px. No console errors or page overflow.
- No real session was deleted or changed and no model was called. Claude Code sessions were generated files, not written by the CLI. Firefox, Safari and physical mobile devices remain untested. Deployed to the test server, the NAS and the online demo, then released as tag v1.9.4.

## 2027-01-02 – v1.9.5 Full-screen LilChat on phones (Codex)

- At widths up to 699 px the signed-in chat fills the screen. A compact header shows the provider, status, model, effort and YOLO setting. Messages use 15 px LilDots with closer spacing. The dotted message box grows to four lines and keeps the attachment and send or stop buttons alongside the text.
- The **⋯** menu opens from the bottom. It uses the existing controls for model selection, approvals, sessions including all system sessions, AI usage, terminal access, sign-in duration and logout. Tapping outside, Escape and Back close it and return focus. Both themes and all eight languages work in the offline demo.
- The chat follows the visible viewport and leaves room for screen insets. Opening the keyboard or growing a draft keeps the latest message in view while preserving the position of someone reading further up.
- Passed gofmt, go vet, go test, go test -race and go build with Go 1.27.5. Headless Chrome covered 320, 360, 390, 834 and 1440 px, both themes, all eight languages, a 450 px viewport and simulated keyboard movement. No console errors or page overflow in the final checks. Tablet and desktop layout measurements matched v1.9.4.
- Tested sign-in, a generated system session, file upload, approval, stop and logout on an isolated server with the simulated Codex CLI. No provider requests or changes to real sessions. Physical phones, Safari and Firefox remain untested. Deployed to the test server, the NAS and the online demo, then released as tag v1.9.5.

## 2027-01-02 – v1.10.0 Selectable themes (Codex)

- Classic keeps the original dots and remains the default. Gravity adds a blue to violet gradient, plus signs and soft corners. Synchro uses a violet honeycomb grid, hexagons, green and orange accents, cut corners and warning stripes. The themes cover every view, including both sign-in screens, LilChat and the terminal.
- Settings and the LilChat phone menu offer separate choices for appearance and theme in all eight languages. Existing light, dark and system preferences still work. Direct connections get the shared choices in the initial HTML. Behind a proxy the browser remembers them. The offline demo saves no changes.
- Added tests for validation, partial updates, the activity log, the initial page, proxy access and compressed responses after a theme change. Checked gofmt, go vet, go test, go test -race and go build with Go 1.27.5.
- Headless Chrome covered all three themes in light and dark at 360, 390, 834 and 1440 px, with no console errors or page overflow. Also checked touch emulation, the eight languages, draft retention and the first frames with the settings response delayed. Compared Classic with v1.9.5 at the same demo time. After accounting for the new controls and version, the only differences were a few antialiased pixels, mostly along the split line of the System preview.
- Used isolated test homes, sample data and simulated conversations. No provider requests or changes to real sessions. Physical phones, Safari and Firefox remain untested. Deployed to the test server, the NAS and the online demo, then released as tag v1.10.0.

## 2027-01-02 – v1.10.1 Synchro redesign (Codex)

- Reworked Synchro across the dashboard, System, Processes, Drives, AI usage, Settings, LilChat, the terminal and both sign-in screens. The new design uses violet panels, colored corner marks, segmented dials, dotted numbers and storage bars. The header switches between light and dark.
- Added a Synchro-only 5 min, 15 min and 1 h selector in all eight languages. CPU and RAM share a percentage scale. The chart uses the existing in-memory measurements and leaves gaps where readings are missing. Classic and Gravity keep their automatic time range. The offline demo uses the same controls with its existing three-minute loop. For the five-minute view the server sends CPU and RAM in four-second steps, so the chart stays fine after an hour of recording.
- LilChat shows the sender, model and available timestamps outside the message text. Added tests for time ranges, gaps, aggregation and timestamps in OpenCode, Codex and Claude Code histories.
- Passed gofmt, go vet, go test, go test -race and go build with Go 1.27.5. Headless Chrome covered all themes in light and dark at 360, 390, 834 and 1440 px, all eight languages in Synchro, both sign-in screens, touch controls, chat draft retention and full-screen terminal sizing. No console errors or horizontal page overflow.
- Compared Classic and Gravity with v1.10.0 at the same demo time. Apart from the version and the Synchro preview, only a few edge pixels differed. Tests used isolated homes and simulated agents. No messages went to providers and no real sessions changed. Physical devices, Safari and Firefox remain untested. Deployed to the test server, the NAS and the online demo, then released as tag v1.10.1.
