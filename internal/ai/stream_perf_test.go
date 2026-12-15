package ai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"block/internal/model"
	"github.com/egoist/mygo/ui/markdown"
)

func TestAIMarkdownRevealParams(t *testing.T) {
	r := aiMarkdownReveal()
	if r == nil {
		t.Fatal("aiMarkdownReveal returned nil")
	}
	if r.Unit != markdown.ByWord {
		t.Fatalf("Unit = %v, want markdown.ByWord", r.Unit)
	}
	if r.CatchUp != 95*time.Millisecond {
		t.Fatalf("CatchUp = %v, want 95ms", r.CatchUp)
	}
	if r.Fade != 135*time.Millisecond {
		t.Fatalf("Fade = %v, want 135ms", r.Fade)
	}
}

func TestStreamingScrollAnimation(t *testing.T) {
	if streamingFollowScroll.Duration != 110*time.Millisecond {
		t.Fatalf("streamingFollowScroll.Duration = %v, want 110ms", streamingFollowScroll.Duration)
	}
	if streamingFollowScroll.Ease == nil {
		t.Fatal("streamingFollowScroll.Ease is nil, want EaseOut")
	}
	// Under Go tests, bui.IsProbeEnabled() is true so streamingScrollAnimation snaps immediately.
	if anim := streamingScrollAnimation(); anim != nil {
		t.Fatalf("streamingScrollAnimation() = %#v, want nil during probe/test mode", anim)
	}
}

func TestRecentThinkPreviewLines(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want []string
	}{
		{name: "empty", raw: "   \n\t\r\n  ", want: nil},
		{name: "single", raw: "  分析上下文  ", want: []string{"分析上下文"}},
		{name: "two_with_blanks", raw: "第一行\n\n  第二行 \n\n", want: []string{"第一行", "第二行"}},
		{
			name: "many_lines_keeps_last_two",
			raw:  strings.Repeat("历史思考行\n", 500) + "\n倒数第二行\n   \n最后一行\r\n\n",
			want: []string{"倒数第二行", "最后一行"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := recentThinkPreviewLines(tc.raw)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("recentThinkPreviewLines() = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestConvRunStatePartialSnapshots(t *testing.T) {
	var st convRunState
	if got := st.partialTextSnapshotLocked(); got != "" {
		t.Fatalf("initial partialTextSnapshot = %q, want empty", got)
	}
	st.partialText.WriteString("hello")
	s1 := st.partialTextSnapshotLocked()
	if s1 != "hello" {
		t.Fatalf("s1 = %q, want hello", s1)
	}
	// Cached snapshot should stay equal when unchanged and stay immutable after more writes.
	if s2 := st.partialTextSnapshotLocked(); s2 != "hello" {
		t.Fatalf("s2 = %q, want hello", s2)
	}
	st.partialText.WriteString(" world")
	if s1 != "hello" {
		t.Fatalf("prior snapshot mutated to %q", s1)
	}
	if s3 := st.partialTextSnapshotLocked(); s3 != "hello world" {
		t.Fatalf("s3 = %q, want hello world", s3)
	}
	st.resetPartialLocked()
	if got := st.partialTextSnapshotLocked(); got != "" {
		t.Fatalf("after reset snapshot = %q, want empty", got)
	}
}

func TestClaudeStreamEventDeduplication(t *testing.T) {
	c := &Controller{
		runs:      make(map[uint64]*convRunState),
		currentID: 1,
	}
	st := c.ensureRunStateLocked(1)
	st.streaming = true
	st.serial = 7

	// 1. Streamed thinking + text deltas via --include-partial-messages.
	c.handleCLIStreamFrame(1, 7, map[string]any{
		"type": "stream_event",
		"event": map[string]any{
			"type": "content_block_delta",
			"delta": map[string]any{
				"type":     "thinking_delta",
				"thinking": "先看结构",
			},
		},
	})
	c.handleCLIStreamFrame(1, 7, map[string]any{
		"type": "stream_event",
		"event": map[string]any{
			"type": "content_block_delta",
			"delta": map[string]any{
				"type": "text_delta",
				"text": "你好，",
			},
		},
	})
	c.handleCLIStreamFrame(1, 7, map[string]any{
		"type": "stream_event",
		"event": map[string]any{
			"type": "content_block_delta",
			"delta": map[string]any{
				"type": "text_delta",
				"text": "世界！",
			},
		},
	})

	if got := st.partialTextSnapshotLocked(); got != "你好，世界！" {
		t.Fatalf("after stream_event partialText = %q, want %q", got, "你好，世界！")
	}
	if got := st.partialThinkSnapshotLocked(); got != "先看结构" {
		t.Fatalf("after stream_event partialThink = %q, want %q", got, "先看结构")
	}

	// 2. Subsequent summary assistant frame must NOT duplicate streamed text,
	// and should promote thinking into a completed step while clearing partialThink.
	c.handleCLIStreamFrame(1, 7, map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"content": []any{
				map[string]any{"type": "thinking", "thinking": "先看结构"},
				map[string]any{"type": "text", "text": "你好，世界！"},
			},
		},
	})

	if got := st.partialTextSnapshotLocked(); got != "你好，世界！" {
		t.Fatalf("after summary assistant frame partialText = %q, want no duplicate %q", got, "你好，世界！")
	}
	if got := st.partialThinkSnapshotLocked(); got != "" {
		t.Fatalf("after summary assistant frame partialThink = %q, want cleared", got)
	}
	if len(st.partialSteps) != 1 || st.partialSteps[0].Kind != model.ToolKindThink || st.partialSteps[0].Detail != "先看结构" {
		t.Fatalf("unexpected partialSteps: %#v", st.partialSteps)
	}

	// 3. Fallback compatibility: a plain assistant frame with no preceding stream_event still appends text.
	c.handleCLIStreamFrame(1, 7, map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"content": []any{
				map[string]any{"type": "text", "text": "第二段"},
			},
		},
	})
	if got := st.partialTextSnapshotLocked(); got != "你好，世界！\n\n第二段" {
		t.Fatalf("fallback assistant append = %q, want %q", got, "你好，世界！\n\n第二段")
	}
}

