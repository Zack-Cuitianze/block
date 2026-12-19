package plugins

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"block/internal/files"
)

// Cursors belong to one desktop or one offline stdio session. They contain
// paths, metadata and positions, never note contents, previews or file handles.
const maxNoteCursorBytes = 16 << 20

var errNoteCursor = errors.New("note cursor expired, changed or mismatched; restart at offset 0 without a cursor")

type noteCursorKey struct {
	root                  string
	epoch                 uint64
	filter                [sha256.Size]byte
	search, caseSensitive bool
}

type noteCursor struct {
	key             noteCursorKey
	rootInfo        os.FileInfo
	ignored         map[string]struct{}
	offset, skipped int
	cost            int
	expires         time.Time

	// Lists keep their original path order. Searches traverse lazily to
	// preserve the fast first page even for very large notebooks.
	list   []NoteMeta
	stack  []noteDirectory
	resume noteSearchPosition
}

func (s *Supervisor) noteCursor(root *os.Root, token string, offset int, filter string, search, caseSensitive bool) (*noteCursor, error) {
	info, err := root.Stat(".")
	if err != nil {
		return nil, err
	}
	key := noteCursorKey{root: root.Name(), epoch: s.notebookEpoch.Load(), filter: sha256.Sum256([]byte(filter)), search: search, caseSensitive: caseSensitive}
	ignored := s.IgnoredDirs()
	if token == "" {
		return &noteCursor{key: key, rootInfo: info, ignored: ignored}, nil
	}
	p := s.notePages
	if p == nil {
		return nil, errNoteCursor
	}
	p.mu.Lock()
	c := p.cursors[token]
	if c == nil || !time.Now().Before(c.expires) || c.key != key || c.offset != offset || !os.SameFile(c.rootInfo, info) || !maps.Equal(c.ignored, ignored) {
		p.mu.Unlock()
		return nil, errNoteCursor
	}
	// Exclusive handoff: no two requests can advance the same walk.
	delete(p.cursors, token)
	p.mu.Unlock()
	for _, frame := range c.stack {
		cur, err := root.Lstat(filepath.FromSlash(frame.dir))
		if err != nil || !sameNoteFile(cur, frame.info) || !cur.IsDir() || files.IsSymlinkOrReparseInfo(cur) {
			return nil, errNoteCursor
		}
	}
	return c, nil
}

func (p *notePaging) offerCursor(result map[string]any, c *noteCursor, next int) {
	if p == nil || c.cost > maxNoteCursorBytes || c.resume.line > 0 && c.resume.changed == 0 {
		return // the original offset API works without a cursor
	}
	token := rand.Text()
	now := time.Now()
	c.offset = next
	c.expires = now.Add(2 * time.Minute)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cursors == nil {
		p.cursors = make(map[string]*noteCursor)
	}
	total := c.cost
	for id, old := range p.cursors {
		if !now.Before(old.expires) {
			delete(p.cursors, id)
		} else {
			total += old.cost
		}
	}
	for len(p.cursors) >= 8 || total > maxNoteCursorBytes {
		oldest := ""
		for id, old := range p.cursors {
			if oldest == "" || old.expires.Before(p.cursors[oldest].expires) {
				oldest = id
			}
		}
		total -= p.cursors[oldest].cost
		delete(p.cursors, oldest)
	}
	p.cursors[token] = c
	result["next_cursor"] = token
}

type noteDirectory struct {
	dir        string
	info       os.FileInfo
	names      []string // directories end in a slash
	next, cost int
}

func (c *noteCursor) enter(root *os.Root, dir string) {
	info, err := root.Lstat(filepath.FromSlash(dir))
	if err != nil || !info.IsDir() || files.IsSymlinkOrReparseInfo(info) {
		c.skipped++
		return
	}
	entries, err := fs.ReadDir(root.FS(), dir)
	if err != nil {
		c.skipped++
		return
	}
	frame := noteDirectory{dir: dir, info: info, cost: 512 + len(dir)}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			if shouldSkipMCPDir(name, c.ignored) {
				continue
			}
			name += "/"
		} else if strings.HasPrefix(name, ".") || !e.Type().IsRegular() || !files.IsMarkdown(name) {
			continue
		}
		frame.names = append(frame.names, name)
		frame.cost += len(name)
	}
	frame.cost += cap(frame.names) * 16
	c.cost += frame.cost
	c.stack = append(c.stack, frame)
}

