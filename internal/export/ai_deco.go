package export

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"block/internal/files"
	"block/internal/model"
	"block/internal/theme"
)

const (
	aiDecoCacheFilename = "export-ai-deco-cache.json"
	aiDecoMaxCacheItems = 64
	aiDecoMaxInputRunes = 6000
)

type aiDecoCacheEntry struct {
	Data      model.ExportAIDeco `json:"data"`
	UpdatedAt int64              `json:"updated_at"`
}

type aiDecoDiskCache struct {
	Entries map[string]aiDecoCacheEntry `json:"entries"`
}

func (c *Controller) SetAIProvider(readyFn func() bool, completeFn func(ctx context.Context, systemPrompt, userPrompt string) (string, error)) {
	c.mu.Lock()
	c.aiReadyFn = readyFn
	c.aiCompleteFn = completeFn
	c.mu.Unlock()
}

func (c *Controller) isAIReadyLocked() bool {
	if c.aiReadyFn == nil || c.aiCompleteFn == nil {
		return false
	}
	return c.aiReadyFn()
}

func (c *Controller) loadAIDecoCacheLocked() {
	if c.aiCacheLoaded {
		return
	}
	c.aiCacheLoaded = true
	if c.aiCache == nil {
		c.aiCache = make(map[string]aiDecoCacheEntry)
	}
	if c.dataDir == "" {
		return
	}
	raw, err := os.ReadFile(filepath.Join(c.dataDir, aiDecoCacheFilename))
	if err != nil {
		return
	}
	var disk aiDecoDiskCache
	if err := json.Unmarshal(raw, &disk); err != nil || len(disk.Entries) == 0 {
		return
	}
	for k, v := range disk.Entries {
		c.aiCache[k] = v
	}
}

func (c *Controller) saveAIDecoCacheLocked() {
	if c.dataDir == "" || len(c.aiCache) == 0 {
		return
	}
	// Evict oldest entries if over limit.
	for len(c.aiCache) > aiDecoMaxCacheItems {
		var oldestKey string
		var oldestTS int64
		for k, v := range c.aiCache {
			if oldestKey == "" || v.UpdatedAt < oldestTS {
				oldestKey = k
				oldestTS = v.UpdatedAt
			}
		}
		if oldestKey == "" {
			break
		}
		delete(c.aiCache, oldestKey)
	}
	raw, err := json.MarshalIndent(aiDecoDiskCache{Entries: c.aiCache}, "", "  ")
	if err != nil {
		return
	}
	if err := files.WriteFileAtomic(filepath.Join(c.dataDir, aiDecoCacheFilename), append(raw, '\n'), 0o600); err != nil {
		files.LogWarnf("save export ai deco cache failed: %v", err)
	}
}

func aiDecoLang() string {
	return theme.Tr("zh", "en")
}

// buildAIDecoSource extracts plain text + structural anchors (h2:N, image:N)
// from the document and returns both the full text (for hashing) and the
// truncated prompt body.
func buildAIDecoSource(title string, doc *model.Doc) (fullText string, promptBody string) {
	if doc == nil {
		return "", ""
	}
	var b strings.Builder
	if t := strings.TrimSpace(title); t != "" {
		b.WriteString("# ")
		b.WriteString(t)
		b.WriteString("\n\n")
	}
	h2Idx := 0
	imgIdx := 0
	for _, blk := range doc.Blocks {
		txt := strings.TrimSpace(blk.PlainText())
		switch blk.Kind {
		case model.BlockHeading2:
			h2Idx++
			fmt.Fprintf(&b, "[h2:%d] ## %s\n", h2Idx, txt)
		case model.BlockImage:
			imgIdx++
			fmt.Fprintf(&b, "[image:%d] %s\n", imgIdx, txt)
		default:
			if txt != "" {
				b.WriteString(txt)
				b.WriteByte('\n')
			}
		}
	}
	full := strings.TrimSpace(b.String())
	return full, truncateRunes(full, aiDecoMaxInputRunes)
}

func aiDecoCacheKey(fullText, lang string) string {
	h := sha256.Sum256([]byte(lang + "\x00" + fullText))
	return hex.EncodeToString(h[:])
}

func truncateRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	out := make([]rune, 0, max)
	for _, r := range s {
		out = append(out, r)
		if len(out) >= max {
			break
		}
	}
	return strings.TrimSpace(string(out))
}

