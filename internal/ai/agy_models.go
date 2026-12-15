package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
	"unicode"

	"block/internal/model"
)

// ThinkingOption describes one selectable reasoning/thinking level for a model.
type ThinkingOption struct {
	Value string `json:"value"`
	Label string `json:"label,omitempty"`
}

var defaultThinkingLevels = []ThinkingOption{
	{Value: "low", Label: "Low"},
	{Value: "medium", Label: "Medium"},
	{Value: "high", Label: "High"},
}

func defaultThinkingOptions() []ThinkingOption {
	out := make([]ThinkingOption, len(defaultThinkingLevels))
	copy(out, defaultThinkingLevels)
	return out
}

// normalizeThinkingLevel canonicalizes known reasoning effort identifiers.
func normalizeThinkingLevel(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "none", "off":
		return "none"
	case "minimal":
		return "minimal"
	case "low":
		return "low"
	case "medium", "med":
		return "medium"
	case "high":
		return "high"
	case "xhigh", "extra", "extra_high", "extra-high":
		return "xhigh"
	case "max":
		return "max"
	default:
		return ""
	}
}

func thinkingLevelRank(lv string) int {
	switch normalizeThinkingLevel(lv) {
	case "none":
		return 0
	case "minimal":
		return 1
	case "low":
		return 2
	case "medium":
		return 3
	case "high":
		return 4
	case "xhigh":
		return 5
	case "max":
		return 6
	default:
		return 100
	}
}

func thinkingDisplayLabel(lv string) string {
	trimmed := strings.TrimSpace(lv)
	if trimmed == "" {
		return ""
	}
	switch normalizeThinkingLevel(trimmed) {
	case "none":
		return "Off"
	case "minimal":
		return "Minimal"
	case "low":
		return "Low"
	case "medium":
		return "Medium"
	case "high":
		return "High"
	case "xhigh":
		return "XHigh"
	case "max":
		return "Max"
	default:
		r := []rune(trimmed)
		r[0] = unicode.ToUpper(r[0])
		return string(r)
	}
}

func sortThinkingOptions(in []ThinkingOption) []ThinkingOption {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]int, len(in))
	out := make([]ThinkingOption, 0, len(in))
	for _, opt := range in {
		val := strings.TrimSpace(opt.Value)
		if val == "" {
			continue
		}
		if norm := normalizeThinkingLevel(val); norm != "" {
			val = norm
		}
		lbl := thinkingDisplayLabel(val)
		if lbl == "" {
			lbl = strings.TrimSpace(opt.Label)
		}
		if idx, ok := seen[val]; ok {
			if out[idx].Label == "" && lbl != "" {
				out[idx].Label = lbl
			}
			continue
		}
		seen[val] = len(out)
		out = append(out, ThinkingOption{Value: val, Label: lbl})
	}
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := thinkingLevelRank(out[i].Value), thinkingLevelRank(out[j].Value)
		if ri != rj {
			return ri < rj
		}
		return false
	})
	return out
}

// resolveThinkingLevel picks the closest supported level from opts for desired.
func resolveThinkingLevel(opts []ThinkingOption, desired string) string {
	if len(opts) == 0 {
		return ""
	}
	normDesired := strings.TrimSpace(desired)
	if n := normalizeThinkingLevel(normDesired); n != "" {
		normDesired = n
	}
	if normDesired != "" {
		for _, opt := range opts {
			if strings.EqualFold(opt.Value, normDesired) {
				return opt.Value
			}
		}
		targetRank := thinkingLevelRank(normDesired)
		bestIdx := -1
		bestRank := -1
		for i, opt := range opts {
			r := thinkingLevelRank(opt.Value)
			if r <= targetRank && r >= bestRank {
				bestRank = r
				bestIdx = i
			}
		}
		if bestIdx >= 0 {
			return opts[bestIdx].Value
		}
		return opts[0].Value
	}
	for _, pref := range []string{"medium", "high"} {
		for _, opt := range opts {
			if opt.Value == pref {
				return opt.Value
			}
		}
	}
	return opts[0].Value
}

