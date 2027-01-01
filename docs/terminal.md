# Web terminal

[Documentation](README.md) · [Start](#start) · [Sessions](#sessions) · [Keys and clipboard](#keys-and-clipboard)

![Web terminal with the simulated demo shell](images/terminal.png)

The terminal opens a local SSH login in the browser. It is off by default.

> [!WARNING]
> Over plain HTTP, passwords and commands cross the network in clear text. Use [HTTPS](installation.md#https) or a direct Tailscale connection. Keep the port private and never publish it through a proxy or tunnel.

## Start

You need the OpenSSH client and, on the same server, an SSH server that accepts password logins on `127.0.0.1`. Its public host key must be readable.

```bash
./lildashboard -terminal
```

Open the page with the IP address of the server, or `localhost` on the server itself. Other addresses are [refused](security.md#direct-private-connections). Enter your Linux username, then type your password at the SSH prompt.

SSH verifies the host key and handles the login. LilDashBoard relays the bytes without storing, checking or logging passwords. The usual `sudo` rules of your account apply. Keys, agents and your `~/.ssh/config` are not used.

SSH sees a local connection. If your SSH server has special rules for local logins, check them first.

If SSH uses a different port or host key, set `-terminal-port` and `-terminal-host-key`. See [Options](options.md#start-options).

## Sessions

- A session keeps running on the server when you reload, switch views, close the browser or lose the connection. The same browser reconnects automatically and gets the latest output (up to 512 KiB, kept in RAM).
- Running and detached sessions stay visible and can be ended individually. Logging out ends all of them.
- Sessions expire with the [login](security.md#logins-and-sessions), by default after five days without use.
- A restart of LilDashBoard ends all SSH sessions.

Limits: two sessions per address and four in total. Each start allows one password attempt. Within five minutes, five starts per address and 30 in total are possible, including successful ones.

## Keys and clipboard

Copy and paste with Ctrl+Shift+C and Ctrl+Shift+V or the buttons. The buttons may need HTTPS and the permission of the browser.

On touchscreens, use the extra keys below the terminal. Tap Ctrl before a letter.

The font can be switched between `Dots` and `Mono`.
