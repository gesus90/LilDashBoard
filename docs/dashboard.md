# Dashboard

[Documentation](README.md) · [Overview](#overview) · [System](#system) · [Processes](#processes) · [Drives](#drives) · [AI usage](#ai-usage) · [Settings](#settings)

Everything is read without root. What your server does not report shows as `—`.

## Overview

The first view shows CPU, RAM, disks, temperature, network, disk I/O, storage, uptime, load, containers, [your services](installation.md#add-your-services) and the [AI usage](#ai-usage) of the week. Values refresh every two seconds. The history covers up to one hour, lives in memory and starts again after a restart.

In [Synchro](#settings), choose **5 min**, **15 min** or **1 h** on the CPU and RAM chart. Both curves use the same percentage scale. Green shows CPU load and orange shows RAM use. If the server has only been running for a few minutes, the chart shows when recording began and leaves the earlier part blank. Point at the chart or focus it and use the arrow keys to inspect a reading. The range starts at five minutes each time you load the page. Classic and Gravity keep their automatic time range.

- A warning at the top links to [Drives](#drives) when a disk or array needs attention.
- Containers are counted if your user may access the Docker or Podman socket.

If an update is slow or fails, the status indicator changes color. After 15 seconds without a successful update, the dashboard dims the readings and shows their age. It checks again as soon as you return to the tab.

## System

![System view with load per core, RAM breakdown and modules](images/system.png)

The values come from `/proc`, `/sys` and the udev database.

- **Temperature per core** needs the Intel `coretemp` sensor. AMD, ARM and most virtual machines report none.
- **RAM modules** come from the firmware tables that udev reads at boot. They are often missing in virtual machines and containers. Mixed modules show every value, for example `5600 / 4800 MT/s`.
- **RAM voltage** is often missing: udev rounds both 1.1 V and 1.2 V to `1`, so LilDashBoard shows `—` instead.
- **Channels** are counted only if the firmware names them.
- **RAM timings** need an [optional helper](../contrib/spd/README.md) that runs as root. It reads the active timings from the memory controller of some Intel CPUs, or the JEDEC profile stored in the modules. The page labels them “active” or “SPD profile”. Read its security notes before installing it.

## Processes

Like a task manager, but read only: LilDashBoard cannot stop or change a process. You can sort, search and show kernel threads.

- **CPU** is the share of the whole CPU: 100% means all CPU threads are busy, one busy thread out of 16 shows as 6.3%. `top` counts per thread and would show 100% there.
- **RAM** is the resident memory (RSS). It includes shared memory, so the sum can be higher than the RAM in use.
- Processes are only measured while someone has the view open.
- If your system hides the processes of other users (`hidepid`), they are missing or show as `—`.

## Drives

![Drives view with two RAID arrays and standalone drives](images/drives.png)

Disks are grouped by Linux md array. Expand an array for its members or a disk for its measurements, their age and the installed firmware version. Readings are refreshed at most once a minute.

The dashboard warns about degraded or inactive arrays, rebuilds, failed SMART checks, sector errors, worn drives and temperatures of 55 °C or higher.

The values come from sysfs, `/proc/mdstat`, udev and matching attribute logs of smartd. LilDashBoard never opens disk devices itself. For the SATA health verdict, also behind a SAS HBA, install the [optional SMART timer](../contrib/smart/README.md). Attribute logs alone can supply sector counts. Check the age of the last reading, especially during standby.

### File types

Each drive shows how much space media, programs, archives, source code, documents, databases and everything else use. This is an estimate based on file extension, size and execute permission. LilDashBoard never opens a file.

- Counting starts when someone opens Drives. It runs in the background with low priority, at most once a day per file system.
- “Not readable” is used space that LilDashBoard cannot reach without root, plus file system overhead.
- Btrfs subvolumes only count if they are mounted themselves, because they could be snapshots.
- Network drives are never counted.
- HDDs and unknown drive types are left alone so they can stay asleep. Start with `-filetypes all` to count them too. Many virtual machines report their disk as an HDD and need this option as well. `-filetypes off` turns counting off.

## AI usage

![AI usage with limits of Codex, Claude, Gemini and Z.AI and spending at OpenRouter](images/usage.png)

LilDashBoard uses the logins that already exist on your server. Set up only what you use:

| Provider | What you need |
|---|---|
| Codex | `codex` installed and signed in |
| Claude | Claude Code installed and signed in |
| Gemini | `agy` (Antigravity CLI) installed and signed in |
| Z.AI | your GLM Personal Coding Plan key in `~/.config/lildashboard/zai.key` |
| OpenRouter | your API key in `~/.config/lildashboard/openrouter.key` |

Protect the key files with `chmod 600`. Other locations are possible with [start options](options.md#start-options).

- The first view shows the current week of each provider: the share of the weekly limit, or the amount spent at OpenRouter. If a provider reports no weekly value, its longest other window appears under its own name with the note “no weekly value”. Nothing is converted. A shorter window that is almost used up is mentioned next to the week.
- Values are updated every five minutes. After a short failure the last values stay for up to an hour.
- The Claude login is only read, never renewed. If it has expired, open Claude Code once.
- Z.AI limits come from an unofficial endpoint. Team plans may return none.
- Manual resets are only shown, never redeemed.
- Turn a provider off with `off`, for example `-codex off`. This also turns it off in [LilChat](lilchat.md).

## Settings

Choose **Light**, **Dark** or **System** under **Appearance**. System follows the color scheme of each device. Under **Theme**, choose the shapes and colors you want to use throughout the dashboard, LilChat, the terminal and their sign-in screens.

| Theme | What changes |
|---|---|
| Classic | The original dot pattern and rounded outlines. This is the default. |
| Gravity | A blue to violet gradient, plus signs in the charts, soft corners and gradient chat bubbles |
| Synchro | Violet panels with colored corner marks, segmented dials, dotted numbers and three rows of dots for storage use |

Each theme works with any appearance setting. In Synchro the sun or moon in the header switches between Light and Dark. Choose System in Settings to follow your device again. In LilChat on a phone, tap **⋯** to change either setting without leaving the conversation. The [offline demo](development.md#demo) lets you try all six combinations and resets them when you reload.

Available languages are English, German, Chinese (simplified), Japanese, Spanish, French, Portuguese and Italian. By default the page follows the browser language and falls back to English.

Language, appearance, theme, process sorting, the kernel thread switch, the terminal font and the session duration are stored on the server and shared across your devices. This needs a [direct private connection](security.md#direct-private-connections). Otherwise, for example behind a proxy, language, appearance, theme and sorting stay in that browser.

The settings also show your [signed-in devices](security.md#logins-and-devices) and the [activity log](security.md#activity-log).
