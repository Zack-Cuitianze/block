package plugins

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	maxAIHostPromptBytes          = 128 * 1024
	maxAIHostTokens               = 16384
	maxAIHostMessages             = 256
	maxAIHostAttachments          = 8
	maxAIHostAttachmentBytes      = 10 * 1024 * 1024
	maxAIHostTotalAttachmentBytes = 20 * 1024 * 1024
	maxAIHostTools                = 32
	maxAIHostToolNameLen          = 128
	maxAIHostToolSchemaBytes      = 32 * 1024
	maxAIHostToolsTotalBytes      = 128 * 1024
	aiHostCallTimeout             = 120 * time.Second
)

// AIStatus describes the availability and capabilities of the host AI subsystem.
type AIStatus struct {
	Enabled        bool   `json:"enabled"`
	Ready          bool   `json:"ready"`
	Streaming      bool   `json:"streaming"`
	Protocol       string `json:"protocol"`
	Model          string `json:"model"`
	SupportsImages bool   `json:"supports_images"`
	SupportsAudio  bool   `json:"supports_audio"`
	SupportsTools  bool   `json:"supports_tools"`
	SupportsStream bool   `json:"supports_stream"`
}

// AIContentPart represents one validated content block inside a message.
type AIContentPart struct {
	Type       string `json:"type"` // "text" | "image" | "audio"
	Text       string `json:"text,omitempty"`
	MimeType   string `json:"mime_type,omitempty"`
	Format     string `json:"format,omitempty"`
	DataBase64 string `json:"data_base64,omitempty"`
}

