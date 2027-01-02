package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Rohe Agentenfelder (auch data:-URLs) gehören nie in eine Browsernachricht.
type agentMedia struct{ Filename, URL string }

func (p *chatPart) UnmarshalJSON(raw []byte) error {
	type plain chatPart
	v := struct {
		*plain
		agentMedia
	}{plain: (*plain)(p)}
	if err := decode(raw, &v); err != nil {
		return err
	}
	if p.Type == "file" {
		p.media = append(p.media, v.agentMedia)
	}
	return nil
}

func mediaPart(name, mime, data string) chatPart {
	return chatPart{Type: "file", media: []agentMedia{{name, "data:" + mime + ";base64," + data}}}
}

// Nur Pfade aus Antworten und abgeschlossenen Werkzeugen. Keine Netzabrufe,
// keine Expansion von ~, Variablen oder Mustern. Mit Anführungszeichen,
// Backticks und Markdown-Links dürfen die Namen Leerzeichen enthalten.
var fileMention = regexp.MustCompile("(`[^`\\n]+`|" + `"[^"\n]+"|'[^'\n]+'|\]\([^)\n]+\)|[^\s<>()\[\]{}"'` + "`" + `]+)`)

func mentions(text string, add func(string)) {
	for _, token := range fileMention.FindAllString(clip(text), 256) {
		quoted := strings.HasPrefix(token, "](") || strings.HasPrefix(token, "`") || strings.HasPrefix(token, "\"") || strings.HasPrefix(token, "'")
		if strings.HasPrefix(token, "](") {
			token = token[1:]
		}
		if quoted {
			token = token[1 : len(token)-1]
		} else {
			token = strings.TrimRight(token, ".,;:!?")
		}
		if token == "" || len(token) > 4096 || strings.Contains(token, "://") && !strings.HasPrefix(token, "file:///") {
			continue
		}
		if !quoted && !strings.ContainsAny(token, "./") {
			continue
		}
		if strings.HasPrefix(token, "file:///") {
			token = strings.TrimPrefix(token, "file://")
		}
		if path, err := url.PathUnescape(token); err == nil {
			add(path)
		}
	}
}

func (c *chatSession) workspacePath(name string) string {
	if name == "" || strings.ContainsAny(name, "\x00\r\n\\") || strings.Contains("/"+name+"/", "/../") {
		return ""
	}
	name = strings.TrimPrefix(name, "./")
	if filepath.IsAbs(name) {
		if filepath.Clean(name) != name {
			return ""
		}
		name, _ = filepath.Rel(c.options.cwd, name)
	}
	if !filepath.IsLocal(name) || filepath.Clean(name) != name {
		return ""
	}
	full := filepath.Join(c.options.cwd, name)
	if strings.HasPrefix(full, c.files.dir+"/") {
		return ""
	}
	for _, p := range c.options.private() {
		if p == "" || p == "off" {
			continue
		}
		if abs, err := filepath.Abs(p); err == nil && (full == abs || strings.HasPrefix(full, abs+"/")) {
			return ""
		}
		if real, err := filepath.EvalSymlinks(p); err == nil && (full == real || strings.HasPrefix(full, real+"/")) {
			return ""
		}
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(part, ".") {
			return ""
		}
	}
	switch strings.ToLower(filepath.Base(name)) {
	case "auth.json", "login", "sessions.json", "credentials.json", "id_rsa", "id_ed25519", "openrouter.key", "zai.key":
		return ""
	}
	return name
}

