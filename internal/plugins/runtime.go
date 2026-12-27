package plugins

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"block/internal/files"
	"block/internal/plugins/wasmrt"
)

type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
	action  *systemAction
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// pluginStartLogged holds the id@version of plugins whose start was logged.
var pluginStartLogged sync.Map

func (err *rpcError) Error() string {
	return fmt.Sprintf("rpc error (%d): %s", err.Code, err.Message)
}

// UserErrorText returns the message a plugin raised without the transport
// prefix ("plugin.action rpc error (-32000): ..."), for display in the UI.
func UserErrorText(err error) string {
	if err == nil {
		return ""
	}
	var re *rpcError
	if errors.As(err, &re) && strings.TrimSpace(re.Message) != "" {
		return re.Message
	}
	return err.Error()
}

type PerfBreakdownEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path,omitempty"`
	Bytes uint64 `json:"bytes"`
	Count int    `json:"count,omitempty"`
}

type PerfDiskCategory struct {
	ID        string               `json:"id"`
	Label     string               `json:"label"`
	Detail    string               `json:"detail"`
	Bytes     uint64               `json:"bytes"`
	FileCount int                  `json:"file_count,omitempty"`
	Entries   []PerfBreakdownEntry `json:"entries,omitempty"`
}

type PerfSnapshot struct {
	CPUPercent float64            `json:"cpu_percent"`
	RSSBytes   uint64             `json:"rss_bytes"`
	TotalBytes uint64             `json:"total_bytes"`
	LastScan   string             `json:"last_scan"`
	ScanError  string             `json:"scan_error,omitempty"`
	Categories []PerfDiskCategory `json:"categories"`
}

type HostConfig struct {
	PluginDir          string
	DataDir            string
	CacheDir           string
	DownloadsDir       string
	NotebookRoot       string
	ActiveNote         string
	Locale             string
	Theme              string
	HostVersion        string
	GetNotebooks       func() []string
	GetNotebookInfos   func() []NotebookInfo
	EnsureNotebookInfo func(path string) (NotebookInfo, bool)
	GetPerfSnapshot    func(refreshDisk bool) (*PerfSnapshot, error)
	ApplyNoteWrite     func(absPath, content string, write func() (bool, error)) (bool, error)
	// ApplyNoteTrash runs verify then trash under the editor save lock so an
	// open note with unsaved edits is never moved to Trash by a plugin.
	ApplyNoteTrash func(pluginID, absPath string, verify, trash func() error) error
	// ApplyNoteRename runs verify then rename under the editor save lock,
	// relocating assets/backlinks and rebasing open tabs/sessions safely.
	ApplyNoteRename  func(req NoteRenameRequest) (NoteRenameResult, error)
	OnNoteWritten    func(pluginID, notebookRoot, absPath string)
	OnNoteRenamed    func(pluginID, notebookRoot, oldAbs, newAbs string, updatedBacklinks, rewrittenAbsPaths []string)
	OnActionProgress func(rt *Runtime, progress ActionProgress)
	OpenNote         func(notebookRoot, relPath string, rootInfo os.FileInfo, content []byte) error
	// ContribHost handles host.titlebar/status/ui/editor/sidebar/stage methods; ok=false falls through.
	AllowPresentation func(*Runtime, *systemAction, string) bool
	ContribHost       func(rt *Runtime, method string, params json.RawMessage, action *systemAction) (any, *rpcError, bool)
	RevealSystemPath  func(rt *Runtime, absPath string, action *systemAction) (bool, error)
	RegisterAsset     func(pluginID, canonPath, filename, mimeType string) (string, error)
	AI                AIHost
	SystemIntegration bool
	LocalDev          bool
	credentialScope   string
	wasmEngine        *wasmrt.Engine
}

var (
	ErrNoteConflict         = errors.New("note changed; read it again before writing")
	ErrNotebookRootMismatch = errors.New("notebook root identity changed")
)

// NoteRenameRequest carries a validated plugin host.notes.rename operation to
// the desktop Workspace (or headless fallback) for dirty-editor-safe execution.
type NoteRenameRequest struct {
	PluginID        string
	NotebookRoot    string
	OldAbs          string
	NewAbs          string
	UpdateBacklinks bool
	RelocateAssets  bool
	Verify          func() error
	Rename          func() error
}

// NoteRenameResult summarizes backlink and asset updates performed during a
// plugin host.notes.rename operation.
type NoteRenameResult struct {
	UpdatedBacklinks      []string
	SkippedDirtyBacklinks []string
	RelocatedAssets       int
	RewrittenAbsPaths     []string
}

const errCodeNotebookRootMismatch = -32008

// NotebookInfo pairs a registered notebook path with its durable registry ID,
// historical paths, and live filesystem identity verification status.
type NotebookInfo struct {
	ID               string   `json:"id"`
	Path             string   `json:"path"`
	PreviousPaths    []string `json:"previous_paths,omitempty"`
	IdentityVerified bool     `json:"identity_verified"`
	RootIdentity     string   `json:"root_identity,omitempty"`
}

type ActionResult struct {
	OK              *bool          `json:"ok,omitempty"`
	Tone            string         `json:"tone,omitempty"`
	Values          map[string]any `json:"values,omitempty"`
	Page            *UIPage        `json:"page,omitempty"`
	Status          string         `json:"status,omitempty"`
	BusyLabel       string         `json:"busy_label,omitempty"`
	SuccessLabel    string         `json:"success_label,omitempty"`
	ErrorLabel      string         `json:"error_label,omitempty"`
	RetryLabel      string         `json:"retry_label,omitempty"`
	Icon            *UIIcon        `json:"icon,omitempty"`
	OpenPath        string         `json:"open_path,omitempty"`
	RevealPath      string         `json:"reveal_path,omitempty"`
	SyncedNotebooks []string       `json:"synced_notebooks,omitempty"`
}

// URIRequest carries a parsed inbound block://plugin/<id>/<action>?... or
// blockmd://plugin/<id>/<action>?... deep link into plugin.uri.
type URIRequest struct {
	Action    string              `json:"action"`
	RawURL    string              `json:"raw_url"`
	Path      string              `json:"path"`
	Query     map[string]string   `json:"query"`
	QueryAll  map[string][]string `json:"query_all"`
	Fragment  string              `json:"fragment"`
	Timestamp string              `json:"timestamp"`
}

// URIResult captures the standard optional response returned by plugin.uri.
type URIResult struct {
	OK             *bool
	Handled        *bool
	Tone           string
	Status         string
	Message        string
	Body           string
	ShowPluginIcon *bool
	Action         *ToastAction
	OpenPath       string
	RevealPath     string
}

const (
	maxStderrBytes = 64 * 1024
	// host.log caps so a plugin cannot flood block.log.
	maxPluginLogEntries = 200
	maxPluginLogField   = 400
	maxPluginStorage    = 32 * 1024 * 1024
	maxPluginNote       = 16 * 1024 * 1024
	maxPluginRPCLine    = 128 * 1024 * 1024
	maxPluginHostRPCs   = 8
	writePipeChunkBytes = 256 * 1024
	hostWriteChunkWait  = 5 * time.Second
)

type ringBuffer struct {
	mu   sync.Mutex
	buf  []byte
	cap  int
	head int
	full bool
}

func newRingBuffer(capacity int) *ringBuffer {
	return &ringBuffer{
		buf: make([]byte, 0, min(capacity, 4096)),
		cap: capacity,
	}
}

func (r *ringBuffer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	n := len(p)
	if r.cap <= 0 {
		return n, nil
	}
	if n >= r.cap {
		if cap(r.buf) < r.cap {
			r.buf = make([]byte, r.cap)
		} else {
			r.buf = r.buf[:r.cap]
		}
		copy(r.buf, p[n-r.cap:])
		r.head = 0
		r.full = true
		return n, nil
	}
	if !r.full {
		if len(r.buf)+n <= r.cap {
			r.buf = append(r.buf, p...)
			if len(r.buf) == r.cap {
				r.full = true
				r.head = 0
			}
			return n, nil
		}
		oldLen := len(r.buf)
		fullBuf := make([]byte, r.cap)
		copy(fullBuf, r.buf)
		r.buf = fullBuf
		r.full = true
		r.head = oldLen
	}
	first := min(n, r.cap-r.head)
	copy(r.buf[r.head:], p[:first])
	if first < n {
		copy(r.buf[0:], p[first:])
	}
	r.head = (r.head + n) % r.cap
	return n, nil
}

func (r *ringBuffer) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.full {
		return string(r.buf)
	}
	out := make([]byte, r.cap)
	tail := r.cap - r.head
	copy(out, r.buf[r.head:])
	copy(out[tail:], r.buf[:r.head])
	return string(out)
}

// Runtime hosts a single sandboxed plugin speaking
// newline-delimited bidirectional JSON-RPC 2.0 over stdin/stdout.
type Runtime struct {
	exited        chan struct{}
	reaped        chan struct{}
	stopping      chan struct{}
	stopOnce      sync.Once
	manifest      Manifest
	cfg           HostConfig
	dataRoot      *os.Root
	dataRootInfo  os.FileInfo
	dataRootAbs   string
	dataRootCanon string

	session *wasmrt.Session
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	stderr  *ringBuffer

	lookupNetIP func(ctx context.Context, network, host string) ([]netip.Addr, error)

	writeGate    chan struct{}
	callGate     chan struct{}
	hostCalls    chan struct{}
	pendingMu    sync.Mutex
	pending      map[string]chan rpcEnvelope
	nextID       atomic.Int64
	themeEdit    atomic.Bool
	systemAction atomic.Pointer[systemAction]

	noteMu         sync.Mutex
	cfgMu          sync.RWMutex
	storageCache   map[string]json.RawMessage
	storageModTime time.Time
	storageSize    int64
	storageValid   bool
	closed         atomic.Bool
	shuttingDown   atomic.Bool
	// initialized is set once plugin.initialize succeeds; events wait for it.
	initialized    atomic.Bool
	syncedEpoch    atomic.Uint64
	lastActiveNano atomic.Int64
	inFlightRPCs   atomic.Int32
	abortOnce      sync.Once
}

func (rt *Runtime) touchActivity() {
	if rt == nil {
		return
	}
	rt.lastActiveNano.Store(time.Now().UnixNano())
}

func (rt *Runtime) lastActiveAt() time.Time {
	if rt == nil {
		return time.Time{}
	}
	ns := rt.lastActiveNano.Load()
	if ns <= 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

func (rt *Runtime) isIdleBusy() bool {
	if rt == nil {
		return false
	}
	return rt.inFlightRPCs.Load() > 0 || len(rt.hostCalls) > 0 || rt.systemAction.Load() != nil
}

// CommittedMemoryBytes returns the current off-heap physical bytes committed
// by this plugin runtime's Wasm session.
func (rt *Runtime) CommittedMemoryBytes() uint64 {
	if rt == nil || rt.session == nil {
		return 0
	}
	return rt.session.CommittedMemoryBytes()
}

func (rt *Runtime) SetNotebookRoot(root string) {
	rt.cfgMu.Lock()
	rt.cfg.NotebookRoot = root
	rt.cfgMu.Unlock()
}

func (rt *Runtime) SetActiveNote(relPath string) {
	rt.cfgMu.Lock()
	rt.cfg.ActiveNote = filepath.ToSlash(strings.TrimSpace(relPath))
	rt.cfgMu.Unlock()
}

func normalizeLocale(locale string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "en") {
		return "en"
	}
	return "zh"
}

func (rt *Runtime) locale() string {
	rt.cfgMu.RLock()
	defer rt.cfgMu.RUnlock()
	return normalizeLocale(rt.cfg.Locale)
}

func (rt *Runtime) notebookRoot() string {
	rt.cfgMu.RLock()
	defer rt.cfgMu.RUnlock()
	return rt.cfg.NotebookRoot
}

func (rt *Runtime) activeNote() string {
	rt.cfgMu.RLock()
	defer rt.cfgMu.RUnlock()
	return rt.cfg.ActiveNote
}

