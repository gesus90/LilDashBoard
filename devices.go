package main

import (
	"cmp"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

// Die Geräteliste zeigt alle Browser, die derselbe Benutzer angemeldet hat. Jeder davon kann
// die anderen abmelden. Kennungen und Namen reichen zum Anmelden nicht aus.
const devicePath = "/api/devices/"

var devicePattern = regexp.MustCompile(`^[A-Za-z]+( [A-Za-z]+)?( · [A-Za-z]+)?$`)

type deviceInfo struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"` // leer = unbekannt
	Current  bool     `json:"current"`
	Chat     bool     `json:"chat"`
	Users    []string `json:"users"`
	Created  int64    `json:"created"`
	LastUsed int64    `json:"lastUsed"`
}

// deviceName benennt Browser und System grob, damit man seine Geräte wiedererkennt. Vom
// User-Agent bleibt nur, was in diesen Listen steht.
func deviceName(agent string) string {
	pick := func(list ...string) string {
		for i := 0; i < len(list); i += 2 {
			if strings.Contains(agent, list[i]) {
				return list[i+1]
			}
		}
		return ""
	}
	browser := pick("Edg", "Edge", "OPR/", "Opera", "Vivaldi/", "Vivaldi", "SamsungBrowser/", "Samsung Internet",
		"Firefox/", "Firefox", "FxiOS/", "Firefox", "CriOS/", "Chrome", "Chrome/", "Chrome", "Safari/", "Safari")
	system := pick("iPhone", "iPhone", "iPad", "iPad", "Android", "Android", "CrOS", "ChromeOS",
		"Windows", "Windows", "Macintosh", "Mac", "Linux", "Linux")
	return strings.Trim(browser+" · "+system, " ·")
}

func cleanDevice(name string) string {
	if devicePattern.MatchString(name) {
		return name
	}
	return ""
}

// devices listet die Geräte des Benutzers hinter rec, zuletzt benutzte zuerst. Andere
// Linux-Benutzer desselben Browsers bleiben ungenannt.
func (a *authStore) devices(rec sessionRecord) []deviceInfo {
	now := a.now()
	a.mu.Lock()
	all, _ := a.splitLocked(a.days, now)
	a.mu.Unlock()
	list := []deviceInfo{}
	for _, s := range all {
		if !s.signedIn() || !a.sameUser(rec, s) {
			continue
		}
		users := slices.DeleteFunc(slices.Clone(s.Users), func(name string) bool { return !a.may(rec, name) })
		list = append(list, deviceInfo{ID: s.ID, Name: s.Device, Current: s.ID == rec.ID, Chat: s.Chat && a.ownsChat(rec), Users: append([]string{}, users...),
			Created: s.Created.UnixMilli(), LastUsed: s.LastUsed.UnixMilli()})
	}
	slices.SortStableFunc(list, func(x, y deviceInfo) int { return cmp.Compare(y.LastUsed, x.LastUsed) })
	return list
}

func (a *authStore) handleDevices(gate *terminalServer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := gate.checkGet(w, r, "/api/devices"); !ok {
			return
		}
		_, rec, _, ok := a.signedIn(w, r)
		if !ok {
			return
		}
		now := a.now()
		a.mu.Lock()
		used := a.devicesLocked(now)
		a.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(struct {
			Devices []deviceInfo `json:"devices"`
			Used    int          `json:"used"` // auch die anderer Benutzer
			Max     int          `json:"max"`
			CanAdd  bool         `json:"canAdd"` // darf einen Code für ein weiteres Gerät erzeugen
		}{a.devices(rec), used, maxDevices, a.hasChat && rec.Chat})
	}
}

// handleDismiss meldet ein Gerät desselben Benutzers ab, auch das eigene.
func (a *authStore) handleDismiss(gate *terminalServer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, devicePath)
		if !deviceIDPattern.MatchString(id) {
			http.NotFound(w, r)
			return
		}
		ip, ok := gate.checkMutate(w, r, devicePath+id)
		if !ok {
			return
		}
		_, rec, _, ok := a.signedIn(w, r)
		if !ok {
			return
		}
		gone, ok := a.dismiss(rec, id)
		if !ok {
			http.NotFound(w, r)
			return
		}
		a.recordLogout(gone, peerString(ip), "revoked")
		w.WriteHeader(http.StatusNoContent)
	}
}
