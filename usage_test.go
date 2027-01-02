package main

import (
	"os/exec"
	"strings"
	"testing"
)

// pageSection liefert den Teil des Seitenskripts von from bis vor to.
func pageSection(t *testing.T, from, to string) string {
	t.Helper()
	_, rest, ok := strings.Cut(pageScript(), from)
	text, _, found := strings.Cut(rest, to)
	if !ok || !found {
		t.Fatalf("%q missing in the page", from)
	}
	return from + text
}

// Das Dashboard zeigt je Anbieter den Wochenverbrauch. Ohne Wochenwert rechnet es nichts um,
// sondern nennt den vorhandenen Wert beim Namen. Braucht Node, das Dashboard selbst nicht.
func TestUsageBrief(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js not installed")
	}
	cmd := exec.Command(node, "-")
	cmd.Stdin = strings.NewReader(`
const assert = require('assert');
const words = { 'win.short': '{n} h', 'win.d': 'Day|{n} days', 'win.w': 'Week|{n} weeks', 'win.quota': 'Quota', week: 'Week', today: 'Today',
  next: 'Update pending', noweek: 'no weekly value', 'query.pending': 'querying' };
function t(key, v) { const forms = words[key].split('|'); return forms[v && v.n === 1 ? 0 : forms.length - 1].replace('{n}', v && v.n); }
function say(code) { return code; }
function has(v) { return typeof v === 'number'; }
function dec2(v) { return v.toFixed(2); }
const data = { history: { now: 1000 } };
` + pageSection(t, "// Name eines Zeitfensters", "function usageTime()") + pageSection(t, "// Anteil eines Fensters.", "function setReset(") +
		pageSection(t, "// Kurzform im Dashboard", "function drawBrief(") + `
function w(label, used, reset, note) { return { label: label, used: used === undefined ? null : used, reset: reset || 2000, note: note || '' }; }
for (const [what, p, name, text, share] of [
  ['week, whatever the short window says', { windows: [w('5h', 12), w('1w', 64)] }, 'Week', '64%', .64],
  ['Anthropic calls it 7d', { windows: [w('5h', 48), w('7d', 15)] }, 'Week', '15%', .15],
  ['an almost empty short window is worth a hint', { windows: [w('5h', 97), w('7d', 15)] }, 'Week · 5 h 97%', '15%', .15],
  ['only a week', { windows: [w('1w', 100)] }, 'Week', '100%', 1],
  ['nothing used yet', { windows: [w('5h', 0), w('1w', 0)] }, 'Week', '0%', 0],
  ['no weekly window', { windows: [w('5h', 42)] }, '5 h · no weekly value', '42%', .42],
  ['weekly window without a value', { windows: [w('5h', 42), w('1w', undefined, 0, 'unreported')] }, '5 h · no weekly value', '42%', .42],
  ['another long window is not a week', { windows: [w('5h', 90), w('30d', 20)] }, '30 days · no weekly value', '20%', .2],
  ['an unnamed window', { windows: [w('', 30)] }, 'Quota · no weekly value', '30%', .3],
  ['the week has just ended', { windows: [w('5h', 42), w('1w', 88, 900)] }, 'Week · Update pending', '—'],
  ['OpenRouter reports the week in dollars', { credit: { day: 1.5, week: 4.25, month: 9 } }, 'Week', '4.25 USD'],
  ['no weekly amount', { credit: { day: 1.5, week: null } }, 'Today · no weekly value', '1.50 USD'],
  ['failed', { note: 'expired', windows: [w('5h'), w('7d')] }, 'expired', '—'],
  ['first query', { state: 'pending', note: '', windows: [w('')] }, 'querying', '—'],
  ['nothing reported', { state: 'ok', windows: [w('5h', undefined, 0, 'unreported')] }, 'unreported', '—'],
]) {
  const got = briefOf(p);
  assert.deepStrictEqual([got.name, got.text, got.share === undefined ? undefined : +got.share.toFixed(2)], [name, text, share], what);
}
`)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
