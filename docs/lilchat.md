# LilChat

[Documentation](README.md) · [Start](#start) · [As a service](#as-a-service) · [Chat](#chat) · [Files and media](#files-and-media) · [Several devices](#several-devices) · [Agents](#agents) · [Sessions](#sessions)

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

The file only exists while LilChat is not open anywhere, so that no agent can read it. You stay signed in until you log out or the [login expires](security.md#logins-and-devices). For more devices see [below](#several-devices).

## As a service

A systemd user service works in your home directory and does not know your shell's `PATH`. In the `[Service]` section of the [unit](installation.md#run-as-a-service), add the first two lines below, adjust the folders and add `-chat` to `ExecStart`:

```ini
WorkingDirectory=%h/my-project
Environment=PATH=%h/.opencode/bin:%h/.local/bin:/usr/local/bin:/usr/bin:/bin
ExecStart=%h/.local/bin/lildashboard -chat
```

OpenCode is only found through `PATH`. For the other agents LilDashBoard also looks in `~/.local/bin`, `/usr/local/bin` and the nvm folders.

## Chat

Your messages appear on the right. Replies appear on the left with the model name at the top. In the default [Classic theme](dashboard.md#settings), your bubbles are green and replies are purple. For older conversations where the agent only reports a model for the whole session, LilChat uses that name for each reply. Three small symbols move while the agent works. They stay still if you prefer reduced motion on your device.

Synchro shows the sender and model above the message bubbles. It groups dated messages by day and shows the time when available. Some agents only record when a reply finished. Messages without timing information have no timestamp. On a phone the top bar shows the provider and model. The effort level and YOLO setting appear below the input.

Classic and Gravity use LilDots for the message box and conversation. Synchro uses the regular text and monospace fonts on your device. Your device supplies emoji and any characters missing from the bundled fonts. LilChat formats Markdown headings, lists, quotes, tables, bold text, links and code. Code uses a fixed-width font. Scroll sideways inside a wide table or code block to see the rest.

Select the whole message text to copy the original Markdown. Select code to copy it with its spacing and indentation. HTML stays plain text, and Markdown images never load automatically.

Choose a model and effort level below the message box or in the **⋯** menu on a phone. Both lists come from the agents. If a provider is missing, the model list says why.

Model names are formatted dynamically into readable titles with the maker and qualifiers underneath where applicable. Verified free models carry a **FREE** tag and can be filtered with the **All / Free** toggle in the picker. Detection uses price metadata first and falls back to `:free` or `-free` suffixes; when unclear (for example flat-rate subscriptions or unpriced OpenRouter routers), models are not marked free. The raw model ID stays unchanged for requests and saved sessions, remains searchable alongside the readable name and maker, and is shown in tooltips.

Every tool call waits for your approval. **YOLO** answers these requests automatically for one message. It is off by default, asks for confirmation and never turns off the approvals in the agent itself.

When a provider reports a limit, an outage or a retired model, LilChat says so and shows the time of the next attempt.

Requests in different chats can run at the same time, up to four. You can leave a chat while it is working. The list shows where an agent is running or waiting for you.

Running requests stop 30 seconds after the last browser has left LilChat, and at once when the last device logs out. Reloading the page does not stop them.

The agents read their models and logins when they start. After signing in to a CLI or adding a key, reload the page or choose **Refresh** in the model list. Both take effect only while no request is running.

### On a phone

After you sign in, LilChat fills the screen. The top bar shows the provider, connection status, model, reasoning effort (when available) and YOLO setting. Tap **‹** to return to the dashboard without signing out.

The message box grows to four lines. Tap **+** to attach files and **↑** to send. While the agent works, the arrow becomes a stop button. Tool requests appear in the conversation. The latest message stays in view when the keyboard opens, unless you scrolled up to read older messages.

Tap **⋯** to open the menu at the bottom of the screen. You can switch models, set the effort, choose **Ask first** or **YOLO**, and open **Sessions** to start a new chat or browse [all sessions on the system](#all-sessions-on-this-system). Use **Appearance** and **Theme** here to change the [page settings](dashboard.md#settings) while keeping your draft. The menu also has AI usage, the terminal if enabled, your sign-in duration, the dashboard and logout. Tap outside the menu, press Escape or use the Back button to close it.

## Files and media

Use **+**, drop files into LilChat or paste them into the message box. You can add several files, check the previews and remove any with **×**. Send once the uploads finish. The message text is optional. You can also paste an HTTP or HTTPS address as a link. LilChat never fetches a link for a preview.

Files go to the server as soon as you add them. Only your signed-in device can use the draft. Sending shares the files with all your LilChat devices. Each file in your message shows how it reached the agent.

- **Direct input** means LilChat included the contents in the prompt. It sends small UTF-8 text files as text. For other files it checks the agent and the model. A provider can still refuse a request or fail to interpret the contents.
- **Path for tools** means the agent gets a path on the server. This also works for archives, binaries and saved websites. A suitable tool and your approval may be needed. If the model reports that it cannot use tools, the card warns you.
- Only send files you trust. Direct inputs can go to the provider without a tool prompt. Check the command before approving it, especially when handling untrusted files. LilChat stores uploads without execute permission. An approved shell command still runs with the agent's permissions.

| Agent | How LilChat selects direct input |
|---|---|
| OpenCode, including OpenRouter and Z.AI | The model's attachment and input capabilities in `/config/providers` and the provider adapter. With OpenCode 1.19.5, video goes directly through the OpenRouter adapter only when the model accepts it. The two OpenAI adapters used by Zen and Z.AI cannot pass video. |
| Codex | Image and audio when listed in `model/list` under `inputModalities` |
| Claude Code | Image and PDF blocks in the user message |
| agy | Image and audio when advertised by the running ACP agent in `promptCapabilities` |

For a file you want back, ask the agent to save it **in the working directory** and name it in the reply. A relative path in backticks works well, including for names with spaces. LilChat also looks for files in completed tool calls and supports embedded media in replies. It does not scan the whole working directory. Files outside it, hidden paths, links, special files and known login files are excluded.

### Previews

The chat keeps a copy when it finds a file. **↓** downloads the original. The agent also gets the original bytes when an image is sent directly. The static demo uses sample attachments and stays offline.

- **Pictures** appear as you scroll to them. While an upload is in progress, the browser makes a small preview locally. Tap the picture after upload to open the full image in a new tab. Animated GIF and WebP previews show a still frame.
- **Video and audio** show the file name, size and format. Press **Play** to load the media. Browsers can request just the byte ranges they need for playback and seeking.
- **Preview** opens a PDF in the browser's viewer or reads the first 4 KiB of a text file. Other files, including HTML and SVG, are downloads only.

For pictures in messages, including older chats and agent replies, the server creates a thumbnail on first view. It keeps a private copy alongside the attachment, up to 640 pixels on the longest side and 60 KB per picture. Detailed images may use fewer pixels to fit. Browser caches must check access again with the server. No external conversion program is needed.

The server checks image dimensions before decoding and processes one picture at a time. Files above 64 MiB, images above 24 million pixels or 32,768 pixels on either side, and images the decoder cannot read remain available for download without a thumbnail.

Deleting a session removes its attachments and thumbnails. Forks keep shared files until the last reference is deleted. Originals in the working directory are left alone. Agent histories and the provider's own retention rules also apply.

### File limits

To change the defaults, add `chatFiles` to `~/.config/lildashboard/settings.json` and restart LilDashBoard. Keep any existing settings. All three values are optional positive integers.

```json
{
  "chatFiles": {
    "fileMiB": 64,
    "sessionMiB": 512,
    "perMessage": 12
  }
}
```

- `fileMiB` limits each upload or saved reply file. It must fit within `sessionMiB`, which covers uploads and copies together per chat and separately limits the pool of drafts. The maximum is 1 TiB. Unsent drafts expire after one hour or on restart.
- `perMessage` limits the number of files per message, up to 64.
- To keep agent requests bounded, direct inputs have a separate budget of 12 MiB per message, including at most 32 KiB of text files. Larger files use the tool path. Provider limits may be lower.

## Several devices

![Signed-in devices with a code for a new one](images/devices.png)

Each device signs in by itself, in one of three ways:

- with the code from the file above
- with a code from a device that is already signed in: **Settings → Signed-in devices → Add device**. It works once and for ten minutes
- without a code, if you already signed in to the [web terminal](terminal.md) there as the user that runs LilDashBoard

All devices see the same chats. Open one while an agent is working and you get the answer so far and everything that follows. Each device can look at a different chat.

- An approval counts once: the first answer from any device wins. YOLO still covers a single request, and every device watching it shows that it is on.
- A chat takes one request at a time. Your draft stays when a message arrives from another device.
- Logging out affects only this device.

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
- The normal list only contains sessions LilChat created itself, separately for each working directory. Only these can be continued, renamed, forked or archived here. Everything else is under [All on this system](#all-sessions-on-this-system).
- Titles, pins and the archive for Codex, Claude and agy exist only in LilChat. Codex sessions are stored with your other Codex sessions.
- Codex keeps a session until its forks are deleted.

### All sessions on this system

**Sessions → All on this system** lists every saved session of Codex, Claude Code, OpenCode and agy that belongs to the user running LilDashBoard. This includes sessions from a terminal or an editor and from all working directories of LilChat. Each entry shows the agent, title, project folder, size and date. Sessions of subagents count as part of the session that started them.

- Search by title or folder, or filter by agent. Select a session to read it. You cannot continue it there. Long conversations show the latest 200 messages, at most 4 MiB, and attachments are left out.
- Delete a single session, the ones you ticked, **All visible**, or all sessions of one agent. LilChat asks first and shows the number per agent. **Deleting is permanent.**
- Sessions in use are locked. LilChat checks this again right before it deletes each session, and bulk deletion skips them. The result names every session that was skipped or failed, with the reason.
- Logins, settings, rules, memory and project files are never deleted.

| Agent | Locked while | How it is deleted |
|---|---|---|
| Codex | A process has the session open or was started with its ID | By Codex, together with its subagents. A session with forks can only go together with them or after them. |
| Claude Code | Claude Code lists it as running, a process was started with its ID, or it changed in the last five minutes. A Claude Code process that is not listed locks all sessions of its project. | Claude Code can only delete whole projects, including memory. LilChat removes the files of the one session: transcript, subagents, file history, tasks, debug log, pasted images and its entries in the prompt history. |
| OpenCode | Another program has the OpenCode database open. It does not show which session is in use, so all of them are locked. | By OpenCode, together with child sessions |
| agy | A process has the session open, or it changed in the last five minutes | By agy. LilChat then removes the transcript that agy leaves in its `brain` folder. |

Good to know:

- Codex keeps the text of your prompts in `~/.codex/history.jsonl`, also after a session is deleted.
- LilChat looks in the usual folders, in `CODEX_HOME`, in `XDG_DATA_HOME` for OpenCode, next to the file given with `-claude` and in its own folders. Sessions of other Linux users, in containers or in private folders of other tools do not appear.
- OpenCode and agy are needed to delete their sessions, and Codex and OpenCode also to list them. An agent turned off with `off` is not listed.
- agy only stores the project folder in a database. It is shown if `sqlite3` is installed.

Tested with OpenCode 1.19.5, Codex 0.180.0, Claude Code 2.1.322 and agy 1.6.7. After updating an agent, check with a harmless command that it still asks. The stored sessions of Claude Code were checked with version 2.1.358.