func StartRuntime(ctx context.Context, m Manifest, cfg HostConfig) (*Runtime, error) {
	if cfg.LocalDev {
		if _, err := m.ValidateWithOptions(ValidateOptions{LocalDev: true}); err != nil {
			return nil, err
		}
	} else {
		if err := m.Validate(); err != nil {
			return nil, err
		}
	}
	if m.IsDeclarativeOnly() || m.Entry.IsEmpty() {
		return nil, errors.New("declarative plugin has no runtime entry")
	}
	dataRoot, err := openPluginDataRoot(cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("open plugin data directory: %w", err)
	}
	started := false
	defer func() {
		if !started {
			dataRoot.Close()
		}
	}()
	dataRootInfo, statErr := dataRoot.Stat(".")
	if statErr != nil {
		return nil, fmt.Errorf("stat plugin data directory: %w", statErr)
	}
	downloadsDir := strings.TrimSpace(cfg.DownloadsDir)
	if downloadsDir == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			downloadsDir = filepath.Join(home, "Downloads")
		}
	}
	cfg.DownloadsDir = downloadsDir

	stderr := newRingBuffer(maxStderrBytes)
	eng := cfg.wasmEngine
	var ownedEng *wasmrt.Engine
	if eng == nil {
		eng, err = wasmrt.NewEngine(cfg.CacheDir)
		if err != nil {
			return nil, fmt.Errorf("init wasm runtime: %w", err)
		}
		ownedEng = eng
	}
	opts := wasmrt.StartOptions{
		Stderr: stderr,
		Env: map[string]string{
			"BLOCK_PLUGIN_ID":       m.ID,
			"BLOCK_DATA_DIR":        cfg.DataDir,
			"BLOCKMD_PLUGIN_ID":     m.ID,
			"BLOCKMD_DATA_DIR":      cfg.DataDir,
			"BLOCKMD_DOWNLOADS_DIR": downloadsDir,
		},
	}
	var sess *wasmrt.Session
	var entryLabel string
	if m.Entry.JS != "" {
		entryLabel = m.Entry.JS
		sess, err = eng.StartJS(ctx, cfg.PluginDir, m.Entry.JS, opts)
	} else {
		entryLabel = m.Entry.Wasm
		sess, err = eng.StartWasm(ctx, cfg.PluginDir, m.Entry.Wasm, opts)
	}
	if err != nil {
		if ownedEng != nil {
			_ = ownedEng.Close(context.Background())
		}
		files.LogErrorf("plugin start failed: id=%s version=%s entry=%s err=%v stderr=%s",
			m.ID, m.Version, entryLabel, err, truncatePluginStderr(stderr.String()))
		return nil, fmt.Errorf("start wasm plugin %s: %w", entryLabel, err)
	}

	dataAbs, _ := filepath.Abs(cfg.DataDir)
	dataCanonPath := filepath.Clean(dataAbs)
	if resolved, rErr := resolveCanonicalPath(cfg.DataDir); rErr == nil && resolved != "" {
		dataCanonPath = resolved
	}
	rt := &Runtime{
		exited:        make(chan struct{}),
		reaped:        make(chan struct{}),
		stopping:      make(chan struct{}),
		manifest:      m,
		cfg:           cfg,
		dataRoot:      dataRoot,
		dataRootInfo:  dataRootInfo,
		dataRootAbs:   filepath.Clean(dataAbs),
		dataRootCanon: dataCanonPath,
		session:       sess,
		stdin:         sess.Stdin(),
		stdout:        sess.Stdout(),
		stderr:        stderr,
		pending:       make(map[string]chan rpcEnvelope),
		writeGate:     make(chan struct{}, 1),
		callGate:      make(chan struct{}, 1),
		hostCalls:     make(chan struct{}, maxPluginHostRPCs),
	}
	rt.touchActivity()

	// Idle runtimes are evicted and restarted on demand all day; only the
	// first start of each version per run is worth a log line.
	if _, seen := pluginStartLogged.LoadOrStore(m.ID+"@"+m.Version, struct{}{}); !seen {
		files.LogInfof("plugin started: id=%s version=%s", m.ID, m.Version)
	}
	started = true

	readDone := make(chan struct{})
	go func() {
		rt.readLoop(rt.stdout)
		close(readDone)
	}()
	go func() {
		waitErr := sess.Wait()
		if ownedEng != nil {
			_ = ownedEng.Close(context.Background())
		}
		if !rt.shuttingDown.Load() && ctx.Err() == nil {
			files.LogErrorf("plugin exited unexpectedly: id=%s entry=%s err=%v stderr=%s",
				rt.manifest.ID, entryLabel, waitErr, truncatePluginStderr(rt.Stderr()))
		}
		readTimer := time.NewTimer(150 * time.Millisecond)
		select {
		case <-readDone:
			readTimer.Stop()
		case <-readTimer.C:
			// Close the reader if the read loop is still draining stdout.
			_ = sess.Kill()
			_ = rt.stdout.Close()
			<-readDone
		}
		_ = rt.stdin.Close()
		_ = rt.stdout.Close()
		_ = dataRoot.Close()
		close(rt.reaped)
	}()
	return rt, nil
}

const maxPluginLogStderr = 1024

func truncatePluginStderr(raw string) string {
	s := strings.Join(strings.Fields(raw), " ")
	if s == "" {
		return "(empty)"
	}
	if len(s) <= maxPluginLogStderr {
		return s
	}
	// Keep the tail so stack traces retain the final error.
	start := len(s) - maxPluginLogStderr
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return "…" + s[start:]
}

func openPluginDataRoot(dataDir string) (*os.Root, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("plugin data directory is required")
	}
	dir, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	parent := filepath.Dir(dir)
	if parent == dir {
		return nil, errors.New("plugin data directory cannot be a filesystem root")
	}
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	name := filepath.Base(dir)
	if err := root.Mkdir(name, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("plugin data path must be a directory")
	}
	dataRoot, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	actual, err := dataRoot.Stat(".")
	if err != nil || !os.SameFile(info, actual) {
		dataRoot.Close()
		return nil, errors.New("plugin data directory changed while opening")
	}
	return dataRoot, nil
}

func (rt *Runtime) Stderr() string {
	if rt.stderr == nil {
		return ""
	}
	return rt.stderr.String()
}

