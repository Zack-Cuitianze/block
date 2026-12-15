//go:build ignore

// Run with go run -tags blockperf ./scripts/ci/perf.go. All files and
// connections are local to this run. No workspace or account is needed.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"block/internal/ai"
	"block/internal/app"
	"block/internal/collab"
	"block/internal/editor"
	"block/internal/files"
	"block/internal/fuzzy"
	"block/internal/icons"
	"block/internal/markdown"
	"block/internal/model"
	"block/internal/plugins"
	"block/internal/plugins/pluginui"
	"block/internal/textmerge"
	"block/internal/theme"
	"block/internal/updater"

	"github.com/egoist/mygo/ui"
	"github.com/gorilla/websocket"
)

func must(err error) {
	if err != nil {
		panic(err)
	}
}
func require(ok bool, what string) {
	if !ok {
		panic(what)
	}
}

var quick = flag.Bool("quick", false, "check behavior without measuring timing or allocations")

// Warm caches and allow for shared runners. Allocation and payload limits
// catch the smaller regressions. Time limits catch accidental full scans.
func bench(name string, n, maxBytes int, maxTime time.Duration, op func(int)) {
	if *quick {
		// Exercise both states of alternating edits and leave the second
		// state in place for the undo and collaboration checks below.
		op(0)
		op(1)
		return
	}
	op(1)
	best, least := time.Hour, ^uint64(0)
	for range 3 {
		runtime.GC()
		var a, b runtime.MemStats
		runtime.ReadMemStats(&a)
		start := time.Now()
		for i := range n {
			op(i)
		}
		elapsed := time.Since(start)
		runtime.ReadMemStats(&b)
		best = min(best, elapsed/time.Duration(n))
		least = min(least, (b.TotalAlloc-a.TotalAlloc)/uint64(n))
	}
	fmt.Printf("%-22s %10v/op  %8d B/op\n", name, best, least)
	require(least <= uint64(maxBytes) && best <= maxTime, fmt.Sprintf("%s exceeds %d B/op or %v/op", name, maxBytes, maxTime))
}

func main() {
	flag.Parse()
	dir, err := os.MkdirTemp("", "block-perf-*")
	must(err)
	defer os.RemoveAll(dir)
	files.SetDataDirOverride(dir)
	windowChrome()
	selectedTree(dir)
	modelFrames(dir)
	typing()
	tableFrames()
	richTableFrame()
	codeSelection()
	longDocument()
	richText()
	matching()
	notebook(dir)
	text := strings.Repeat("编辑器里的中文段落。Block 📝\n", 8192)
	guestJoin(text)
	persistence(dir, text)
}

func codeSelection() {
	codec := markdown.NewCodec()
	line := "    // 中文说明 👩‍💻 " + strings.Repeat("content ", 8) + "\n"
	doc := codec.Parse("首段\n\n~~~go\n" + strings.Repeat(line, 900) + "~~~\n\n末段")
	require(len(doc.Blocks) == 3 && doc.Blocks[1].Kind == model.BlockCode, "code fixture")
	s := editor.NewSession("", doc, codec, nil)
	view := ui.NewTester(func(c *ui.Context) { s.Render(c, 800, false) }, 800, 580)
	s.SelectAllBlocks()
	view.Frame()
	view.Advance(time.Second)
	bench("code-hit-selection", 4, 5<<20, 40*time.Millisecond, func(int) {
		require(s.BenchmarkCodeSelection(1), "virtual code pointer and selection")
	})
}