// Eine Kopie je Fundstelle. Das Original darf sich später ändern oder
// verschwinden. Löschen einer Session fasst keine Projektdatei an.
func (c *chatSession) attachments(id string, list []chatMessage) {
	f := c.files
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	inputs := map[string][]chatFile{}
	replies := map[string]chatFile{}
	folder := fileFolder(f.sessions[id])
	uploads := map[string]chatFile{}
	for _, a := range f.sessions[id] {
		if a.Group != "" {
			inputs[a.Group] = append(inputs[a.Group], a.chatFile)
			uploads[filepath.Join(f.dir, a.path())] = a.chatFile
		} else {
			replies[a.Reply] = a.chatFile
		}
	}
	remaining := f.limits.Session*mib - fileBytes(f.sessions[id])
	changed := false
	for i := range list {
		m := &list[i]
		if m.Info.Role == "user" {
			for j, p := range m.Parts {
				if p.Type != "text" || p.Synthetic {
					continue
				}
				text, tail, ok := strings.Cut(p.Text, fileMarker)
				key, _, _ := strings.Cut(tail, "]")
				if ok && len(inputs[key]) > 0 {
					m.Parts[j].Text = text
					m.Files = inputs[key]
				}
			}
			continue
		}
		if m.Info.Role != "assistant" || len(m.Files) > 0 {
			continue
		}
		seen := map[string]bool{}
		collect := func(name, data string) {
			key := strconv.Itoa(i) + ":"
			if data == "" {
				name = c.workspacePath(name)
				if name == "" {
					return
				}
				key += name
			} else {
				key += fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
			}
			if seen[key] {
				return
			}
			seen[key] = true
			if a, ok := replies[key]; ok {
				m.Files = append(m.Files, a)
				return
			}
			var src io.Reader
			limit := min(remaining, f.limits.File*mib)
			if data != "" {
				kind, payload, ok := strings.Cut(data, ";base64,")
				if !ok || !strings.HasPrefix(kind, "data:") || payload == "" {
					m.FileError = true
					return
				}
				if name == "" {
					name = "attachment." + map[string]string{"data:image/png": "png", "data:image/jpeg": "jpg", "data:image/webp": "webp", "data:video/mp4": "mp4", "data:audio/wav": "wav", "data:application/pdf": "pdf"}[kind]
				}
				src = base64.NewDecoder(base64.StdEncoding, strings.NewReader(payload))
			} else {
				in, err := regularFile(c.options.cwd, name)
				if err != nil {
					return
				}
				defer in.Close()
				if fi, err := in.Stat(); err != nil || fi.Size() > limit {
					m.FileError = true
					return
				}
				src = in
			}
			if len(m.Files) >= f.limits.Count {
				m.FileError = true
				return
			}
			a := savedFile{chatFile: chatFile{ID: rand.Text(), Name: safeFileName(name)}, Folder: folder, Reply: key}
			if err := privateDir(filepath.Join(f.dir, folder), "session"); err != nil || f.write(folder, &a.chatFile, src, limit) != nil {
				m.FileError = true
				return
			}
			remaining -= a.Size
			f.sessions[id] = append(f.sessions[id], a)
			m.Files = append(m.Files, a.chatFile)
			changed = true
		}
		path := func(name string) { collect(name, "") }
		for j, p := range m.Parts {
			if p.Type == "text" && !p.Synthetic {
				mentions(p.Text, func(name string) {
					if upload, ok := uploads[name]; ok {
						if !seen[name] && len(m.Files) < f.limits.Count {
							seen[name] = true
							upload.Mode = ""
							m.Files = append(m.Files, upload)
						}
					} else {
						path(name)
					}
				})
			}
			if s := p.State; s != nil && s.Status == "completed" {
				for name := range strings.SplitSeq(s.Input.File, ", ") {
					path(name)
				}
				mentions(s.Input.Command, path)
				mentions(s.Output, path)
				p.media = append(p.media, s.media...)
				s.media = nil
			}
			for _, media := range p.media {
				if strings.HasPrefix(media.URL, "file:///") {
					if name, err := url.PathUnescape(strings.TrimPrefix(media.URL, "file://")); err == nil {
						path(name)
					}
				} else if media.URL != "" {
					collect(media.Filename, media.URL)
				} else {
					m.FileError = true
				}
			}
			m.Parts[j].media = nil
		}
	}
	if changed && f.save() != nil && len(list) > 0 {
		list[len(list)-1].FileError = true
	}
}