func (rt *Runtime) knownNotebooks() []string {
	rt.cfgMu.RLock()
	active := strings.TrimSpace(rt.cfg.NotebookRoot)
	getter := rt.cfg.GetNotebooks
	rt.cfgMu.RUnlock()

	seen := make(map[string]bool)
	out := make([]string, 0, 4)
	add := func(raw string) {
		p := strings.TrimSpace(raw)
		if p == "" {
			return
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		} else {
			p = filepath.Clean(p)
		}
		if seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	if getter != nil {
		for _, nb := range getter() {
			add(nb)
		}
		return out
	}
	add(active)
	return out
}

func (rt *Runtime) knownNotebookInfos() []NotebookInfo {
	rt.cfgMu.RLock()
	infoGetter := rt.cfg.GetNotebookInfos
	rt.cfgMu.RUnlock()
	if infoGetter != nil {
		raw := infoGetter()
		seen := make(map[string]bool, len(raw))
		out := make([]NotebookInfo, 0, len(raw))
		for _, item := range raw {
			p := strings.TrimSpace(item.Path)
			if p == "" {
				continue
			}
			if abs, err := filepath.Abs(p); err == nil {
				p = abs
			} else {
				p = filepath.Clean(p)
			}
			if seen[p] {
				continue
			}
			seen[p] = true
			id := strings.TrimSpace(item.ID)
			verified := item.IdentityVerified
			if !files.IsSafeNotebookID(id) {
				id = files.DeterministicFallbackNotebookID(p)
				verified = false
			}
			prev := append([]string(nil), item.PreviousPaths...)
			out = append(out, NotebookInfo{
				ID:               id,
				Path:             p,
				PreviousPaths:    prev,
				IdentityVerified: verified,
				RootIdentity:     strings.TrimSpace(item.RootIdentity),
			})
		}
		return out
	}
	nbs := rt.knownNotebooks()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out := make([]NotebookInfo, 0, len(nbs))
	for _, nb := range nbs {
		out = append(out, NotebookInfo{
			ID:               files.DeterministicFallbackNotebookID(nb),
			Path:             nb,
			IdentityVerified: false,
			RootIdentity:     files.DirRootIdentity(ctx, nb),
		})
	}
	return out
}

func (rt *Runtime) resolveNotebookInfo(selector string) (NotebookInfo, error) {
	infos := rt.knownNotebookInfos()
	sel := strings.TrimSpace(selector)
	if sel == "" {
		nbRoot := strings.TrimSpace(rt.notebookRoot())
		if nbRoot == "" {
			return NotebookInfo{}, errors.New("no active notebook folder")
		}
		sel = nbRoot
	} else {
		for _, info := range infos {
			if info.ID == sel {
				return info, nil
			}
		}
	}
	selAbs, err := filepath.Abs(sel)
	if err != nil {
		selAbs = filepath.Clean(sel)
	}
	selCanon := selAbs
	if resolved, err := filepath.EvalSymlinks(selAbs); err == nil && resolved != "" {
		selCanon = filepath.Clean(resolved)
	}
	for _, info := range infos {
		if info.Path == selAbs {
			return info, nil
		}
		infoCanon := info.Path
		if resolved, err := filepath.EvalSymlinks(info.Path); err == nil && resolved != "" {
			infoCanon = filepath.Clean(resolved)
		}
		if infoCanon == selCanon {
			return info, nil
		}
	}

	// Single-notebook fallback when a known notebook has not yet been mirrored into the snapshot.
	rt.cfgMu.RLock()
	ensureFn := rt.cfg.EnsureNotebookInfo
	rt.cfgMu.RUnlock()
	if ensureFn != nil {
		for _, kn := range rt.knownNotebooks() {
			knAbs, err := filepath.Abs(kn)
			if err != nil {
				knAbs = filepath.Clean(kn)
			}
			knCanon := knAbs
			if resolved, err := filepath.EvalSymlinks(knAbs); err == nil && resolved != "" {
				knCanon = filepath.Clean(resolved)
			}
			if knAbs == selAbs || knCanon == selCanon {
				if info, ok := ensureFn(knAbs); ok && files.IsSafeNotebookID(info.ID) {
					return info, nil
				}
				break
			}
		}
	}
	return NotebookInfo{}, fmt.Errorf("notebook %q is not registered in host", selector)
}

func (rt *Runtime) resolveNotebookRoot(requested string) (string, error) {
	req := strings.TrimSpace(requested)
	if req == "" {
		nbRoot := rt.notebookRoot()
		if strings.TrimSpace(nbRoot) == "" {
			return "", errors.New("no active notebook folder")
		}
		reqAbs, err := filepath.Abs(nbRoot)
		if err != nil {
			return "", err
		}
		for _, allowed := range rt.knownNotebooks() {
			if allowed == reqAbs {
				return reqAbs, nil
			}
		}
		return "", fmt.Errorf("notebook root %q is no longer registered in host", nbRoot)
	}
	reqAbs, err := filepath.Abs(req)
	if err != nil {
		return "", err
	}
	for _, allowed := range rt.knownNotebooks() {
		if allowed == reqAbs {
			return reqAbs, nil
		}
	}
	return "", fmt.Errorf("notebook root %q is not registered in host", requested)
}

func runtimeCapabilities(contributions, system bool) []string {
	capabilities := []string{
		"kv_tooltip", "treemap", "host_perf", "checklist", "form_layout", "multi_notebook",
		"card_collapse", "metric_tone", "log_columns", "file_picker", "action_feedback", "note_revision",
		"sidebar_sections", "file_badges", "sidebar_menu", "backdrops", "status_icon", "toast_icon",
		"notes_open", "log_actions", "log_media", "action_progress", "panel_toggle", "editor_insert_mode", "dialog_token",
		"checklist_add_folder", "item_icons", "tab_menu", "file_path", "log_timeline",
		"progress_bar", "segmented_status", "toast_banner", "open_settings", "form_autosave", "button_link",
		"save_download", "fs_chunked", "fs_create_asset_url", "workspace_open_file", "input_multiline", "store_changelog", "menubar",
	}
	if contributions {
		capabilities = append(capabilities, "host_commands", "mindmap_selection", "file_editor", "table_editor", "block_types")
		capabilities = append(capabilities, "sidebar_ignored_dirs", "selection_token", "slash_menu")
	}
	if system {
		capabilities = append(capabilities, "system_integration", "save_dialog_directory", "reveal_path", "system_open_file")
	}
	if goruntime.GOOS == "darwin" {
		capabilities = append(capabilities, "menubar_drop")
	}
	return capabilities
}

func (rt *Runtime) Initialize(ctx context.Context) error {
	locale := rt.cfg.Locale
	if locale == "" {
		locale = "zh"
	}
	ver := rt.cfg.HostVersion
	if ver == "" {
		ver = "1.0.301"
	}
	var notebookRoot string
	notebooks := []string{}
	if rt.manifest.HasPermission(PermNotesRead) || rt.manifest.HasPermission(PermNotesWrite) ||
		rt.manifest.HasPermission(PermEventNoteSaved) {
		notebookRoot = rt.notebookRoot()
	}
	if rt.manifest.HasPermission(PermNotesRead) {
		notebooks = rt.knownNotebooks()
	}
	themeName := strings.TrimSpace(rt.cfg.Theme)
	if themeName == "" {
		themeName = "system"
	}
	capabilities := runtimeCapabilities(rt.cfg.ContribHost != nil, rt.cfg.SystemIntegration)
	params := map[string]any{
		"plugin_id":       rt.manifest.ID,
		"data_dir":        rt.cfg.DataDir,
		"downloads_dir":   rt.cfg.DownloadsDir,
		"notebook_root":   notebookRoot,
		"notebooks":       notebooks,
		"locale":          locale,
		"theme":           themeName,
		"host_version":    ver,
		"ui_capabilities": capabilities,
	}
	var res struct {
		Ready bool `json:"ready"`
	}
	if err := rt.call(ctx, "plugin.initialize", params, &res); err != nil {
		return err
	}
	if !res.Ready {
		return errors.New("plugin.initialize did not return {\"ready\": true}")
	}
	rt.initialized.Store(true)
	return nil
}

func (rt *Runtime) Render(ctx context.Context, surface Surface) (*UIPage, error) {
	return rt.RenderWithValues(ctx, surface, nil)
}

func (rt *Runtime) RenderWithValues(ctx context.Context, surface Surface, values map[string]any) (*UIPage, error) {
	page, _, err := rt.RenderWithValuesResult(ctx, surface, values)
	return page, err
}

func (rt *Runtime) RenderWithValuesResult(ctx context.Context, surface Surface, values map[string]any) (*UIPage, map[string]any, error) {
	if !rt.manifest.HasSurface(surface) {
		return nil, nil, fmt.Errorf("surface %q not declared in manifest", surface)
	}
	var rawRes struct {
		Page   json.RawMessage `json:"page"`
		Values map[string]any  `json:"values,omitempty"`
	}
	params := map[string]any{"surface": string(surface)}
	if len(values) > 0 {
		params["values"] = values
	}
	if err := rt.call(ctx, "plugin.render", params, &rawRes); err != nil {
		return nil, nil, err
	}
	if len(rawRes.Page) == 0 {
		return nil, nil, errors.New("plugin.render response missing \"page\" object")
	}
	page, err := rt.decodeUIPage(rawRes.Page)
	if err != nil {
		return nil, nil, err
	}
	return page, rawRes.Values, nil
}

func (rt *Runtime) decodeUIPage(raw json.RawMessage) (*UIPage, error) {
	if rt != nil && rt.cfg.LocalDev {
		page, warnings, err := DecodePageLenient(raw)
		if len(warnings) > 0 {
			files.LogWarnf("dev plugin %s UIPage normalized: %s", rt.manifest.ID, strings.Join(warnings, "; "))
		}
		return page, err
	}
	return DecodePageStrict(raw)
}

func (rt *Runtime) Action(ctx context.Context, surface Surface, actionID string, values map[string]any) (*ActionResult, error) {
	return rt.ActionWithDialogToken(ctx, surface, actionID, values, "")
}

func (rt *Runtime) ActionWithDialogToken(ctx context.Context, surface Surface, actionID string, values map[string]any, dialogToken string) (*ActionResult, error) {
	return rt.actionWithTrigger(ctx, surface, actionID, values, dialogToken, "")
}

func (rt *Runtime) actionWithTrigger(ctx context.Context, surface Surface, actionID string, values map[string]any, dialogToken, trigger string) (*ActionResult, error) {
	if values == nil {
		values = map[string]any{}
	}
	var rawRes struct {
		OK              *bool           `json:"ok,omitempty"`
		Tone            string          `json:"tone,omitempty"`
		Values          map[string]any  `json:"values,omitempty"`
		Page            json.RawMessage `json:"page,omitempty"`
		Status          string          `json:"status,omitempty"`
		Message         string          `json:"message,omitempty"`
		BusyLabel       string          `json:"busy_label,omitempty"`
		SuccessLabel    string          `json:"success_label,omitempty"`
		ErrorLabel      string          `json:"error_label,omitempty"`
		RetryLabel      string          `json:"retry_label,omitempty"`
		Icon            *UIIcon         `json:"icon,omitempty"`
		OpenPath        string          `json:"open_path,omitempty"`
		RevealPath      string          `json:"reveal_path,omitempty"`
		SyncedNotebooks []string        `json:"synced_notebooks,omitempty"`
	}
	params := map[string]any{
		"surface":   string(surface),
		"action_id": actionID,
		"values":    values,
	}
	if strings.TrimSpace(dialogToken) != "" {
		params["dialog_token"] = strings.TrimSpace(dialogToken)
	}
	if trigger != "" {
		params["trigger"] = trigger
	}
	if err := rt.call(ctx, "plugin.action", params, &rawRes); err != nil {
		return nil, err
	}
	if rawRes.Icon != nil {
		if err := validateUIIcon("plugin.action.icon", *rawRes.Icon); err != nil {
			return nil, fmt.Errorf("plugin.action(%s) invalid icon: %w", actionID, err)
		}
	}
	status := rawRes.Status
	if strings.TrimSpace(status) == "" && strings.TrimSpace(rawRes.Message) != "" {
		status = strings.TrimSpace(rawRes.Message)
	}
	out := &ActionResult{
		OK:              rawRes.OK,
		Tone:            strings.TrimSpace(rawRes.Tone),
		Values:          rawRes.Values,
		Status:          status,
		BusyLabel:       strings.TrimSpace(rawRes.BusyLabel),
		SuccessLabel:    strings.TrimSpace(rawRes.SuccessLabel),
		ErrorLabel:      strings.TrimSpace(rawRes.ErrorLabel),
		RetryLabel:      strings.TrimSpace(rawRes.RetryLabel),
		Icon:            rawRes.Icon,
		OpenPath:        strings.TrimSpace(rawRes.OpenPath),
		RevealPath:      strings.TrimSpace(rawRes.RevealPath),
		SyncedNotebooks: rawRes.SyncedNotebooks,
	}
	if len(rawRes.Page) > 0 && string(rawRes.Page) != "null" {
		page, err := rt.decodeUIPage(rawRes.Page)
		if err != nil {
			return nil, fmt.Errorf("plugin.action(%s) invalid page: %w", actionID, err)
		}
		out.Page = page
		if out.Page != nil {
			out.Status = strings.TrimSpace(out.Status)
		}
	}
	return out, nil
}

func (rt *Runtime) NotifyNoteSaved(ctx context.Context, notebookRoot, relPath string) error {
	_, err := rt.NotifyNoteSavedResult(ctx, notebookRoot, relPath)
	return err
}

func (rt *Runtime) NotifyNoteSavedResult(ctx context.Context, notebookRoot, relPath string) (string, error) {
	return rt.NotifyNoteEventResult(ctx, "note.saved", notebookRoot, relPath, "")
}

func (rt *Runtime) NotifyNoteEventResult(ctx context.Context, eventName, notebookRoot, relPath, relFolder string) (string, error) {
	if !rt.manifest.HasPermission(PermEventNoteSaved) {
		return "", nil
	}
	eventName = strings.TrimSpace(eventName)
	if eventName == "" {
		eventName = "note.saved"
	}
	nbRoot := strings.TrimSpace(notebookRoot)
	if nbRoot == "" {
		nbRoot = rt.notebookRoot()
	}
	params := map[string]any{
		"event":         eventName,
		"notebook_root": nbRoot,
		"path":          filepath.ToSlash(relPath),
		"timestamp":     time.Now().UTC().Format(time.RFC3339),
	}
	if folder := strings.TrimSpace(relFolder); folder != "" {
		params["folder"] = filepath.ToSlash(folder)
	}
	var res struct {
		Handled bool   `json:"handled"`
		Outcome string `json:"outcome,omitempty"`
	}
	if err := rt.call(ctx, "plugin.event", params, &res); err != nil {
		return "", err
	}
	outcome := strings.TrimSpace(res.Outcome)
	if !res.Handled && outcome == "" {
		return "skipped", nil
	}
	return outcome, nil
}

// CallURI invokes plugin.uri on the runtime for a validated inbound URI action.
func (rt *Runtime) CallURI(ctx context.Context, req URIRequest) (*URIResult, error) {
	if !rt.manifest.HasPermission(PermEventsURI) {
		return nil, fmt.Errorf("plugin %q lacks permission %q", rt.manifest.ID, PermEventsURI)
	}
	if !rt.manifest.Contributes.hasURIHandler(req.Action) {
		return nil, fmt.Errorf("uri handler action %q not declared in manifest", req.Action)
	}
	if req.Query == nil {
		req.Query = map[string]string{}
	}
	if req.QueryAll == nil {
		req.QueryAll = map[string][]string{}
	}
	if strings.TrimSpace(req.Timestamp) == "" {
		req.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	var rawRes struct {
		OK             *bool        `json:"ok,omitempty"`
		Handled        *bool        `json:"handled,omitempty"`
		Tone           string       `json:"tone,omitempty"`
		Status         string       `json:"status,omitempty"`
		Message        string       `json:"message,omitempty"`
		Body           string       `json:"body,omitempty"`
		ShowPluginIcon *bool        `json:"show_plugin_icon,omitempty"`
		Action         *ToastAction `json:"action,omitempty"`
		OpenPath       string       `json:"open_path,omitempty"`
		RevealPath     string       `json:"reveal_path,omitempty"`
	}
	if err := rt.call(ctx, "plugin.uri", req, &rawRes); err != nil {
		return nil, err
	}
	return &URIResult{
		OK:             rawRes.OK,
		Handled:        rawRes.Handled,
		Tone:           strings.TrimSpace(rawRes.Tone),
		Status:         strings.TrimSpace(rawRes.Status),
		Message:        strings.TrimSpace(rawRes.Message),
		Body:           strings.TrimSpace(rawRes.Body),
		ShowPluginIcon: rawRes.ShowPluginIcon,
		Action:         rawRes.Action,
		OpenPath:       strings.TrimSpace(rawRes.OpenPath),
		RevealPath:     strings.TrimSpace(rawRes.RevealPath),
	}, nil
}

func (rt *Runtime) NotifyNoteRenamedResult(ctx context.Context, notebookRoot, oldRelPath, newRelPath string, updatedBacklinks []string) (string, error) {
	if !rt.manifest.HasPermission(PermEventNoteSaved) {
		return "", nil
	}
	nbRoot := strings.TrimSpace(notebookRoot)
	if nbRoot == "" {
		nbRoot = rt.notebookRoot()
	}
	oldSlash := filepath.ToSlash(oldRelPath)
	newSlash := filepath.ToSlash(newRelPath)
	params := map[string]any{
		"event":         "note.renamed",
		"notebook_root": nbRoot,
		"old_path":      oldSlash,
		"new_path":      newSlash,
		"path":          newSlash,
		"timestamp":     time.Now().UTC().Format(time.RFC3339),
	}
	if len(updatedBacklinks) > 0 {
		links := make([]string, len(updatedBacklinks))
		for i, p := range updatedBacklinks {
			links[i] = filepath.ToSlash(p)
		}
		params["updated_backlinks"] = links
	}
	var res struct {
		Handled bool   `json:"handled"`
		Outcome string `json:"outcome,omitempty"`
	}
	if err := rt.call(ctx, "plugin.event", params, &res); err != nil {
		return "", err
	}
	outcome := strings.TrimSpace(res.Outcome)
	if !res.Handled && outcome == "" {
		return "skipped", nil
	}
	return outcome, nil
}

func (rt *Runtime) markStopping() {
	if rt.stopping == nil {
		return
	}
	rt.stopOnce.Do(func() {
		close(rt.stopping)
	})
}

func (rt *Runtime) Shutdown(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	rt.shuttingDown.Store(true)
	rt.markStopping()
	if !rt.closed.Swap(true) {
		// Only send graceful plugin.shutdown when the single-threaded guest is idle.
		// If another RPC holds callGate (e.g. a long git/HTTP sync), the guest cannot
		// read stdin anyway, so abort immediately instead of stalling until timeout.
		idle := false
		select {
		case rt.callGate <- struct{}{}:
			<-rt.callGate
			idle = true
		default:
		}
		if idle {
			_ = rt.call(ctx, "plugin.shutdown", map[string]any{}, nil)
			if rt.stdin != nil {
				_ = rt.stdin.Close()
			}
		} else {
			rt.abort()
		}
	}
	select {
	case <-rt.reaped:
		return nil
	case <-ctx.Done():
		rt.abort()
		reapTimer := time.NewTimer(150 * time.Millisecond)
		defer reapTimer.Stop()
		select {
		case <-rt.reaped:
			return nil
		case <-reapTimer.C:
			return errors.New("plugin sandbox did not exit")
		}
	}
}

func (rt *Runtime) abort() {
	rt.closed.Store(true)
	rt.markStopping()
	rt.abortOnce.Do(func() {
		select {
		case <-rt.reaped:
		default:
			if rt.session != nil {
				_ = rt.session.Kill()
			}
		}
		if rt.stdin != nil {
			_ = rt.stdin.Close()
		}
		if rt.stdout != nil {
			_ = rt.stdout.Close()
		}
	})
}

func isInteractivePluginRPC(method string) bool {
	return method == "plugin.action" || method == "plugin.command" || method == "plugin.stage_action"
}

func (rt *Runtime) truncatedStderr() string {
	stderr := truncatePluginStderr(rt.Stderr())
	if stderr == "(empty)" {
		return ""
	}
	return stderr
}

func (rt *Runtime) exitedError(prefix string) error {
	if rt.reaped != nil {
		select {
		case <-rt.reaped:
		case <-time.After(100 * time.Millisecond):
		}
	}
	if stderr := rt.truncatedStderr(); stderr != "" {
		return fmt.Errorf("%s (stderr: %s)", prefix, stderr)
	}
	return errors.New(prefix)
}

type themeEditKey struct{}

func (rt *Runtime) call(ctx context.Context, method string, params any, out any) error {
	if method != "plugin.shutdown" {
		rt.inFlightRPCs.Add(1)
		defer rt.inFlightRPCs.Add(-1)
		rt.touchActivity()
		defer rt.touchActivity()
	}
	select {
	case rt.callGate <- struct{}{}:
		defer func() { <-rt.callGate }()
	case <-ctx.Done():
		return ctx.Err()
	case <-rt.exited:
		return rt.exitedError("plugin exited")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if rt.closed.Load() && method != "plugin.shutdown" {
		return errors.New("plugin is stopping")
	}
	stopAbort := context.AfterFunc(ctx, rt.abort)
	defer stopAbort()
	idNum := rt.nextID.Add(1)
	idKey := fmt.Sprintf("%d", idNum)
	idRaw := json.RawMessage(idKey)
	paramsRaw, err := json.Marshal(params)
	if err != nil {
		return err
	}

	ch := make(chan rpcEnvelope, 1)
	rt.pendingMu.Lock()
	rt.pending[idKey] = ch
	rt.pendingMu.Unlock()
	defer func() {
		rt.pendingMu.Lock()
		delete(rt.pending, idKey)
		rt.pendingMu.Unlock()
	}()

	req := rpcEnvelope{
		JSONRPC: "2.0",
		ID:      idRaw,
		Method:  method,
		Params:  paramsRaw,
	}
	if method == "plugin.render" && ctx.Value(themeEditKey{}) == true {
		rt.themeEdit.Store(true)
		defer rt.themeEdit.Store(false)
	}
	if scope, ok := ctx.Value(systemActionKey{}).(systemAction); ok && isInteractivePluginRPC(method) {
		scope.ctx, scope.rpcID = ctx, idKey
		rt.systemAction.Store(&scope)
		defer rt.systemAction.CompareAndSwap(&scope, nil)
	}
	if err := rt.writeLine(ctx, req); err != nil {
		rt.abort()
		if strings.Contains(err.Error(), "(stderr:") {
			return fmt.Errorf("send %s: %w", method, err)
		}
		if stderr := rt.truncatedStderr(); stderr != "" {
			return fmt.Errorf("send %s: %w (stderr: %s)", method, err, stderr)
		}
		return fmt.Errorf("send %s: %w", method, err)
	}

	select {
	case resp := <-ch:
		if resp.Error != nil {
			return fmt.Errorf("%s %w", method, resp.Error)
		}
		if out != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("decode %s result: %w", method, err)
			}
		}
		return nil
	case <-rt.exited:
		return rt.exitedError(method + ": plugin exited")
	case <-ctx.Done():
		rt.abort()
		if stderr := rt.truncatedStderr(); stderr != "" {
			return fmt.Errorf("%s timed out: %w (stderr: %s)", method, ctx.Err(), stderr)
		}
		return fmt.Errorf("%s timed out: %w", method, ctx.Err())
	}
}

func (rt *Runtime) writeLine(ctx context.Context, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	select {
	case rt.writeGate <- struct{}{}:
		defer func() { <-rt.writeGate }()
	case <-ctx.Done():
		return ctx.Err()
	case <-rt.exited:
		return rt.exitedError("plugin exited")
	}
	dw, hasDeadline := rt.stdin.(interface{ SetWriteDeadline(time.Time) error })
	if hasDeadline {
		deadline, _ := ctx.Deadline()
		if err := dw.SetWriteDeadline(deadline); err != nil && !errors.Is(err, os.ErrNoDeadline) {
			return err
		}
		defer func() { _ = dw.SetWriteDeadline(time.Time{}) }()
	}
	b = append(b, '\n')
	_, err = rt.stdin.Write(b)
	return err
}

func (rt *Runtime) writeLineChunked(v any, chunkTimeout time.Duration) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if chunkTimeout <= 0 {
		chunkTimeout = hostWriteChunkWait
	}
	gateTimer := time.NewTimer(chunkTimeout)
	select {
	case rt.writeGate <- struct{}{}:
		gateTimer.Stop()
		defer func() { <-rt.writeGate }()
	case <-gateTimer.C:
		return os.ErrDeadlineExceeded
	case <-rt.stopping:
		gateTimer.Stop()
		return errors.New("plugin is stopping")
	case <-rt.exited:
		gateTimer.Stop()
		return rt.exitedError("plugin exited")
	}
	dw, hasDeadline := rt.stdin.(interface{ SetWriteDeadline(time.Time) error })
	if hasDeadline {
		defer func() { _ = dw.SetWriteDeadline(time.Time{}) }()
	}
	b = append(b, '\n')
	for offset := 0; offset < len(b); {
		if rt.closed.Load() {
			return errors.New("plugin is stopping")
		}
		end := min(offset+writePipeChunkBytes, len(b))
		if hasDeadline {
			if err := dw.SetWriteDeadline(time.Now().Add(chunkTimeout)); err != nil && !errors.Is(err, os.ErrNoDeadline) {
				return err
			}
		}
		n, err := rt.stdin.Write(b[offset:end])
		offset += n
		if err != nil {
			return err
		}
	}
	return nil
}

