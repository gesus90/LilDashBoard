package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestZaiLimits(t *testing.T) {
	// Die Reihenfolge der Antwort bestimmt weder das Fenster noch die Kurzform.
	const fixture = `{"code":200,"success":true,"data":{"level":"lite","limits":[
		{"type":"CREDIT_LIMIT","unit":6,"number":1,"percentage":87,"nextResetTime":1810500000000},
		{"type":"TIME_LIMIT","unit":5,"number":1,"percentage":99,"nextResetTime":1811000000000},
		{"type":"CREDIT_LIMIT","unit":3,"number":5,"percentage":12.5,"nextResetTime":1810000000000}
	]}}`
	var res zaiLimits
	if err := json.Unmarshal([]byte(fixture), &res); err != nil {
		t.Fatal(err)
	}
	d, err := res.data()
	want := []usageWindow{
		{Label: "5h", Used: 12.5, Reset: 1810000000000},
		{Label: "1w", Used: 87, Reset: 1810500000000},
	}
	if err != nil || d.Plan != "Lite" || !slices.Equal(d.Windows, want) || d.Resets != nil || d.Credit != nil {
		t.Fatalf("got %+v, %v", d, err)
	}
}

func TestZaiPartialLimits(t *testing.T) {
	for _, tc := range []struct {
		level, plan, limits string
		five, week          num
	}{
		{"pro", "Pro", `{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":0,"nextResetTime":""}`, 0, none},
		{"MAX", "Max", `{"type":"TOKENS_LIMIT","unit":6,"number":7,"percentage":100,"nextResetTime":null}`, none, 100},
		{"private", "", `{"type":"CREDIT_LIMIT","unit":3,"number":5,"percentage":null},
			{"type":"CREDIT_LIMIT","unit":6,"number":1,"percentage":34}`, none, 34},
	} {
		var res zaiLimits
		raw := `{"code":200,"success":true,"data":{"level":"` + tc.level + `","limits":[` + tc.limits + `]}}`
		if err := json.Unmarshal([]byte(raw), &res); err != nil {
			t.Fatal(err)
		}
		d, err := res.data()
		if err != nil || d.Plan != tc.plan || len(d.Windows) != 2 {
			t.Fatalf("got %+v, %v", d, err)
		}
		for i, want := range []num{tc.five, tc.week} {
			w := d.Windows[i]
			if !want.ok() {
				if w.Used.ok() || w.Note != notReported {
					t.Errorf("expected a missing window, got %+v", w)
				}
			} else if w.Used != want || w.Reset != 0 || w.Note != "" {
				t.Errorf("got %+v, want %v", w, want)
			}
		}
	}
}

func TestZaiErrors(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want reason
	}{
		{`{"code":200,"success":true,"data":{"level":"team","limits":[]}}`, reason{code: "nolimits"}},
		{`{"code":200,"success":true,"data":{"limits":[{"type":"TIME_LIMIT","unit":5,"number":1,"percentage":90}]}}`, reason{code: "nolimits"}},
		{`{"code":500,"success":false,"msg":"private"}`, reason{"error:Z.AI", true}},
		{`{"code":401,"success":false,"msg":"private"}`, reason{code: "badkey"}},
		{`{"code":429,"success":false}`, reason{"busy", true}},
		{`{"code":200,"success":true,"data":{}}`, errAnswer},
		{`{}`, errAnswer},
	} {
		var res zaiLimits
		if err := json.Unmarshal([]byte(tc.raw), &res); err != nil {
			t.Fatal(err)
		}
		if _, err := res.data(); !errors.Is(err, tc.want) {
			t.Errorf("got %v, want %v", err, tc.want)
		}
	}
}

type zaiTransport func(*http.Request) (*http.Response, error)

func (f zaiTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestZaiUsage(t *testing.T) {
	file := filepath.Join(t.TempDir(), "zai.key")
	ctx := context.Background()
	calls := 0
	transport := usageClient.Transport
	t.Cleanup(func() { usageClient.Transport = transport })
	usageClient.Transport = zaiTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Method != "GET" || req.URL.String() != "https://api.z.ai/api/monitor/usage/quota/limit" ||
			req.Header.Get("Authorization") != "fixture" || req.Body != nil {
			t.Fatal("unexpected quota request")
		}
		// Selbst bei einer Weiterleitung darf es keinen zweiten Aufruf geben.
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"/other"}}, Body: http.NoBody}, nil
	})
	if _, err := zaiUsage(ctx, file); !errors.Is(err, reason{code: "nokey"}) || calls != 0 {
		t.Fatal("missing key should disable requests")
	}
	if err := os.WriteFile(file, []byte("fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := zaiUsage(ctx, file); !errors.Is(err, reason{"http:302", true}) || calls != 1 {
		t.Fatalf("got %d requests, error %v", calls, err)
	}
}