// AIToolCall represents one tool invocation requested by or replayed to the model.
type AIToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// AIMessage represents one normalized turn in a multi-turn AI completion request.
// Text-only messages populate Content with empty Parts; multimodal messages
// populate Parts in order with empty Content.
type AIMessage struct {
	Role       string          `json:"role"` // "system" | "user" | "assistant" | "tool"
	Content    string          `json:"content,omitempty"`
	Parts      []AIContentPart `json:"parts,omitempty"`
	ToolCalls  []AIToolCall    `json:"tool_calls,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
}

// AIToolDefinition describes one callable function tool passed to the model.
type AIToolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

// AIStreamEvent carries one incremental text or thinking chunk during streaming.
type AIStreamEvent struct {
	Delta    string `json:"delta,omitempty"`
	Thinking string `json:"thinking,omitempty"`
}

// AICompleteRequest describes a single- or multi-turn AI completion request from a plugin.
type AICompleteRequest struct {
	PluginID     string `json:"plugin_id,omitempty"`
	SystemPrompt string `json:"system_prompt,omitempty"`
	UserPrompt   string `json:"user_prompt,omitempty"`
	// Deprecated: MaxTokens is ignored by the host and never sent to the model.
	// It is still range-checked so old plugins keep getting the same errors.
	MaxTokens int                 `json:"max_tokens,omitempty"`
	Messages  []AIMessage         `json:"messages,omitempty"`
	Tools     []AIToolDefinition  `json:"tools,omitempty"`
	Stream    bool                `json:"stream,omitempty"`
	Thinking  bool                `json:"thinking,omitempty"`
	OnStream  func(AIStreamEvent) `json:"-"`
}

// AICompleteResult holds the generated text, optional thinking, tool calls, and metadata.
type AICompleteResult struct {
	Text         string       `json:"text"`
	Model        string       `json:"model,omitempty"`
	Thinking     string       `json:"thinking,omitempty"`
	ToolCalls    []AIToolCall `json:"tool_calls,omitempty"`
	FinishReason string       `json:"finish_reason,omitempty"`
}

// AIOpenPromptRequest asks the host to open the AI panel prefilled with a prompt.
type AIOpenPromptRequest struct {
	PluginID string `json:"plugin_id,omitempty"`
	Prompt   string `json:"prompt"`
	NotePath string `json:"note_path,omitempty"`
}

// AIHost is implemented by the host application to serve host.ai.* plugin RPCs.
type AIHost interface {
	Status() AIStatus
	Complete(ctx context.Context, req AICompleteRequest) (AICompleteResult, error)
	OpenWithPrompt(req AIOpenPromptRequest) error
}

type aiHostPartIn struct {
	Type         string `json:"type"`
	Text         string `json:"text"`
	DataBase64   string `json:"data_base64"`
	Path         string `json:"path"`
	NotebookRoot string `json:"notebook_root"`
	MimeType     string `json:"mime_type"`
	Format       string `json:"format"`
}

type aiHostToolCallIn struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
	Type      string          `json:"type"`
	Function  *struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	} `json:"function"`
}

type aiHostMessageIn struct {
	Role       string             `json:"role"`
	Content    string             `json:"content"`
	Parts      []aiHostPartIn     `json:"parts"`
	ToolCalls  []aiHostToolCallIn `json:"tool_calls"`
	ToolCallID string             `json:"tool_call_id"`
}

func (rt *Runtime) dispatchAIHostMethod(method string, params json.RawMessage, reqID json.RawMessage, notify func(method string, params any) error) (any, *rpcError) {
	if !rt.manifest.HasPermission(PermAIComplete) {
		return nil, missingPerm(PermAIComplete)
	}
	decode := func(v any) *rpcError {
		if len(params) == 0 {
			return nil
		}
		if err := json.Unmarshal(params, v); err != nil {
			return rpcErr(-32602, "invalid params: "+err.Error())
		}
		return nil
	}

	switch method {
	case "host.ai.status":
		if rt.cfg.AI == nil {
			return AIStatus{}, nil
		}
		return rt.cfg.AI.Status(), nil

	case "host.ai.complete":
		var p struct {
			SystemPrompt string            `json:"system_prompt"`
			UserPrompt   string            `json:"user_prompt"`
			MaxTokens    int               `json:"max_tokens"` // deprecated, validated then ignored
			Messages     []aiHostMessageIn `json:"messages"`
			Attachments  []aiHostPartIn    `json:"attachments"`
			Tools        []json.RawMessage `json:"tools"`
			Stream       bool              `json:"stream"`
			Thinking     bool              `json:"thinking"`
		}
		if e := decode(&p); e != nil {
			return nil, e
		}
		if p.MaxTokens < 0 || p.MaxTokens > maxAIHostTokens {
			return nil, rpcErr(-32602, "host.ai.complete max_tokens out of range")
		}
		sys := strings.TrimSpace(p.SystemPrompt)
		usr := strings.TrimSpace(p.UserPrompt)
		if len(p.Messages) > 0 && usr != "" {
			return nil, rpcErr(-32602, "host.ai.complete cannot combine user_prompt with messages")
		}
		if len(p.Messages) == 0 && usr == "" && len(p.Attachments) == 0 {
			return nil, rpcErr(-32602, "host.ai.complete requires non-empty user_prompt")
		}

		tools, rerr := parseAIHostTools(p.Tools)
		if rerr != nil {
			return nil, rerr
		}
		messages, rerr := rt.buildAIHostMessages(sys, usr, p.Messages, p.Attachments)
		if rerr != nil {
			return nil, rerr
		}
		if rt.cfg.AI == nil {
			return nil, rpcErr(-32005, "host AI service unavailable")
		}

		ctx, cancel := context.WithTimeout(context.Background(), aiHostCallTimeout)
		done := make(chan struct{})
		if rt.exited != nil {
			go func() {
				select {
				case <-rt.exited:
					cancel()
				case <-done:
				}
			}()
		}

		req := AICompleteRequest{
			PluginID:     rt.manifest.ID,
			SystemPrompt: sys,
			UserPrompt:   usr,
			Messages:     messages,
			Tools:        tools,
			Stream:       p.Stream,
			Thinking:     p.Thinking,
		}
		trimmedID := bytes.TrimSpace(reqID)
		if p.Stream && notify != nil && len(trimmedID) > 0 && !bytes.Equal(trimmedID, []byte("null")) {
			reqIDCopy := append(json.RawMessage(nil), trimmedID...)
			req.OnStream = func(ev AIStreamEvent) {
				if ev.Delta == "" && ev.Thinking == "" {
					return
				}
				payload := struct {
					RequestID json.RawMessage `json:"request_id"`
					Delta     string          `json:"delta,omitempty"`
					Thinking  string          `json:"thinking,omitempty"`
				}{
					RequestID: reqIDCopy,
					Delta:     ev.Delta,
					Thinking:  ev.Thinking,
				}
				if err := notify("host.stream", payload); err != nil {
					cancel()
				}
			}
		}

		res, err := rt.cfg.AI.Complete(ctx, req)
		close(done)
		cancel()
		if err != nil {
			return nil, rpcErr(-32005, err.Error())
		}
		return res, nil

	case "host.ai.open_with_prompt":
		var p struct {
			Prompt   string `json:"prompt"`
			NotePath string `json:"note_path"`
		}
		if e := decode(&p); e != nil {
			return nil, e
		}
		prompt := strings.TrimSpace(p.Prompt)
		if prompt == "" {
			return nil, rpcErr(-32602, "host.ai.open_with_prompt requires non-empty prompt")
		}
		if len(prompt) > maxAIHostPromptBytes {
			return nil, rpcErr(-32602, "host.ai.open_with_prompt prompt exceeds size limit")
		}
		notePath := strings.TrimSpace(p.NotePath)
		if notePath != "" {
			clean, ok := normalizeBadgeRelPath(notePath)
			if !ok {
				return nil, rpcErr(-32602, "invalid note_path: "+p.NotePath)
			}
			notePath = clean
		}
		if rt.cfg.AI == nil {
			return nil, rpcErr(-32005, "host AI service unavailable")
		}
		if err := rt.cfg.AI.OpenWithPrompt(AIOpenPromptRequest{
			PluginID: rt.manifest.ID,
			Prompt:   prompt,
			NotePath: notePath,
		}); err != nil {
			return nil, rpcErr(-32005, err.Error())
		}
		return map[string]any{"ok": true}, nil
	}

	return nil, rpcErr(-32601, "unknown host method: "+method)
}

type aiHostAttachmentBudget struct {
	count      int
	totalBytes int64
}

func (rt *Runtime) buildAIHostMessages(sys, usr string, rawMsgs []aiHostMessageIn, topAttachments []aiHostPartIn) ([]AIMessage, *rpcError) {
	totalTextBytes := len(sys)
	addTextBytes := func(n int) *rpcError {
		totalTextBytes += n
		if totalTextBytes > maxAIHostPromptBytes {
			return rpcErr(-32602, "host.ai.complete prompt exceeds size limit")
		}
		return nil
	}
	if totalTextBytes > maxAIHostPromptBytes {
		return nil, rpcErr(-32602, "host.ai.complete prompt exceeds size limit")
	}

	var budget aiHostAttachmentBudget
	resolvedTopAtts := make([]AIContentPart, 0, len(topAttachments))
	for _, att := range topAttachments {
		kind := strings.ToLower(strings.TrimSpace(att.Type))
		if kind != "image" && kind != "audio" {
			return nil, rpcErr(-32602, "attachments entries must have type \"image\" or \"audio\"")
		}
		part, rerr := rt.resolveAIHostMediaPart(att, &budget)
		if rerr != nil {
			return nil, rerr
		}
		resolvedTopAtts = append(resolvedTopAtts, part)
	}

	if len(rawMsgs) == 0 {
		if rerr := addTextBytes(len(usr)); rerr != nil {
			return nil, rerr
		}
		out := make([]AIMessage, 0, 2)
		if sys != "" {
			out = append(out, AIMessage{Role: "system", Content: sys})
		}
		if len(resolvedTopAtts) > 0 {
			parts := make([]AIContentPart, 0, len(resolvedTopAtts)+1)
			if usr != "" {
				parts = append(parts, AIContentPart{Type: "text", Text: usr})
			}
			parts = append(parts, resolvedTopAtts...)
			out = append(out, AIMessage{Role: "user", Parts: parts})
		} else {
			out = append(out, AIMessage{Role: "user", Content: usr})
		}
		return out, nil
	}

	if len(rawMsgs) > maxAIHostMessages {
		return nil, rpcErr(-32602, fmt.Sprintf("host.ai.complete allows at most %d messages", maxAIHostMessages))
	}

	lastUserIdx := -1
	for i, m := range rawMsgs {
		if strings.TrimSpace(m.Role) == "user" {
			lastUserIdx = i
		}
	}
	if len(resolvedTopAtts) > 0 && lastUserIdx < 0 {
		return nil, rpcErr(-32602, "host.ai.complete attachments require at least one user message")
	}

	out := make([]AIMessage, 0, len(rawMsgs)+1)
	if sys != "" {
		out = append(out, AIMessage{Role: "system", Content: sys})
	}

	for i, raw := range rawMsgs {
		role := strings.TrimSpace(raw.Role)
		switch role {
		case "system":
			if len(raw.ToolCalls) > 0 || strings.TrimSpace(raw.ToolCallID) != "" {
				return nil, rpcErr(-32602, "system message cannot include tool_calls or tool_call_id")
			}
			text, rerr := collectTextOnlyParts(raw.Content, raw.Parts, "system")
			if rerr != nil {
				return nil, rerr
			}
			if strings.TrimSpace(text) == "" {
				return nil, rpcErr(-32602, "system message requires non-empty text")
			}
			if rerr := addTextBytes(len(text)); rerr != nil {
				return nil, rerr
			}
			out = append(out, AIMessage{Role: "system", Content: text})

		case "tool":
			if len(raw.ToolCalls) > 0 {
				return nil, rpcErr(-32602, "tool message cannot include tool_calls")
			}
			callID := strings.TrimSpace(raw.ToolCallID)
			if callID == "" {
				return nil, rpcErr(-32602, "tool message requires non-empty tool_call_id")
			}
			text, rerr := collectTextOnlyParts(raw.Content, raw.Parts, "tool")
			if rerr != nil {
				return nil, rerr
			}
			if rerr := addTextBytes(len(callID) + len(text)); rerr != nil {
				return nil, rerr
			}
			out = append(out, AIMessage{
				Role:       "tool",
				ToolCallID: callID,
				Content:    text,
			})

		case "assistant":
			if strings.TrimSpace(raw.ToolCallID) != "" {
				return nil, rpcErr(-32602, "assistant message cannot include tool_call_id")
			}
			text, rerr := collectTextOnlyParts(raw.Content, raw.Parts, "assistant")
			if rerr != nil {
				return nil, rerr
			}
			if rerr := addTextBytes(len(text)); rerr != nil {
				return nil, rerr
			}
			var toolCalls []AIToolCall
			if len(raw.ToolCalls) > 0 {
				toolCalls = make([]AIToolCall, 0, len(raw.ToolCalls))
				for _, tc := range raw.ToolCalls {
					id := strings.TrimSpace(tc.ID)
					name := strings.TrimSpace(tc.Name)
					rawArgs := tc.Arguments
					if tc.Function != nil {
						if name == "" {
							name = strings.TrimSpace(tc.Function.Name)
						}
						if len(bytes.TrimSpace(rawArgs)) == 0 {
							rawArgs = tc.Function.Arguments
						}
					}
					if id == "" || name == "" {
						return nil, rpcErr(-32602, "assistant tool_calls require non-empty id and name")
					}
					argsStr, rerr := parseAIHostToolCallArgs(rawArgs)
					if rerr != nil {
						return nil, rerr
					}
					if rerr := addTextBytes(len(id) + len(name) + len(argsStr)); rerr != nil {
						return nil, rerr
					}
					toolCalls = append(toolCalls, AIToolCall{
						ID:        id,
						Name:      name,
						Arguments: argsStr,
					})
				}
			}
			if strings.TrimSpace(text) == "" && len(toolCalls) == 0 {
				return nil, rpcErr(-32602, "assistant message requires non-empty content or tool_calls")
			}
			out = append(out, AIMessage{
				Role:      "assistant",
				Content:   text,
				ToolCalls: toolCalls,
			})

		case "user":
			if len(raw.ToolCalls) > 0 || strings.TrimSpace(raw.ToolCallID) != "" {
				return nil, rpcErr(-32602, "user message cannot include tool_calls or tool_call_id")
			}
			var (
				parts    []AIContentPart
				hasMedia bool
				textBuf  strings.Builder
			)
			if raw.Content != "" {
				if rerr := addTextBytes(len(raw.Content)); rerr != nil {
					return nil, rerr
				}
				parts = append(parts, AIContentPart{Type: "text", Text: raw.Content})
				textBuf.WriteString(raw.Content)
			}
			for _, pt := range raw.Parts {
				kind := strings.ToLower(strings.TrimSpace(pt.Type))
				switch kind {
				case "text":
					if pt.Text != "" {
						if rerr := addTextBytes(len(pt.Text)); rerr != nil {
							return nil, rerr
						}
						parts = append(parts, AIContentPart{Type: "text", Text: pt.Text})
						if textBuf.Len() > 0 {
							textBuf.WriteByte('\n')
						}
						textBuf.WriteString(pt.Text)
					}
				case "image", "audio":
					mediaPart, rerr := rt.resolveAIHostMediaPart(pt, &budget)
					if rerr != nil {
						return nil, rerr
					}
					hasMedia = true
					parts = append(parts, mediaPart)
				default:
					return nil, rpcErr(-32602, "unsupported message part type: "+pt.Type)
				}
			}
			if i == lastUserIdx && len(resolvedTopAtts) > 0 {
				hasMedia = true
				parts = append(parts, resolvedTopAtts...)
			}
			if !hasMedia && strings.TrimSpace(textBuf.String()) == "" {
				return nil, rpcErr(-32602, "user message requires non-empty content or media parts")
			}
			if hasMedia {
				out = append(out, AIMessage{Role: "user", Parts: parts})
			} else {
				out = append(out, AIMessage{Role: "user", Content: textBuf.String()})
			}

		default:
			return nil, rpcErr(-32602, "invalid message role: "+raw.Role)
		}
	}

	return out, nil
}

func collectTextOnlyParts(content string, parts []aiHostPartIn, role string) (string, *rpcError) {
	if len(parts) == 0 {
		return content, nil
	}
	var sb strings.Builder
	if content != "" {
		sb.WriteString(content)
	}
	for _, pt := range parts {
		if strings.ToLower(strings.TrimSpace(pt.Type)) != "text" {
			return "", rpcErr(-32602, role+" message only supports text parts")
		}
		if pt.Text != "" {
			if sb.Len() > 0 {
				sb.WriteByte('\n')
			}
			sb.WriteString(pt.Text)
		}
	}
	return sb.String(), nil
}

func parseAIHostToolCallArgs(raw json.RawMessage) (string, *rpcError) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "{}", nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return "", rpcErr(-32602, "invalid tool_call arguments: "+err.Error())
		}
		if strings.TrimSpace(s) == "" {
			return "{}", nil
		}
		return s, nil
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err != nil {
		return "", rpcErr(-32602, "invalid tool_call arguments: "+err.Error())
	}
	return compact.String(), nil
}

func parseAIHostTools(rawTools []json.RawMessage) ([]AIToolDefinition, *rpcError) {
	if len(rawTools) == 0 {
		return nil, nil
	}
	if len(rawTools) > maxAIHostTools {
		return nil, rpcErr(-32602, fmt.Sprintf("host.ai.complete allows at most %d tools", maxAIHostTools))
	}
	out := make([]AIToolDefinition, 0, len(rawTools))
	seen := make(map[string]bool, len(rawTools))
	totalBytes := 0
	for _, raw := range rawTools {
		var item struct {
			Type        string          `json:"type"`
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
			Function    *struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				Parameters  json.RawMessage `json:"parameters"`
			} `json:"function"`
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, rpcErr(-32602, "invalid tool definition: "+err.Error())
		}
		if t := strings.TrimSpace(item.Type); t != "" && t != "function" {
			return nil, rpcErr(-32602, "unsupported tool type: "+item.Type)
		}
		name := item.Name
		desc := item.Description
		rawParams := item.Parameters
		if item.Function != nil {
			if strings.TrimSpace(name) == "" {
				name = item.Function.Name
			}
			if strings.TrimSpace(desc) == "" {
				desc = item.Function.Description
			}
			if len(bytes.TrimSpace(rawParams)) == 0 {
				rawParams = item.Function.Parameters
			}
		}
		name = strings.TrimSpace(name)
		if name == "" || len(name) > maxAIHostToolNameLen || strings.ContainsAny(name, " \t\r\n") {
			return nil, rpcErr(-32602, "tool name must be a non-empty identifier (<= 128 bytes)")
		}
		if seen[name] {
			return nil, rpcErr(-32602, "duplicate tool name: "+name)
		}
		seen[name] = true
		desc = strings.TrimSpace(desc)

		trimmedParams := bytes.TrimSpace(rawParams)
		var paramsMap map[string]any
		if len(trimmedParams) == 0 || bytes.Equal(trimmedParams, []byte("null")) {
			paramsMap = map[string]any{"type": "object", "properties": map[string]any{}}
		} else {
			if len(trimmedParams) > maxAIHostToolSchemaBytes {
				return nil, rpcErr(-32602, "tool parameters schema exceeds 32 KiB limit")
			}
			if trimmedParams[0] != '{' {
				return nil, rpcErr(-32602, "tool parameters must be a JSON object")
			}
			if err := json.Unmarshal(trimmedParams, &paramsMap); err != nil || paramsMap == nil {
				return nil, rpcErr(-32602, "invalid tool parameters schema")
			}
		}
		totalBytes += len(name) + len(desc) + len(trimmedParams)
		if totalBytes > maxAIHostToolsTotalBytes {
			return nil, rpcErr(-32602, "tools definitions exceed total size limit")
		}
		out = append(out, AIToolDefinition{
			Name:        name,
			Description: desc,
			Parameters:  paramsMap,
		})
	}
	return out, nil
}

func (rt *Runtime) resolveAIHostMediaPart(pt aiHostPartIn, budget *aiHostAttachmentBudget) (AIContentPart, *rpcError) {
	if budget.count+1 > maxAIHostAttachments {
		return AIContentPart{}, rpcErr(-32602, fmt.Sprintf("host.ai.complete allows at most %d attachments", maxAIHostAttachments))
	}
	raw, rerr := rt.loadAIHostAttachmentBytes(pt)
	if rerr != nil {
		return AIContentPart{}, rerr
	}
	if len(raw) == 0 {
		return AIContentPart{}, rpcErr(-32602, "attachment data must not be empty")
	}
	if int64(len(raw)) > maxAIHostAttachmentBytes {
		return AIContentPart{}, rpcErr(-32602, "attachment exceeds 10 MiB size limit")
	}
	if budget.totalBytes+int64(len(raw)) > maxAIHostTotalAttachmentBytes {
		return AIContentPart{}, rpcErr(-32602, "total attachments exceed 20 MiB size limit")
	}

	kind := strings.ToLower(strings.TrimSpace(pt.Type))
	switch kind {
	case "image":
		detected, ok := detectAllowedImageMime(raw)
		if !ok {
			return AIContentPart{}, rpcErr(-32602, "unsupported or invalid image data (allowed: image/png, image/jpeg, image/webp, image/gif)")
		}
		if declared := strings.ToLower(strings.TrimSpace(pt.MimeType)); declared != "" {
			if declared == "image/jpg" {
				declared = "image/jpeg"
			}
			if declared != detected {
				return AIContentPart{}, rpcErr(-32602, fmt.Sprintf("image mime_type %q does not match detected type %q", pt.MimeType, detected))
			}
		}
		budget.count++
		budget.totalBytes += int64(len(raw))
		return AIContentPart{
			Type:       "image",
			MimeType:   detected,
			DataBase64: base64.StdEncoding.EncodeToString(raw),
		}, nil

	case "audio":
		detected, ok := detectAllowedAudioFormat(raw)
		if !ok {
			return AIContentPart{}, rpcErr(-32602, "unsupported or invalid audio data (allowed: wav, mp3)")
		}
		if declared := strings.ToLower(strings.TrimSpace(pt.Format)); declared != "" {
			if declared != "wav" && declared != "mp3" {
				return AIContentPart{}, rpcErr(-32602, "unsupported audio format (allowed: wav, mp3)")
			}
			if declared != detected {
				return AIContentPart{}, rpcErr(-32602, fmt.Sprintf("audio format %q does not match detected format %q", pt.Format, detected))
			}
		}
		budget.count++
		budget.totalBytes += int64(len(raw))
		return AIContentPart{
			Type:       "audio",
			Format:     detected,
			DataBase64: base64.StdEncoding.EncodeToString(raw),
		}, nil

	default:
		return AIContentPart{}, rpcErr(-32602, "unsupported attachment type: "+pt.Type)
	}
}

func (rt *Runtime) loadAIHostAttachmentBytes(pt aiHostPartIn) ([]byte, *rpcError) {
	b64 := strings.TrimSpace(pt.DataBase64)
	rawPath := strings.TrimSpace(pt.Path)
	hasB64 := b64 != ""
	hasPath := rawPath != ""
	if hasB64 == hasPath {
		return nil, rpcErr(-32602, "attachment must specify exactly one of data_base64 or path")
	}
	if hasB64 {
		if int64(base64.StdEncoding.DecodedLen(len(b64))) > maxAIHostAttachmentBytes+3 {
			return nil, rpcErr(-32602, "attachment exceeds 10 MiB size limit")
		}
		decoded, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return nil, rpcErr(-32602, "invalid base64 attachment data")
		}
		return decoded, nil
	}
	return rt.readAIHostAttachmentFile(rawPath, pt.NotebookRoot, maxAIHostAttachmentBytes)
}

func (rt *Runtime) readAIHostAttachmentFile(rawPath, notebookRoot string, maxBytes int64) ([]byte, *rpcError) {
	if rawPath == "" || strings.ContainsRune(rawPath, 0) {
		return nil, rpcErr(-32602, "invalid attachment path")
	}
	if filepath.IsAbs(rawPath) {
		if rt.manifest.HasPermission(PermSystemFS) {
			f, info, root, canonPath, rerr := rt.openFSReadFile(rawPath)
			if rerr != nil {
				return nil, rerr
			}
			defer root.Close()
			defer f.Close()
			if strings.TrimSpace(rt.cfg.DataDir) != "" {
				if dataCanon, err := resolveCanonicalPath(rt.cfg.DataDir); err == nil {
					if relInData, ok := pathWithinDir(canonPath, dataCanon); ok {
						if reserved, blocked := matchProtectedDataFile(relInData); blocked {
							return nil, rpcErr(-32001, "cannot read protected file "+reserved)
						}
					}
				}
			}
			if info.Size() > maxBytes {
				return nil, rpcErr(-32602, "attachment exceeds 10 MiB size limit")
			}
			data, err := readLimited(f, maxBytes)
			if err != nil {
				if strings.Contains(err.Error(), "exceeds size limit") {
					return nil, rpcErr(-32602, "attachment exceeds 10 MiB size limit")
				}
				return nil, rpcErr(-32004, err.Error())
			}
			return data, nil
		}
		if rt.manifest.HasPermission(PermNotesRead) {
			canon, err := resolveCanonicalLeafPath(rawPath)
			if err != nil {
				return nil, rpcErr(-32602, err.Error())
			}
			var candidates []string
			if strings.TrimSpace(notebookRoot) != "" {
				nb, nerr := rt.resolveNotebookRoot(notebookRoot)
				if nerr != nil {
					return nil, rpcErr(-32003, nerr.Error())
				}
				candidates = []string{nb}
			} else {
				candidates = rt.knownNotebooks()
			}
			for _, nb := range candidates {
				nbCanon, cerr := resolveCanonicalPath(nb)
				if cerr != nil {
					continue
				}
				if rel, ok := pathWithinDir(canon, nbCanon); ok && rel != "." {
					if _, cleanRel, nerr := rt.notebookFilePath(nb, rel, false); nerr == nil {
						return readScopedNotebookAttachment(nbCanon, cleanRel, maxBytes)
					}
				}
			}
			return nil, rpcErr(-32001, "attachment path is outside registered notebooks; declare system:fs to read authorized external paths")
		}
		return nil, rpcErr(-32001, "missing permission: notes:read or system:fs")
	}

	if !rt.manifest.HasPermission(PermNotesRead) {
		return nil, missingPerm(PermNotesRead)
	}
	if strings.Contains(rawPath, "\\") {
		return nil, rpcErr(-32602, "invalid attachment path")
	}
	if strings.TrimSpace(notebookRoot) != "" {
		if _, err := rt.resolveNotebookRoot(notebookRoot); err != nil {
			return nil, rpcErr(-32003, err.Error())
		}
	}
	nbRoot, cleanRel, err := rt.notebookFilePath(notebookRoot, rawPath, false)
	if err != nil {
		return nil, rpcErr(-32602, err.Error())
	}
	return readScopedNotebookAttachment(nbRoot, cleanRel, maxBytes)
}

func readScopedNotebookAttachment(rootDir, cleanRel string, maxBytes int64) ([]byte, *rpcError) {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, rpcErr(-32004, err.Error())
	}
	defer root.Close()
	data, err := readPluginFile(root, cleanRel, maxBytes)
	if err != nil {
		if strings.Contains(err.Error(), "exceeds size limit") {
			return nil, rpcErr(-32602, "attachment exceeds 10 MiB size limit")
		}
		return nil, rpcErr(-32004, err.Error())
	}
	return data, nil
}

func detectAllowedImageMime(raw []byte) (string, bool) {
	if len(raw) >= 8 && bytes.Equal(raw[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return "image/png", true
	}
	if len(raw) >= 3 && raw[0] == 0xFF && raw[1] == 0xD8 && raw[2] == 0xFF {
		return "image/jpeg", true
	}
	if len(raw) >= 6 && (bytes.Equal(raw[:6], []byte("GIF87a")) || bytes.Equal(raw[:6], []byte("GIF89a"))) {
		return "image/gif", true
	}
	if len(raw) >= 12 && bytes.Equal(raw[:4], []byte("RIFF")) && bytes.Equal(raw[8:12], []byte("WEBP")) {
		return "image/webp", true
	}
	return "", false
}

func detectAllowedAudioFormat(raw []byte) (string, bool) {
	if len(raw) >= 12 && bytes.Equal(raw[:4], []byte("RIFF")) && bytes.Equal(raw[8:12], []byte("WAVE")) {
		return "wav", true
	}
	if len(raw) >= 3 && bytes.Equal(raw[:3], []byte("ID3")) {
		return "mp3", true
	}
	if len(raw) >= 2 && raw[0] == 0xFF && (raw[1]&0xE0) == 0xE0 && (raw[1]&0x18) != 0x08 && (raw[1]&0x06) != 0x00 {
		return "mp3", true
	}
	return "", false
}
