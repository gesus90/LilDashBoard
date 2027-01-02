package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	checkEvery   = 30 * time.Second
	checkTimeout = 5 * time.Second
	maxChecks    = int(historySpan / checkEvery)
)

type service struct {
	name, url, check string

	mu     sync.Mutex
	state  string // "pending", "up" oder "down"
	detail string
	checks []checkResult
}

type checkResult struct {
	T  int64 `json:"t"`  // Zeitpunkt in ms
	Ms num   `json:"ms"` // Antwortzeit, null = Prüfung fehlgeschlagen
}

// serviceView geht an den Browser. Die Prüfadresse bleibt auf dem Server.
type serviceView struct {
	Name   string        `json:"name"`
	URL    string        `json:"url"`
	State  string        `json:"state"`
	Detail string        `json:"detail"` // Code wie "running" oder "http:503"
	Checks []checkResult `json:"checks"`
}

func loadServices(path string) ([]*service, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var entries []struct {
		Name  string `json:"name"`
		URL   string `json:"url"`
		Check string `json:"check"`
	}
	dec := json.NewDecoder(file)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&entries); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	services := make([]*service, 0, len(entries))
	for i, e := range entries {
		if strings.TrimSpace(e.Name) == "" {
			return nil, fmt.Errorf("%s: entry %d: \"name\" is missing", path, i+1)
		}
		link, err := parseHTTP(e.URL)
		if err != nil {
			return nil, fmt.Errorf("%s: %s: \"url\": %w", path, e.Name, err)
		}
		if link.User != nil {
			return nil, fmt.Errorf("%s: %s: \"url\" must not contain credentials, everyone could see them", path, e.Name)
		}
		if e.Check == "" {
			e.Check = e.URL
		} else if _, err := parseHTTP(e.Check); err != nil {
			return nil, fmt.Errorf("%s: %s: \"check\": %w", path, e.Name, err)
		}
		services = append(services, &service{name: e.Name, url: link.String(), check: e.Check, state: "pending"})
	}
	return services, nil
}

func parseHTTP(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("invalid address")
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("address must start with http:// or https://")
	}
	return u, nil
}

// probeClient folgt keinen Weiterleitungen und nutzt keinen Proxy:
// Geprüft wird genau die Adresse aus der Datei.
var probeClient = &http.Client{
	Timeout:       checkTimeout,
	Transport:     &http.Transport{DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (s *service) run(ctx context.Context) {
	tick := time.NewTicker(checkEvery)
	defer tick.Stop()
	for {
		s.probe(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *service) probe(ctx context.Context) {
	start := time.Now()
	state, detail, ms := "down", "offline", none
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.check, nil)
	if err == nil {
		req.Header.Set("User-Agent", "LilDashBoard")
		var resp *http.Response
		if resp, err = probeClient.Do(req); err == nil {
			elapsed := time.Since(start)
			resp.Body.Close()
			// Eine Anmeldeseite (401/403) heißt: Der Dienst läuft.
			if c := resp.StatusCode; c < 400 || c == 401 || c == 403 {
				state, detail, ms = "up", "running", num(elapsed.Seconds()*1000)
			} else {
				detail = "http:" + strconv.Itoa(c)
			}
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		detail = failure(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state, s.detail = state, detail
	s.checks = append(s.checks, checkResult{start.UnixMilli(), ms})
	if n := len(s.checks) - maxChecks; n > 0 {
		s.checks = append([]checkResult(nil), s.checks[n:]...)
	}
}

// failure liefert einen Code für den Fehler, ohne die Prüfadresse preiszugeben.
func failure(err error) string {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var timeout net.Error
	switch {
	case errors.As(err, &cert):
		return "tls"
	case errors.As(err, &dns):
		return "dns"
	case errors.As(err, &timeout) && timeout.Timeout():
		return "timeout"
	}
	return "offline"
}

func (s *service) view() serviceView {
	s.mu.Lock()
	defer s.mu.Unlock()
	return serviceView{s.name, s.url, s.state, s.detail, append([]checkResult{}, s.checks...)}
}