func (rt *Runtime) readLoop(r io.Reader) {
	defer close(rt.exited)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), maxPluginRPCLine)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var env rpcEnvelope
		if err := json.Unmarshal(line, &env); err != nil {
			continue
		}
		if env.Method != "" {
			rt.touchActivity()
			if env.Method == "host.action.progress" {
				// Process all progress updates inline in readLoop to guarantee strict ordering
				// across notifications and calls, and prevent semaphore saturation on tight loops.
				res, rpcErr := rt.dispatchHostMethod(env.Method, env.Params, nil, env.ID)
				trimmedID := bytes.TrimSpace(env.ID)
				if len(trimmedID) > 0 && !bytes.Equal(trimmedID, []byte("null")) {
					select {
					case rt.hostCalls <- struct{}{}:
						go func(reqID json.RawMessage, result any, callErr *rpcError) {
							defer func() { <-rt.hostCalls }()
							rt.writeHostResponse(reqID, result, callErr)
						}(env.ID, res, rpcErr)
					default:
						rt.abort()
						return
					}
				}
				continue
			}
			env.action = rt.systemAction.Load()
			select {
			case rt.hostCalls <- struct{}{}:
				go func() {
					defer func() { <-rt.hostCalls }()
					rt.handleHostCall(env)
				}()
			default:
				rt.abort()
				return
			}
			continue
		}
		idKey := normalizeID(env.ID)
		if scope := rt.systemAction.Load(); scope != nil && scope.rpcID == idKey {
			rt.systemAction.CompareAndSwap(scope, nil)
		}
		rt.pendingMu.Lock()
		ch, ok := rt.pending[idKey]
		rt.pendingMu.Unlock()
		if ok {
			select {
			case ch <- env:
			default:
			}
		}
	}
	if sc.Err() != nil {
		rt.abort()
	}
}

func normalizeID(raw json.RawMessage) string {
	return strings.Trim(strings.TrimSpace(string(raw)), "\"")
}

func (rt *Runtime) handleHostCall(req rpcEnvelope) {
	if rt.closed.Load() {
		return
	}
	res, rpcErr := rt.dispatchHostMethod(req.Method, req.Params, req.action, req.ID)
	trimmedID := bytes.TrimSpace(req.ID)
	if len(trimmedID) == 0 || bytes.Equal(trimmedID, []byte("null")) {
		// JSON-RPC 2.0 notification: no response is expected.
		return
	}
	rt.writeHostResponse(req.ID, res, rpcErr)
}

func (rt *Runtime) sendHostNotification(method string, params any) error {
	if rt.closed.Load() {
		return errors.New("plugin is stopping")
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	notif := rpcEnvelope{
		JSONRPC: "2.0",
		Method:  method,
		Params:  raw,
	}
	return rt.writeLineChunked(notif, hostWriteChunkWait)
}

func (rt *Runtime) writeHostResponse(reqID json.RawMessage, res any, rpcErr *rpcError) {
	if rt.closed.Load() {
		return
	}
	resp := rpcEnvelope{
		JSONRPC: "2.0",
		ID:      reqID,
	}
	if rpcErr != nil {
		resp.Error = rpcErr
	} else {
		raw, _ := json.Marshal(res)
		resp.Result = raw
	}
	if err := rt.writeLineChunked(resp, hostWriteChunkWait); err != nil {
		rt.abort()
	}
}

func hasUnpairedSurrogateEscape(raw []byte) bool {
	inStr := false
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		if !inStr {
			if b == '"' {
				inStr = true
			}
			continue
		}
		if b == '"' {
			inStr = false
			continue
		}
		if b != '\\' {
			continue
		}
		if i+1 >= len(raw) {
			break
		}
		i++
		if raw[i] != 'u' {
			continue
		}
		if i+4 >= len(raw) {
			return false
		}
		v, ok := parseHex4(raw[i+1 : i+5])
		if !ok {
			continue
		}
		i += 4
		if v >= 0xDC00 && v <= 0xDFFF {
			return true // lone low surrogate
		}
		if v >= 0xD800 && v <= 0xDBFF {
			if i+6 < len(raw) && raw[i+1] == '\\' && raw[i+2] == 'u' {
				if v2, ok2 := parseHex4(raw[i+3 : i+7]); ok2 && v2 >= 0xDC00 && v2 <= 0xDFFF {
					i += 6
					continue
				}
			}
			return true // lone high surrogate
		}
	}
	return false
}

func parseHex4(b []byte) (uint16, bool) {
	if len(b) != 4 {
		return 0, false
	}
	var out uint16
	for _, c := range b {
		out <<= 4
		switch {
		case c >= '0' && c <= '9':
			out |= uint16(c - '0')
		case c >= 'a' && c <= 'f':
			out |= uint16(c - 'a' + 10)
		case c >= 'A' && c <= 'F':
			out |= uint16(c - 'A' + 10)
		default:
			return 0, false
		}
	}
	return out, true
}

