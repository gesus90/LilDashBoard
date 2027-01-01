# Security and privacy

[Documentation](README.md) · [Who can see what](#who-can-see-what) · [Direct private connections](#direct-private-connections) · [Logins and sessions](#logins-and-sessions) · [Activity log](#activity-log) · [Outgoing connections](#outgoing-connections)

## Who can see what

**The dashboard has no login.** Anyone who can reach the page can see your server data. Use it only on a trusted network or VPN. To limit it to the server itself, start it with `-addr 127.0.0.1:6067`.

| Area | Access |
|---|---|
| Dashboard, system, processes, drives, AI usage | Everyone who can reach the page |
| Language, theme and other shared settings | Everyone with a direct private connection |
| Activity log, session duration | Signed in to LilChat, or to the terminal if LilChat is off |
| [Web terminal](terminal.md) | Off by default, Linux username and password |
| [LilChat](lilchat.md) | Off by default, single-use code from the server |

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

## Logins and sessions

The web terminal and LilChat share one login per browser:

- After signing in, the browser holds a random token in a cookie (`HttpOnly`, `SameSite=Strict`, and `Secure` over HTTPS). The server stores only its SHA-256 hash.
- The login expires after five days without use. While signed in you can set 1 to 365 days, or `0` for unlimited. A shorter duration applies immediately.
- A LilChat login survives reloads and restarts of the browser and the service. A login used only for the terminal ends with its last SSH session or a service restart.
- Logging out revokes the token on the server and ends the linked SSH sessions.
- LilChat accepts five code attempts per address and 30 in total within five minutes. The terminal has its [own limits](terminal.md#sessions).

## Activity log

LilDashBoard records setting changes and, with `-chat` or `-terminal`, logins, failed attempts, logouts and expirations. An entry contains the time, the event, the IP address of the browser if known and the changed values.

Passwords, tokens, single-use codes, keys, usernames and the contents of chats or terminals are never logged.

The log is in `~/.local/share/lildashboard/log/events.jsonl`. A new file starts at 256 KiB, and three older ones are kept. With `-chat` or `-terminal`, **Settings** shows the latest 100 entries after you sign in.

## Outgoing connections

The page loads nothing from other servers. LilDashBoard itself only connects to:

- the addresses in your `services.json`
- Anthropic, Z.AI and OpenRouter for the [AI usage](dashboard.md#ai-usage), if a login or key exists

The `codex` and `agy` programs contact their own providers when LilDashBoard asks them for the usage, and so do the agents in LilChat. Turn a provider off with `off`, for example `-claude off`.
