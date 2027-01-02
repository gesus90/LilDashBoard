package main

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// modelCost beschreibt die Preisangaben eines Modells aus der Anbieterantwort.
type modelCost struct {
	Input  *float64
	Output *float64
	Cache  struct {
		Read  *float64
		Write *float64
	}
	Tiers []struct {
		Input  *float64
		Output *float64
		Cache  struct {
			Read  *float64
			Write *float64
		}
	}
}

// chatModelInfo beschreibt die lesbare Darstellung eines gespeicherten Modells,
// falls es nicht mehr in der aktuellen Anbieterliste steht.
type chatModelInfo struct {
	Name   string `json:"name"`
	Maker  string `json:"maker,omitempty"`
	Detail string `json:"detail,omitempty"`
	Free   bool   `json:"free,omitempty"`
}

func hasFreeSuffix(id string) bool {
	low := strings.ToLower(strings.TrimSpace(id))
	return strings.HasSuffix(low, ":free") || strings.HasSuffix(low, "-free")
}

// costState prüft, ob Preisangaben vorliegen und ob jeder genannte Preis exakt 0 ist.
// Negative oder ungültige Werte gelten nicht als kostenlos.
func costState(c *modelCost) (known, zero bool) {
	if c == nil || c.Input == nil || c.Output == nil {
		return false, false
	}
	zero = true
	check := func(p *float64) {
		if p == nil {
			return
		}
		if math.IsNaN(*p) || math.IsInf(*p, 0) || *p != 0 {
			zero = false
		}
	}
	check(c.Input)
	check(c.Output)
	check(c.Cache.Read)
	check(c.Cache.Write)
	for _, tier := range c.Tiers {
		check(tier.Input)
		check(tier.Output)
		check(tier.Cache.Read)
		check(tier.Cache.Write)
	}
	return true, zero
}

// isFreeModel erkennt kostenlose Modelle konservativ aus echten Preis-Metadaten
// oder dem Suffix ":free" bzw. "-free". Im Zweifel bleibt ein Modell kostenpflichtig.
func isFreeModel(providerID, modelID string, cost *modelCost) bool {
	known, zero := costState(cost)
	if known && !zero {
		return false
	}
	freeTag := hasFreeSuffix(modelID)
	switch providerID {
	case "openrouter":
		// OpenCode meldet fehlende Preise, Anfragepreise und dynamische Router als 0.
		return freeTag || strings.EqualFold(strings.TrimSpace(modelID), "openrouter/free")
	case "zai-coding-plan":
		// Der Coding Plan ist ein kostenpflichtiges Abo; 0 pro Token bedeutet nicht kostenlos.
		return freeTag
	default:
		if known {
			return zero
		}
		return freeTag
	}
}

// Schreibweisen von Hersteller-Slugs, deren Groß-/Kleinschreibung sich nicht aus
// Kleinbuchstaben ableiten lässt. Keine Modellnamen.
var vendorDisplay = map[string]string{
	"ai21":                  "AI21",
	"bytedance":             "ByteDance",
	"bytedance-seed":        "ByteDance",
	"cognitivecomputations": "Cognitive Computations",
	"deepseek":              "DeepSeek",
	"ibm-granite":           "IBM",
	"inclusionai":           "InclusionAI",
	"kt":                    "KT",
	"meta-llama":            "Meta",
	"minimax":               "MiniMax",
	"mistralai":             "Mistral",
	"moonshotai":            "Moonshot",
	"nex-agi":               "Nex AGI",
	"nvidia":                "NVIDIA",
	"openai":                "OpenAI",
	"openrouter":            "OpenRouter",
	"radixark":              "RadixArk",
	"rekaai":                "Reka",
	"ricursiveai":           "RicursiveAI",
	"sao10k":                "Sao10K",
	"scaledown":             "ScaleDown",
	"stepfun":               "StepFun",
	"thedrummer":            "TheDrummer",
	"thinkingmachines":      "Thinking Machines",
	"tngtech":               "TNG",
	"x-ai":                  "xAI",
	"z-ai":                  "Z.AI",
}

var upperAcronyms = map[string]bool{
	"ai": true, "agi": true, "api": true, "dt": true, "glm": true, "gpt": true,
	"hd": true, "ibm": true, "it": true, "kt": true, "lfm": true, "llm": true,
	"ml": true, "moe": true, "mt": true, "ocr": true, "oss": true, "rag": true,
	"rp": true, "stt": true, "tee": true, "tng": true, "tts": true, "ui": true,
	"vl": true, "xl": true, "xxl": true,
}

