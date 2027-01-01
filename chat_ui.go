package main

import (
	_ "embed"
	"strings"
)

type chatMode int

const (
	chatDisabled chatMode = iota
	chatBlocked
	chatLive
)

var (
	//go:embed chat/chat.css
	chatCSS string
	//go:embed chat/panel.html
	chatPanel string
	//go:embed chat/login.html
	chatLogin string
	//go:embed chat/chat.js
	chatScript string
	//go:embed chat/live.js
	chatConnect string
	//go:embed chat/demo.js
	chatDemo string
)

func chatPage(mode chatMode, demo bool) (string, string) {
	login, adapter := chatLogin, chatConnect
	if demo {
		login, adapter = "", chatDemo
	} else if mode != chatLive {
		reason, example := "chat.disabled", `<code>./lildashboard -chat</code>`
		if mode == chatBlocked {
			reason, example = "chat.blocked", ""
		}
		return `<div id="chat" hidden><div class="card chat-login"><div class="chat-brand"><i class="ic" aria-hidden="true">/*bubble*/</i>LilChat</div><p data-t="` + reason + `"></p>` + example + `</div></div>`, ""
	}
	return `<div id="chat" hidden>` + login + chatPanel + "</div>\n", strings.Replace(chatScript, "/*ADAPTER*/", adapter, 1)
}