// Keep the same per-directory lexical and depth-first order as fs.WalkDir.
// Only the unfinished branch needs to survive between pages.
func (c *noteCursor) nextPath(root *os.Root) string {
	for len(c.stack) > 0 {
		i := len(c.stack) - 1
		frame := &c.stack[i]
		if frame.next == len(frame.names) {
			c.cost -= frame.cost
			*frame = noteDirectory{}
			c.stack = c.stack[:i]
			continue
		}
		name := frame.names[frame.next]
		frame.next++
		rel := path.Join(frame.dir, name)
		if strings.HasSuffix(name, "/") {
			c.enter(root, rel)
			continue
		}
		return rel
	}
	return ""
}

type noteSearchPosition struct {
	path    string
	line    int // zero resumes at a path match
	pos     int64
	info    os.FileInfo
	changed int64
}

// Stop just before the first unreturned match, not just after the last
// returned one. Thus truncated and skipped keep their original meanings.
func (c *noteCursor) searchPage(root *os.Root, match func(string) bool, add func(string, int, string) bool) (bool, error) {
	start := c.resume
	c.resume = noteSearchPosition{}
	for {
		if start.path == "" {
			start.path = c.nextPath(root)
			if start.path == "" {
				return false, nil
			}
		}
		if start.line == 0 && match(start.path) {
			// Never disclose a saved path match after a move, deletion or
			// symlink substitution, even before its contents are opened.
			rel := filepath.FromSlash(start.path)
			if checkPluginParents(root, rel) != nil {
				return false, errNoteCursor
			}
			info, err := root.Lstat(rel)
			if err != nil || files.IsSymlinkOrReparseInfo(info) || !info.Mode().IsRegular() {
				return false, errNoteCursor
			}
			if !add(start.path, 0, start.path) {
				c.resume = start
				return true, nil
			}
		}
		if err := c.searchLines(root, start, match, add); err != nil {
			return false, err
		}
		if c.resume.path != "" {
			return true, nil
		}
		start = noteSearchPosition{}
	}
}

func (c *noteCursor) searchLines(root *os.Root, start noteSearchPosition, match func(string) bool, add func(string, int, string) bool) error {
	f, info, err := openPluginFile(root, filepath.FromSlash(start.path))
	if err != nil {
		if start.line > 0 {
			return errNoteCursor
		}
		c.skipped++
		return nil
	}
	defer f.Close()
	changed := noteChangeTime(f)
	if start.line > 0 {
		if !sameNoteFile(info, start.info) || changed != start.changed {
			return errNoteCursor
		}
		if _, err := f.Seek(start.pos, io.SeekStart); err != nil {
			return errNoteCursor
		}
	}
	reader := bufio.NewReaderSize(f, 64<<10)
	pos := start.pos
	for lineNo := max(start.line, 1); ; lineNo++ {
		line, err := reader.ReadString('\n')
		if err != nil && err != io.EOF || strings.IndexByte(line, 0) >= 0 || !utf8.ValidString(line) {
			c.skipped++
			break
		}
		if len(line) > 0 && match(strings.TrimRight(line, "\r\n")) && !add(start.path, lineNo, line) {
			after, statErr := f.Stat()
			if statErr != nil || !sameNoteFile(info, after) || changed != noteChangeTime(f) {
				return errNoteCursor
			}
			c.resume = noteSearchPosition{path: start.path, line: lineNo, pos: pos, info: info, changed: changed}
			break
		}
		if err == io.EOF {
			break
		}
		pos += int64(len(line))
	}
	return nil
}