var (
	reVersion      = regexp.MustCompile(`^\d+(?:\.\d+)*$`)
	reSmallNum     = regexp.MustCompile(`^(?:0|[1-9]\d?)$`)
	reTwoDigit     = regexp.MustCompile(`^\d{2}$`)
	reSize         = regexp.MustCompile(`(?i)^\d+(?:\.\d+)?[bm]$`)
	reActiveSize   = regexp.MustCompile(`(?i)^a\d+(?:\.\d+)?b$`)
	reVersionPref  = regexp.MustCompile(`(?i)^v\d+(?:\.\d+)*$`)
	reLetterVer    = regexp.MustCompile(`(?i)^[rkmo]\d+(?:\.\d+)*$`)
	reNumSuffix    = regexp.MustCompile(`(?i)^\d+[a-z]$`)
	reGlued        = regexp.MustCompile(`^([A-Za-z]{2,})(\d+(?:\.\d+)?[BMbm]?)$`)
	reDefaultName  = regexp.MustCompile(`(?i)^default(?:\s*\(.*\))?$`)
	reTrailFreePar = regexp.MustCompile(`(?i)\s*[\(\[]\s*free\s*[\)\]]\s*$`)
	reTrailFreeW   = regexp.MustCompile(`(?i)[\s-]+free$`)
	reTrailTEE     = regexp.MustCompile(`(?i)\s*\(tee\)\s*$`)
	reTrailLatest  = regexp.MustCompile(`(?i)\s*\(latest\)\s*$`)
	reISODate      = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}\b`)
)

func formatVendor(raw string) string {
	clean := strings.ToLower(strings.TrimLeft(strings.TrimSpace(raw), "~"))
	if clean == "" {
		return ""
	}
	if name, ok := vendorDisplay[clean]; ok {
		return name
	}
	parts := splitSlug(clean)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		switch {
		case upperAcronyms[p]:
			out = append(out, strings.ToUpper(p))
		case strings.HasSuffix(p, "ai") && len(p) > 3:
			out = append(out, capWord(p[:len(p)-2])+" AI")
		default:
			out = append(out, capWord(p))
		}
	}
	return strings.Join(out, " ")
}

func capWord(s string) string {
	if s == "" {
		return ""
	}
	r := []rune(s)
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

func splitSlug(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == '-' || r == '_' })
}

func hasUpper(s string) bool {
	for _, r := range s {
		if r >= 'A' && r <= 'Z' {
			return true
		}
	}
	return false
}

func formatToken(tok string, fromRaw bool) string {
	if tok == "" {
		return ""
	}
	low := strings.ToLower(tok)
	switch {
	case reSize.MatchString(tok) || reActiveSize.MatchString(tok):
		return strings.ToUpper(tok)
	case reVersionPref.MatchString(tok):
		return "V" + tok[1:]
	case reLetterVer.MatchString(tok):
		return strings.ToUpper(tok[:1]) + tok[1:]
	case reNumSuffix.MatchString(tok):
		if strings.HasSuffix(low, "o") {
			return low
		}
		return tok[:len(tok)-1] + strings.ToUpper(tok[len(tok)-1:])
	case upperAcronyms[low]:
		return strings.ToUpper(low)
	case fromRaw && hasUpper(tok):
		return tok
	default:
		return capWord(tok)
	}
}

func splitGlued(tok string) []string {
	if m := reGlued.FindStringSubmatch(tok); m != nil {
		return []string{m[1], m[2]}
	}
	return []string{tok}
}

func stripFreeWords(s string) string {
	s = strings.TrimSpace(reTrailFreePar.ReplaceAllString(s, ""))
	if trimmed := strings.TrimSpace(reTrailFreeW.ReplaceAllString(s, "")); trimmed != "" {
		return trimmed
	}
	return s
}

func appendUniqueFold(list []string, val string) []string {
	if val == "" || slices.ContainsFunc(list, func(x string) bool { return strings.EqualFold(x, val) }) {
		return list
	}
	return append(list, val)
}

func formatSlugTokens(tokens []string, stripTrailingIT bool) string {
	// Benachbarte Versionsziffern wie 5-6 zu 5.6 verbinden, Datumsangaben wie 02-15 oder 2024-08-06 erhalten.
	merged := make([]string, 0, len(tokens))
	for i := 0; i < len(tokens); {
		if i+2 < len(tokens) && len(tokens[i]) == 4 && reVersion.MatchString(tokens[i]) &&
			reTwoDigit.MatchString(tokens[i+1]) && reTwoDigit.MatchString(tokens[i+2]) {
			merged = append(merged, tokens[i]+"-"+tokens[i+1]+"-"+tokens[i+2])
			i += 3
			continue
		}
		if i+1 < len(tokens) && reSmallNum.MatchString(tokens[i]) && reSmallNum.MatchString(tokens[i+1]) &&
			!(i+2 < len(tokens) && reTwoDigit.MatchString(tokens[i+2])) {
			merged = append(merged, tokens[i]+"."+tokens[i+1])
			i += 2
			continue
		}
		merged = append(merged, tokens[i])
		i++
	}
	if stripTrailingIT && len(merged) > 1 && strings.EqualFold(merged[len(merged)-1], "it") {
		merged = merged[:len(merged)-1]
	}
	// Steht die Version vor dem Namen (z. B. 4-neon), wandert sie hinter das erste Wort (Neon 4).
	if len(merged) >= 2 && reVersion.MatchString(merged[0]) && !reVersion.MatchString(merged[1]) {
		reordered := make([]string, 0, len(merged))
		reordered = append(reordered, merged[1], merged[0])
		reordered = append(reordered, merged[2:]...)
		merged = reordered
	}
	out := make([]string, 0, len(merged))
	for _, tok := range merged {
		if reISODate.MatchString(tok) {
			out = append(out, tok)
			continue
		}
		for _, sub := range splitGlued(tok) {
			out = append(out, formatToken(sub, false))
		}
	}
	return strings.Join(out, " ")
}

// formatModel leitet aus Anbieter, Modell-ID und Anzeigenamen dynamisch einen lesbaren
// Namen, den Hersteller und optionale Zusätze ab. Keine feste Modellliste.
func formatModel(providerID, id, rawName string, free bool) (name, maker, detail string) {
	id = strings.TrimSpace(id)
	base, tag, _ := strings.Cut(id, ":")
	vendorRaw, slug, scoped := strings.Cut(base, "/")
	if !scoped {
		vendorRaw, slug = "", base
	}
	maker = formatVendor(vendorRaw)

	slugClean := slug
	if free && len(slugClean) > 5 && strings.HasSuffix(strings.ToLower(slugClean), "-free") {
		slugClean = slugClean[:len(slugClean)-5]
	}
	slugTokens := splitSlug(slugClean)

	var details []string
	if tag != "" && !strings.EqualFold(tag, "free") {
		details = appendUniqueFold(details, formatToken(tag, false))
	}

	// Anbieter, deren Gruppenname die Modellfamilie bereits nennt, lassen das doppelte Präfix weg.
	redundantFamily := map[string]string{"agy": "gemini", "claude": "claude"}[providerID]
	trimmedRaw := strings.Join(strings.Fields(rawName), " ")
	useSlug := false
	switch {
	case redundantFamily != "" && len(slugTokens) > 1 && strings.EqualFold(slugTokens[0], redundantFamily):
		useSlug = true
		slugTokens = slugTokens[1:]
	case trimmedRaw == "" || strings.EqualFold(trimmedRaw, id) || reDefaultName.MatchString(trimmedRaw):
		useSlug = true
	}

	if useSlug {
		toks := slices.Clone(slugTokens)
		if len(toks) > 1 {
			if last := strings.ToLower(toks[len(toks)-1]); last == "reasoning" || last == "thinking" {
				details = appendUniqueFold(details, capWord(last))
				toks = toks[:len(toks)-1]
			}
		}
		name = formatSlugTokens(toks, true)
	} else {
		clean := trimmedRaw
		if maker != "" {
			if head, rest, ok := strings.Cut(clean, ":"); ok && strings.EqualFold(strings.TrimSpace(head), maker) && strings.TrimSpace(rest) != "" {
				clean = strings.TrimSpace(rest)
			} else if strings.HasPrefix(strings.ToLower(clean), strings.ToLower(maker)+" ") &&
				!strings.HasPrefix(strings.ToLower(slugClean), strings.ToLower(maker)) {
				if rest := strings.TrimSpace(clean[len(maker):]); rest != "" && !reVersion.MatchString(rest) {
					clean = rest
				}
			}
		}
		if free {
			clean = stripFreeWords(clean)
		}
		if reTrailTEE.MatchString(clean) {
			clean = strings.TrimSpace(reTrailTEE.ReplaceAllString(clean, ""))
			details = appendUniqueFold(details, "TEE")
		}
		clean = reTrailLatest.ReplaceAllString(clean, " Latest")

		var dates []string
		clean = reISODate.ReplaceAllStringFunc(clean, func(d string) string {
			dates = append(dates, d)
			return "\x00D" + strconv.Itoa(len(dates)-1) + "\x00"
		})
		clean = strings.NewReplacer("-", " ", "_", " ").Replace(clean)
		for i, d := range dates {
			clean = strings.ReplaceAll(clean, "\x00D"+strconv.Itoa(i)+"\x00", d)
		}

		var out []string
		for _, tok := range strings.Fields(clean) {
			if len(tok) > 2 && tok[0] == '(' && tok[len(tok)-1] == ')' {
				inner := tok[1 : len(tok)-1]
				if reSize.MatchString(inner) {
					out = append(out, strings.ToUpper(inner))
				} else {
					out = append(out, "("+inner+")")
				}
				continue
			}
			for _, sub := range splitGlued(tok) {
				out = append(out, formatToken(sub, true))
			}
		}
		if len(out) > 1 && out[len(out)-1] == "IT" {
			out = out[:len(out)-1]
		}
		name = strings.Join(out, " ")
	}

	if name == "" {
		name = id
	}

	// Enthält die ID eine Parametergröße, die im Anzeigenamen fehlt, ergänzen.
	hasSize := false
	for _, tok := range strings.Fields(name) {
		if reSize.MatchString(strings.Trim(tok, "()")) {
			hasSize = true
			break
		}
	}
	if !hasSize {
		for _, tok := range slugTokens {
			if reSize.MatchString(tok) {
				name += " " + strings.ToUpper(tok)
				break
			}
		}
	}

	lowName := strings.ToLower(name)
	for _, q := range []string{"reasoning", "thinking"} {
		if slices.ContainsFunc(slugTokens, func(t string) bool { return strings.EqualFold(t, q) }) && !strings.Contains(lowName, q) {
			details = appendUniqueFold(details, capWord(q))
		}
	}

	return name, maker, strings.Join(details, " · ")
}

func modelVisibleKey(m chatModel) string {
	return strings.ToLower(m.Name) + "\x00" + strings.ToLower(m.Maker) + "\x00" + strings.ToLower(m.Detail) + "\x00" + strconv.FormatBool(m.Free)
}

func appendDetail(detail, extra string) string {
	if extra == "" {
		return detail
	}
	if detail == "" {
		return extra
	}
	return detail + " · " + extra
}

func idDiffTokens(id string) []string {
	base, tag, _ := strings.Cut(id, ":")
	var toks []string
	if strings.HasPrefix(base, "~") {
		toks = append(toks, "~")
	}
	if _, slug, ok := strings.Cut(base, "/"); ok {
		toks = append(toks, splitSlug(slug)...)
	} else {
		toks = append(toks, splitSlug(base)...)
	}
	if tag != "" && !strings.EqualFold(tag, "free") {
		toks = append(toks, tag)
	}
	return toks
}

// formatProviderModels versieht alle Modelle eines Anbieters mit lesbaren Namen und
// stellt sicher, dass zwei Modelle nie denselben sichtbaren Namen samt Zusatz teilen.
func formatProviderModels(providerID string, models []chatModel) {
	for i := range models {
		models[i].Name, models[i].Maker, models[i].Detail = formatModel(providerID, models[i].ID, models[i].Name, models[i].Free)
	}
	groups := map[string][]int{}
	for i, m := range models {
		k := modelVisibleKey(m)
		groups[k] = append(groups[k], i)
	}
	for _, idxs := range groups {
		if len(idxs) < 2 {
			continue
		}
		tokLists := make([][]string, len(idxs))
		common := map[string]bool{}
		for j, idx := range idxs {
			tokLists[j] = idDiffTokens(models[idx].ID)
			if j == 0 {
				for _, t := range tokLists[j] {
					common[strings.ToLower(t)] = true
				}
				continue
			}
			present := map[string]bool{}
			for _, t := range tokLists[j] {
				present[strings.ToLower(t)] = true
			}
			for k := range common {
				if !present[k] {
					delete(common, k)
				}
			}
		}
		for j, idx := range idxs {
			var diff []string
			for _, t := range tokLists[j] {
				if common[strings.ToLower(t)] {
					continue
				}
				if t == "~" {
					diff = append(diff, "Alias")
				} else {
					diff = append(diff, formatToken(t, false))
				}
			}
			if len(diff) > 0 {
				models[idx].Detail = appendDetail(models[idx].Detail, strings.Join(diff, " "))
			}
		}
	}
	// Bleibt trotz Token-Vergleich eine Kollision (auch über Gruppen hinweg), ID ergänzen.
	final := map[string][]int{}
	for i, m := range models {
		k := modelVisibleKey(m)
		final[k] = append(final[k], i)
	}
	for _, still := range final {
		if len(still) < 2 {
			continue
		}
		for _, idx := range still {
			models[idx].Detail = appendDetail(models[idx].Detail, models[idx].ID)
		}
	}
}

func (c *chatSession) modelInfoFor(sel chatSelection) *chatModelInfo {
	if sel.ID == "" {
		return nil
	}
	for _, p := range c.providers {
		if p.ID != sel.Provider {
			continue
		}
		for _, m := range p.Models {
			if m.ID == sel.ID {
				return nil // steht schon vollständig in providers
			}
		}
	}
	free := isFreeModel(sel.Provider, sel.ID, nil)
	name, maker, detail := formatModel(sel.Provider, sel.ID, "", free)
	return &chatModelInfo{Name: name, Maker: maker, Detail: detail, Free: free}
}
