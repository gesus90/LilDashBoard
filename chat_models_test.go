package main

import (
	"math"
	"testing"
)

func ptr(v float64) *float64 { return &v }

func TestIsFreeModel(t *testing.T) {
	zeroCost := &modelCost{Input: ptr(0), Output: ptr(0)}
	paidCost := &modelCost{Input: ptr(0.5), Output: ptr(1.5)}
	cacheCost := &modelCost{Input: ptr(0), Output: ptr(0)}
	cacheCost.Cache.Read = ptr(0.01)
	tierCost := &modelCost{Input: ptr(0), Output: ptr(0), Tiers: []struct {
		Input  *float64
		Output *float64
		Cache  struct {
			Read  *float64
			Write *float64
		}
	}{{Input: ptr(0.2), Output: ptr(0.4)}}}
	negCost := &modelCost{Input: ptr(-1), Output: ptr(0)}
	nanCost := &modelCost{Input: ptr(math.NaN()), Output: ptr(0)}
	partialCost := &modelCost{Input: ptr(0)}

	cases := []struct {
		name     string
		provider string
		id       string
		cost     *modelCost
		want     bool
	}{
		{"opencode zero cost", "opencode", "big-pickle", zeroCost, true},
		{"opencode zero cost suffix", "opencode", "crux-alpha-free", zeroCost, true},
		{"opencode paid", "opencode", "a-paid", paidCost, false},
		{"opencode paid beats suffix", "opencode", "x-free", paidCost, false},
		{"opencode cache cost not free", "opencode", "x-free", cacheCost, false},
		{"opencode tier cost not free", "opencode", "x-free", tierCost, false},
		{"opencode negative cost not free", "opencode", "x", negCost, false},
		{"opencode nan cost not free", "opencode", "x", nanCost, false},
		{"opencode missing cost no suffix", "opencode", "unknown-model", nil, false},
		{"opencode missing cost -free suffix", "opencode", "unknown-free", nil, true},
		{"opencode partial cost :free suffix", "opencode", "unknown:free", partialCost, true},
		{"opencode partial cost no suffix", "opencode", "unknown", partialCost, false},

		{"openrouter :free zero cost", "openrouter", "google/gemma-4-31b-it:free", zeroCost, true},
		{"openrouter free router", "openrouter", "openrouter/free", zeroCost, true},
		{"openrouter zero cost lyria trap", "openrouter", "google/lyria-4", zeroCost, false},
		{"openrouter zero cost auto trap", "openrouter", "openrouter/auto", zeroCost, false},
		{"openrouter zero cost fusion trap", "openrouter", "openrouter/fusion", zeroCost, false},
		{"openrouter paid", "openrouter", "google/gemma-4-31b-it", paidCost, false},
		{"openrouter paid beats :free", "openrouter", "vendor/model:free", paidCost, false},
		{"openrouter missing cost :free", "openrouter", "vendor/new-model:free", nil, true},
		{"openrouter missing cost -free", "openrouter", "vendor/new-model-free", nil, true},
		{"openrouter missing cost no suffix", "openrouter", "vendor/new-model", nil, false},

		{"zai subscription zero cost not free", "zai-coding-plan", "glm-5.3", zeroCost, false},
		{"zai subscription flash not free", "zai-coding-plan", "glm-5.3-flash", zeroCost, false},
		{"zai explicit -free suffix", "zai-coding-plan", "glm-trial-free", zeroCost, true},

		{"agy normal not free", "agy", "gemini-4-neon", nil, false},
		{"codex normal not free", "codex", "gpt-6.3-astra", nil, false},
		{"claude normal not free", "claude", "claude-opus-5-6", nil, false},
		{"cli explicit :free fallback", "agy", "gemini-demo:free", nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isFreeModel(tc.provider, tc.id, tc.cost); got != tc.want {
				t.Errorf("isFreeModel(%q, %q) = %v, want %v", tc.provider, tc.id, got, tc.want)
			}
		})
	}
}