func (rt *Runtime) dispatchHostMethod(method string, params json.RawMessage, action *systemAction, reqID json.RawMessage) (any, *rpcError) {
	if len(params) > 0 && (!utf8.Valid(params) || hasUnpairedSurrogateEscape(params)) {
		return nil, &rpcError{Code: -32602, Message: "params must be valid UTF-8"}
	}
	switch method {
	case "host.ui.open_settings", "host.ui.open_panel", "host.ui.toggle_panel", "host.ui.open_dialog", "host.stage.open", "host.ai.open_with_prompt", "host.notes.open", "host.workspace.open_file", "host.table.edit", "host.editor.insert":
		if rt.cfg.AllowPresentation != nil && !rt.cfg.AllowPresentation(rt, action, method) {
			return nil, rpcErr(-32007, "this UI action requires an active user request and an enabled plugin control")
		}
	}
	switch method {
	case "host.storage.get":
		if !rt.manifest.HasPermission(PermStorage) {
			return nil, &rpcError{Code: -32001, Message: "missing permission: storage"}
		}
		var p struct {
			Key string `json:"key"`
		}
		if len(params) > 0 {
			_ = json.Unmarshal(params, &p)
		}
		if p.Key == "" {
			store, err := rt.loadStorageMap()
			if err != nil {
				return nil, &rpcError{Code: -32002, Message: err.Error()}
			}
			return map[string]any{"data": store}, nil
		}
		val, ok, err := rt.loadStorageKey(p.Key)
		if err != nil {
			return nil, &rpcError{Code: -32002, Message: err.Error()}
		}
		if !ok {
			val = json.RawMessage("null")
		}
		return map[string]any{"value": val, "found": ok}, nil

	case "host.storage.set":
		if !rt.manifest.HasPermission(PermStorage) {
			return nil, &rpcError{Code: -32001, Message: "missing permission: storage"}
		}
		var p struct {
			Key   string          `json:"key"`
			Value json.RawMessage `json:"value"`
		}
		if err := json.Unmarshal(params, &p); err != nil || strings.TrimSpace(p.Key) == "" {
			return nil, &rpcError{Code: -32602, Message: "host.storage.set requires non-empty key"}
		}
		if err := rt.setStorageKey(p.Key, p.Value); err != nil {
			return nil, &rpcError{Code: -32002, Message: err.Error()}
		}
		return map[string]any{"ok": true}, nil

	case "host.storage.set_many":
		if !rt.manifest.HasPermission(PermStorage) {
			return nil, missingPerm(PermStorage)
		}
		var p struct {
			Values map[string]json.RawMessage `json:"values"`
		}
		if err := json.Unmarshal(params, &p); err != nil || len(p.Values) == 0 || len(p.Values) > 64 {
			return nil, rpcErr(-32602, "values must contain 1–64 storage entries")
		}
		for key := range p.Values {
			if strings.TrimSpace(key) == "" {
				return nil, rpcErr(-32602, "storage keys must not be blank")
			}
		}
		if err := rt.setStorageValues(p.Values); err != nil {
			return nil, rpcErr(-32002, err.Error())
		}
		return map[string]any{"ok": true}, nil

	case "host.notes.active":
		if !rt.manifest.HasPermission(PermNotesRead) {
			return nil, &rpcError{Code: -32001, Message: "missing permission: notes:read"}
		}
		return map[string]any{"path": rt.activeNote()}, nil

	case "host.notebooks.list":
		if !rt.manifest.HasPermission(PermNotesRead) {
			return nil, &rpcError{Code: -32001, Message: "missing permission: notes:read"}
		}
		activeRoot := strings.TrimSpace(rt.notebookRoot())
		if activeRoot != "" {
			if abs, err := filepath.Abs(activeRoot); err == nil {
				activeRoot = abs
			}
		}
		type notebookEntry struct {
			ID               string   `json:"id"`
			Path             string   `json:"path"`
			Name             string   `json:"name"`
			Active           bool     `json:"active"`
			PreviousPaths    []string `json:"previous_paths"`
			IdentityVerified bool     `json:"identity_verified"`
			RootIdentity     string   `json:"root_identity,omitempty"`
		}
		nbs := rt.knownNotebookInfos()
		entries := make([]notebookEntry, 0, len(nbs))
		for _, nb := range nbs {
			name := filepath.Base(nb.Path)
			if name == "" || name == "." || name == string(filepath.Separator) {
				name = nb.Path
			}
			prevPaths := append([]string(nil), nb.PreviousPaths...)
			if prevPaths == nil {
				prevPaths = []string{}
			}
			entries = append(entries, notebookEntry{
				ID:               nb.ID,
				Path:             nb.Path,
				Name:             name,
				Active:           activeRoot != "" && nb.Path == activeRoot,
				PreviousPaths:    prevPaths,
				IdentityVerified: nb.IdentityVerified,
				RootIdentity:     nb.RootIdentity,
			})
		}
		return map[string]any{"notebooks": entries}, nil

	case "host.notebooks.data_dir":
		if !rt.manifest.HasPermission(PermNotesRead) {
			return nil, &rpcError{Code: -32001, Message: "missing permission: notes:read"}
		}
		var p struct {
			ID           string `json:"id"`
			Path         string `json:"path"`
			Notebook     string `json:"notebook"`
			NotebookID   string `json:"notebook_id"`
			NotebookRoot string `json:"notebook_root"`
		}
		if len(bytes.TrimSpace(params)) > 0 && string(bytes.TrimSpace(params)) != "null" {
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, &rpcError{Code: -32602, Message: err.Error()}
			}
		}
		selector := strings.TrimSpace(p.ID)
		if selector == "" {
			selector = strings.TrimSpace(p.NotebookID)
		}
		if selector == "" {
			selector = strings.TrimSpace(p.Path)
		}
		if selector == "" {
			selector = strings.TrimSpace(p.NotebookRoot)
		}
		if selector == "" {
			selector = strings.TrimSpace(p.Notebook)
		}
		nb, err := rt.resolveNotebookInfo(selector)
		if err != nil {
			return nil, &rpcError{Code: -32003, Message: err.Error()}
		}
		if !files.IsSafeNotebookID(nb.ID) {
			return nil, &rpcError{Code: -32004, Message: "invalid notebook id"}
		}
		if rt.dataRoot == nil {
			return nil, &rpcError{Code: -32004, Message: "plugin data directory unavailable"}
		}
		relDir := filepath.Join("notebooks", nb.ID)
		if err := rt.dataRoot.MkdirAll(relDir, 0o700); err != nil {
			return nil, &rpcError{Code: -32004, Message: err.Error()}
		}
		canonDataDir, err := resolveCanonicalPath(rt.cfg.DataDir)
		if err != nil {
			canonDataDir = filepath.Clean(rt.cfg.DataDir)
		}
		prevPaths := append([]string(nil), nb.PreviousPaths...)
		if prevPaths == nil {
			prevPaths = []string{}
		}
		res := map[string]any{
			"id":                nb.ID,
			"path":              filepath.Join(canonDataDir, "notebooks", nb.ID),
			"previous_paths":    prevPaths,
			"identity_verified": nb.IdentityVerified,
		}
		if nb.RootIdentity != "" {
			res["root_identity"] = nb.RootIdentity
		}
		return res, nil

	case "host.notes.list":
		if !rt.manifest.HasPermission(PermNotesRead) {
			return nil, &rpcError{Code: -32001, Message: "missing permission: notes:read"}
		}
		var p struct {
			NotebookRoot string `json:"notebook_root"`
		}
		if len(params) > 0 {
			_ = json.Unmarshal(params, &p)
		}
		notes, err := rt.listNotebookNotes(p.NotebookRoot)
		if err != nil {
			return nil, &rpcError{Code: -32003, Message: err.Error()}
		}
		return map[string]any{"notes": notes}, nil

	case "host.notes.read":
		if !rt.manifest.HasPermission(PermNotesRead) {
			return nil, &rpcError{Code: -32001, Message: "missing permission: notes:read"}
		}
		var p struct {
			NotebookRoot string `json:"notebook_root"`
			Path         string `json:"path"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		rootPath, cleanRel, err := rt.notebookNotePath(p.NotebookRoot, p.Path)
		if err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		root, err := os.OpenRoot(rootPath)
		if err != nil {
			return nil, &rpcError{Code: -32004, Message: err.Error()}
		}
		defer root.Close()
		b, err := readPluginFile(root, cleanRel, maxPluginNote)
		if err != nil {
			return nil, &rpcError{Code: -32004, Message: err.Error()}
		}
		if !utf8.Valid(b) {
			return nil, &rpcError{Code: -32004, Message: "note file is not valid UTF-8"}
		}
		return map[string]any{"path": filepath.ToSlash(cleanRel), "content": string(b), "revision": noteRevision(b)}, nil

	case "host.notes.write":
		if !rt.manifest.HasPermission(PermNotesWrite) {
			return nil, &rpcError{Code: -32001, Message: "missing permission: notes:write"}
		}
		var p struct {
			NotebookRoot         string  `json:"notebook_root"`
			Path                 string  `json:"path"`
			Content              *string `json:"content"`
			ExpectedRevision     *string `json:"expected_revision"`
			ExpectedRootIdentity string  `json:"expected_root_identity"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		// A missing or null content must never be read as "clear the note".
		if p.Content == nil {
			return nil, &rpcError{Code: -32602, Message: "host.notes.write requires a string content; pass \"\" to clear"}
		}
		expectedRootID, rerr := parseExpectedRootIdentityParam(p.ExpectedRootIdentity)
		if rerr != nil {
			return nil, rerr
		}
		content := *p.Content
		rootPath, cleanRel, err := rt.notebookNotePath(p.NotebookRoot, p.Path)
		if err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		root, err := os.OpenRoot(rootPath)
		if err != nil {
			return nil, &rpcError{Code: -32004, Message: err.Error()}
		}
		defer root.Close()
		if rerr := verifyRootExpectedIdentity(root, expectedRootID); rerr != nil {
			return nil, rerr
		}
		if err := checkPluginParents(root, cleanRel); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, &rpcError{Code: -32004, Message: err.Error()}
		}
		abs := filepath.Join(rootPath, cleanRel)
		_, priorErr := root.Lstat(cleanRel)
		created := errors.Is(priorErr, os.ErrNotExist)
		write := func() (bool, error) {
			if rt.closed.Load() {
				return false, errors.New("plugin is stopping")
			}
			// Verify the opened root handle identity and registration at commit point
			// without re-resolving the notebook path on disk.
			if expectedRootID != "" {
				if matched, _ := files.RootMatchesIdentity(root, expectedRootID); !matched {
					return false, ErrNotebookRootMismatch
				}
			}
			if _, err := rt.resolveNotebookRoot(rootPath); err != nil {
				return false, err
			}
			return writePluginNote(root, cleanRel, content, p.ExpectedRevision)
		}
		var changed bool
		if rt.cfg.ApplyNoteWrite != nil {
			changed, err = rt.cfg.ApplyNoteWrite(abs, content, write)
		} else {
			rt.noteMu.Lock()
			changed, err = write()
			rt.noteMu.Unlock()
		}
		if errors.Is(err, ErrNotebookRootMismatch) {
			return nil, &rpcError{Code: errCodeNotebookRootMismatch, Message: err.Error()}
		}
		if errors.Is(err, ErrNoteConflict) {
			return nil, &rpcError{Code: -32006, Message: err.Error()}
		}
		if err != nil {
			return nil, &rpcError{Code: -32004, Message: err.Error()}
		}
		if changed {
			files.LogInfof("plugin note written: plugin=%s path=%s created=%t", rt.manifest.ID, abs, created)
		}
		if changed && rt.cfg.OnNoteWritten != nil {
			rt.cfg.OnNoteWritten(rt.manifest.ID, rootPath, abs)
		}
		return map[string]any{"ok": true, "changed": changed}, nil

	case "host.notes.trash":
		if !rt.manifest.HasPermission(PermNotesWrite) {
			return nil, &rpcError{Code: -32001, Message: "missing permission: notes:write"}
		}
		var p struct {
			NotebookRoot         string  `json:"notebook_root"`
			Path                 string  `json:"path"`
			ExpectedRevision     *string `json:"expected_revision"`
			ExpectedRootIdentity string  `json:"expected_root_identity"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		// Trashing is only allowed against a known revision so a plugin can never
		// discard content it has not seen.
		if p.ExpectedRevision == nil || strings.TrimSpace(*p.ExpectedRevision) == "" {
			return nil, &rpcError{Code: -32602, Message: "host.notes.trash requires expected_revision"}
		}
		expectedRootID, rerr := parseExpectedRootIdentityParam(p.ExpectedRootIdentity)
		if rerr != nil {
			return nil, rerr
		}
		expected := strings.ToLower(strings.TrimSpace(*p.ExpectedRevision))
		rootPath, cleanRel, err := rt.notebookFilePath(p.NotebookRoot, p.Path, false)
		if err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		root, err := os.OpenRoot(rootPath)
		if err != nil {
			return nil, &rpcError{Code: -32004, Message: err.Error()}
		}
		defer root.Close()
		if rerr := verifyRootExpectedIdentity(root, expectedRootID); rerr != nil {
			return nil, rerr
		}
		abs := filepath.Join(rootPath, cleanRel)
		var (
			verifiedDirRoot *os.Root
			verifiedOpened  []*os.Root
			verifiedBase    string
			verifiedInfo    os.FileInfo
		)
		closeVerifiedParents := func() {
			for i := len(verifiedOpened) - 1; i >= 0; i-- {
				_ = verifiedOpened[i].Close()
			}
			verifiedOpened = nil
			verifiedDirRoot = nil
		}
		defer closeVerifiedParents()

		verify := func() error {
			closeVerifiedParents()
			if rt.closed.Load() {
				return errors.New("plugin is stopping")
			}
			if expectedRootID != "" {
				if matched, _ := files.RootMatchesIdentity(root, expectedRootID); !matched {
					return ErrNotebookRootMismatch
				}
			}
			if _, err := rt.resolveNotebookRoot(rootPath); err != nil {
				return err
			}
			dirRoot, opened, base, err := openVerifiedRelParentInRoot(root, cleanRel)
			if err != nil {
				return err
			}
			verifiedDirRoot = dirRoot
			verifiedOpened = opened
			verifiedBase = base
			f, info, err := openPluginFile(dirRoot, base)
			if err != nil {
				return err
			}
			defer f.Close()
			if info.Size() > maxPluginNote {
				return fmt.Errorf("file exceeds maximum size (%d bytes)", maxPluginNote)
			}
			b, err := io.ReadAll(io.LimitReader(f, maxPluginNote+1))
			if err != nil {
				return err
			}
			if int64(len(b)) > maxPluginNote {
				return fmt.Errorf("file exceeds maximum size (%d bytes)", maxPluginNote)
			}
			if noteRevision(b) != expected {
				return ErrNoteConflict
			}
			verifiedInfo = info
			return nil
		}
		trash := func() error {
			return files.TrashVerifiedItemAt(verifiedDirRoot, verifiedBase, verifiedInfo)
		}
		if rt.cfg.ApplyNoteTrash != nil {
			err = rt.cfg.ApplyNoteTrash(rt.manifest.ID, abs, verify, trash)
		} else {
			rt.noteMu.Lock()
			if err = verify(); err == nil {
				err = trash()
			}
			rt.noteMu.Unlock()
		}
		if errors.Is(err, ErrNotebookRootMismatch) {
			return nil, &rpcError{Code: errCodeNotebookRootMismatch, Message: err.Error()}
		}
		if errors.Is(err, os.ErrNotExist) {
			return map[string]any{"ok": true, "trashed": false}, nil
		}
		if errors.Is(err, ErrNoteConflict) {
			files.LogWarnf("plugin trash skipped (changed): plugin=%s path=%s", rt.manifest.ID, abs)
			return nil, &rpcError{Code: -32006, Message: err.Error()}
		}
		if err != nil {
			files.LogErrorf("plugin trash failed: plugin=%s path=%s err=%v", rt.manifest.ID, abs, err)
			return nil, &rpcError{Code: -32004, Message: err.Error()}
		}
		files.LogInfof("plugin trashed file: plugin=%s path=%s", rt.manifest.ID, abs)
		return map[string]any{"ok": true, "trashed": true}, nil

	case "host.notes.rename":
		if !rt.manifest.HasPermission(PermNotesWrite) {
			return nil, &rpcError{Code: -32001, Message: "missing permission: notes:write"}
		}
		var p struct {
			NotebookRoot         string  `json:"notebook_root"`
			FromPath             string  `json:"from_path"`
			ToPath               string  `json:"to_path"`
			ExpectedRevision     *string `json:"expected_revision"`
			ExpectedRootIdentity string  `json:"expected_root_identity"`
			UpdateBacklinks      *bool   `json:"update_backlinks"`
			RelocateAssets       *bool   `json:"relocate_assets"`
			MkdirParents         bool    `json:"mkdir_parents"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		expectedRootID, rerr := parseExpectedRootIdentityParam(p.ExpectedRootIdentity)
		if rerr != nil {
			return nil, rerr
		}
		rootPath, fromCleanRel, err := rt.notebookNotePath(p.NotebookRoot, p.FromPath)
		if err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		toRootPath, toCleanRel, err := rt.notebookNotePath(p.NotebookRoot, p.ToPath)
		if err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		if filepath.Clean(rootPath) != filepath.Clean(toRootPath) {
			return nil, &rpcError{Code: -32602, Message: "from_path and to_path must belong to the same notebook"}
		}
		root, err := os.OpenRoot(rootPath)
		if err != nil {
			return nil, &rpcError{Code: -32004, Message: err.Error()}
		}
		defer root.Close()
		if rerr := verifyRootExpectedIdentity(root, expectedRootID); rerr != nil {
			return nil, rerr
		}
		fromSlash := filepath.ToSlash(fromCleanRel)
		toSlash := filepath.ToSlash(toCleanRel)
		if fromCleanRel == toCleanRel {
			f, _, ferr := openPluginFile(root, fromCleanRel)
			if ferr != nil {
				return nil, &rpcError{Code: -32004, Message: ferr.Error()}
			}
			_ = f.Close()
			return map[string]any{
				"ok":                      true,
				"changed":                 false,
				"from_path":               fromSlash,
				"to_path":                 toSlash,
				"updated_backlinks":       []string{},
				"skipped_dirty_backlinks": []string{},
				"relocated_assets":        0,
			}, nil
		}

		updateBacklinks := true
		if p.UpdateBacklinks != nil {
			updateBacklinks = *p.UpdateBacklinks
		}
		relocateAssets := true
		if p.RelocateAssets != nil {
			relocateAssets = *p.RelocateAssets
		}
		var expectedRev *string
		if p.ExpectedRevision != nil {
			normRev := strings.ToLower(strings.TrimSpace(*p.ExpectedRevision))
			expectedRev = &normRev
		}

		oldAbs := filepath.Join(rootPath, fromCleanRel)
		newAbs := filepath.Join(rootPath, toCleanRel)

		var (
			verifiedFromDir    *os.Root
			verifiedFromOpened []*os.Root
			verifiedFromBase   string
			verifiedFromInfo   os.FileInfo
		)
		closeVerifiedFrom := func() {
			for i := len(verifiedFromOpened) - 1; i >= 0; i-- {
				_ = verifiedFromOpened[i].Close()
			}
			verifiedFromOpened = nil
			verifiedFromDir = nil
		}
		defer closeVerifiedFrom()

		verify := func() error {
			closeVerifiedFrom()
			if rt.closed.Load() {
				return errors.New("plugin is stopping")
			}
			if expectedRootID != "" {
				if matched, _ := files.RootMatchesIdentity(root, expectedRootID); !matched {
					return ErrNotebookRootMismatch
				}
			}
			if _, err := rt.resolveNotebookRoot(rootPath); err != nil {
				return err
			}
			fromDirRoot, fromOpened, fromBase, err := openVerifiedRelParentInRoot(root, fromCleanRel)
			if err != nil {
				return err
			}
			verifiedFromDir = fromDirRoot
			verifiedFromOpened = fromOpened
			verifiedFromBase = fromBase

			f, info, err := openPluginFile(fromDirRoot, fromBase)
			if err != nil {
				return err
			}
			if expectedRev != nil {
				if info.Size() > maxPluginNote {
					_ = f.Close()
					return fmt.Errorf("file exceeds maximum size (%d bytes)", maxPluginNote)
				}
				b, rerr := io.ReadAll(io.LimitReader(f, maxPluginNote+1))
				_ = f.Close()
				if rerr != nil {
					return rerr
				}
				if int64(len(b)) > maxPluginNote {
					return fmt.Errorf("file exceeds maximum size (%d bytes)", maxPluginNote)
				}
				if noteRevision(b) != *expectedRev {
					return ErrNoteConflict
				}
			} else {
				_ = f.Close()
			}
			verifiedFromInfo = info

			toDirRoot, toOpened, toBase, parentExists, err := inspectDestParentInRoot(root, toCleanRel, p.MkdirParents)
			if err != nil {
				return err
			}
			defer func() {
				for i := len(toOpened) - 1; i >= 0; i-- {
					_ = toOpened[i].Close()
				}
			}()
			if parentExists {
				if dstInfo, lerr := toDirRoot.Lstat(toBase); lerr == nil {
					if !os.SameFile(verifiedFromInfo, dstInfo) || !strings.EqualFold(fromCleanRel, toCleanRel) {
						return fmt.Errorf("%w: destination note already exists", ErrNoteConflict)
					}
					if verifiedFromBase == toBase {
						return errors.New("cannot change parent directory case with host.notes.rename")
					}
				} else if !errors.Is(lerr, os.ErrNotExist) {
					return lerr
				}
			}
			return nil
		}

		rename := func() error {
			toDirRoot, toOpened, toBase, err := openOrCreateVerifiedRelParentInRoot(root, toCleanRel, p.MkdirParents)
			if err != nil {
				return err
			}
			defer func() {
				for i := len(toOpened) - 1; i >= 0; i-- {
					_ = toOpened[i].Close()
				}
			}()
			info, err := verifiedFromDir.Lstat(verifiedFromBase)
			if err != nil {
				return err
			}
			if !os.SameFile(info, verifiedFromInfo) {
				return ErrNoteConflict
			}
			err = renamePluginEntryExclusive(verifiedFromDir, verifiedFromBase, toDirRoot, toBase, info, strings.EqualFold(fromCleanRel, toCleanRel))
			if errors.Is(err, os.ErrExist) {
				return fmt.Errorf("%w: destination note already exists: %v", ErrNoteConflict, err)
			}
			return err
		}

		req := NoteRenameRequest{
			PluginID:        rt.manifest.ID,
			NotebookRoot:    rootPath,
			OldAbs:          oldAbs,
			NewAbs:          newAbs,
			UpdateBacklinks: updateBacklinks,
			RelocateAssets:  relocateAssets,
			Verify:          verify,
			Rename:          rename,
		}
		var renameRes NoteRenameResult
		if rt.cfg.ApplyNoteRename != nil {
			renameRes, err = rt.cfg.ApplyNoteRename(req)
		} else {
			rt.noteMu.Lock()
			renameRes, err = runHeadlessNoteRename(req)
			rt.noteMu.Unlock()
		}
		if errors.Is(err, ErrNotebookRootMismatch) {
			return nil, &rpcError{Code: errCodeNotebookRootMismatch, Message: err.Error()}
		}
		if errors.Is(err, ErrNoteConflict) {
			files.LogWarnf("plugin rename skipped (conflict): plugin=%s from=%s to=%s err=%v", rt.manifest.ID, oldAbs, newAbs, err)
			return nil, &rpcError{Code: -32006, Message: err.Error()}
		}
		if err != nil {
			files.LogErrorf("plugin rename failed: plugin=%s from=%s to=%s err=%v", rt.manifest.ID, oldAbs, newAbs, err)
			return nil, &rpcError{Code: -32004, Message: err.Error()}
		}
		files.LogInfof("plugin note renamed: plugin=%s from=%s to=%s backlinks=%d skipped_dirty=%d assets=%d",
			rt.manifest.ID, oldAbs, newAbs, len(renameRes.UpdatedBacklinks), len(renameRes.SkippedDirtyBacklinks), renameRes.RelocatedAssets)
		if rt.cfg.OnNoteRenamed != nil {
			rt.cfg.OnNoteRenamed(rt.manifest.ID, rootPath, oldAbs, newAbs, renameRes.UpdatedBacklinks, renameRes.RewrittenAbsPaths)
		}
		updated := renameRes.UpdatedBacklinks
		if updated == nil {
			updated = []string{}
		}
		skipped := renameRes.SkippedDirtyBacklinks
		if skipped == nil {
			skipped = []string{}
		}
		return map[string]any{
			"ok":                      true,
			"changed":                 true,
			"from_path":               fromSlash,
			"to_path":                 toSlash,
			"updated_backlinks":       updated,
			"skipped_dirty_backlinks": skipped,
			"relocated_assets":        renameRes.RelocatedAssets,
		}, nil

	case "host.notes.open":
		if !rt.manifest.HasPermission(PermNotesRead) {
			return nil, &rpcError{Code: -32001, Message: "missing permission: notes:read"}
		}
		var p struct {
			NotebookRoot string `json:"notebook_root"`
			Path         string `json:"path"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		rootPath, cleanRel, err := rt.notebookNotePath(p.NotebookRoot, p.Path)
		if err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		root, err := os.OpenRoot(rootPath)
		if err != nil {
			return nil, &rpcError{Code: -32004, Message: err.Error()}
		}
		defer root.Close()
		if err := checkPluginParents(root, cleanRel); err != nil {
			return nil, &rpcError{Code: -32004, Message: err.Error()}
		}
		info, err := root.Lstat(cleanRel)
		if err != nil {
			return nil, &rpcError{Code: -32004, Message: err.Error()}
		}
		if !info.Mode().IsRegular() {
			return nil, &rpcError{Code: -32004, Message: "target note must be a regular file"}
		}
		if rt.cfg.OpenNote == nil {
			return nil, &rpcError{Code: -32005, Message: "host note open unavailable"}
		}
		rootInfo, err := root.Stat(".")
		if err != nil {
			return nil, &rpcError{Code: -32004, Message: err.Error()}
		}
		content, err := readPluginFile(root, cleanRel, maxPluginNote)
		if err != nil {
			return nil, &rpcError{Code: -32004, Message: err.Error()}
		}
		if err := rt.cfg.OpenNote(rootPath, filepath.ToSlash(cleanRel), rootInfo, content); err != nil {
			return nil, &rpcError{Code: -32004, Message: err.Error()}
		}
		return map[string]any{"ok": true, "path": filepath.ToSlash(cleanRel)}, nil

	case "host.log":
		var p struct {
			Entries []struct {
				Level        string `json:"level"`
				Event        string `json:"event"`
				NotebookRoot string `json:"notebook_root"`
				Path         string `json:"path"`
				Protocol     string `json:"protocol"`
				Detail       string `json:"detail"`
			} `json:"entries"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		if len(p.Entries) > maxPluginLogEntries {
			p.Entries = p.Entries[:maxPluginLogEntries]
		}
		for _, e := range p.Entries {
			// Notebook-relative paths are logged as absolute paths so their masked
			// tags match the host's own note lines in block.log.
			target := pluginLogField(e.Path)
			if target != "" {
				if rootPath, cleanRel, err := rt.notebookFilePath(e.NotebookRoot, e.Path, false); err == nil {
					target = filepath.Join(rootPath, cleanRel)
				}
			}
			event := pluginLogField(e.Event)
			proto := pluginLogField(e.Protocol)
			detail := pluginLogField(e.Detail)
			switch strings.ToLower(strings.TrimSpace(e.Level)) {
			case "error":
				files.LogErrorf("plugin %s: event=%s protocol=%s path=%s detail=%s", rt.manifest.ID, event, proto, target, detail)
			case "warn", "warning":
				files.LogWarnf("plugin %s: event=%s protocol=%s path=%s detail=%s", rt.manifest.ID, event, proto, target, detail)
			default:
				files.LogInfof("plugin %s: event=%s protocol=%s path=%s detail=%s", rt.manifest.ID, event, proto, target, detail)
			}
		}
		return map[string]any{"ok": true}, nil

	case "host.action.progress":
		var p struct {
			Channel  string   `json:"channel,omitempty"`
			Progress *float64 `json:"progress,omitempty"`
			Done     int      `json:"done,omitempty"`
			Total    int      `json:"total,omitempty"`
			Label    string   `json:"label,omitempty"`
			Tone     string   `json:"tone,omitempty"`
			Running  *bool    `json:"running,omitempty"`
		}
		if len(params) > 0 {
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, &rpcError{Code: -32602, Message: "invalid host.action.progress params"}
			}
		}
		ch := strings.TrimSpace(p.Channel)
		if ch != "" {
			if err := validateProgressChannel("channel", ch); err != nil {
				return nil, &rpcError{Code: -32602, Message: err.Error()}
			}
		}
		tone := strings.ToLower(strings.TrimSpace(p.Tone))
		if err := validateStatusTone("tone", tone); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		lbl := strings.TrimSpace(p.Label)
		if runes := []rune(lbl); len(runes) > 32 {
			lbl = string(runes[:32])
		}
		ap := ActionProgress{
			Channel: ch,
			Label:   lbl,
			Tone:    tone,
		}
		if p.Total > 0 {
			ap.Total = p.Total
			ap.Done = min(max(p.Done, 0), p.Total)
		} else if p.Progress != nil {
			v := *p.Progress
			if !(v >= 0 && v <= 1) {
				// Reject NaN, Inf, or out-of-range ratios instead of clamping bogus values.
				return map[string]any{"ok": false}, nil
			}
			ap.HasProgress = true
			ap.Progress = v
		}
		if p.Running != nil {
			ap.Running = *p.Running
		} else if ch != "" {
			terminal := tone == "success" || tone == "danger" || tone == "error" || tone == "warning" || tone == "warn" ||
				(ap.HasProgress && ap.Progress >= 1) || (ap.Total > 0 && ap.Done >= ap.Total)
			ap.Running = !terminal
		}
		// Ignore empty or malformed payloads (e.g. {}, null, done without total) so they
		// never overwrite valid in-flight progress.
		if ap.Total == 0 && !ap.HasProgress && ap.Label == "" && ap.Channel == "" {
			return map[string]any{"ok": false}, nil
		}
		if rt.cfg.OnActionProgress != nil {
			rt.cfg.OnActionProgress(rt, ap)
		}
		return map[string]any{"ok": true}, nil

	case "host.perf.snapshot":
		if !rt.manifest.HasPermission(PermNotesRead) {
			return nil, &rpcError{Code: -32001, Message: "missing permission: notes:read"}
		}
		if rt.cfg.GetPerfSnapshot == nil {
			return nil, &rpcError{Code: -32005, Message: "host performance metrics unavailable"}
		}
		var p struct {
			RefreshDisk bool `json:"refresh_disk"`
		}
		if len(params) > 0 {
			_ = json.Unmarshal(params, &p)
		}
		snap, err := rt.cfg.GetPerfSnapshot(p.RefreshDisk)
		if err != nil {
			return nil, &rpcError{Code: -32005, Message: err.Error()}
		}
		return snap, nil

	case "host.fs.list_grants",
		"host.fs.stat",
		"host.fs.list",
		"host.fs.read",
		"host.fs.write",
		"host.fs.save_download",
		"host.fs.mkdir",
		"host.fs.delete",
		"host.fs.delete_data",
		"host.fs.rename",
		"host.fs.copy",
		"host.fs.atomic_swap",
		"host.fs.create_asset_url":
		return rt.dispatchFSHostMethod(method, params, action)

	case "host.crypto.hash",
		"host.crypto.hmac",
		"host.crypto.random_bytes",
		"host.crypto.random_uuid",
		"host.crypto.derive_key",
		"host.crypto.encrypt",
		"host.crypto.decrypt":
		return rt.dispatchCryptoHostMethod(method, params)

	case "host.http.request":
		return rt.dispatchHTTPHostMethod(params)

	case "host.exec.run":
		return rt.dispatchExecHostMethod(params)

	case "host.scheduler.register", "host.scheduler.unregister", "host.scheduler.list":
		return rt.dispatchSchedulerHostMethod(method, params)

	case "host.ai.status", "host.ai.complete", "host.ai.open_with_prompt":
		return rt.dispatchAIHostMethod(method, params, reqID, rt.sendHostNotification)

	default:
		if rt.cfg.ContribHost != nil {
			if res, rerr, ok := rt.cfg.ContribHost(rt, method, params, action); ok {
				return res, rerr
			}
		}
		return nil, &rpcError{Code: -32601, Message: "unknown host method: " + method}
	}
}

