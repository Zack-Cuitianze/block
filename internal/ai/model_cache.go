package ai

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"block/internal/files"
	"block/internal/model"
)

const modelsCacheVersion = 1

type cachedModelsPayload struct {
	Version  int                      `json:"version"`
	Backends map[string][]ModelOption `json:"backends,omitempty"`
}

func (c *Controller) modelsCachePath() string {
	return filepath.Join(c.dataDir, "cache", "ai-models.json")
}

func cloneModelOptions(opts []ModelOption) []ModelOption {
	if len(opts) == 0 {
		return nil
	}
	out := make([]ModelOption, len(opts))
	for i, opt := range opts {
		cp := opt
		if len(opt.ThinkingLevels) > 0 {
			cp.ThinkingLevels = slices.Clone(opt.ThinkingLevels)
		}
		if len(opt.ThinkingModels) > 0 {
			cp.ThinkingModels = maps.Clone(opt.ThinkingModels)
		}
		out[i] = cp
	}
	return out
}

func sanitizeCachedModelOptions(raw []ModelOption) []ModelOption {
	if len(raw) == 0 {
		return nil
	}
	out := make([]ModelOption, 0, len(raw))
	for _, opt := range raw {
		val := strings.TrimSpace(opt.Value)
		if val == "" {
			continue
		}
		cp := ModelOption{
			Value:           val,
			Label:           strings.TrimSpace(opt.Label),
			Group:           strings.TrimSpace(opt.Group),
			ThinkingManaged: opt.ThinkingManaged,
		}
		if len(opt.ThinkingLevels) > 0 {
			cp.ThinkingLevels = sortThinkingOptions(opt.ThinkingLevels)
		}
		if len(opt.ThinkingModels) > 0 {
			cp.ThinkingModels = maps.Clone(opt.ThinkingModels)
		}
		out = append(out, cp)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (c *Controller) readModelsCacheFile() map[model.BackendKind][]ModelOption {
	raw, err := os.ReadFile(c.modelsCachePath())
	if err != nil || len(raw) == 0 {
		return nil
	}
	var payload cachedModelsPayload
	if err := json.Unmarshal(raw, &payload); err != nil || payload.Version != modelsCacheVersion || len(payload.Backends) == 0 {
		return nil
	}
	out := make(map[model.BackendKind][]ModelOption, len(payload.Backends))
	for k, list := range payload.Backends {
		kind := model.BackendKind(strings.TrimSpace(k))
		if kind == "" {
			continue
		}
		if clean := sanitizeCachedModelOptions(list); len(clean) > 0 {
			out[kind] = clean
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (c *Controller) applyModelsCacheLocked(cached map[model.BackendKind][]ModelOption) {
	for kind, opts := range cached {
		if len(opts) == 0 || len(c.backendModels[kind]) > 0 {
			continue
		}
		c.backendModels[kind] = cloneModelOptions(opts)
		c.rebuildVisibleModelsLocked(kind)
		if kind == model.BackendBuiltin {
			c.syncProviderModelsFromBuiltinLocked(c.backendModels[kind], 0)
		}
	}
}

func (c *Controller) snapshotModelsCacheLocked() *cachedModelsPayload {
	if len(c.backendModels) == 0 {
		return nil
	}
	backends := make(map[string][]ModelOption, len(c.backendModels))
	for kind, opts := range c.backendModels {
		if kind == "" || len(opts) == 0 {
			continue
		}
		backends[string(kind)] = cloneModelOptions(opts)
	}
	// Persist an empty snapshot too when the last endpoint was removed or
	// replaced. Otherwise the previous list would reappear on restart.
	return &cachedModelsPayload{
		Version:  modelsCacheVersion,
		Backends: backends,
	}
}

func (c *Controller) writeModelsCachePayload(payload *cachedModelsPayload) {
	if payload == nil {
		return
	}
	path := c.modelsCachePath()
	data, err := json.Marshal(payload)
	if err != nil {
		files.LogWarnf("ai: marshal model cache failed: %v", err)
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		files.LogWarnf("ai: create model cache dir failed: %v", err)
		return
	}
	if err := files.WriteFileAtomic(path, data, 0o600); err != nil {
		files.LogWarnf("ai: write model cache failed: %v", err)
	}
}

func (c *Controller) persistModelsCacheLocked() {
	if c.mockResponder {
		return
	}
	snap := c.snapshotModelsCacheLocked()
	if snap == nil {
		return
	}
	if testing.Testing() {
		c.writeModelsCachePayload(snap)
		return
	}
	c.modelCachePending = snap
	if c.modelCacheDone == nil {
		c.modelCacheDone = make(chan struct{})
		go c.drainModelCache()
	}
}

func (c *Controller) drainModelCache() {
	for {
		c.mu.Lock()
		snap := c.modelCachePending
		if snap == nil {
			close(c.modelCacheDone)
			c.modelCacheDone = nil
			c.mu.Unlock()
			return
		}
		c.modelCachePending = nil
		c.mu.Unlock()
		c.writeModelsCachePayload(snap)
	}
}