func parseAIDecoJSON(raw string) (*model.ExportAIDeco, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, errors.New("empty response")
	}
	// Strip markdown code fences if present.
	if strings.HasPrefix(s, "```") {
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = s[nl+1:]
		}
		if end := strings.LastIndex(s, "```"); end >= 0 {
			s = s[:end]
		}
		s = strings.TrimSpace(s)
	}
	// Extract outermost JSON object.
	if start := strings.IndexByte(s, '{'); start >= 0 {
		if end := strings.LastIndexByte(s, '}'); end > start {
			s = s[start : end+1]
		}
	}
	var parsed model.ExportAIDeco
	if err := json.Unmarshal([]byte(s), &parsed); err != nil {
		return nil, err
	}
	cleaned := sanitizeAIDeco(parsed)
	if isAIDecoEmpty(cleaned) {
		return nil, errors.New("no usable fields")
	}
	return &cleaned, nil
}

func sanitizeAIDeco(in model.ExportAIDeco) model.ExportAIDeco {
	out := model.ExportAIDeco{
		Summary:  truncateRunes(in.Summary, 60),
		Subtitle: truncateRunes(in.Subtitle, 20),
		Sticker:  truncateRunes(in.Sticker, 4),
	}
	for _, n := range in.Notes {
		anchor := strings.ToLower(strings.TrimSpace(n.Anchor))
		text := truncateRunes(n.Text, 10)
		if anchor == "" || text == "" {
			continue
		}
		if !strings.HasPrefix(anchor, "image:") && !strings.HasPrefix(anchor, "h2:") {
			continue
		}
		out.Notes = append(out.Notes, model.ExportAINote{Anchor: anchor, Text: text})
		if len(out.Notes) >= 3 {
			break
		}
	}
	for _, kp := range in.Keypoints {
		t := truncateRunes(kp, 14)
		if t == "" {
			continue
		}
		out.Keypoints = append(out.Keypoints, t)
		if len(out.Keypoints) >= 5 {
			break
		}
	}
	return out
}

func isAIDecoEmpty(d model.ExportAIDeco) bool {
	return d.Summary == "" && d.Subtitle == "" && d.Sticker == "" && len(d.Notes) == 0 && len(d.Keypoints) == 0
}

func cloneAIDeco(d *model.ExportAIDeco) *model.ExportAIDeco {
	if d == nil {
		return nil
	}
	cp := *d
	if len(d.Notes) > 0 {
		cp.Notes = append([]model.ExportAINote(nil), d.Notes...)
	}
	if len(d.Keypoints) > 0 {
		cp.Keypoints = append([]string(nil), d.Keypoints...)
	}
	return &cp
}

func buildAIDecoPrompts(lang, promptBody, hint string) (string, string) {
	if h := truncateRunes(hint, 200); h != "" {
		if lang == "en" {
			promptBody += "\n\nExtra request from the user: " + h
		} else {
			promptBody += "\n\n用户额外要求：" + h
		}
	}
	if lang == "en" {
		sys := `You write concise editorial accents for a note export card. Reply with ONLY valid JSON matching:
{"summary":"<=60 chars","subtitle":"<=20 chars","sticker":"<=4 chars","notes":[{"anchor":"image:1 or h2:2","text":"<=10 chars"}],"keypoints":["<=14 chars"]}
Rules:
- Use English.
- notes: 1-3 items, anchor must use an existing [image:N] or [h2:N] marker from the note.
- keypoints: up to 5 short takeaways.
- Output raw JSON only, no markdown fences or explanation.`
		return sys, promptBody
	}
	sys := `你为笔记长图导出生成精炼的排版点缀文案。只返回合法 JSON，格式：
{"summary":"≤60字","subtitle":"≤20字","sticker":"≤4字","notes":[{"anchor":"image:1 或 h2:2","text":"≤10字"}],"keypoints":["≤14字"]}
要求：
- 使用简体中文。
- notes 给 1-3 条，anchor 必须对应笔记里出现的 [image:N] 或 [h2:N] 标记。
- keypoints 最多 5 条短要点。
- 只输出纯 JSON，不要任何多余说明。`
	return sys, promptBody
}

