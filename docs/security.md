# Security and privacy

[Documentation](README.md) · [Who can see what](#who-can-see-what) · [Direct private connections](#direct-private-connections) · [Logins and devices](#logins-and-devices) · [Activity log](#activity-log) · [Outgoing connections](#outgoing-connections)

## Who can see what

**The dashboard has no login.** Anyone who can reach the page can see your server data. Use it only on a trusted network or VPN. To limit it to the server itself, start it with `-addr 127.0.0.1:6067`.

| Area | Access |
|---|---|
| Dashboard, system, processes, drives, AI usage | Everyone who can reach the page |
| Language, theme and other shared settings | Everyone with a direct private connection |
| Signed-in devices | Devices of the same user |
| Activity log, session duration | Signed in to LilChat, or to the terminal if LilChat is off |
| [Web terminal](terminal.md) | Off by default, Linux username and password |
| [LilChat](lilchat.md) | Off by default, single-use code or the Linux password of the user that runs LilDashBoard |

Some details never reach the browser:

- **Processes:** command lines, environment, paths and open files are never read. Only the short process name (up to 15 characters, longer for kernel threads) and the user are sent.
- **Hardware:** serial numbers, asset tags and part numbers of RAM modules and serial numbers of drives stay on the server.
- **File types:** only the total size and number of files per group are sent, no names, paths or extensions.
- **Services:** a separate `check` address stays on the server.
- **AI usage:** keys and logins stay on the server. Plans, limits and spending are visible on the page.

## Direct private connections

Shared settings, the activity log, the web terminal and LilChat only accept direct connections:

- The browser must have a loopback or private address, or one from the [shared range used by Tailscale](https://tailscale.com/docs/concepts/tailscale-ip-addresses).
- The address bar must show the IP address of the server, or `localhost` on the server itself. To use a DNS name, allow exactly one with `-terminal-host server.example.lan`.
- Requests with forwarding or Cloudflare headers are blocked. A relay that removes every sign of forwarding can still look local, so never publish the port through a proxy or tunnel.

Over HTTP, the password, the LilChat code and all content cross the network in clear text. Use [HTTPS](installation.md#https) or a direct Tailscale connection.

## Logins and devices

The web terminal and LilChat share one login per browser. You can be signed in on up to ten devices at the same time. Signing in or out on one does not affect the others, and a new device never replaces an old one.

**Settings → Signed-in devices** lists them and logs out any of them at once.

- Every device signs in by itself and holds its own random token in a cookie (`HttpOnly`, `SameSite=Strict`, and `Secure` over HTTPS). The server stores only its SHA-256 hash, together with a coarse name such as “Firefox · Linux”, the times and the Linux user. No password is stored anywhere.
- The terminal signs in a device only after SSH has accepted the password. Until then the device has access to nothing but its own password prompt, and other devices do not see it.
- A device sees only devices and terminal sessions of its own Linux user. It can also type in them, so do not leave a root shell open.
- A device signed in to LilChat can read and delete [all saved agent sessions](lilchat.md#all-sessions-on-this-system) of the user that runs LilDashBoard, including those from a terminal. The browser only gets IDs from the last listing, never paths, and the server does not follow symbolic links when it deletes.
- A LilChat code stands for the user that runs LilDashBoard, because only that user can read it. A device signed in to LilChat therefore sees the terminal sessions of that user. This applies only if the terminal uses the SSH server of this machine, not one in a container. Terminal logins count only for the SSH server that checked the password. They end if you point the terminal to a different one.
- Logins survive restarts of the browser and the service. They expire after five days without use. While signed in you can set 1 to 365 days, or `0` for unlimited. A shorter duration applies immediately to all devices.
- Logging out revokes the token on the server and closes the connections of that device. A terminal session that no other device can reach ends with it.
- The token changes whenever a device gains rights, so a cookie planted before the login is worthless.
- While agents are running, there is no login code on the disk. A code from a signed-in device exists only in memory, works once, expires after ten minutes and ends when that device logs out.
- LilChat accepts five code attempts per address and 30 in total within five minutes. The terminal has its [own limits](terminal.md#sessions).

If ten devices are signed in and you can reach none of them, stop LilDashBoard, delete `~/.local/share/lildashboard/auth/sessions.json` and start it again. This logs out every device.

## Activity log

LilDashBoard records setting changes and, with `-chat` or `-terminal`, logins, codes for new devices, failed attempts, logouts and expirations. It also records how many sessions were deleted per agent under **All on this system**. An entry contains the time, the event, the IP address of the browser if known and the changed values.

Passwords, tokens, single-use codes, keys, usernames and the contents of chats or terminals are never logged.

The log is in `~/.local/share/lildashboard/log/events.jsonl`. A new file starts at 256 KiB, and three older ones are kept. With `-chat` or `-terminal`, **Settings** shows the latest 100 entries after you sign in.

## Outgoing connections

The page loads nothing from other servers. LilDashBoard itself only connects to:

- the addresses in your `services.json`
- Anthropic, Z.AI and OpenRouter for the [AI usage](dashboard.md#ai-usage), if a login or key exists

The `codex` and `agy` programs contact their own providers when LilDashBoard asks them for the usage, and so do the agents in LilChat. Turn a provider off with `off`, for example `-claude off`.
