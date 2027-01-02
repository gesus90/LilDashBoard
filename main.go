// LilDashBoard ist ein kleines Server-Dashboard für Linux. Hier stehen die Startoptionen.
// Was welche Datei enthält, steht in docs/development.md.
package main

import (
	"context"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"time"
)

// version ist beim Bauen mit -ldflags "-X main.version=…" überschreibbar.
var version = "1.10.1"

// logAddresses nennt die Adressen, unter denen das Dashboard erreichbar ist.
func logAddresses(scheme string, addr net.Addr) {
	tcp, ok := addr.(*net.TCPAddr)
	if !ok || !tcp.IP.IsUnspecified() {
		log.Printf("LilDashBoard is running on %s://%s", scheme, addr)
		return
	}
	port := strconv.Itoa(tcp.Port)
	log.Printf("LilDashBoard is running on %s://localhost:%s", scheme, port)
	// Verbindet nicht, sondern ermittelt nur die eigene Adresse im lokalen Netz.
	if conn, err := net.Dial("udp", "192.0.2.1:9"); err == nil {
		log.Printf("On your network: %s://%s", scheme, net.JoinHostPort(conn.LocalAddr().(*net.UDPAddr).IP.String(), port))
		conn.Close()
	}
}

func run() error {
	addr := flag.String("addr", ":6067", "address and port, for example :8080 or 127.0.0.1:6067")
	cert := flag.String("cert", "", "TLS certificate (PEM), only together with -key")
	key := flag.String("key", "", "TLS key (PEM), only together with -cert")
	file := flag.String("services", "", "JSON `file` with your services (optional)")
	home, _ := os.UserHomeDir()
	env := func(name, fallback string) string {
		if v := os.Getenv("LILDASHBOARD_" + name); v != "" {
			return v
		}
		return fallback
	}
	agy := flag.String("agy", env("AGY", "agy"), "agy `program` for AI usage and LilChat, name or path; \"off\" disables it")
	codex := flag.String("codex", env("CODEX", "codex"), "codex `program` for the AI usage, name or path; \"off\" disables it")
	claude := flag.String("claude", env("CLAUDE", home+"/.claude/.credentials.json"), "login `file` of Claude Code, read only; \"off\" disables it")
	zai := flag.String("zai", env("ZAI", home+"/.config/lildashboard/zai.key"), "`file` with the Z.AI Coding Plan key; \"off\" disables it")
	router := flag.String("openrouter", env("OPENROUTER", home+"/.config/lildashboard/openrouter.key"), "`file` with the OpenRouter key; \"off\" disables it")
	count := flag.String("filetypes", "ssd", "count space per file type on \"ssd\" drives, on \"all\" local drives (wakes sleeping HDDs) or \"off\"")
	flag.String("firmware", "", "ignored, so that start commands from older versions still work")
	enableChat := flag.Bool("chat", false, "enable private LilChat with OpenCode, Codex, Claude Code and agy (use HTTPS or Tailscale)")
	enableTerminal := flag.Bool("terminal", false, "enable the private web terminal (use HTTPS or Tailscale)")
	sshPort := flag.Int("terminal-port", 22, "local SSH port for -terminal")
	hostKey := flag.String("terminal-host-key", "/etc/ssh/ssh_host_ed25519_key.pub", "trusted public SSH host key file for -terminal")
	terminalHost := flag.String("terminal-host", "", "also allow this exact DNS name for direct terminal and chat access")
	demo := flag.String("demo", "", "write a static demo with made-up values to this `directory` and exit")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if flag.NArg() > 0 {
		return fmt.Errorf("unknown argument %q", flag.Arg(0))
	}
	if *showVersion {
		fmt.Println("LilDashBoard v" + version)
		return nil
	}
	if *demo != "" {
		return writeDemo(*demo)
	}
	if (*cert == "") != (*key == "") {
		return errors.New("-cert and -key must be used together")
	}
	if !slices.Contains([]string{"ssd", "all", "off"}, *count) {
		return errors.New("-filetypes must be ssd, all or off")
	}
	var audit *auditLog
	if filepath.IsAbs(home) {
		var err error
		audit, err = openAudit(home)
		if err != nil {
			return fmt.Errorf("log: %w", err)
		}
		defer audit.close()
	}
	settings := newSettingsStore(home, audit)
	var auth *authStore
	if *enableChat || *enableTerminal {
		var err error
		auth, err = openAuth(home, *enableChat, *enableTerminal, settings, audit)
		if err != nil {
			return fmt.Errorf("session: %w", err)
		}
		defer auth.close()
	}
	var chat *chatServer
	if *enableChat {
		var err error
		chat, err = newChat(*terminalHost, chatOptions{home: home, router: *router, zai: *zai, agy: *agy, codex: *codex, claude: *claude}, auth)
		if err != nil {
			return fmt.Errorf("chat: %w", err)
		}
		defer chat.close()
		if *cert == "" {
			log.Print("Warning: HTTP sends chat login and messages in clear text. Use HTTPS or Tailscale.")
		}
	}
	var terminal *terminalServer
	if *enableTerminal {
		var err error
		terminal, err = newTerminal(*sshPort, *hostKey, *terminalHost, auth)
		if err != nil {
			return fmt.Errorf("terminal: %w", err)
		}
		defer terminal.close()
		if *cert == "" {
			log.Print("Warning: HTTP sends terminal input, including passwords, in clear text. Use HTTPS or Tailscale.")
		}
	}
	var services []*service
	if *file != "" {
		var err error
		if services, err = loadServices(*file); err != nil {
			return err
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	listener, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	usage := usageProviders(*agy, *codex, *claude, *zai, *router)
	c := newCollector(services, usage)
	go c.runSlow(ctx)
	go c.run(ctx)
	for _, s := range services {
		go every(ctx, checkEvery, func() { s.probe(ctx) })
	}
	for _, p := range usage {
		go every(ctx, usageEvery, func() { p.poll(ctx) })
	}

	var types *typeCounter
	if *count != "off" {
		types = newTypeCounter(ctx, *count == "all")
	}
	server := &http.Server{
		Handler:           newHandler(c, settings, types, terminal, chat, *terminalHost),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
	}
	failed := make(chan error, 1)
	go func() {
		if *cert != "" {
			failed <- server.ServeTLS(listener, *cert, *key)
		} else {
			failed <- server.Serve(listener)
		}
	}()
	scheme := "http"
	if *cert != "" {
		scheme = "https"
	}
	logAddresses(scheme, listener.Addr())

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return server.Shutdown(shutdown)
}

func main() {
	log.SetFlags(log.Ltime)
	if err := run(); err != nil {
		log.Fatal("Error: ", err)
	}
}
