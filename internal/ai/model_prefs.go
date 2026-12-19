package ai

import (
	"context"
	"fmt"
	"strings"
	"time"

	"block/internal/files"
	"block/internal/model"
	"block/internal/theme"
)

type managedModelItem struct {
	CanonicalID string
	RawValue    string
	Label       string
	Enabled     bool
	Pinned      bool
}

func isProviderEntryQueryable(e ProviderEntry) bool {
	baseURL := strings.TrimSpace(e.BaseURL)
	if baseURL == "" {
		return false
	}
	endpoint, err := providerEndpoint(baseURL)
	if err != nil {
		return false
	}
	keyReq := !loopbackProviderHost(endpoint.Hostname())
	if p := findProviderPreset(e.ID); p != nil && !p.KeyRequired {
		keyReq = false
	}
	if keyReq && strings.TrimSpace(e.APIKey) == "" {
		return false
	}
	return true
}

func modelDisplayLabel(opt ModelOption) string {
	lbl := strings.TrimSpace(opt.Label)
	if lbl != "" {
		return lbl
	}
	_, pure := splitProviderModelRef(strings.TrimSpace(opt.Value))
	if pure != "" {
		return pure
	}
	return strings.TrimSpace(opt.Value)
}

func modelSliceIndex(list []string, target string) int {
	for i, item := range list {
		if item == target {
			return i
		}
	}
	return -1
}

func addUniqueModelID(list []string, id string) []string {
	if id == "" || modelSliceIndex(list, id) >= 0 {
		return list
	}
	return append(list, id)
}