// pluginStorageLocks serializes state.json access per data directory, so an
// old runtime still finishing a request cannot overwrite what its replacement
// wrote after a disable/enable or restart.
var pluginStorageLocks sync.Map // cleaned DataDir -> *sync.Mutex

func (rt *Runtime) storageLock() *sync.Mutex {
	mu, _ := pluginStorageLocks.LoadOrStore(filepath.Clean(rt.cfg.DataDir), &sync.Mutex{})
	return mu.(*sync.Mutex)
}

func (rt *Runtime) loadStorageMap() (map[string]json.RawMessage, error) {
	mu := rt.storageLock()
	mu.Lock()
	defer mu.Unlock()
	cached, err := rt.readStorageMapCachedLocked()
	if err != nil {
		return nil, err
	}
	out := make(map[string]json.RawMessage, len(cached))
	for k, v := range cached {
		out[k] = v
	}
	return out, nil
}

func (rt *Runtime) loadStorageKey(key string) (json.RawMessage, bool, error) {
	mu := rt.storageLock()
	mu.Lock()
	defer mu.Unlock()
	cached, err := rt.readStorageMapCachedLocked()
	if err != nil {
		return nil, false, err
	}
	val, ok := cached[key]
	return val, ok, nil
}

// readStorageMapCachedLocked returns the cached state.json map when size and
// modtime are unchanged, avoiding repeated disk reads and full JSON parses
// during plugin initialization. Caller must hold rt.storageLock().
func (rt *Runtime) readStorageMapCachedLocked() (map[string]json.RawMessage, error) {
	st, err := rt.dataRoot.Stat("state.json")
	if errors.Is(err, os.ErrNotExist) {
		rt.storageCache = map[string]json.RawMessage{}
		rt.storageModTime = time.Time{}
		rt.storageSize = -1
		rt.storageValid = true
		return rt.storageCache, nil
	}
	if err != nil {
		return nil, err
	}
	if rt.storageValid && rt.storageSize == st.Size() && rt.storageModTime.Equal(st.ModTime()) {
		return rt.storageCache, nil
	}
	out, err := rt.readStorageMap()
	if err != nil {
		return nil, err
	}
	rt.storageCache = out
	rt.storageModTime = st.ModTime()
	rt.storageSize = st.Size()
	rt.storageValid = true
	return rt.storageCache, nil
}

// readStorageMap keeps every value as raw JSON so numbers such as 64-bit
// cursors round-trip exactly instead of passing through float64.
func (rt *Runtime) readStorageMap() (map[string]json.RawMessage, error) {
	b, err := readPluginFile(rt.dataRoot, "state.json", maxPluginStorage)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]json.RawMessage{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	if out == nil {
		return map[string]json.RawMessage{}, nil
	}
	return out, nil
}