func TestFormatModel(t *testing.T) {
	cases := []struct {
		provider, id, raw        string
		free                     bool
		wantName, wantMaker, sub string
	}{
		// Beispiele aus Auftrag und Entwurf
		{"openrouter", "google/gemma-4-31b-it:free", "Gemma 4 31B (free)", true, "Gemma 4 31B", "Google", ""},
		{"openrouter", "google/gemma-4-31b-it:free", "", true, "Gemma 4 31B", "Google", ""},
		{"openrouter", "google/gemma-4-26b-a4b-it:free", "Gemma 4 26B A4B  (free)", true, "Gemma 4 26B A4B", "Google", ""},
		{"openrouter", "liquid/lfm-3-1.7b:free", "LFM3-1.7B (free)", true, "LFM 3 1.7B", "Liquid", ""},
		{"openrouter", "nvidia/nemotron-3-nano-omni-30b-a3b-reasoning:free", "Nemotron 3 Nano Omni (free)", true, "Nemotron 3 Nano Omni 30B", "NVIDIA", "Reasoning"},
		{"openrouter", "nvidia/nemotron-3-ultra-550b-a55b:free", "Nemotron 3 Ultra (free)", true, "Nemotron 3 Ultra 550B", "NVIDIA", ""},
		{"agy", "gemini-4-neon", "Gemini Neon", false, "Neon 4", "", ""},
		{"agy", "gemini-4-neon", "", false, "Neon 4", "", ""},
		{"agy", "gemini-4-carbon", "Gemini Carbon", false, "Carbon 4", "", ""},
		{"agy", "gemini-4-hydrogen", "Gemini Hydrogen", false, "Hydrogen 4", "", ""},
		{"agy", "gemini-helium", "Gemini Helium", false, "Helium", "", ""},
		{"agy", "gemini-4-helium", "Gemini Helium", false, "Helium 4", "", ""},
		{"agy", "gemini-pro-orchestrator-neon", "Orchestrator (Neon)", false, "Pro Orchestrator Neon", "", ""},
		{"agy", "gemini-pro-orchestrator", "Orchestrator (Carbon)", false, "Pro Orchestrator", "", ""},
		{"agy", "claude-opus-5-5", "Claude Opus 5.5", false, "Claude Opus 5.5", "", ""},

		// Weitere reale Anbieter
		{"claude", "claude-opus-5-6", "Default (recommended)", false, "Opus 5.6", "", ""},
		{"claude", "claude-sonnet-5-6", "Sonnet", false, "Sonnet 5.6", "", ""},
		{"claude", "claude-haiku-5-5", "Haiku", false, "Haiku 5.5", "", ""},
		{"codex", "gpt-6.3-astra", "GPT-6.3-Astra", false, "GPT 6.3 Astra", "", ""},
		{"zai-coding-plan", "glm-5.3-flash", "GLM-5.3-Flash", false, "GLM 5.3 Flash", "", ""},
		{"opencode", "big-pickle", "Big Pickle", true, "Big Pickle", "", ""},
		{"opencode", "crux-alpha-free", "Crux-Alpha Free", true, "Crux Alpha", "", ""},
		{"opencode", "hy4-flash-free", "Hy4.1 flash Free", true, "Hy 4.1 Flash", "", ""},
		{"openrouter", "openrouter/free", "Free Models Router", true, "Free Models Router", "OpenRouter", ""},
		{"openrouter", "z-ai/glm-5.3:tee", "GLM 5.3 (TEE)", false, "GLM 5.3", "Z.AI", "TEE"},
		{"openrouter", "amazon/ergo-1.0:tee", "Amazon Ergo (TEE)", false, "Ergo", "Amazon", "TEE"},
		{"openrouter", "openai/gpt-4o-2024-08-06", "GPT-4o (2024-08-06)", false, "GPT 4o (2024-08-06)", "OpenAI", ""},
		{"openrouter", "qwen/qwen3.5-plus-02-15", "", false, "Qwen 3.5 Plus 02 15", "Qwen", ""},
		{"openrouter", "~google/gemini-neon-latest", "Gemini Neon Latest", false, "Gemini Neon Latest", "Google", ""},

		// Unbekannte zukünftige Modelle und Hersteller (dynamisch, keine Versionsnummer erfinden)
		{"openrouter", "stellar-labs/nova-7-70b-it:free", "", true, "Nova 7 70B", "Stellar Labs", ""},
		{"openrouter", "quantumai/quark-2.5-mini", "", false, "Quark 2.5 Mini", "Quantum AI", ""},
		{"openrouter", "nebula/horizon-reasoning:free", "", true, "Horizon", "Nebula", "Reasoning"},
		{"agy", "gemini-6-xenon", "Gemini Xenon", false, "Xenon 6", "", ""},
		{"agy", "gemini-5.5-aurora-preview", "Gemini Aurora", false, "Aurora 5.5 Preview", "", ""},
		{"agy", "gemini-aurora", "Gemini Aurora", false, "Aurora", "", ""},
		{"claude", "claude-zenith-6-1", "Zenith", false, "Zenith 6.1", "", ""},
		{"opencode", "mystery-9-free", "", true, "Mystery 9", "", ""},
	}
	for _, tc := range cases {
		name, maker, detail := formatModel(tc.provider, tc.id, tc.raw, tc.free)
		if name != tc.wantName || maker != tc.wantMaker || detail != tc.sub {
			t.Errorf("formatModel(%q, %q, %q, %v) = (%q, %q, %q), want (%q, %q, %q)",
				tc.provider, tc.id, tc.raw, tc.free, name, maker, detail, tc.wantName, tc.wantMaker, tc.sub)
		}
	}
}

