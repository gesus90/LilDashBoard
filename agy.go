package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Antigravity CLI: agy models liefert die Modell-IDs mit Denkstufe. ACP
// bestätigt beides getrennt. Nur Kombinationen aus der Liste sind zulässig.
type agyAgent struct {
	ctx      context.Context
	o        chatOptions
	events   *agentQueue
	provider chatProvider

	mu   sync.Mutex
	runs map[string]*agyRun // laufender oder letzter Auftrag je Session
}

var errAgySlash = errors.New("agy slash commands are disabled")

const agyConfig = ".gemini/antigravity-cli"
const agyToken = "antigravity-oauth-token"

func (o chatOptions) agyLogin() string { return filepath.Join(o.home, agyConfig, agyToken) }
func (o chatOptions) agyHome() string  { return filepath.Join(o.directory(), "agy") }

// Auch bei Auto-Modus oder dauerhaften Freigaben im normalen Profil muss die
// CLI vor jedem Zugriff fragen. Strict umfasst auch Lesen innerhalb des Projekts.
// https://antigravity.google/schemas/v1/settings.json
const agySettings = `{
 "agentMode":"","toolPermission":"strict","enableTerminalSandbox":true,
 "permissions":{"ask":["read_file(*)","write_file(*)","command(*)","unsandboxed(*)","read_url(*)","execute_url(*)"],"deny":["mcp(*)"]},
 "enableTelemetry":false,"useG1Credits":false,"sharedServer":"off"
}`

// Hooks können Befehle ausführen und Freigaben umgehen. Auch im Projekt
// keine eigenen Erweiterungen zulassen. Bei Lesefehlern geschlossen bleiben.
func (o chatOptions) agySafe() bool {
	for _, dir := range []string{filepath.Join(o.cwd, ".agents"), filepath.Join(o.cwd, ".agent"), filepath.Join(o.agyHome(), ".gemini/config")} {
		if _, err := os.Lstat(filepath.Join(dir, "hooks.json")); !errors.Is(err, os.ErrNotExist) {
			return false
		}
		entries, err := os.ReadDir(filepath.Join(dir, "plugins"))
		if len(entries) > 0 || (err != nil && !errors.Is(err, os.ErrNotExist)) {
			return false
		}
		// agy legt selbst eine leere Datei an.
		fi, err := os.Lstat(filepath.Join(dir, "mcp_config.json"))
		if !errors.Is(err, os.ErrNotExist) && (err != nil || !fi.Mode().IsRegular() || fi.Size() != 0) {
			return false
		}
	}
	return true
}

// Eigenes HOME je Arbeitsordner, einschließlich der Unterbefehle models und
// conversations. Einzig die Anmeldung wird über einen Link mitbenutzt.
func (o chatOptions) prepareAgy() error {
	home := o.agyHome()
	dir := filepath.Join(home, agyConfig)
	for _, path := range []string{o.directory(), home, filepath.Join(home, ".gemini"), dir} {
		if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if fi, err := os.Lstat(path); err != nil || !fi.IsDir() || fi.Mode().Perm()&0077 != 0 {
			return errAgent
		}
	}
	link := filepath.Join(dir, agyToken)
	if target, err := os.Readlink(link); err != nil || target != o.agyLogin() {
		// Gleichzeitig kann ein anderer Auftrag denselben Link anlegen.
		if err := os.Symlink(o.agyLogin(), link); err != nil {
			if target, _ := os.Readlink(link); target != o.agyLogin() {
				return err
			}
		}
	}
	f, err := os.CreateTemp(dir, ".settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(agySettings)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, "settings.json"))
}

// Zwischen dem Start und dem Prompt darf die CLI die strikten Regeln nicht
// durch Einstellungen aus einem anderen Profil ersetzt haben.
func (o chatOptions) agyReady() bool {
	dir := filepath.Join(o.agyHome(), agyConfig)
	target, err := os.Readlink(filepath.Join(dir, agyToken))
	return err == nil && target == o.agyLogin() && readString(filepath.Join(dir, "settings.json")) == agySettings && o.agySafe()
}

func (o chatOptions) agyCommand(ctx context.Context, args ...string) (*exec.Cmd, error) {
	cli := o
	cli.home = o.agyHome()
	return agentCommandContext(ctx, cli, o.agy, []string{"AGY_CLI_DISABLE_AUTO_UPDATE=true"}, args...)
}

func startAgy(ctx context.Context, o chatOptions, events *agentQueue) (*agyAgent, string) {
	if o.agy == "off" || o.agy == "" {
		return nil, "providerOff"
	}
	limited, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd, err := o.agyCommand(limited, "--log-file", os.DevNull, "models")
	if err != nil {
		return nil, "nocli"
	}
	if fi, err := os.Stat(o.agyLogin()); err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
		return nil, "nologin"
	}
	if !o.agySafe() {
		return nil, "agyRules"
	}
	if o.prepareAgy() != nil {
		return nil, "nostart"
	}
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && bytes.Contains(bytes.ToLower(exit.Stderr), []byte("sign in")) {
			return nil, "nologin"
		}
		return nil, "nostart"
	}
	models := agyModels(string(out))
	if len(models) == 0 {
		return nil, "unavailable"
	}
	return &agyAgent{ctx: ctx, o: o, events: events, runs: map[string]*agyRun{}, provider: chatProvider{ID: "agy", Models: models}}, ""
}

var agyModelID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

func agyModels(out string) (models []chatModel) {
	for line := range strings.SplitSeq(out, "\n") {
		id, name, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok || !agyModelID.MatchString(id) || strings.Contains(name, "\t") {
			continue
		}
		variant := ""
		if i := strings.LastIndexByte(id, '-'); i > 0 {
			level := id[i+1:]
			suffix := " (" + level + ")"
			if len(name) > len(suffix) && strings.EqualFold(name[len(name)-len(suffix):], suffix) {
				switch level {
				case "none", "low", "medium", "high", "xhigh", "max":
					id, name, variant = id[:i], name[:len(name)-len(suffix)], level
				}
			}
		}
		i := slices.IndexFunc(models, func(m chatModel) bool { return m.ID == id })
		if i < 0 {
			i = len(models)
			models = append(models, chatModel{ID: id, Name: name, Variants: []string{}})
		}
		m := &models[i]
		if variant != "" && !slices.Contains(m.Variants, variant) {
			m.Variants = append(m.Variants, variant)
			slices.SortFunc(m.Variants, compareVariants)
		}
	}
	return models
}

// ACP bietet kein Löschen. Ausschließlich die einzelne, vom chatStore geprüfte
// UUID an die CLI im privaten HOME übergeben, niemals Filter oder Präfixe.
func (a *agyAgent) remove(id string) error {
	if !agentSession.MatchString(id) || !a.o.agySafe() || a.o.prepareAgy() != nil {
		return errAgent
	}
	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
	defer cancel()
	cmd, err := a.o.agyCommand(ctx, "--log-file", os.DevNull, "conversations", "clean", "--yes", id)
	if err != nil || cmd.Run() != nil {
		return errAgent
	}
	a.mu.Lock()
	delete(a.runs, id)
	a.mu.Unlock()
	return nil
}

func (a *agyAgent) run(id string) *agyRun {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.runs[id]
}