// resolveThinkingForOption returns the UI options and active thinking value for
// a model. When opt is nil (models not yet discovered or offline), any known
// desired thinking level (such as xhigh/max) is preserved rather than clamped
// down to high. When opt does not declare ThinkingManaged, the standard
// Low/Medium/High set is returned.
func resolveThinkingForOption(opt *ModelOption, desired string) ([]ThinkingOption, string) {
	if opt == nil {
		levels := defaultThinkingOptions()
		if norm := normalizeThinkingLevel(desired); norm != "" {
			for _, lv := range levels {
				if lv.Value == norm {
					return levels, norm
				}
			}
			levels = sortThinkingOptions(append(levels, ThinkingOption{
				Value: norm,
				Label: thinkingDisplayLabel(norm),
			}))
			return levels, norm
		}
		if strings.TrimSpace(desired) == "" {
			return levels, "high"
		}
		return levels, resolveThinkingLevel(levels, desired)
	}
	if !opt.ThinkingManaged {
		levels := defaultThinkingOptions()
		if strings.TrimSpace(desired) == "" {
			return levels, "high"
		}
		return levels, resolveThinkingLevel(levels, desired)
	}
	if len(opt.ThinkingLevels) == 0 {
		return nil, ""
	}
	return opt.ThinkingLevels, resolveThinkingLevel(opt.ThinkingLevels, desired)
}

// splitAgyVariantSuffix checks whether an Agy model ID ends with a known
// thinking-level suffix (e.g. "gemini-4-neon-xhigh" -> "gemini-4-neon", "xhigh").
func splitAgyVariantSuffix(modelID string) (base, level string, ok bool) {
	idx := strings.LastIndexByte(modelID, '-')
	if idx <= 0 || idx == len(modelID)-1 {
		return "", "", false
	}
	lv := normalizeThinkingLevel(modelID[idx+1:])
	if lv == "" {
		return "", "", false
	}
	return modelID[:idx], lv, true
}

// stripAgyLabelLevel removes a trailing "(High)" / "(XHigh)" / "(Medium)" / "(Low)"
// annotation when it matches level.
func stripAgyLabelLevel(label, level string) (clean string, stripped bool) {
	label = strings.TrimSpace(label)
	if !strings.HasSuffix(label, ")") {
		return label, false
	}
	openIdx := strings.LastIndexByte(label, '(')
	if openIdx <= 0 {
		return label, false
	}
	inside := strings.TrimSpace(label[openIdx+1 : len(label)-1])
	if normalizeThinkingLevel(inside) != normalizeThinkingLevel(level) {
		return label, false
	}
	return strings.TrimSpace(label[:openIdx]), true
}

// foldAgyFlatModels groups flattened Agy model entries (such as those emitted by
// `agy models` or legacy `models.availableModels`) into one entry per base model
// with dynamic per-model ThinkingLevels.
func foldAgyFlatModels(raw []ModelOption, currentRaw string) []ModelOption {
	if len(raw) == 0 {
		return nil
	}
	type candidate struct {
		opt           ModelOption
		base          string
		level         string
		cleanLabel    string
		hasSuffix     bool
		labelStripped bool
	}
	cands := make([]candidate, len(raw))
	baseCount := make(map[string]int)
	for i, opt := range raw {
		c := candidate{opt: opt}
		if base, lv, ok := splitAgyVariantSuffix(opt.Value); ok {
			c.base = base
			c.level = lv
			c.hasSuffix = true
			c.cleanLabel, c.labelStripped = stripAgyLabelLevel(opt.Label, lv)
			baseCount[base]++
		}
		cands[i] = c
	}

	var out []ModelOption
	indexByBase := make(map[string]int)
	currentBase := ""
	for _, c := range cands {
		fold := c.hasSuffix && (c.labelStripped || baseCount[c.base] >= 2)
		if !fold {
			if c.opt.Value == currentRaw {
				currentBase = c.opt.Value
			}
			if _, exists := indexByBase[c.opt.Value]; exists {
				continue
			}
			indexByBase[c.opt.Value] = len(out)
			out = append(out, ModelOption{
				Value:           c.opt.Value,
				Label:           c.opt.Label,
				Group:           c.opt.Group,
				ThinkingManaged: true,
			})
			continue
		}
		if c.opt.Value == currentRaw {
			currentBase = c.base
		}
		idx, exists := indexByBase[c.base]
		if !exists {
			lbl := c.cleanLabel
			if lbl == "" {
				lbl = c.base
			}
			idx = len(out)
			indexByBase[c.base] = idx
			out = append(out, ModelOption{
				Value:           c.base,
				Label:           lbl,
				Group:           c.opt.Group,
				ThinkingManaged: true,
				ThinkingModels:  make(map[string]string),
			})
		}
		out[idx].ThinkingLevels = append(out[idx].ThinkingLevels, ThinkingOption{
			Value: c.level,
			Label: thinkingDisplayLabel(c.level),
		})
		if out[idx].ThinkingModels == nil {
			out[idx].ThinkingModels = make(map[string]string)
		}
		out[idx].ThinkingModels[c.level] = c.opt.Value
	}
	for i := range out {
		out[i].ThinkingLevels = sortThinkingOptions(out[i].ThinkingLevels)
	}
	if currentBase != "" {
		for i, opt := range out {
			if opt.Value == currentBase {
				copy(out[1:i+1], out[:i])
				out[0] = opt
				break
			}
		}
	}
	return out
}