func (rt *Runtime) setStorageKey(key string, val json.RawMessage) error {
	return rt.setStorageValues(map[string]json.RawMessage{key: val})
}

func (rt *Runtime) setStorageValues(values map[string]json.RawMessage) error {
	mu := rt.storageLock()
	mu.Lock()
	defer mu.Unlock()
	base, err := rt.readStorageMapCachedLocked()
	if err != nil {
		return err
	}
	cur := make(map[string]json.RawMessage, len(base)+len(values))
	for k, v := range base {
		cur[k] = v
	}
	for key, val := range values {
		if len(val) == 0 {
			val = json.RawMessage("null")
		}
		cur[key] = val
	}
	// Compact JSON: indentation grows quadratically with nesting depth and
	// would allocate far past the limit before the size check below.
	raw, err := json.Marshal(cur)
	if err != nil {
		return err
	}
	if len(raw) > maxPluginStorage {
		return errors.New("plugin storage exceeds size limit")
	}
	if err := files.WriteNoteAt(rt.dataRoot, "state.json", string(raw)); err != nil {
		rt.storageValid = false
		return err
	}
	if st, statErr := rt.dataRoot.Stat("state.json"); statErr == nil {
		rt.storageCache = cur
		rt.storageModTime = st.ModTime()
		rt.storageSize = st.Size()
		rt.storageValid = true
	} else {
		rt.storageValid = false
	}
	return nil
}

type NoteMeta struct {
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	ModTime string `json:"mod_time"`
}

func (rt *Runtime) listNotebookNotes(requestedRoot string) ([]NoteMeta, error) {
	var nbRoot string
	if strings.TrimSpace(requestedRoot) == "" {
		nbRoot = rt.notebookRoot()
		if nbRoot == "" {
			return []NoteMeta{}, nil
		}
	} else {
		var err error
		nbRoot, err = rt.resolveNotebookRoot(requestedRoot)
		if err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(nbRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	list := []NoteMeta{}
	err = fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.HasPrefix(entry.Name(), ".") && path != "." {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() || !files.IsMarkdown(entry.Name()) {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		list = append(list, NoteMeta{
			Path:    path,
			Size:    info.Size(),
			ModTime: info.ModTime().UTC().Format(time.RFC3339),
		})
		return nil
	})
	return list, err
}

func noteRevision(data []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func writePluginNote(root *os.Root, rel, content string, expected *string) (bool, error) {
	if !utf8.ValidString(content) {
		return false, errors.New("note content must be valid UTF-8")
	}
	if len(content) > maxPluginNote {
		return false, fmt.Errorf("note exceeds maximum size (%d bytes)", maxPluginNote)
	}
	prior, err := readPluginFile(root, rel, maxPluginNote)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	exists := err == nil
	if exists && !utf8.Valid(prior) {
		return false, errors.New("note file is not valid UTF-8")
	}
	if exists && bytes.Equal(prior, []byte(content)) {
		return false, nil
	}
	if expected != nil && ((!exists && *expected != "") || (exists && *expected != noteRevision(prior))) {
		return false, ErrNoteConflict
	}
	return files.WriteNoteConditionalAt(root, rel, content, expected, ErrNoteConflict)
}

func parseExpectedRootIdentityParam(raw string) (string, *rpcError) {
	if raw == "" {
		return "", nil
	}
	if _, _, ok := files.ParseRootIdentity(raw); !ok {
		return "", &rpcError{Code: -32602, Message: "invalid expected_root_identity"}
	}
	return raw, nil
}

func verifyRootExpectedIdentity(root *os.Root, expected string) *rpcError {
	if expected == "" {
		return nil
	}
	matched, valid := files.RootMatchesIdentity(root, expected)
	if !valid {
		return &rpcError{Code: -32602, Message: "invalid expected_root_identity"}
	}
	if !matched {
		return &rpcError{Code: errCodeNotebookRootMismatch, Message: ErrNotebookRootMismatch.Error()}
	}
	return nil
}

func checkRegisteredNotebookRootIdentity(rt *Runtime, requestedRoot, expected string) *rpcError {
	if expected == "" {
		return nil
	}
	regRoot, err := rt.resolveNotebookRoot(requestedRoot)
	if err != nil {
		return &rpcError{Code: -32003, Message: err.Error()}
	}
	nbRoot, err := os.OpenRoot(regRoot)
	if err != nil {
		return &rpcError{Code: -32004, Message: err.Error()}
	}
	defer nbRoot.Close()
	return verifyRootExpectedIdentity(nbRoot, expected)
}

func openVerifiedRelParentInRoot(root *os.Root, cleanRel string) (*os.Root, []*os.Root, string, error) {
	dir := filepath.Dir(cleanRel)
	base := filepath.Base(cleanRel)
	if base == "" || base == "." || base == ".." {
		return nil, nil, "", os.ErrInvalid
	}
	if dir == "." || dir == "" {
		return root, nil, base, nil
	}
	segs := strings.Split(filepath.ToSlash(dir), "/")
	opened := make([]*os.Root, 0, len(segs))
	cur := root
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			for i := len(opened) - 1; i >= 0; i-- {
				_ = opened[i].Close()
			}
			return nil, nil, "", os.ErrInvalid
		}
		info, err := cur.Lstat(seg)
		if err != nil || files.IsSymlinkOrReparseInfo(info) || !info.IsDir() {
			for i := len(opened) - 1; i >= 0; i-- {
				_ = opened[i].Close()
			}
			if err != nil {
				return nil, nil, "", err
			}
			return nil, nil, "", errors.New("plugin file parent must be a directory")
		}
		next, err := cur.OpenRoot(seg)
		if err != nil {
			for i := len(opened) - 1; i >= 0; i-- {
				_ = opened[i].Close()
			}
			return nil, nil, "", err
		}
		subInfo, sErr := next.Stat(".")
		if sErr != nil || files.IsSymlinkOrReparseInfo(subInfo) || !subInfo.IsDir() || !os.SameFile(info, subInfo) {
			_ = next.Close()
			for i := len(opened) - 1; i >= 0; i-- {
				_ = opened[i].Close()
			}
			if sErr != nil {
				return nil, nil, "", sErr
			}
			return nil, nil, "", errors.New("plugin file parent identity changed while opening")
		}
		opened = append(opened, next)
		cur = next
	}
	return cur, opened, base, nil
}

func inspectDestParentInRoot(root *os.Root, cleanRel string, allowMissing bool) (*os.Root, []*os.Root, string, bool, error) {
	dir := filepath.Dir(cleanRel)
	base := filepath.Base(cleanRel)
	if base == "" || base == "." || base == ".." {
		return nil, nil, "", false, os.ErrInvalid
	}
	if dir == "." || dir == "" {
		return root, nil, base, true, nil
	}
	segs := strings.Split(filepath.ToSlash(dir), "/")
	opened := make([]*os.Root, 0, len(segs))
	closeAll := func() {
		for i := len(opened) - 1; i >= 0; i-- {
			_ = opened[i].Close()
		}
	}
	cur := root
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			closeAll()
			return nil, nil, "", false, os.ErrInvalid
		}
		info, err := cur.Lstat(seg)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) && allowMissing {
				closeAll()
				return nil, nil, base, false, nil
			}
			closeAll()
			return nil, nil, "", false, err
		}
		if files.IsSymlinkOrReparseInfo(info) || !info.IsDir() {
			closeAll()
			return nil, nil, "", false, errors.New("plugin file parent must be a directory")
		}
		next, err := cur.OpenRoot(seg)
		if err != nil {
			closeAll()
			return nil, nil, "", false, err
		}
		subInfo, sErr := next.Stat(".")
		if sErr != nil || files.IsSymlinkOrReparseInfo(subInfo) || !subInfo.IsDir() || !os.SameFile(info, subInfo) {
			_ = next.Close()
			closeAll()
			if sErr != nil {
				return nil, nil, "", false, sErr
			}
			return nil, nil, "", false, errors.New("plugin file parent identity changed while opening")
		}
		opened = append(opened, next)
		cur = next
	}
	return cur, opened, base, true, nil
}

func openOrCreateVerifiedRelParentInRoot(root *os.Root, cleanRel string, mkdirParents bool) (*os.Root, []*os.Root, string, error) {
	if !mkdirParents {
		return openVerifiedRelParentInRoot(root, cleanRel)
	}
	dir := filepath.Dir(cleanRel)
	base := filepath.Base(cleanRel)
	if base == "" || base == "." || base == ".." {
		return nil, nil, "", os.ErrInvalid
	}
	if dir == "." || dir == "" {
		return root, nil, base, nil
	}
	segs := strings.Split(filepath.ToSlash(dir), "/")
	opened := make([]*os.Root, 0, len(segs))
	closeAll := func() {
		for i := len(opened) - 1; i >= 0; i-- {
			_ = opened[i].Close()
		}
	}
	cur := root
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			closeAll()
			return nil, nil, "", os.ErrInvalid
		}
		info, err := cur.Lstat(seg)
		if errors.Is(err, os.ErrNotExist) {
			if merr := cur.Mkdir(seg, 0o755); merr != nil && !errors.Is(merr, os.ErrExist) {
				closeAll()
				return nil, nil, "", merr
			}
			info, err = cur.Lstat(seg)
		}
		if err != nil || files.IsSymlinkOrReparseInfo(info) || !info.IsDir() {
			closeAll()
			if err != nil {
				return nil, nil, "", err
			}
			return nil, nil, "", errors.New("plugin file parent must be a directory")
		}
		next, err := cur.OpenRoot(seg)
		if err != nil {
			closeAll()
			return nil, nil, "", err
		}
		subInfo, sErr := next.Stat(".")
		if sErr != nil || files.IsSymlinkOrReparseInfo(subInfo) || !subInfo.IsDir() || !os.SameFile(info, subInfo) {
			_ = next.Close()
			closeAll()
			if sErr != nil {
				return nil, nil, "", sErr
			}
			return nil, nil, "", errors.New("plugin file parent identity changed while opening")
		}
		opened = append(opened, next)
		cur = next
	}
	return cur, opened, base, nil
}

func renamePluginEntryExclusive(fromDir *os.Root, from string, toDir *os.Root, to string, source os.FileInfo, caseOnly bool) error {
	if !caseOnly || from == to {
		return files.RenameLeafExclusive(fromDir, from, toDir, to)
	}
	dst, err := toDir.Lstat(to)
	if errors.Is(err, os.ErrNotExist) {
		return files.RenameLeafExclusive(fromDir, from, toDir, to)
	}
	if err != nil {
		return err
	}
	if !os.SameFile(source, dst) {
		return os.ErrExist
	}
	fromParent, err := fromDir.Stat(".")
	if err != nil {
		return err
	}
	toParent, err := toDir.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(fromParent, toParent) {
		return os.ErrExist
	}

	// The same entry occupies both spellings on a case-insensitive volume.
	// A concurrent writer can claim either name while it is staged.
	for range 16 {
		tmp := ".block-rename-" + randomHex(8) + ".tmp"
		err := files.RenameLeafExclusive(fromDir, from, fromDir, tmp)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := files.RenameLeafExclusive(fromDir, tmp, toDir, to); err != nil {
			if rollbackErr := files.RenameLeafExclusive(fromDir, tmp, fromDir, from); rollbackErr != nil {
				return fmt.Errorf("%w: rollback failed (%v), original kept as %s", err, rollbackErr, tmp)
			}
			return err
		}
		return nil
	}
	return errors.New("could not allocate temporary rename path")
}

func runHeadlessNoteRename(req NoteRenameRequest) (NoteRenameResult, error) {
	if err := req.Verify(); err != nil {
		return NoteRenameResult{}, err
	}
	if err := req.Rename(); err != nil {
		return NoteRenameResult{}, err
	}
	res := NoteRenameResult{
		UpdatedBacklinks:      []string{},
		SkippedDirtyBacklinks: []string{},
	}
	rewrittenSet := make(map[string]bool)
	cleanOld := filepath.Clean(req.OldAbs)
	cleanNew := filepath.Clean(req.NewAbs)
	if req.RelocateAssets && filepath.Dir(cleanOld) != filepath.Dir(cleanNew) {
		assetReloc := files.RelocateMovedAssets([]files.MovedPath{{
			OldPath: cleanOld,
			NewPath: cleanNew,
			IsDir:   false,
		}}, []string{req.NotebookRoot}, "assets")
		res.RelocatedAssets = assetReloc.RelocatedCount
		for p := range assetReloc.RewrittenNotes {
			rewrittenSet[filepath.Clean(p)] = true
		}
	}
	if req.UpdateBacklinks {
		backlinks := files.RelocateNoteBacklinks(files.RelocateNoteBacklinksOptions{
			NotebookRoot: req.NotebookRoot,
			OldAbs:       cleanOld,
			NewAbs:       cleanNew,
		})
		res.UpdatedBacklinks = backlinks.UpdatedPaths
		res.SkippedDirtyBacklinks = backlinks.SkippedDirty
		for p := range backlinks.RewrittenNotes {
			rewrittenSet[filepath.Clean(p)] = true
		}
	}
	if len(rewrittenSet) > 0 {
		res.RewrittenAbsPaths = make([]string, 0, len(rewrittenSet))
		for p := range rewrittenSet {
			res.RewrittenAbsPaths = append(res.RewrittenAbsPaths, p)
		}
		slices.Sort(res.RewrittenAbsPaths)
	}
	return res, nil
}

func checkPluginParents(root *os.Root, name string) error {
	dir := filepath.Dir(name)
	if dir == "." {
		return nil
	}
	parent := ""
	for part := range strings.SplitSeq(dir, string(filepath.Separator)) {
		parent = filepath.Join(parent, part)
		info, err := root.Lstat(parent)
		if err != nil {
			return err
		}
		if files.IsSymlinkOrReparseInfo(info) || !info.IsDir() {
			return errors.New("plugin file parent must be a directory")
		}
	}
	return nil
}

