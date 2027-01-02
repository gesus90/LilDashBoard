# Options

[Documentation](README.md) · [Start options](#start-options) · [Environment variables](#environment-variables) · [Files](#files)

## Start options

`./lildashboard -h` prints this list for your version.

| Option | Default | Meaning |
|---|---|---|
| `-addr` | `:6067` | Address and port, for example `:8080` or `127.0.0.1:6067` |
| `-services` | none | JSON file with [your services](installation.md#add-your-services) |
| `-cert`, `-key` | none | TLS certificate and key (PEM) for [HTTPS](installation.md#https), always both |
| `-filetypes` | `ssd` | Count [file types](dashboard.md#file-types) on `ssd` drives only, on `all` local drives (wakes sleeping HDDs) or `off` |
| `-chat` | off | Enable [LilChat](lilchat.md) |
| `-terminal` | off | Enable the [web terminal](terminal.md) |
| `-terminal-port` | `22` | SSH port on `127.0.0.1` |
| `-terminal-host-key` | `/etc/ssh/ssh_host_ed25519_key.pub` | Trusted public SSH host key, read at startup |
| `-terminal-host` | none | Also allow one exact DNS name for [direct connections](security.md#direct-private-connections): shared settings, activity log, terminal and LilChat |
| `-codex` | `codex` | Name or path of the program, or `off` |
| `-agy` | `agy` | Name or path of the program, or `off` |
| `-claude` | `~/.claude/.credentials.json` | Login file of Claude Code, or `off`. The AI usage only reads it, LilChat lets Claude Code use it |
| `-zai` | `~/.config/lildashboard/zai.key` | File with your Z.AI key, or `off` |
| `-openrouter` | `~/.config/lildashboard/openrouter.key` | File with your OpenRouter key, or `off` |
| `-demo` | none | Write the static [demo](development.md#demo) to this folder and exit |
| `-version` | | Print the version and exit |
| `-firmware` | | Ignored, so that start commands from older versions still work |

The five provider options apply to both the AI usage and LilChat.

## Environment variables

`LILDASHBOARD_CODEX`, `LILDASHBOARD_AGY`, `LILDASHBOARD_CLAUDE`, `LILDASHBOARD_ZAI` and `LILDASHBOARD_OPENROUTER` replace the defaults of the matching options. An option on the command line wins.

## Files

LilDashBoard creates these files as needed, except for the two keys:

| Path | Content |
|---|---|
| `~/.config/lildashboard/settings.json` | Shared settings, session duration and [attachment limits](lilchat.md#file-limits) |
| `~/.config/lildashboard/zai.key`, `openrouter.key` | Your API keys |
| `~/.local/share/lildashboard/auth/sessions.json` | [Signed-in devices](security.md#logins-and-devices) with the hashes of their tokens |
| `~/.local/share/lildashboard/log/` | [Activity log](security.md#activity-log) |
| `~/.local/share/lildashboard/chat/` | LilChat: single-use code and data per working directory |
| `~/.local/share/lildashboard/attachments/` | Private uploads and copies of files in [LilChat](lilchat.md#files-and-media), grouped by working directory and chat |
| `~/.cache/lildashboard/filetypes.json` | Last count of the file types |
| `/run/lildashboard-smart/`, `/run/lildashboard-timings/`, `/run/lildashboard-spd/` | Readings of the optional root helpers |

- The settings, logins and log are only readable for your user (mode `0600`). If other users can access the `auth`, `log` or `chat` folder, LilDashBoard refuses to start with the feature that needs it. The log is always needed.
- `settings.json` is replaced atomically. Unknown fields are kept, and a damaged file is never overwritten.
- Settings that older versions kept in the browser and the session duration from v1.8.2 move to `settings.json` automatically, as long as it has no value of its own. Settings of the removed firmware check are ignored.
- Each browser tab remembers the LilChat conversation and SSH session that was open last.