func TestClaudeSplitAssistantFramesAndToolInterleave(t *testing.T) {
	c := &Controller{
		runs:      make(map[uint64]*convRunState),
		currentID: 1,
	}
	st := c.ensureRunStateLocked(1)
	st.streaming = true
	st.serial = 9

	// Stream thinking_delta + text_delta before split assistant summary frames arrive.
	c.handleCLIStreamFrame(1, 9, map[string]any{
		"type": "stream_event",
		"event": map[string]any{
			"type": "content_block_delta",
			"delta": map[string]any{
				"type":     "thinking_delta",
				"thinking": "先检索再总结",
			},
		},
	})
	c.handleCLIStreamFrame(1, 9, map[string]any{
		"type": "stream_event",
		"event": map[string]any{
			"type": "content_block_delta",
			"delta": map[string]any{
				"type": "text_delta",
				"text": "第一段结论。",
			},
		},
	})

	// 1. A tool_use-only assistant frame must NOT clear claudeStreamedText / claudeStreamedThink.
	c.handleCLIStreamFrame(1, 9, map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"content": []any{
				map[string]any{
					"type":  "tool_use",
					"id":    "call-1",
					"name":  "readPage",
					"input": map[string]any{"path": "note.md"},
				},
			},
		},
	})
	if !st.claudeStreamedText || !st.claudeStreamedThink {
		t.Fatalf("tool_use-only assistant frame cleared flags: streamedText=%v streamedThink=%v", st.claudeStreamedText, st.claudeStreamedThink)
	}

	// 2. Next comes a text-only assistant summary frame: must deduplicate text AND preserve claudeStreamedThink.
	c.handleCLIStreamFrame(1, 9, map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"content": []any{
				map[string]any{"type": "text", "text": "第一段结论。"},
			},
		},
	})
	if got := st.partialTextSnapshotLocked(); got != "第一段结论。" {
		t.Fatalf("split text assistant frame duplicated text: got %q", got)
	}
	if st.claudeStreamedText {
		t.Fatal("claudeStreamedText should be consumed after text assistant frame")
	}
	if !st.claudeStreamedThink {
		t.Fatal("text-only assistant frame should not clear claudeStreamedThink")
	}

	// 3. Next comes a thinking-only assistant summary frame: must clear partialThink and record one think step.
	c.handleCLIStreamFrame(1, 9, map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"content": []any{
				map[string]any{"type": "thinking", "thinking": "先检索再总结"},
			},
		},
	})
	if got := st.partialThinkSnapshotLocked(); got != "" {
		t.Fatalf("partialThink should be cleared after thinking assistant frame, got %q", got)
	}
	if st.claudeStreamedThink {
		t.Fatal("claudeStreamedThink should be consumed after thinking assistant frame")
	}
	thinkSteps := 0
	for _, s := range st.partialSteps {
		if s.Kind == model.ToolKindThink {
			thinkSteps++
		}
	}
	if thinkSteps != 1 {
		t.Fatalf("expected exactly 1 thinking step, got %d (%#v)", thinkSteps, st.partialSteps)
	}

	// 4. Second streamed turn after tool call: text_delta followed by its assistant summary frame.
	c.handleCLIStreamFrame(1, 9, map[string]any{
		"type": "stream_event",
		"event": map[string]any{
			"type": "content_block_delta",
			"delta": map[string]any{
				"type": "text_delta",
				"text": "工具执行完成。",
			},
		},
	})
	c.handleCLIStreamFrame(1, 9, map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"content": []any{
				map[string]any{"type": "text", "text": "工具执行完成。"},
			},
		},
	})
	if got := st.partialTextSnapshotLocked(); got != "第一段结论。\n\n工具执行完成。" {
		t.Fatalf("second streamed segment mismatch: got %q", got)
	}

	// 5. Legacy CLI fallback without stream_event: plain assistant frames still append cleanly.
	c.handleCLIStreamFrame(1, 9, map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"content": []any{
				map[string]any{"type": "text", "text": "旧版回退段。"},
			},
		},
	})
	if got := st.partialTextSnapshotLocked(); got != "第一段结论。\n\n工具执行完成。\n\n旧版回退段。" {
		t.Fatalf("legacy fallback mismatch: got %q", got)
	}
}