func removeModelID(list []string, id string) []string {
	if id == "" || len(list) == 0 {
		return list
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		if item != id {
			out = append(out, item)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func applyModelListPrefs(raw []ModelOption, hidden, pinned []string, providerScoped bool) []ModelOption {
	if len(raw) == 0 {
		return nil
	}
	if len(hidden) == 0 && len(pinned) == 0 {
		return raw
	}
	hiddenSet := make(map[string]struct{}, len(hidden))
	for _, id := range hidden {
		if id = strings.TrimSpace(id); id != "" {
			hiddenSet[id] = struct{}{}
		}
	}
	pinnedRank := make(map[string]int, len(pinned))
	for i, id := range pinned {
		if id = strings.TrimSpace(id); id != "" {
			if _, exists := pinnedRank[id]; !exists {
				pinnedRank[id] = i
			}
		}
	}

	pinnedOut := make([]ModelOption, 0, len(pinnedRank))
	pinnedRanks := make([]int, 0, len(pinnedRank))
	normalOut := make([]ModelOption, 0, len(raw))
	for _, opt := range raw {
		key := opt.Value
		if providerScoped {
			// Built-in preferences use the pure ID, even after changing primary provider.
			_, key = splitProviderModelRef(key)
		}
		key = strings.TrimSpace(key)
		if _, isHidden := hiddenSet[key]; isHidden {
			continue
		}
		if rank, isPinned := pinnedRank[key]; isPinned {
			pinnedOut = append(pinnedOut, opt)
			pinnedRanks = append(pinnedRanks, rank)
		} else {
			normalOut = append(normalOut, opt)
		}
	}
	// Preserve pinned order explicitly.
	for i := 1; i < len(pinnedOut); i++ {
		curOpt, curRank := pinnedOut[i], pinnedRanks[i]
		j := i - 1
		for j >= 0 && pinnedRanks[j] > curRank {
			pinnedOut[j+1], pinnedRanks[j+1] = pinnedOut[j], pinnedRanks[j]
			j--
		}
		pinnedOut[j+1], pinnedRanks[j+1] = curOpt, curRank
	}
	return append(pinnedOut, normalOut...)
}

// The picker, composer and annotations share a read-only snapshot. Build it
// when discovery or preferences change, never while drawing a frame.
func (c *Controller) visibleModelsLocked(kind model.BackendKind) []ModelOption {
	if opts, ok := c.filteredModels[kind]; ok {
		return opts // May be empty when the user hid every model.
	}
	return c.backendModels[kind]
}

func (c *Controller) rebuildVisibleModelsLocked(kind model.BackendKind) {
	delete(c.filteredModels, kind)
	raw := c.backendModels[kind]
	if len(raw) == 0 {
		return
	}
	var visible []ModelOption
	if kind == model.BackendBuiltin {
		for _, prof := range c.providerCfg.Providers {
			if len(prof.HiddenModels) != 0 || len(prof.PinnedModels) != 0 {
				visible = c.filterProviderModelsLocked(raw)
				break
			}
		}
		if visible == nil {
			return
		}
	} else {
		opt := c.backendsCfg.Adapters[string(kind)]
		if len(opt.HiddenModels) == 0 && len(opt.PinnedModels) == 0 {
			return
		}
		visible = applyModelListPrefs(raw, opt.HiddenModels, opt.PinnedModels, false)
	}
	if c.filteredModels == nil {
		c.filteredModels = make(map[model.BackendKind][]ModelOption)
	}
	c.filteredModels[kind] = visible
}

func (c *Controller) filterProviderModelsLocked(raw []ModelOption) []ModelOption {
	normPrimary := normalizeProviderConfig(c.providerCfg).Provider
	type provBucket struct {
		provID string
		opts   []ModelOption
	}
	var buckets []provBucket
	bucketIdx := make(map[string]int)
	for _, opt := range raw {
		provID, _ := splitProviderModelRef(opt.Value)
		if provID == "" {
			provID = normPrimary
		}
		idx, ok := bucketIdx[provID]
		if !ok {
			idx = len(buckets)
			bucketIdx[provID] = idx
			buckets = append(buckets, provBucket{provID: provID})
		}
		buckets[idx].opts = append(buckets[idx].opts, opt)
	}

	out := make([]ModelOption, 0, len(raw))
	for _, b := range buckets {
		prof := c.providerCfg.Providers[b.provID]
		out = append(out, applyModelListPrefs(b.opts, prof.HiddenModels, prof.PinnedModels, true)...)
	}

	if distinctModelGroups(out) <= 1 {
		for i := range out {
			out[i].Group = ""
		}
	}
	return out
}

func (c *Controller) syncProviderModelsFromBuiltinLocked(opts []ModelOption, gen uint64) {
	if c.providerModels == nil {
		c.providerModels = make(map[string][]ModelOption)
	}
	if c.providerModelStat == nil {
		c.providerModelStat = make(map[string]string)
	}
	if c.providerModelAt == nil {
		c.providerModelAt = make(map[string]time.Time)
	}
	normPrimary := normalizeProviderConfig(c.providerCfg).Provider
	grouped := make(map[string][]ModelOption)
	// A successful empty batch means all configured endpoints returned no models.
	if gen != 0 && len(opts) == 0 {
		for _, e := range orderedProviderEntries(c.providerCfg) {
			if isProviderEntryConfigured(e) {
				grouped[e.ID] = nil
			}
		}
	}
	for _, opt := range opts {
		provID, pure := splitProviderModelRef(opt.Value)
		if provID == "" {
			provID = normPrimary
		}
		pure = strings.TrimSpace(pure)
		if provID == "" || pure == "" {
			continue
		}
		grouped[provID] = append(grouped[provID], ModelOption{
			Value: pure,
			Label: modelDisplayLabel(opt),
		})
	}
	now := time.Now()
	for provID, list := range grouped {
		// Batch discovery and individual refreshes share one sequence.
		if c.providerModelGen[provID] > gen {
			continue
		}
		delete(c.providerModelGen, provID)
		c.providerModels[provID] = list
		c.providerModelStat[provID] = "ready"
		c.providerModelAt[provID] = now
	}
}

// Model lists belong to endpoints. Changing the primary, display order or
// enabled state only changes how we present the combined picker.
func (c *Controller) reconcileProviderModelsLocked(prev model.AIProviderConfig) []string {
	const kind = model.BackendBuiltin
	previous := orderedProviderEntries(prev)
	entries := orderedProviderEntries(c.providerCfg)
	old := make(map[string]ProviderEntry, len(previous))
	for _, e := range previous {
		old[e.ID] = e
	}
	changed := prev.Provider != c.providerCfg.Provider || prev.Enabled != c.providerCfg.Enabled || len(previous) != len(entries)
	interrupted := c.modelStatus[kind] == "loading"
	var refresh []string
	for i, e := range entries {
		before, found := old[e.ID]
		same := found && before.Protocol == e.Protocol && before.BaseURL == e.BaseURL && before.APIKey == e.APIKey
		if same {
			delete(old, e.ID)
		}
		if !changed && (!same || before.Enabled != e.Enabled || before.Name != e.Name || previous[i].ID != e.ID) {
			changed = true
		}
		if (!same || !before.Enabled || interrupted && len(c.providerModels[e.ID]) == 0) && isProviderEntryConfigured(e) {
			refresh = append(refresh, e.ID)
		}
	}
	if !changed {
		return nil
	}
	// Only removed or reconfigured endpoints remain. Reject replies from
	// their old requests and from any batch using the previous primary.
	for id := range old {
		if c.settingsTestingProv == id {
			c.settingsTesting = false
			c.settingsTestingProv = ""
			c.settingsTestOK = false
			c.settingsTestErr = ""
		}
		delete(c.providerModels, id)
		delete(c.providerModelStat, id)
		delete(c.providerModelAt, id)
		delete(c.providerModelGen, id)
	}
	if interrupted || prev.Enabled != c.providerCfg.Enabled {
		delete(c.modelGeneration, kind)
		delete(c.modelStatus, kind)
		delete(c.modelRefreshed, kind)
	}
	c.rebuildBuiltinModelsLocked(entries)
	c.persistModelsCacheLocked()
	return refresh
}

func (c *Controller) rebuildBuiltinModelsLocked(entries []ProviderEntry) {
	primary := normalizeProviderConfig(c.providerCfg).Provider
	var next []ModelOption
	for _, e := range entries {
		if !e.Enabled {
			continue
		}
		for _, opt := range c.providerModels[e.ID] {
			if e.ID != primary {
				opt.Value = e.ID + "::" + opt.Value
			}
			opt.Group = e.Name
			next = append(next, opt)
		}
	}
	if distinctModelGroups(next) <= 1 {
		for i := range next {
			next[i].Group = ""
		}
	}
	c.backendModels[model.BackendBuiltin] = next
	c.rebuildVisibleModelsLocked(model.BackendBuiltin)
}

func (c *Controller) markProviderModelLoadingLocked(provID string, gen uint64) {
	if c.providerModelStat == nil {
		c.providerModelStat = make(map[string]string)
	}
	if c.providerModelAt == nil {
		c.providerModelAt = make(map[string]time.Time)
	}
	if c.providerModelGen == nil {
		c.providerModelGen = make(map[string]uint64)
	}
	c.providerModelGen[provID] = gen
	c.providerModelStat[provID] = "loading"
}

func (c *Controller) refreshProviderModelsAsync(provID string, force bool) {
	provID = strings.TrimSpace(provID)
	if provID == "" {
		return
	}
	c.mu.Lock()
	if c.mockResponder || !c.providerCfg.Enabled || c.providerModelStat[provID] == "loading" {
		c.mu.Unlock()
		return
	}
	if !force {
		if at := c.providerModelAt[provID]; !at.IsZero() && time.Since(at) < modelCacheFreshFor && c.providerModelStat[provID] == "ready" && len(c.providerModels[provID]) > 0 {
			c.mu.Unlock()
			return
		}
	}
	target, ok := findProviderEntry(c.providerCfg, provID)
	if !ok || !isProviderEntryQueryable(target) {
		if c.providerModelStat == nil {
			c.providerModelStat = make(map[string]string)
		}
		c.providerModelStat[provID] = "unconfigured"
		c.mu.Unlock()
		c.requestRedraw()
		return
	}
	c.modelGenSeq++
	gen := c.modelGenSeq
	c.markProviderModelLoadingLocked(provID, gen)
	c.mu.Unlock()
	c.requestRedraw()

	go c.loadProviderModels(target, gen)
}

func (c *Controller) loadProviderModels(target ProviderEntry, gen uint64) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ids, err := listBuiltinModels(ctx, target.modelListConfig())
	c.finishProviderModelRefresh(target.ID, gen, ids, err)
}

func (c *Controller) finishProviderModelRefresh(provID string, gen uint64, ids []string, err error) {
	if err != nil {
		files.LogWarnf("ai provider model refresh failed: provider=%s err=%v", provID, err)
	}
	c.mu.Lock()
	if c.providerModelGen[provID] != gen {
		c.mu.Unlock()
		return
	}
	if err != nil {
		c.providerModelStat[provID] = "error:" + fmt.Sprintf("%s: %v", theme.Tr("获取模型列表失败", "Could not load models"), err)
		c.mu.Unlock()
		c.requestRedraw()
		return
	}
	opts := make([]ModelOption, 0, len(ids))
	for _, id := range ids {
		opts = append(opts, ModelOption{Value: id, Label: id})
	}
	if c.providerModels == nil {
		c.providerModels = make(map[string][]ModelOption)
	}
	c.providerModels[provID] = opts
	c.providerModelStat[provID] = "ready"
	c.providerModelAt[provID] = time.Now()
	if _, enabled := findEnabledProviderEntry(c.providerCfg, provID); enabled {
		const kind = model.BackendBuiltin
		c.rebuildBuiltinModelsLocked(orderedProviderEntries(c.providerCfg))
		if c.modelStatus[kind] != "loading" {
			c.modelStatus[kind] = "ready"
			c.modelRefreshed[kind] = time.Now()
		}
		if c.annotCfg.Provider == provID && len(opts) > 0 {
			c.updateAnnotationModelLocked(kind, c.backendModels[kind])
		}
		c.persistModelsCacheLocked()
	}
	c.mu.Unlock()
	c.requestRedraw()
}

func (c *Controller) providerModelOptionsLocked(provID string) []ModelOption {
	if cached := c.providerModels[provID]; len(cached) > 0 {
		return cached
	}
	raw := c.backendModels[model.BackendBuiltin]
	if len(raw) == 0 {
		return nil
	}
	normPrimary := normalizeProviderConfig(c.providerCfg).Provider
	var out []ModelOption
	for _, opt := range raw {
		p, pure := splitProviderModelRef(opt.Value)
		if p == "" {
			p = normPrimary
		}
		if p != provID {
			continue
		}
		pure = strings.TrimSpace(pure)
		if pure == "" {
			continue
		}
		out = append(out, ModelOption{Value: pure, Label: modelDisplayLabel(opt)})
	}
	return out
}

func buildManagedItems(raw []ModelOption, hidden, pinned []string) []managedModelItem {
	if len(raw) == 0 {
		return nil
	}
	hiddenSet := make(map[string]struct{}, len(hidden))
	for _, id := range hidden {
		if id = strings.TrimSpace(id); id != "" {
			hiddenSet[id] = struct{}{}
		}
	}
	pinnedRank := make(map[string]int, len(pinned))
	for i, id := range pinned {
		if id = strings.TrimSpace(id); id != "" {
			if _, exists := pinnedRank[id]; !exists {
				pinnedRank[id] = i
			}
		}
	}

	pinnedItems := make([]managedModelItem, 0, len(pinnedRank))
	pinnedRanks := make([]int, 0, len(pinnedRank))
	normalItems := make([]managedModelItem, 0, len(raw))
	for _, opt := range raw {
		canon := strings.TrimSpace(opt.Value)
		if canon == "" {
			continue
		}
		_, isHidden := hiddenSet[canon]
		rank, isPinned := pinnedRank[canon]
		if isHidden {
			isPinned = false
		}
		item := managedModelItem{
			CanonicalID: canon,
			RawValue:    strings.TrimSpace(opt.Value),
			Label:       modelDisplayLabel(opt),
			Enabled:     !isHidden,
			Pinned:      isPinned,
		}
		if isPinned {
			pinnedItems = append(pinnedItems, item)
			pinnedRanks = append(pinnedRanks, rank)
		} else {
			normalItems = append(normalItems, item)
		}
	}
	for i := 1; i < len(pinnedItems); i++ {
		curItem, curRank := pinnedItems[i], pinnedRanks[i]
		j := i - 1
		for j >= 0 && pinnedRanks[j] > curRank {
			pinnedItems[j+1], pinnedRanks[j+1] = pinnedItems[j], pinnedRanks[j]
			j--
		}
		pinnedItems[j+1], pinnedRanks[j+1] = curItem, curRank
	}
	return append(pinnedItems, normalItems...)
}

func (c *Controller) managedProviderModelsLocked(provID string) ([]managedModelItem, string) {
	raw := c.providerModelOptionsLocked(provID)
	prof := c.providerCfg.Providers[provID]
	status := c.providerModelStat[provID]
	if status == "" && len(raw) == 0 {
		if c.modelStatus[model.BackendBuiltin] == "loading" {
			entries := orderedProviderEntries(c.providerCfg)
			for _, e := range entries {
				if e.ID == provID && e.Enabled {
					status = "loading"
					break
				}
			}
		}
	}
	return buildManagedItems(raw, prof.HiddenModels, prof.PinnedModels), status
}

func (c *Controller) managedBackendModelsLocked(kind model.BackendKind) ([]managedModelItem, string) {
	raw := c.backendModels[kind]
	opt := c.backendsCfg.Adapters[string(kind)]
	return buildManagedItems(raw, opt.HiddenModels, opt.PinnedModels), c.modelStatus[kind]
}

func (c *Controller) providerEnabledModelCountLocked(provID string) (enabled, total int) {
	raw := c.providerModelOptionsLocked(provID)
	total = len(raw)
	if total == 0 {
		return 0, 0
	}
	prof := c.providerCfg.Providers[provID]
	if len(prof.HiddenModels) == 0 {
		return total, total
	}
	hiddenSet := make(map[string]struct{}, len(prof.HiddenModels))
	for _, id := range prof.HiddenModels {
		if id = strings.TrimSpace(id); id != "" {
			hiddenSet[id] = struct{}{}
		}
	}
	for _, opt := range raw {
		if _, isHidden := hiddenSet[strings.TrimSpace(opt.Value)]; !isHidden {
			enabled++
		}
	}
	return enabled, total
}

func (c *Controller) backendEnabledModelCountLocked(kind model.BackendKind) (enabled, total int) {
	raw := c.backendModels[kind]
	total = len(raw)
	if total == 0 {
		return 0, 0
	}
	opt := c.backendsCfg.Adapters[string(kind)]
	if len(opt.HiddenModels) == 0 {
		return total, total
	}
	hiddenSet := make(map[string]struct{}, len(opt.HiddenModels))
	for _, id := range opt.HiddenModels {
		if id = strings.TrimSpace(id); id != "" {
			hiddenSet[id] = struct{}{}
		}
	}
	for _, m := range raw {
		if _, isHidden := hiddenSet[strings.TrimSpace(m.Value)]; !isHidden {
			enabled++
		}
	}
	return enabled, total
}

// SetProviderModelEnabled toggles visibility of one model under an API provider
// without invalidating or re-fetching the provider's cached model list.
func (c *Controller) SetProviderModelEnabled(provID, modelID string, enabled bool) error {
	return c.SetProviderModelsEnabled(provID, []string{modelID}, enabled)
}

// SetProviderModelsEnabled updates visibility for a batch of models under an
// API provider under a single lock and config save.
func (c *Controller) SetProviderModelsEnabled(provID string, modelIDs []string, enabled bool) error {
	provID = strings.TrimSpace(provID)
	if provID == "" || len(modelIDs) == 0 {
		return nil
	}
	pures := make([]string, 0, len(modelIDs))
	for _, id := range modelIDs {
		_, pure := splitProviderModelRef(strings.TrimSpace(id))
		if pure = strings.TrimSpace(pure); pure != "" {
			pures = append(pures, pure)
		}
	}
	if len(pures) == 0 {
		return nil
	}
	c.mu.Lock()
	cfg := cloneProviderConfig(c.providerCfg)
	if cfg.Providers == nil {
		cfg.Providers = make(map[string]model.ProviderProfile)
	}
	if _, ok := cfg.Providers[provID]; !ok {
		for _, e := range orderedProviderEntries(cfg) {
			if e.ID == provID {
				on := e.Enabled
				cfg.Providers[provID] = model.ProviderProfile{
					Name:     e.Name,
					Protocol: e.Protocol,
					BaseURL:  e.BaseURL,
					APIKey:   e.APIKey,
					Model:    e.Model,
					Enabled:  &on,
					Custom:   e.Custom,
				}
				break
			}
		}
	}
	prof := cfg.Providers[provID]
	for _, pure := range pures {
		if enabled {
			prof.HiddenModels = removeModelID(prof.HiddenModels, pure)
		} else {
			prof.HiddenModels = addUniqueModelID(prof.HiddenModels, pure)
			prof.PinnedModels = removeModelID(prof.PinnedModels, pure)
		}
	}
	cfg.Providers[provID] = prof
	if err := c.saveProviderConfigLocked(cfg); err != nil {
		c.mu.Unlock()
		return err
	}
	c.providerCfg = cfg
	c.rebuildVisibleModelsLocked(model.BackendBuiltin)
	c.mu.Unlock()
	c.requestRedraw()
	return nil
}

// SetProviderModelPinned pins or unpins one model under an API provider.
// Pinning automatically enables the model if it was hidden.
func (c *Controller) SetProviderModelPinned(provID, modelID string, pinned bool) error {
	provID = strings.TrimSpace(provID)
	_, pure := splitProviderModelRef(strings.TrimSpace(modelID))
	pure = strings.TrimSpace(pure)
	if provID == "" || pure == "" {
		return nil
	}
	c.mu.Lock()
	cfg := cloneProviderConfig(c.providerCfg)
	if cfg.Providers == nil {
		cfg.Providers = make(map[string]model.ProviderProfile)
	}
	if _, ok := cfg.Providers[provID]; !ok {
		for _, e := range orderedProviderEntries(cfg) {
			if e.ID == provID {
				on := e.Enabled
				cfg.Providers[provID] = model.ProviderProfile{
					Name:     e.Name,
					Protocol: e.Protocol,
					BaseURL:  e.BaseURL,
					APIKey:   e.APIKey,
					Model:    e.Model,
					Enabled:  &on,
					Custom:   e.Custom,
				}
				break
			}
		}
	}
	prof := cfg.Providers[provID]
	if pinned {
		prof.HiddenModels = removeModelID(prof.HiddenModels, pure)
		prof.PinnedModels = addUniqueModelID(prof.PinnedModels, pure)
	} else {
		prof.PinnedModels = removeModelID(prof.PinnedModels, pure)
	}
	cfg.Providers[provID] = prof
	if err := c.saveProviderConfigLocked(cfg); err != nil {
		c.mu.Unlock()
		return err
	}
	c.providerCfg = cfg
	c.rebuildVisibleModelsLocked(model.BackendBuiltin)
	c.mu.Unlock()
	c.requestRedraw()
	return nil
}

// SetBackendModelEnabled toggles visibility of one model under a local CLI agent.
func (c *Controller) SetBackendModelEnabled(kind model.BackendKind, modelValue string, enabled bool) error {
	return c.SetBackendModelsEnabled(kind, []string{modelValue}, enabled)
}

// SetBackendModelsEnabled updates visibility for a batch of models under a
// local CLI agent under a single lock and config save.
func (c *Controller) SetBackendModelsEnabled(kind model.BackendKind, modelValues []string, enabled bool) error {
	if kind == "" || kind == model.BackendBuiltin || len(modelValues) == 0 {
		return nil
	}
	vals := make([]string, 0, len(modelValues))
	for _, v := range modelValues {
		if v = strings.TrimSpace(v); v != "" {
			vals = append(vals, v)
		}
	}
	if len(vals) == 0 {
		return nil
	}
	c.mu.Lock()
	cfg := cloneBackendsConfig(c.backendsCfg)
	if cfg.Adapters == nil {
		cfg.Adapters = make(map[string]model.AIBackendAdapterOptions)
	}
	opt := cfg.Adapters[string(kind)]
	for _, modelValue := range vals {
		if enabled {
			opt.HiddenModels = removeModelID(opt.HiddenModels, modelValue)
		} else {
			opt.HiddenModels = addUniqueModelID(opt.HiddenModels, modelValue)
			opt.PinnedModels = removeModelID(opt.PinnedModels, modelValue)
		}
	}
	cfg.Adapters[string(kind)] = opt
	if err := c.writeJSONFile("ai-backends.json", cfg); err != nil {
		c.mu.Unlock()
		return err
	}
	c.backendsCfg = cfg
	c.rebuildVisibleModelsLocked(kind)
	c.mu.Unlock()
	c.requestRedraw()
	return nil
}

// SetBackendModelPinned pins or unpins one model under a local CLI agent.
// Pinning automatically enables the model if it was hidden.
func (c *Controller) SetBackendModelPinned(kind model.BackendKind, modelValue string, pinned bool) error {
	modelValue = strings.TrimSpace(modelValue)
	if kind == "" || kind == model.BackendBuiltin || modelValue == "" {
		return nil
	}
	c.mu.Lock()
	cfg := cloneBackendsConfig(c.backendsCfg)
	if cfg.Adapters == nil {
		cfg.Adapters = make(map[string]model.AIBackendAdapterOptions)
	}
	opt := cfg.Adapters[string(kind)]
	if pinned {
		opt.HiddenModels = removeModelID(opt.HiddenModels, modelValue)
		opt.PinnedModels = addUniqueModelID(opt.PinnedModels, modelValue)
	} else {
		opt.PinnedModels = removeModelID(opt.PinnedModels, modelValue)
	}
	cfg.Adapters[string(kind)] = opt
	if err := c.writeJSONFile("ai-backends.json", cfg); err != nil {
		c.mu.Unlock()
		return err
	}
	c.backendsCfg = cfg
	c.rebuildVisibleModelsLocked(kind)
	c.mu.Unlock()
	c.requestRedraw()
	return nil
}