// These are queried by the titlebar and sidebar on every repaint. Keep
// the budget small enough to catch rebuilding shadow slices, copying file
// format lists, or cloning the updater's detailed channel probes.
func windowChrome() {
	palettes := [2]theme.Palette{theme.OceanForMode(false), theme.OceanForMode(true)}
	svc := updater.NewService(updater.Config{InitialReleaseChannel: updater.ReleaseNightly, ChannelChosen: true})
	bench("chrome-lookups", 4096, 16, 30*time.Microsecond, func(i int) {
		g := palettes[i&1].Glass(i&2 != 0)
		icon, ok := files.ResolveFormatIcon("note.md")
		badge := svc.Indicator()
		require(ok && icon != "" && len(g.ModalShadows) > 0 && badge.CurrentVersion != "" && theme.ResolvedCodeFont() != "", "window chrome")
	})
	// Repainting icons should not reassemble or parse their SVG paths.
	spec := plugins.DefaultPluginIconSpec()
	colors := palettes[0].DuoIconColors(palettes[0].Text)
	view := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Children(func() {
			for range 8 {
				icons.DrawAnimated(c, icons.Note, 16, colors, false)
				icons.Draw(c, icons.Folder, 16, colors)
				pluginui.DrawDuoSpec(c, spec, 16, colors)
				pluginui.DrawDuoSpecAnimated(c, spec, 16, colors, false)
			}
		})
	}, 540, 32)
	bench("window-icons", 100, 8<<10, time.Millisecond, func(int) { view.Frame() })
}

// Scrolling a document also repaints the sidebar. A multi-selection must
// not rebuild the full tree index or construct a drag payload for every row.
func selectedTree(dir string) {
	const selected = 32
	entries := make([]model.FileEntry, 2048)
	paths := make([]string, selected)
	for i := range entries {
		name := "note-" + strconv.Itoa(i)
		path := filepath.Join(dir, name+".md")
		entries[i] = model.FileEntry{Path: path, Name: name, RawName: name + ".md", IsMarkdown: true}
		if i < selected {
			paths[i] = path
		}
	}
	state := app.NewSidebarUIState()
	state.SetSelectedPaths(paths)
	state.RevealCursor = false
	props := app.SidebarProps{State: state, ActiveNotebook: dir, Notebooks: []string{dir}, Entries: entries}
	view := ui.NewTester(func(c *ui.Context) { app.RenderSidebar(c, props) }, 320, 700)
	view.Frame()
	view.Advance(time.Second)
	require(view.HasText("note-1") && state.SelectedCount() == selected, "visible sidebar selection")
	bench("sidebar-multi", 20, 48<<10, 5*time.Millisecond, func(int) { view.Frame() })
}

