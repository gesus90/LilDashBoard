# Web terminal

[Documentation](README.md) · [Start](#start) · [Sessions](#sessions) · [Several devices](#several-devices) · [Keys and clipboard](#keys-and-clipboard)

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

SSH verifies the host key and handles the login. LilDashBoard relays the bytes without storing, checking or logging passwords. It only notices that SSH accepted the login, and that signs in this browser. The usual `sudo` rules of your account apply. Keys, agents and your `~/.ssh/config` are not used.

SSH sees a local connection. If your SSH server has special rules for local logins, check them first.

If SSH uses a different port or host key, set `-terminal-port` and `-terminal-host-key`. See [Options](options.md#start-options).

## Sessions

- A session keeps running on the server when you reload, switch views, close the browser or lose the connection. The browser reconnects automatically and gets the latest output (up to 512 KiB, kept in RAM).
- **Sessions** lists everything that is running. You can open or end each one.
- Every new session asks for the password again, because LilDashBoard does not store it.
- A restart of LilDashBoard ends all SSH sessions. The connection belongs to the service and cannot survive it. Your devices stay [signed in](security.md#logins-and-devices).

Limits: ten sessions in total. Only two per address and four altogether can wait for a password at the same time. Each start allows one password attempt. Within five minutes, five starts per address and 30 in total are possible, including successful ones.

## Several devices

Sign in once on each device with your Linux password. From then on it shows the running sessions of all your devices, and you can open the same session on several of them:

- Everyone sees the same output and can type. Input is passed on in the order it arrives.
- The device used last sets the size. The others show the same lines, in a smaller font if needed. Type or tap to take over.
- A slow or frozen device does not hold up the others. It reconnects and catches up.
- Logging out affects only this device. A session ends when nobody who may see it is signed in anymore.

Devices only see sessions of the Linux user they signed in as. A [LilChat](lilchat.md) login counts as the user that runs LilDashBoard. As long as a new device has not entered the right password, nobody else sees its session.

## Keys and clipboard

Copy and paste with Ctrl+Shift+C and Ctrl+Shift+V or the buttons. The buttons may need HTTPS and the permission of the browser.

On touchscreens, use the extra keys below the terminal. Tap Ctrl before a letter.

The font can be switched between `Dots` and `Mono`.
