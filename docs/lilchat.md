# LilChat

[Documentation](README.md) · [Start](#start) · [As a service](#as-a-service) · [Chat](#chat) · [Agents](#agents) · [Sessions](#sessions)

![LilChat with a session list, a tool call waiting for approval and AI usage](images/chat.png)

LilChat brings coding agents that are installed on your server into the browser. It is off by default, and its page then shows how to start it.

> [!WARNING]
> **The agents run with the permissions of the dashboard user.** Only approve commands and file access you trust. The selected provider receives your prompt and may receive file contents and tool output. Use [HTTPS](installation.md#https) or a direct Tailscale connection.

## Start

1. Install and sign in to at least one agent: [OpenCode](https://opencode.ai/), [Codex](https://developers.openai.com/codex/cli/), [Claude Code](https://code.claude.com/docs/) or [Antigravity CLI](https://antigravity.google/docs/ide/extensions/acp/) (`agy`). OpenCode also works without an account.
2. Start LilDashBoard in the directory the agents should work in:

   ```bash
   cd ~/my-project
   /path/to/lildashboard -chat
   ```

3. Open the page with the IP address of the server and choose LilChat. Other addresses are [refused](security.md#direct-private-connections).
4. Read the single-use code as the dashboard user, locally or over SSH, and enter it:

   ```bash
   cat ~/.local/share/lildashboard/chat/login
   ```

The file only exists while no chat is open. You stay signed in until you log out or the [login expires](security.md#logins-and-sessions).

## As a service

A systemd user service works in your home directory and does not know your shell's `PATH`. In the `[Service]` section of the [unit](installation.md#run-as-a-service), add the first two lines below, adjust the folders and add `-chat` to `ExecStart`:

```ini
WorkingDirectory=%h/my-project
Environment=PATH=%h/.opencode/bin:%h/.local/bin:/usr/local/bin:/usr/bin:/bin
ExecStart=%h/.local/bin/lildashboard -chat
```

OpenCode is only found through `PATH`. For the other agents LilDashBoard also looks in `~/.local/bin`, `/usr/local/bin` and the nvm folders.

## Chat

Choose a model and effort level below the message box. Both lists come from the agents. If a provider is missing, the model list says why.

Every tool call waits for your approval. **YOLO** answers these requests automatically for one message. It is off by default, asks for confirmation and never turns off the approvals in the agent itself.

When a provider reports a limit, an outage or a retired model, LilChat says so and shows the time of the next attempt.

Only one browser can use LilChat at a time. Opening it in a second tab of the same browser takes over the connection. Closing the tab stops running agents, but you stay signed in. Logging out also ends linked terminal sessions and creates a new code.

## Agents

LilChat starts every agent with its own strict settings, so your normal configuration cannot skip approvals.

| | Approvals | After approval | Login |
|---|---|---|---|
| OpenCode | Every tool call, including reading files | No sandbox | Own data, keys for OpenRouter and Z.AI from LilDashBoard |
| Codex | Every command and file change | Sandbox: may write to the working directory, no network, no access to login files | Your Codex login |
| Claude Code | Every tool call, including reading files | No sandbox | Your Claude Code login |
| agy | Every tool call, including reading files | May run outside the sandbox | Your Google login in agy |

### OpenCode

- It runs as a password-protected local server with its own data per working directory. Your own OpenCode configuration, `~/.opencode` and login are left alone.
- The free models of OpenCode Zen work without an account. OpenRouter and the Z.AI Coding Plan use the [key files of the AI usage](dashboard.md#ai-usage). Free models are listed first.
- OpenCode does not ask about shell commands without a program, such as `> file`, so LilChat refuses them.
- If other settings, for example in `/etc/opencode`, would skip approvals, OpenCode stays off.

### Codex

- It runs as `codex app-server`. Codex may ask to run a command outside its sandbox.
- Web search, MCP servers, hooks, plugins, subagents and project instructions are off.
- If you have your own rules in `~/.codex/rules`, Codex stays off, because they could skip approvals.

### Claude Code

- It runs as `claude -p` with a private configuration folder per working directory.
- Your settings, MCP servers, hooks, plugins and `CLAUDE.md` are not loaded. Subagents are off.

### agy

- It runs as `agy acp` with a private profile per working directory and a link to your login.
- The lowest available effort is preselected. Messages cannot start with `/`.
- Hooks, plugins or MCP configurations in the project keep agy off.

## Sessions

You can pin, rename, fork, archive and delete sessions. Opening a session restores its model. If that model is no longer available, choose another one before sending.

- A session stays with its agent. Picking a model of another agent starts a new chat.
- LilChat only lists, changes and deletes sessions it created itself, separately for each working directory.
- Titles, pins and the archive for Codex, Claude and agy exist only in LilChat. Codex sessions are stored with your other Codex sessions.
- Codex keeps a session until its forks are deleted.

Tested with OpenCode 1.19.5, Codex 0.180.0, Claude Code 2.1.322 and agy 1.6.7. After updating an agent, check with a harmless command that it still asks.