// Exercise the real composer and picker with a large, entirely local catalog.
// Steady frames must not rebuild every model just to display one selection.
func modelFrames(dir string) {
	const n = 1024
	entries := make([]map[string]string, n)
	for i := range entries {
		entries[i] = map[string]string{"id": fmt.Sprintf("fixture-%04d", i)}
	}
	body, err := json.Marshal(map[string]any{"data": entries})
	must(err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	path := filepath.Join(dir, "local-models")
	must(os.MkdirAll(path, 0700))
	c := ai.NewController(path, nil, nil)
	c.EnableMockResponder(true)
	must(c.SaveProviderConfig(model.AIProviderConfig{
		Enabled: true, Provider: "local", BaseURL: srv.URL + "/v1", Model: "fixture-0000",
		Providers: map[string]model.ProviderProfile{"local": {Custom: true}},
	}))
	opts, err := c.RefreshBuiltinModels(nil)
	must(err)
	require(len(opts) == n, "local catalog")
	must(c.SetProviderModelPinned("local", "fixture-0099", true))
	must(c.SetProviderModelEnabled("local", "fixture-0002", false))
	c.SetOpen(true)
	view := ui.NewTester(c.RenderPanel, 420, 680)
	view.Frame()
	view.Advance(time.Second)
	require(view.HasText("fixture-0000"), "composer selected model")
	bench("ai-composer", 30, 48<<10, 3*time.Millisecond, func(int) { view.Frame() })
	must(view.Click("fixture-0000"))
	view.Advance(time.Second)
	require(view.HasText("fixture-0001") && view.HasText("fixture-0099") && !view.HasText("fixture-0002"), "picker pinned and hidden models")
	bench("ai-picker", 30, 48<<10, 3*time.Millisecond, func(int) { view.Frame() })
}

var tableSource = "|a|b|c|d|e|f|g|h|i|j|\n|-|-|-|-|-|-|-|-|-|-|\n" + strings.Repeat("|甲|乙|丙|丁|戊|己|庚|辛|壬|癸|\n", 1000)

// Exercise full-document table selection and the toolbar for a single cell.
// Rebuilding the entire table string per visible cell used to allocate
// tens of MiB per frame. Do not include opening or animation.
func tableFrames() {
	codec := markdown.NewCodec()
	doc := codec.Parse("首段\n\n" + tableSource + "\n末段")
	require(len(doc.Blocks) == 3 && doc.Blocks[1].Table != nil && len(doc.Blocks[1].Table.Rows) == 1001, "selected table fixture")
	s := editor.NewSession("", doc, codec, nil)
	bench("table-first-widths", 4, 512<<10, 20*time.Millisecond, func(int) {
		widths := s.BenchmarkTableWidths(1, 800)
		require(len(widths) == 10 && widths[0] > 0 && widths[9] > 0, "initial column widths")
	})
	view := ui.NewTester(func(c *ui.Context) { s.Render(c, 800, false) }, 800, 580)
	s.SelectAllBlocks()
	view.Frame()
	view.Advance(time.Second)
	require(!s.IsSelectionToolbarOpen(), "full-document selection must not show the toolbar")
	bench("table-selected-frame", 8, 96<<10, 30*time.Millisecond, func(int) { view.Frame() })

	s.SelectRange(1, 0, 1, 1) // select the first header cell's text, not the entire table
	view.Frame()
	view.Advance(time.Second)
	require(s.IsSelectionToolbarOpen(), "single-cell selection toolbar missing")
	bench("table-cell-selected-frame", 8, 96<<10, 30*time.Millisecond, func(int) { view.Frame() })

	// Include layout after typing. Timing only the document mutation misses
	// reshaping 10,000 independent cells on the next frame.
	s.FocusBlock(1)
	s.BenchmarkInput(1, "预热")
	view.Frame()
	view.Advance(time.Second) // settle the focus and scroll-to-cell animation
	bench("table-edited-frame", 8, 128<<10, 35*time.Millisecond, func(i int) {
		s.BenchmarkInput(1, [2]string{"字", "字甲"}[i%2])
		view.Frame()
	})

	// A manual resize pins all the columns. Without pins, a long cell
	// can still determine the final width regardless of all later rows.
	grid := codec.Parse(tableSource)
	table := grid.Blocks[0].Table
	for r, row := range table.Rows {
		for col := range row {
			row[col].Spans[0].Text = strconv.Itoa(r*len(row) + col)
		}
	}
	for col := range table.Rows[0] {
		table.Rows[0][col].Spans[0].Text = strings.Repeat("宽", 64)
	}
	sized := editor.NewSession("", grid, codec, nil)
	bench("table-capped-widths", 4, 512<<10, 20*time.Millisecond, func(int) {
		widths := sized.BenchmarkTableWidths(0, 800)
		require(len(widths) == 10 && widths[0] > 300, "automatic width cap")
	})
	table.Widths = []float32{120, 140, 100, 110, 100, 100, 100, 100, 100, 100}
	bench("table-fixed-widths", 16, 8<<10, 2*time.Millisecond, func(int) {
		widths := sized.BenchmarkTableWidths(0, 800)
		require(len(widths) == 10 && widths[0] == 120 && widths[1] == 140, "manual column widths")
	})
}

// Exercise the inline code and mixed formatting used in reference tables.
// Plain cells alone do not expose rebuilding both decoration and text spans.
func richTableFrame() {
	codec := markdown.NewCodec()
	row := "| **参数** `key` | *值* `value` | 中文，`id` | 说明 `text` |\n"
	doc := codec.Parse("首段\n\n|a|b|c|d|\n|-|-|-|-|\n" + strings.Repeat(row, 48))
	require(len(doc.Blocks) == 2 && doc.Blocks[1].Table != nil && len(doc.Blocks[1].Table.Rows) == 49, "rich table fixture")
	spans := doc.Blocks[1].Table.Rows[1][0].Spans
	require(len(spans) >= 2 && spans[0].Marks&model.MarkBold != 0 && spans[len(spans)-1].Marks&model.MarkCode != 0, "styled cell lost formatting")
	s := editor.NewSession("", doc, codec, nil)
	view := ui.NewTester(func(c *ui.Context) { s.Render(c, 800, false) }, 800, 580)
	view.Frame()
	view.Advance(time.Second)
	bench("table-styled-frame", 12, 128<<10, 30*time.Millisecond, func(int) { view.Frame() })
}

func typing() {
	codec := markdown.NewCodec()
	for _, sample := range []struct {
		name, source string
		idx          int
	}{
		{"typing-10k", strings.Repeat("正文\n\n", 10000), 5000},
		{"table-10k", tableSource, 0},
	} {
		doc := codec.Parse(sample.source)
		if sample.idx == 0 {
			t := doc.Blocks[0].Table
			require(t != nil && len(t.Rows) == 1001 && len(t.Rows[0]) == 10, "table fixture")
		} else {
			require(len(doc.Blocks) >= 10000, "paragraph fixture")
		}
		s := editor.NewSession("", doc, codec, nil)
		bench(sample.name, 32, 16<<10, 150*time.Microsecond, func(i int) { s.BenchmarkInput(sample.idx, [2]string{"字", "字甲"}[i%2]) })
		after := s.Markdown()
		if sample.idx != 0 {
			bench("serialize-10k", 8, 160<<10, 20*time.Millisecond, func(int) {
				require(s.Markdown() == after, "serialized paragraphs changed")
			})
		}
		require(s.Undo() && s.Markdown() != after && s.Redo() && s.Markdown() == after, "typing did not round trip")
		if sample.idx != 0 {
			// Retain the typing history. Remote changes at the end must survive
			// undoing edits in the middle without rebuilding every old document.
			peers := [2]*model.Doc{codec.Parse(after + "\n\n协作甲"), codec.Parse(after + "\n\n协作乙")}
			bench("collab-rebase-10k", 6, 512<<10, 20*time.Millisecond, func(i int) {
				s.ApplyCollabRemoteDoc(peers[i%2], "")
			})
			require(s.Undo() && strings.Contains(s.Markdown(), "协作乙") && s.Redo() && strings.Count(s.Markdown(), "字甲") == 1, "local history lost a peer edit or duplicated text")
		}
		s.Close()
	}
}

func longDocument() {
	codec := markdown.NewCodec()
	source := strings.Repeat("项目记录📒\n\n", 10000)
	var doc *model.Doc
	bench("parse-10k", 3, 8<<20, 60*time.Millisecond, func(int) {
		doc = codec.Parse(source)
		require(len(doc.Blocks) == 10001 && doc.Blocks[9999].PlainText() == "项目记录📒", "paragraph boundaries")
	})
	s := editor.NewSession("", doc, codec, nil)
	defer theme.SetZoom(theme.Zoom())
	bench("zoom-10k", 24, 1024, 2*time.Millisecond, func(i int) {
		z := theme.SetZoom(1 + float32(i%2)/8)
		require(s.BenchmarkViewport(960) == float32(len(doc.Blocks))*32*z, "scaled document height")
	})
	s.Close()
	s = editor.NewSession("", codec.Parse(strings.Repeat("甲🍏", 1<<14)), codec, nil)
	bench("collab-caret", 64, 1024, 150*time.Microsecond, func(i int) {
		pos := 30000 + i
		anchor, head, ok := s.BenchmarkCursor(pos)
		require(ok && anchor == head && head == pos+pos/2, "moving UTF-16 caret")
	})
	s.Close()
}

func richText() {
	codec := markdown.NewCodec()
	source := "|a|b|c|d|e|f|g|h|i|j|\n|-|-|-|-|-|-|-|-|-|-|\n" + strings.Repeat("|日期|标题|\n", 1000)
	bench("sparse-table-10k", 4, 1536<<10, 30*time.Millisecond, func(int) {
		t := codec.Parse(source).Blocks[0].Table
		require(t != nil && len(t.Rows) == 1001 && len(t.Rows[1000]) == 10 && t.Rows[1000][1].PlainText() == "标题" && t.Rows[1000][9].PlainText() == "", "missing table cells")
	})
	bench("rich-inline", 128, 3<<10, 150*time.Microsecond, func(int) {
		spans := markdown.ParseInline("这是**加粗**，以及[标题](https://example.com)一段普通文字。")
		require(len(spans) == 5 && spans[1].Marks&model.MarkBold != 0 && spans[3].Link == "https://example.com", "inline styles or link changed")
	})
}

func matching() {
	part := strings.Repeat("果🍏", 1<<15)
	before, after := part+"😀"+part, part+"文"+part
	bench("collab-utf16", 12, 1024, 3*time.Millisecond, func(int) {
		pos, del, ins := collab.DiffUTF16(before, after)
		require(pos == 3<<15 && del == 2 && ins == "文", "UTF-16 position")
	})
	lines := make([]string, 10000)
	for i := range lines {
		lines[i] = strconv.Itoa(i)
	}
	next := slices.Clone(lines)
	next[1], next[len(next)-2] = "a", "b"
	bench("review-10k", 8, 512<<10, 5*time.Millisecond, func(int) {
		m := textmerge.MatchLines(lines, next)
		require(m[1] < 0 && m[len(m)-2] < 0 && m[5000] == 5000, "sparse alignment")
	})
	paths := []string{strings.Repeat("folder/", 15) + "notes.md"}
	bench("title-score", 128, 1024, 100*time.Microsecond, func(int) {
		_, ok := fuzzy.Score("文档 搜索", paths, nil, false)
		require(!ok, "unexpected title match")
	})
	ctx := context.Background()
	line := []byte(strings.Repeat("行程记录，", 1024) + "北京")
	p, ok := fuzzy.CompileBodyPinyin("beijing")
	require(ok, "pinyin compile")
	bench("pinyin", 24, 4096, 3*time.Millisecond, func(int) {
		a, b, found, err := p.FindFirstInLine(ctx, line)
		must(err)
		require(found && string(line[a:b]) == "北京", "pinyin offsets")
	})
	raw := strings.Repeat("ß中文İ", 1<<14) + "END"
	bench("unicode-search", 8, 1024, 8*time.Millisecond, func(int) {
		a, b, found, err := fuzzy.FindFirstFoldRangeCtx(ctx, raw, "end")
		must(err)
		require(found && raw[a:b] == "END", "case-fold offsets")
	})
}

func notebook(dir string) {
	root := filepath.Join(dir, "notes")
	must(os.Mkdir(root, 0700))
	body := strings.Repeat("记录本次的意见。Block 2026.\n", 3000)
	for i := range 96 {
		text := body
		if i == 95 {
			text += "北京"
		}
		must(os.WriteFile(filepath.Join(root, strconv.Itoa(i)+".md"), []byte(text), 0600))
	}
	bench("search-10MB", 8, 256<<10, 15*time.Millisecond, func(int) {
		hits, err := files.SearchNotebooks([]string{root}, "beijing", files.ScanOptions{})
		must(err)
		require(len(hits) == 1 && filepath.Base(hits[0].Path) == "95.md", "indexed pinyin match")
	})
	bench("multiword-10MB", 8, 256<<10, 15*time.Millisecond, func(int) {
		hits, err := files.SearchNotebooks([]string{root}, "意见 北京", files.ScanOptions{})
		must(err)
		require(len(hits) == 1 && filepath.Base(hits[0].Path) == "95.md", "multiword match")
	})
}

// Count the actual WebSocket messages through the first awareness update.
// A fresh guest must not echo the room snapshot back to the relay.
func guestJoin(text string) {
	id := collab.GenerateRoomID()
	keys, err := collab.DeriveRoomKeys(id, collab.GeneratePasscode())
	must(err)
	data := collab.NewCRDTDocument(3, text).SnapshotState()
	payload, err := collab.EncryptPayload(keys.E2EEKey, 1, []byte("sync:"+id), data)
	must(err)
	ack := &collab.HelloAck{Accepted: true, RoomID: id, NegotiatedProtocol: collab.CurrentProtocolVersion, Role: collab.RoleEdit, KeyEpoch: 1, HasSnapshot: true, EncryptedSnapshot: payload}
	sent := make(chan int, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var up websocket.Upgrader
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		total := 0
		for {
			_, msg, err := ws.ReadMessage()
			if err != nil {
				return
			}
			total += len(msg)
			var env collab.WireEnvelope
			if json.Unmarshal(msg, &env) != nil {
				return
			}
			switch env.Type {
			case collab.MsgHello:
				if ws.WriteJSON(collab.WireEnvelope{Type: collab.MsgHelloAck, HelloAck: ack}) != nil {
					return
				}
			case collab.MsgAwareness:
				sent <- total
				return
			}
		}
	}))
	defer srv.Close()
	client := collab.NewRoomClient("", "note", "note", collab.ModePlan1Guest, srv.URL, id, keys, "guest", "", collab.RoomClientCallbacks{})
	defer client.Close()
	client.Start(false)
	select {
	case size := <-sent:
		fmt.Printf("guest uplink %d B for %d B room\n", size, len(text))
		require(client.Markdown() == text && size <= 4096, "guest sync or uplink budget")
	case <-time.After(10 * time.Second):
		panic("local guest failed to join: " + client.Snapshot().LastError)
	}
}