// parseAgyACPSessionModels builds dynamic per-model options from an Agy ACP
// `session/new` response. It prefers authoritative `configOptions` ("model" +
// "thought_level") and enriches each base model's supported thinking levels from
// `models.availableModels` in a single round-trip.
func parseAgyACPSessionModels(session map[string]any) []ModelOption {
	if session == nil {
		return nil
	}
	var flat []ModelOption
	var currentRaw string
	if modelsMap, ok := session["models"].(map[string]any); ok {
		currentRaw, _ = modelsMap["currentModelId"].(string)
		if list, ok := modelsMap["availableModels"].([]any); ok {
			for _, raw := range list {
				m, _ := raw.(map[string]any)
				id, _ := m["modelId"].(string)
				if id == "" {
					continue
				}
				name, _ := m["name"].(string)
				if name == "" {
					name = id
				}
				flat = append(flat, ModelOption{Value: id, Label: name})
			}
		}
	}

	modelCfg, hasModelCfg := acpFindConfigOption(session, "model")
	thoughtCfg, hasThoughtCfg := acpFindConfigOption(session, "thought_level")

	if !hasModelCfg || len(modelCfg.choices) == 0 {
		return foldAgyFlatModels(flat, currentRaw)
	}

	out := make([]ModelOption, 0, len(modelCfg.choices))
	byID := make(map[string]int, len(modelCfg.choices))
	for _, ch := range modelCfg.choices {
		if ch.Value == "" {
			continue
		}
		if _, dup := byID[ch.Value]; dup {
			continue
		}
		byID[ch.Value] = len(out)
		out = append(out, ModelOption{
			Value:           ch.Value,
			Label:           ch.Label,
			Group:           ch.Group,
			ThinkingManaged: true,
		})
	}

	// Match each flattened availableModel back to its longest matching base ID to
	// capture per-model thinking capabilities without extra RPC round-trips.
	for _, item := range flat {
		if _, exact := byID[item.Value]; exact {
			continue
		}
		base, lv, ok := splitAgyVariantSuffix(item.Value)
		if !ok {
			continue
		}
		idx, found := byID[base]
		if !found {
			continue
		}
		out[idx].ThinkingLevels = append(out[idx].ThinkingLevels, ThinkingOption{
			Value: lv,
			Label: thinkingDisplayLabel(lv),
		})
		if out[idx].ThinkingModels == nil {
			out[idx].ThinkingModels = make(map[string]string)
		}
		out[idx].ThinkingModels[lv] = item.Value
	}

	// Also merge the authoritative thought_level choices for the active default
	// model (future-proof if Agy drops suffixed variants from availableModels).
	if hasThoughtCfg && len(thoughtCfg.choices) > 0 {
		if idx, ok := byID[modelCfg.current]; ok {
			for _, ch := range thoughtCfg.choices {
				lv := normalizeThinkingLevel(ch.Value)
				if lv == "" {
					lv = strings.TrimSpace(ch.Value)
				}
				if lv == "" {
					continue
				}
				out[idx].ThinkingLevels = append(out[idx].ThinkingLevels, ThinkingOption{
					Value: lv,
					Label: thinkingDisplayLabel(lv),
				})
			}
		}
	}

	for i := range out {
		out[i].ThinkingLevels = sortThinkingOptions(out[i].ThinkingLevels)
	}

	// Place the CLI's current model first so default selection matches the CLI.
	if modelCfg.current != "" {
		for i, opt := range out {
			if opt.Value == modelCfg.current {
				copy(out[1:i+1], out[:i])
				out[0] = opt
				break
			}
		}
	}
	return out
}