// ensureAIDecoLocked checks cache or starts an async AI generation when aiDeco is enabled for PNG.
func (c *Controller) ensureAIDecoLocked() {
	if !c.aiDeco || !formatSupportsAIDeco(c.format) || !c.open {
		return
	}
	doc := c.activeDocLocked()
	if doc == nil {
		return
	}
	fullText, promptBody := buildAIDecoSource(c.title, doc)
	if fullText == "" {
		return
	}
	lang := aiDecoLang()
	key := aiDecoCacheKey(fullText, lang)

	c.loadAIDecoCacheLocked()
	if entry, ok := c.aiCache[key]; ok {
		cp := cloneAIDeco(&entry.Data)
		c.aiDecoKey = key
		c.aiDecoData = cp
		c.aiLoading = false
		c.aiErr = ""
		c.aiDecoRev++
		return
	}

	if c.aiLoading && c.aiDecoKey == key {
		return
	}
	c.startAIDecoGenLocked(key, lang, promptBody, "")
}

// regenerateAIDecoLocked skips the cache and asks the AI again, carrying the
// user's optional request from the sidebar input.
func (c *Controller) regenerateAIDecoLocked() {
	if !c.aiDeco || !formatSupportsAIDeco(c.format) || !c.open {
		return
	}
	doc := c.activeDocLocked()
	if doc == nil {
		return
	}
	fullText, promptBody := buildAIDecoSource(c.title, doc)
	if fullText == "" {
		return
	}
	lang := aiDecoLang()
	c.loadAIDecoCacheLocked()
	c.startAIDecoGenLocked(aiDecoCacheKey(fullText, lang), lang, promptBody, c.aiHint)
}

func (c *Controller) startAIDecoGenLocked(key, lang, promptBody, hint string) {
	if !c.isAIReadyLocked() {
		return
	}
	if c.aiCancel != nil {
		c.aiCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	c.aiCancel = cancel
	c.aiDecoKey = key
	c.aiGen++
	gen := c.aiGen
	c.aiLoading = true
	c.aiErr = ""
	completeFn := c.aiCompleteFn
	sysPrompt, userPrompt := buildAIDecoPrompts(lang, promptBody, hint)

	go func() {
		raw, err := completeFn(ctx, sysPrompt, userPrompt)
		cancel()

		var parsed *model.ExportAIDeco
		if err == nil {
			parsed, err = parseAIDecoJSON(raw)
		}

		c.mu.Lock()
		if !c.open || c.aiDecoKey != key || c.aiGen != gen {
			c.mu.Unlock()
			return
		}
		c.aiCancel = nil
		c.aiLoading = false
		if err != nil || parsed == nil {
			c.aiErr = theme.Tr("生成失败：", "Generation failed: ") + aiDecoErrReason(err)
			c.mu.Unlock()
			c.notifyRedraw()
			return
		}
		c.aiDecoData = parsed
		c.aiErr = ""
		c.aiDecoRev++
		c.aiCache[key] = aiDecoCacheEntry{
			Data:      *cloneAIDeco(parsed),
			UpdatedAt: time.Now().Unix(),
		}
		c.saveAIDecoCacheLocked()
		c.exportDataRev++
		c.clearExportsLocked()
		c.queuePreviewLocked()
		c.mu.Unlock()
		c.notifyRedraw()
	}()
}

// aiDecoErrReason turns a provider/parse error into a short human reason.
func aiDecoErrReason(err error) string {
	if err == nil {
		return theme.Tr("没有可用内容", "nothing usable")
	}
	low := strings.ToLower(err.Error())
	switch {
	case strings.Contains(low, "402") || strings.Contains(low, "balance") || strings.Contains(low, "quota"):
		return theme.Tr("AI 账户余额不足", "AI account out of balance")
	case strings.Contains(low, "401") || strings.Contains(low, "403") || strings.Contains(low, "api key") || strings.Contains(low, "密钥"):
		return theme.Tr("密钥无效", "invalid API key")
	case strings.Contains(low, "deadline") || strings.Contains(low, "timeout") || strings.Contains(low, "timed out"):
		return theme.Tr("请求超时", "timed out")
	case strings.Contains(low, "invalid character") || strings.Contains(low, "unexpected end") ||
		strings.Contains(low, "no usable") || strings.Contains(low, "empty response") || strings.Contains(low, "cannot unmarshal"):
		return theme.Tr("AI 返回格式不对", "unexpected AI reply")
	default:
		return truncateRunes(err.Error(), 40)
	}
}