func persistence(dir, text string) {
	path := filepath.Join(dir, "ai-chats.json")
	turns := []model.ChatMessage{{Role: "assistant", Content: text}}
	raw, err := json.Marshal([]model.Conversation{{ID: 1, Messages: turns}, {ID: 2, Messages: turns}})
	must(err)
	must(os.WriteFile(path, raw, 0600))
	c := ai.NewController(dir, nil, nil)
	c.SelectConversation(1)
	c.Flush()
	before, err := os.Stat(path)
	must(err)
	c.SelectConversation(2)
	c.Flush()
	after, err := os.Stat(path)
	must(err)
	draft, err := os.Stat(filepath.Join(dir, "ai-active-draft.json"))
	must(err)
	fmt.Printf("chat switch %d B metadata, history replaced=%v\n", draft.Size(), !os.SameFile(before, after))
	require(os.SameFile(before, after) && draft.Size() <= 4096, "chat switch rewrote history")
	restored := ai.NewController(dir, nil, nil).CurrentConversation()
	require(restored != nil && restored.ID == 2, "chat selection lost")

	note := filepath.Join(dir, "page.md")
	short := strings.Repeat("- [ ] 整理本周笔记\n", 240)
	first, err := files.RecordHistorySnapshot(note, short, "small")
	must(err)
	snap, err := files.RecordHistorySnapshot(note, text, "perf")
	must(err)
	// Move the store to force a disk read independent of in-memory caches.
	root := filepath.Join(dir, "reload")
	must(os.Mkdir(root, 0700))
	history := filepath.Join(root, "History")
	must(os.Rename(filepath.Join(dir, "History"), history))
	files.SetDataDirOverride(root)
	var size, shortSize int64
	must(filepath.Walk(history, func(_ string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			if strings.HasPrefix(info.Name(), first.ID+".") {
				shortSize = info.Size()
			} else {
				size += info.Size()
			}
		}
		return err
	}))
	read, err := files.ReadHistorySnapshot(note, first.ID)
	must(err)
	fmt.Printf("small snapshot %d B for %d B note\n", shortSize, len(short))
	require(read == short && shortSize > 0 && shortSize <= 4096, "small snapshot round trip or storage budget")
	read, err = files.ReadHistorySnapshot(note, snap.ID)
	must(err)
	fmt.Printf("history %d B for %d B note\n", size, len(text))
	require(read == text && size < int64(len(text))/4, "history round trip or storage budget")

	// This note exceeds the compression and in-memory snapshot limits.
	// Check the cost of recording it separately from reading it back.
	large := strings.Repeat("大", 3<<20)
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	plain, err := files.RecordHistorySnapshot(note, large, "large")
	must(err)
	runtime.ReadMemStats(&b)
	if !*quick {
		fmt.Printf("large snapshot %d B allocated for %d B note\n", b.TotalAlloc-a.TotalAlloc, len(large))
		require(b.TotalAlloc-a.TotalAlloc <= 1<<20, "recording a large snapshot copied the entire note")
	}
	read, err = files.ReadHistorySnapshot(note, plain.ID)
	must(err)
	require(read == large, "large snapshot round trip")
}
