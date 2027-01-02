package main

import "strings"

type chatMode int

const (
	chatDisabled chatMode = iota
	chatBlocked
	chatLive
)

func chatPage(mode chatMode, demo bool) (html, js string) {
	login, adapter := asset("chat/login.html"), "chat/live.js"
	if demo {
		login, adapter = "", "chat/demo.js"
	} else if mode != chatLive {
		reason, example := "chat.disabled", `<code>./lildashboard -chat</code>`
		if mode == chatBlocked {
			reason, example = "chat.blocked", ""
		}
		return `<div id="chat" hidden><div class="card chat-login"><div class="chat-brand"><i class="ic" aria-hidden="true">/*bubble*/</i>LilChat</div><p data-t="` + reason + `"></p>` + example + `</div></div>`, ""
	}
	panel := strings.Replace(asset("chat/panel.html"), "<!--DURATION-->", durationHTML("chat"), 1)
	js = strings.NewReplacer(
		"/*FILES*/", asset("chat/files.js"),
		"/*MARKDOWN*/", asset("chat/markdown.js"),
		"/*SYSTEM*/", asset("chat/system.js"),
		"/*PHONE*/", asset("chat/phone.js"),
		"/*ADAPTER*/", asset(adapter),
	).Replace(asset("chat/chat.js"))
	return `<div id="chat" hidden>` + login + panel + "</div>\n", js
}

// durationHTML ist der Dialog für die Sitzungsdauer, den LilChat und Terminal je einmal haben.
func durationHTML(id string) string {
	return strings.ReplaceAll(asset("web/duration.html"), "/*ID*/", id)
}