// matchAgyModelSelection maps a stored model ID (including legacy suffixed IDs
// like "gemini-4-neon-medium") to its canonical base ModelOption.
func matchAgyModelSelection(stored string, models []ModelOption) (base string, inferredLevel string, matched bool) {
	stored = strings.TrimSpace(stored)
	if stored == "" {
		return "", "", false
	}
	for _, opt := range models {
		if opt.Value == stored {
			return opt.Value, "", true
		}
	}
	for _, opt := range models {
		for lv, rawID := range opt.ThinkingModels {
			if rawID == stored {
				return opt.Value, lv, true
			}
		}
	}
	if candidateBase, lv, ok := splitAgyVariantSuffix(stored); ok {
		for _, opt := range models {
			if opt.Value == candidateBase {
				return opt.Value, lv, true
			}
		}
	}
	return "", "", false
}

// listAgyACPModels queries Agy's ACP server for structured base models and
// per-model thinking capabilities.
func listAgyACPModels(parent context.Context) ([]ModelOption, error) {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "block-agy-models-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	cmd := cliCommand(ctx, "agy", "acp", "--process-per-session")
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	stopClosing := context.AfterFunc(ctx, func() { _ = stdout.Close() })
	finish := func() {
		stopClosing()
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}

	conn := &acpConn{kind: model.BackendAgy, ctx: ctx, scanner: newLineReader(stdout), out: json.NewEncoder(stdin)}
	init, session, sessionID, err := conn.open(dir, []map[string]any{})
	if err != nil {
		// Wait joins the stderr copy before reading the authentication result.
		finish()
		if strings.Contains(strings.ToLower(stderr.String()), "please sign in") {
			return nil, errors.New(agySignInMessage())
		}
		if ctx.Err() != nil {
			return nil, errors.New("Agy model list timed out")
		}
		return nil, err
	}
	defer finish()
	// Close the temporary discovery session so it does not pollute session history.
	caps, _ := init["agentCapabilities"].(map[string]any)
	sessionCaps, _ := caps["sessionCapabilities"].(map[string]any)
	for _, action := range []string{"delete", "close"} {
		if _, ok := sessionCaps[action]; ok {
			closeCtx, stop := context.WithTimeout(ctx, 2*time.Second)
			conn.ctx = closeCtx
			stopRead := context.AfterFunc(closeCtx, func() { _ = stdout.Close() })
			_, _ = conn.call("session/"+action, map[string]any{"sessionId": sessionID})
			stopRead()
			stop()
			break
		}
	}
	opts := parseAgyACPSessionModels(session)
	if len(opts) == 0 {
		return nil, errors.New("agy acp returned no models")
	}
	return opts, nil
}

func listAgyCLIModels(ctx context.Context) ([]ModelOption, error) {
	agyCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := cliCommand(agyCtx, "agy", "models").Output()
	if err != nil {
		if agySignInRequired(err) {
			return nil, errors.New(agySignInMessage())
		}
		return nil, fmt.Errorf("agy models failed: %w", err)
	}
	var raw []ModelOption
	for _, line := range strings.Split(string(out), "\n") {
		val, label, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		label = strings.TrimSpace(label)
		if val == "" {
			continue
		}
		if label == "" {
			label = val
		}
		raw = append(raw, ModelOption{Value: val, Label: label})
	}
	if len(raw) == 0 {
		return nil, errors.New("agy returned no models; run agy in a terminal to check sign-in")
	}
	return foldAgyFlatModels(raw, ""), nil
}

