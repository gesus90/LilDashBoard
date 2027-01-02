package main

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Die drei Ansichten lesen dieselben Serverwerte. Lücken, auch vor der
// ersten Messung und nach der letzten, dürfen keine Kurvenpunkte ergeben.
func TestSynchroHistory(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js not installed")
	}
	now := time.Unix(3600, 0)
	samples := []sample{
		{t: now.Add(-55 * time.Minute), cpu: 55, ram: none},
		{t: now.Add(-11 * time.Minute), cpu: 11, ram: 50},
		{t: now.Add(-2 * time.Minute), cpu: 0, ram: 60},
		{t: now, cpu: 12, ram: none},
	}
	var dense []sample
	for at := now.Add(-time.Hour); !at.After(now); at = at.Add(sampleEvery) {
		dense = append(dense, sample{t: at, cpu: 1, ram: 2})
	}
	// Auch mit voller Stunde bleibt die Fünf-Minuten-Ansicht fein und lückenlos.
	r := buildHistory(dense, now).Recent
	if r.Step != 4000 || len(r.CPU) != 76 {
		t.Fatalf("recent: step %d, %d buckets", r.Step, len(r.CPU))
	}
	for i := range r.CPU {
		if !r.CPU[i].ok() || !r.RAM[i].ok() {
			t.Fatalf("recent: gap at %d", i)
		}
	}
	raw, err := json.Marshal([]history{buildHistory(samples, now), buildHistory(samples[2:], now), buildHistory(nil, now)})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, "-")
	cmd.Stdin = strings.NewReader(`
const assert = require('assert').strict;
const [full, short, empty] = ` + string(raw) + `;
` + pageSection(t, "function has(", "function setText(") + pageSection(t, "function syncColumns(", "function syncHistory(") + `
for (const minutes of [5, 15, 60]) {
  const plot = (h, values) => syncColumns(h, values, minutes * 60000, minutes + 1);
  const cpu = plot(full, full.cpu);
  assert.deepEqual(cpu.filter(has), [55, 11, 0, 12].slice(minutes === 5 ? 2 : minutes === 15 ? 1 : 0));
  assert.equal(cpu[minutes - 1], null);
  assert.equal(cpu[minutes], 12);
  assert.equal(plot(full, full.ram)[minutes], null);
  assert.deepEqual(plot(short, short.cpu), [...Array(minutes - 2).fill(null), 0, null, 12]);
  assert.ok(plot(empty, empty.ram).every(v => v === null));
}
assert.equal(syncColumns(full, full.cpu, 3600000, 3, 17)[2], 17);
assert.equal(syncColumns(empty, empty.cpu, 3600000, 3, 17)[2], null);
const h = { start: 0, step: 10, now: 100 };
assert.deepEqual(syncColumns(h, [99, null, 1, 3, 5, null, null, null, null, null, 7, 99], 80, 3), [2, 5, 7]);
`)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