func TestFormatProviderModelsDisambiguation(t *testing.T) {
	models := []chatModel{
		{ID: "acme/alpha-v1", Name: "Alpha"},
		{ID: "acme/alpha-v2", Name: "Alpha"},
		{ID: "google/gemma-4-31b", Name: "Gemma 4 31B"},
		{ID: "google/gemma-4-31b-it", Name: "Gemma 4 31B IT"},
		{ID: "google/gemma-4-31b-it:free", Name: "Gemma 4 31B (free)", Free: true},
		{ID: "google/gemma-4-31b-it:tee", Name: "Gemma 4 31B (TEE)"},
		{ID: "google/gemini-neon-latest", Name: "Gemini Neon Latest"},
		{ID: "~google/gemini-neon-latest", Name: "Gemini Neon Latest"},
		{ID: "acme/foo-bar", Name: "Foo Bar"},
		{ID: "acme/foo_bar", Name: "Foo Bar"},
		{ID: "acme/sec", Name: "Sec"},
		{ID: "acme/sec-tee", Name: "Sec"},
		{ID: "acme/sec:tee", Name: "Sec (TEE)"},
	}
	formatProviderModels("openrouter", models)

	seen := map[string]string{}
	for _, m := range models {
		k := modelVisibleKey(m)
		if prev, dup := seen[k]; dup {
			t.Errorf("collision between %q and %q: name=%q maker=%q detail=%q free=%v", prev, m.ID, m.Name, m.Maker, m.Detail, m.Free)
		}
		seen[k] = m.ID
	}

	byID := map[string]chatModel{}
	for _, m := range models {
		byID[m.ID] = m
	}
	if byID["acme/alpha-v1"].Detail != "V1" || byID["acme/alpha-v2"].Detail != "V2" {
		t.Errorf("unexpected alpha details: %+v / %+v", byID["acme/alpha-v1"], byID["acme/alpha-v2"])
	}
	if byID["google/gemma-4-31b-it"].Detail != "IT" {
		t.Errorf("expected IT disambiguator, got %+v", byID["google/gemma-4-31b-it"])
	}
	if byID["google/gemma-4-31b-it:free"].Detail != "" || !byID["google/gemma-4-31b-it:free"].Free {
		t.Errorf("free variant should rely on FREE tag without duplicate detail: %+v", byID["google/gemma-4-31b-it:free"])
	}
	if byID["~google/gemini-neon-latest"].Detail != "Alias" {
		t.Errorf("expected Alias disambiguator, got %+v", byID["~google/gemini-neon-latest"])
	}
}

func TestSessionModelInfoFallback(t *testing.T) {
	c := &chatSession{
		providers: []chatProvider{
			{ID: "openrouter", Models: []chatModel{{ID: "google/gemma-4-31b-it:free", Name: "Gemma 4 31B", Maker: "Google", Free: true}}},
		},
	}
	if info := c.modelInfoFor(chatSelection{Provider: "openrouter", ID: "google/gemma-4-31b-it:free"}); info != nil {
		t.Fatalf("live model should not duplicate info: %+v", info)
	}
	retired := c.modelInfoFor(chatSelection{Provider: "openrouter", ID: "google/gemma-3-27b-it:free"})
	if retired == nil || retired.Name != "Gemma 3 27B" || retired.Maker != "Google" || !retired.Free {
		t.Fatalf("unexpected retired model info: %+v", retired)
	}
	retiredAgy := c.modelInfoFor(chatSelection{Provider: "agy", ID: "gemini-4-helium"})
	if retiredAgy == nil || retiredAgy.Name != "Helium 4" || retiredAgy.Maker != "" || retiredAgy.Free {
		t.Fatalf("unexpected retired agy info: %+v", retiredAgy)
	}
}