func openPluginFile(root *os.Root, name string) (*os.File, os.FileInfo, error) {
	if err := checkPluginParents(root, name); err != nil {
		return nil, nil, err
	}
	info, err := root.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if files.IsSymlinkOrReparseInfo(info) || !info.Mode().IsRegular() {
		return nil, nil, errors.New("plugin file must be a regular file")
	}
	// Each page reopens its source. A concurrent replacement with a FIFO
	// must not block the session before we can compare file identities.
	file, actual, err := files.OpenRootRegularNonBlockNoFollow(root, name)
	if err != nil {
		return nil, nil, err
	}
	if !os.SameFile(info, actual) {
		file.Close()
		return nil, nil, errors.New("plugin file changed while opening")
	}
	return file, actual, nil
}

func readPluginFile(root *os.Root, name string, limit int64) ([]byte, error) {
	file, info, err := openPluginFile(root, name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if info.Size() > limit {
		return nil, fmt.Errorf("plugin file exceeds size limit (%d > %d bytes)", info.Size(), limit)
	}
	return readLimited(file, limit)
}

func readLimited(reader io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("plugin data exceeds size limit (> %d bytes)", limit)
	}
	return data, nil
}

// pluginLogField flattens one plugin-supplied log value to a short single line.
func pluginLogField(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > maxPluginLogField {
		cut := maxPluginLogField
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut] + "…"
	}
	return s
}

func (rt *Runtime) notebookNotePath(requestedRoot, rel string) (string, string, error) {
	return rt.notebookFilePath(requestedRoot, rel, true)
}

// notebookFilePath validates a visible file inside a registered notebook;
// markdownOnly restricts it to supported note extensions.
func (rt *Runtime) notebookFilePath(requestedRoot, rel string, markdownOnly bool) (string, string, error) {
	if strings.TrimSpace(rel) == "" {
		return "", "", errors.New("note path is empty")
	}
	rootAbs, err := rt.resolveNotebookRoot(requestedRoot)
	if err != nil {
		return "", "", err
	}
	cleaned := filepath.Clean(filepath.FromSlash(rel))
	if !filepath.IsLocal(cleaned) || strings.Contains(cleaned, ":") || (markdownOnly && !files.IsMarkdown(cleaned)) {
		return "", "", fmt.Errorf("path %q escapes notebook root", rel)
	}
	for part := range strings.SplitSeq(cleaned, string(filepath.Separator)) {
		if strings.HasPrefix(part, ".") {
			return "", "", errors.New("plugin notes must be visible Markdown files")
		}
	}
	return rootAbs, cleaned, nil
}

// AttachHeadlessCheckHost attaches a headless ContribHost handler suitable for
// CLI validators (such as cmd/block-plugin-check) that exercise plugin
// lifecycles without a live GUI Supervisor. It enforces manifest permissions
// strictly and returns safe no-op or cancelled responses for legitimate UI,
// contribution, workspace, and system methods while still rejecting unknown
// methods with -32601.
func AttachHeadlessCheckHost(cfg *HostConfig) {
	if cfg == nil {
		return
	}
	var (
		mu         sync.Mutex
		backdrop   EditorBackdropState
		themeState ThemeSkinState
		stageOpen  bool
	)
	cfg.ContribHost = func(rt *Runtime, method string, params json.RawMessage, _ *systemAction) (any, *rpcError, bool) {
		m := rt.manifest
		switch method {
		case "host.commands.list", "host.commands.execute":
			res, err := (*Supervisor)(nil).dispatchCommandMethod(rt, method, params, nil)
			return res, err, true
		case "host.mindmap.selection", "host.mindmap.select", "host.mindmap.layout":
			res, err := (*Supervisor)(nil).dispatchMindMapMethod(rt, method, params, nil)
			return res, err, true
		case "host.titlebar.set_button":
			if !m.HasPermission(PermUITitlebar) {
				return nil, missingPerm(PermUITitlebar), true
			}
			return map[string]any{"ok": true}, nil, true

		case "host.menubar.set":
			if !m.HasPermission(PermUIMenubar) {
				return nil, missingPerm(PermUIMenubar), true
			}
			return map[string]any{"ok": true}, nil, true

		case "host.status.set":
			if !m.HasPermission(PermUIStatus) {
				return nil, missingPerm(PermUIStatus), true
			}
			return map[string]any{"ok": true}, nil, true

		case "host.ui.toast":
			var p struct {
				Message string `json:"message"`
			}
			if len(params) > 0 {
				if err := json.Unmarshal(params, &p); err != nil {
					return nil, rpcErr(-32602, "invalid params: "+err.Error()), true
				}
			}
			if strings.TrimSpace(p.Message) == "" {
				return nil, rpcErr(-32602, "message is required"), true
			}
			return map[string]any{"ok": true}, nil, true

		case "host.ui.set_background_error", "host.ui.clear_background_error", "host.ui.open_settings", "host.ui.refresh":
			return map[string]any{"ok": true}, nil, true

		case "host.ui.open_dialog", "host.ui.close_dialog":
			if !m.HasPermission(PermUINotify) {
				return nil, missingPerm(PermUINotify), true
			}
			return map[string]any{"ok": true}, nil, true

		case "host.ui.open_panel", "host.ui.close_panel", "host.ui.toggle_panel":
			if !m.HasPermission(PermUIPanels) {
				return nil, missingPerm(PermUIPanels), true
			}
			return map[string]any{"ok": true}, nil, true

		case "host.ui.backdrop":
			if !m.HasPermission(PermUIAppearance) {
				return nil, missingPerm(PermUIAppearance), true
			}
			mu.Lock()
			st := backdrop
			mu.Unlock()
			if st.ID == "" && m.Contributes != nil && len(m.Contributes.Backdrops) > 0 {
				base := m.Contributes.Backdrops[0]
				st = normalizeBackdropState(base, EditorBackdropState{ID: base.ID, Enabled: false, Contrast: base.Contrast, Scope: base.Scope, DarkGlow: base.DarkGlow})
			}
			return st, nil, true

		case "host.ui.set_backdrop":
			if !m.HasPermission(PermUIAppearance) {
				return nil, missingPerm(PermUIAppearance), true
			}
			if m.Contributes == nil || len(m.Contributes.Backdrops) == 0 {
				return nil, rpcErr(-32602, "manifest declares no backdrops"), true
			}
			var p struct {
				ID      string `json:"id"`
				Enabled *bool  `json:"enabled"`
			}
			if len(params) > 0 {
				if err := json.Unmarshal(params, &p); err != nil {
					return nil, rpcErr(-32602, "invalid params: "+err.Error()), true
				}
			}
			base := m.Contributes.Backdrops[0]
			if id := strings.TrimSpace(p.ID); id != "" {
				foundBase, ok := m.Contributes.backdropByID(id)
				if !ok {
					return nil, rpcErr(-32602, "unknown backdrop: "+p.ID), true
				}
				base = foundBase
			}
			enabled := true
			if p.Enabled != nil {
				enabled = *p.Enabled
			}
			next := normalizeBackdropState(base, EditorBackdropState{ID: base.ID, Enabled: enabled})
			mu.Lock()
			backdrop = next
			mu.Unlock()
			return next, nil, true

		case "host.ui.theme_skin_state":
			if !m.HasPermission(PermUIAppearance) {
				return nil, missingPerm(PermUIAppearance), true
			}
			mu.Lock()
			st := themeState
			mu.Unlock()
			if st.ID == "" && m.Contributes != nil && len(m.Contributes.Themes) > 0 {
				st.ID = m.Contributes.Themes[0].ID
			}
			st.UIVersion = skinUIVersion
			return st, nil, true

		case "host.ui.set_theme_skin":
			if !m.HasPermission(PermUIAppearance) {
				return nil, missingPerm(PermUIAppearance), true
			}
			if m.Contributes == nil || len(m.Contributes.Themes) == 0 {
				return nil, rpcErr(-32602, "manifest declares no themes"), true
			}
			var p struct {
				ID      string `json:"id"`
				Enabled *bool  `json:"enabled"`
			}
			if len(params) > 0 {
				if err := json.Unmarshal(params, &p); err != nil {
					return nil, rpcErr(-32602, "invalid params: "+err.Error()), true
				}
			}
			targetID := strings.TrimSpace(p.ID)
			if targetID == "" {
				targetID = m.Contributes.Themes[0].ID
			}
			enabled := true
			if p.Enabled != nil {
				enabled = *p.Enabled
			}
			next := ThemeSkinState{ID: targetID, Enabled: enabled}
			if enabled {
				next.SkinID = targetID
			}
			mu.Lock()
			themeState = next
			mu.Unlock()
			return next, nil, true

		case "host.stage.open", "host.stage.close", "host.stage.state", "host.stage.emit":
			if !m.HasPermission(PermUIAppearance) && !m.HasPermission(PermUICommands) && !m.HasPermission(PermUIPanels) {
				return nil, missingPerm(PermUIPanels), true
			}
			mu.Lock()
			switch method {
			case "host.stage.open":
				stageOpen = true
			case "host.stage.close":
				stageOpen = false
			case "host.stage.state":
				open := stageOpen
				mu.Unlock()
				return map[string]any{"open": open}, nil, true
			}
			mu.Unlock()
			return map[string]any{"ok": true}, nil, true

		case "host.sidebar.get_badges":
			if !m.HasPermission(PermUISidebar) {
				return nil, missingPerm(PermUISidebar), true
			}
			return map[string]any{"badges": map[string]any{}}, nil, true

		case "host.sidebar.set_badges":
			if !m.HasPermission(PermUISidebar) {
				return nil, missingPerm(PermUISidebar), true
			}
			return map[string]any{"ok": true, "count": 0}, nil, true

		case "host.sidebar.get_ignored_dirs":
			if !m.HasPermission(PermUISidebar) {
				return nil, missingPerm(PermUISidebar), true
			}
			return map[string]any{"dirs": []string{}}, nil, true

		case "host.sidebar.set_ignored_dirs":
			if !m.HasPermission(PermUISidebar) {
				return nil, missingPerm(PermUISidebar), true
			}
			return map[string]any{"ok": true}, nil, true

		case "host.sidebar.get_file_icons":
			if !m.HasPermission(PermUISidebar) {
				return nil, missingPerm(PermUISidebar), true
			}
			return map[string]any{
				"entries":       map[string]FileIconEntry{},
				"recent":        []string{},
				"notebook_root": rt.notebookRoot(),
				"prefs": map[string]bool{
					"picker":       true,
					"sync_tabs":    true,
					"context_menu": true,
				},
			}, nil, true

		case "host.sidebar.set_file_icons":
			if !m.HasPermission(PermUISidebar) {
				return nil, missingPerm(PermUISidebar), true
			}
			return map[string]any{"ok": true}, nil, true

		case "host.table.read", "host.table.edit":
			if !m.HasPermission(PermTableRead) {
				return nil, missingPerm(PermTableRead), true
			}
			if method == "host.table.edit" && !m.HasPermission(PermTableWrite) {
				return nil, missingPerm(PermTableWrite), true
			}
			return nil, rpcErr(-32005, "no active table"), true

		case "host.editor.selection":
			if !m.HasPermission(PermEditorRead) {
				return nil, missingPerm(PermEditorRead), true
			}
			return EditorSelection{Note: rt.cfg.ActiveNote, Text: "", HasFocus: false}, nil, true

		case "host.editor.insert":
			if !m.HasPermission(PermEditorEdit) {
				return nil, missingPerm(PermEditorEdit), true
			}
			var p struct {
				Text *string `json:"text"`
			}
			if len(params) > 0 {
				if err := json.Unmarshal(params, &p); err != nil {
					return nil, rpcErr(-32602, "invalid params: "+err.Error()), true
				}
			}
			if p.Text == nil {
				return nil, rpcErr(-32602, "host.editor.insert requires a string text"), true
			}
			return map[string]any{"ok": true}, nil, true

		case "host.workspace.open_file":
			if !m.HasPermission(PermNotesRead) && !m.HasPermission(PermSystemFS) {
				return nil, missingPerm(PermNotesRead), true
			}
			return map[string]any{"ok": true}, nil, true

		case "host.store.changelog":
			return map[string]any{"entries": []any{}}, nil, true

		case "host.system.capabilities":
			return map[string]any{"headless": true}, nil, true

		case "host.system.open_dialog":
			if !m.HasPermission(PermSystemDialogs) {
				return nil, missingPerm(PermSystemDialogs), true
			}
			return map[string]any{"cancelled": true, "paths": []string{}}, nil, true

		case "host.system.save_dialog":
			if !m.HasPermission(PermSystemDialogs) {
				return nil, missingPerm(PermSystemDialogs), true
			}
			return map[string]any{"cancelled": true, "path": ""}, nil, true

		case "host.system.open_file":
			if !m.HasPermission(PermSystemOpen) {
				return nil, missingPerm(PermSystemOpen), true
			}
			if !m.HasPermission(PermSystemFS) {
				return nil, missingPerm(PermSystemFS), true
			}
			return map[string]any{"ok": true}, nil, true

		case "host.system.notify", "host.system.open_url", "host.system.reveal", "host.system.trash", "host.system.badge":
			if reqPerm := systemMethods[method]; reqPerm != "" && !m.HasPermission(reqPerm) {
				return nil, missingPerm(reqPerm), true
			}
			return map[string]any{"ok": true}, nil, true

		case "host.clipboard.read":
			if !m.HasPermission(PermClipboardRead) {
				return nil, missingPerm(PermClipboardRead), true
			}
			return map[string]any{"ok": true, "text": "", "available_formats": []string{}}, nil, true

		case "host.clipboard.write":
			if !m.HasPermission(PermClipboardWrite) {
				return nil, missingPerm(PermClipboardWrite), true
			}
			return map[string]any{"ok": true, "formats": []string{}}, nil, true

		case "host.secrets.get":
			if !m.HasPermission(PermSystemSecrets) {
				return nil, missingPerm(PermSystemSecrets), true
			}
			return map[string]any{"found": false, "value": ""}, nil, true

		case "host.secrets.set", "host.secrets.delete":
			if !m.HasPermission(PermSystemSecrets) {
				return nil, missingPerm(PermSystemSecrets), true
			}
			return map[string]any{"ok": true}, nil, true
		}
		return nil, nil, false
	}
}