type stubRedrawHost struct {
	model.WorkspaceHost
	redraws atomic.Int32
}

func (h *stubRedrawHost) RequestRedraw() {
	h.redraws.Add(1)
}

func TestScheduleStreamRedrawCoalescesWithinInterval(t *testing.T) {
	host := &stubRedrawHost{}
	c := &Controller{host: host}

	c.mu.Lock()
	first := c.scheduleStreamRedrawLocked()
	second := c.scheduleStreamRedrawLocked()
	third := c.scheduleStreamRedrawLocked()
	c.mu.Unlock()

	if !first {
		t.Fatal("first scheduleStreamRedrawLocked should fire immediately")
	}
	if second || third {
		t.Fatalf("subsequent calls inside window should coalesce (second=%v, third=%v)", second, third)
	}
	// Wait past streamRedrawInterval for the trailing timer to fire once.
	deadline := time.Now().Add(150 * time.Millisecond)
	for host.redraws.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if got := host.redraws.Load(); got != 1 {
		t.Fatalf("trailing redraw count = %d, want 1", got)
	}
}

func TestDoStreamJSONRequestHeaders(t *testing.T) {
	var mu sync.Mutex
	var gotAccept, gotCache, gotEnc string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAccept = r.Header.Get("Accept")
		gotCache = r.Header.Get("Cache-Control")
		gotEnc = r.Header.Get("Accept-Encoding")
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	resp, err := doStreamJSONRequest(context.Background(), model.AIProviderConfig{
		BaseURL:  srv.URL,
		Protocol: model.ProtocolOpenAI,
	}, "/chat/completions", map[string]any{"stream": true})
	if err != nil {
		t.Fatalf("doStreamJSONRequest failed: %v", err)
	}
	_ = resp.Body.Close()

	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(gotAccept, "text/event-stream") {
		t.Fatalf("Accept = %q, want text/event-stream", gotAccept)
	}
	if gotCache != "no-cache" {
		t.Fatalf("Cache-Control = %q, want no-cache", gotCache)
	}
	if gotEnc != "identity" {
		t.Fatalf("Accept-Encoding = %q, want identity", gotEnc)
	}
}