func listAgyModels(ctx context.Context) ([]ModelOption, error) {
	if opts, err := listAgyACPModels(ctx); err == nil && len(opts) > 0 {
		return opts, nil
	} else if err != nil && err.Error() == agySignInMessage() {
		return nil, err
	}
	return listAgyCLIModels(ctx)
}

// resolveAgyACPTurnConfig resolves the model ID and thought_level to send over
// Agy ACP, supporting both modern configOptions and legacy suffixed set_model.
func resolveAgyACPTurnConfig(session map[string]any, modelName, thinking string) (
	modelConfigID string,
	targetModel string,
	useSetModel bool,
	thoughtConfigID string,
	targetThought string,
) {
	modelName = strings.TrimSpace(modelName)
	thinking = strings.TrimSpace(thinking)
	if n := normalizeThinkingLevel(thinking); n != "" {
		thinking = n
	}

	modelOpt, hasModelCfg := acpFindConfigOption(session, "model")
	if hasModelCfg && len(modelOpt.choices) > 0 {
		modelConfigID = modelOpt.id
		if modelName != "" && modelName != "default" {
			// Match exact base ID first, then fall back to stripping a legacy suffix.
			found := false
			for _, ch := range modelOpt.choices {
				if ch.Value == modelName {
					targetModel = ch.Value
					found = true
					break
				}
			}
			if !found {
				if base, suffixLv, ok := splitAgyVariantSuffix(modelName); ok {
					for _, ch := range modelOpt.choices {
						if ch.Value == base {
							targetModel = ch.Value
							if thinking == "" {
								thinking = suffixLv
							}
							found = true
							break
						}
					}
				}
			}
			if !found {
				targetModel = modelName
			}
		}
		return modelConfigID, targetModel, false, "", thinking
	}

	// Legacy fallback: no configOptions.model; resolve against availableModels.
	if modelName != "" && modelName != "default" {
		targetModel = modelName
		if thinking != "" {
			if modelsMap, ok := session["models"].(map[string]any); ok {
				if list, ok := modelsMap["availableModels"].([]any); ok {
					want := modelName + "-" + thinking
					for _, raw := range list {
						m, _ := raw.(map[string]any)
						if id, _ := m["modelId"].(string); id == want {
							targetModel = id
							break
						}
					}
				}
			}
		}
		useSetModel = true
	}
	if thoughtOpt, ok := acpFindConfigOption(session, "thought_level"); ok {
		thoughtConfigID = thoughtOpt.id
		targetThought = thinking
	}
	return "", targetModel, useSetModel, thoughtConfigID, targetThought
}

func resolveAgyACPThoughtLevel(session map[string]any, desired string) (configID, value string, ok bool) {
	thoughtOpt, found := acpFindConfigOption(session, "thought_level")
	if !found || len(thoughtOpt.choices) == 0 {
		return "", "", false
	}
	opts := make([]ThinkingOption, 0, len(thoughtOpt.choices))
	rawByNorm := make(map[string]string, len(thoughtOpt.choices))
	for _, ch := range thoughtOpt.choices {
		val := strings.TrimSpace(ch.Value)
		if val == "" {
			continue
		}
		norm := normalizeThinkingLevel(val)
		if norm == "" {
			norm = val
		}
		rawByNorm[norm] = val
		opts = append(opts, ThinkingOption{Value: norm, Label: thinkingDisplayLabel(norm)})
	}
	opts = sortThinkingOptions(opts)
	picked := resolveThinkingLevel(opts, desired)
	if picked == "" {
		return "", "", false
	}
	rawVal := rawByNorm[picked]
	if rawVal == "" {
		rawVal = picked
	}
	if rawVal == thoughtOpt.current {
		return thoughtOpt.id, rawVal, false
	}
	return thoughtOpt.id, rawVal, true
}
