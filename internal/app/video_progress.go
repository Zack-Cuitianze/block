package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"block/internal/files"
)

const (
	videoProgressFile       = "video-progress.json"
	videoProgressMaxEntries = 500
	// Shorter clips always start over; so does a video left near either end. The tail that counts
	// as "finished" is a tenth of the video, kept between the two bounds.
	videoProgressMinDuration = 10 * time.Second
	videoProgressHeadSkip    = 2 * time.Second
	videoProgressTailMin     = 2 * time.Second
	videoProgressTailMax     = 10 * time.Second
)

// videoProgressEntry is where one video file was left off.
type videoProgressEntry struct {
	PosMs int64 `json:"pos"`
	Size  int64 `json:"size"`
	At    int64 `json:"at"`
}

var videoProgress struct {
	mu      sync.Mutex
	loaded  bool
	items   map[string]videoProgressEntry
	writeMu sync.Mutex
	writeWG sync.WaitGroup
}

func videoProgressDisabled() bool {
	return testing.Testing()
}

func loadVideoProgressLocked() {
	if videoProgress.loaded {
		return
	}
	videoProgress.loaded = true
	videoProgress.items = make(map[string]videoProgressEntry)
	raw, err := os.ReadFile(filepath.Join(files.AppDataDir(), videoProgressFile))
	if err != nil {
		return
	}
	_ = json.Unmarshal(raw, &videoProgress.items)
	if videoProgress.items == nil {
		videoProgress.items = make(map[string]videoProgressEntry)
	}
}

// lookupVideoProgress returns where path was left off, or 0 to start from the beginning.
func lookupVideoProgress(path string) time.Duration {
	if path == "" || videoProgressDisabled() {
		return 0
	}
	clean := filepath.Clean(path)
	videoProgress.mu.Lock()
	loadVideoProgressLocked()
	e, ok := videoProgress.items[clean]
	videoProgress.mu.Unlock()
	if !ok || e.PosMs <= 0 {
		return 0
	}
	// A different file now lives at this path: its old position means nothing.
	if info, err := os.Stat(clean); err != nil || info.Size() != e.Size {
		return 0
	}
	return time.Duration(e.PosMs) * time.Millisecond
}

// rememberVideoProgress records where path was left off, or forgets it when there is nothing worth
// resuming (short video, barely started, or watched to the end).
func rememberVideoProgress(path string, pos, dur time.Duration, ended bool) {
	if path == "" || dur <= 0 || videoProgressDisabled() {
		return
	}
	clean := filepath.Clean(path)
	keep := !ended && dur >= videoProgressMinDuration &&
		pos >= videoProgressHeadSkip && pos <= dur-min(max(dur/10, videoProgressTailMin), videoProgressTailMax)
	var size int64
	if keep {
		info, err := os.Stat(clean)
		if err != nil {
			return
		}
		size = info.Size()
	}

	videoProgress.mu.Lock()
	loadVideoProgressLocked()
	old, had := videoProgress.items[clean]
	if keep {
		posMs := pos.Milliseconds()
		if had && old.PosMs == posMs && old.Size == size {
			videoProgress.mu.Unlock()
			return
		}
		videoProgress.items[clean] = videoProgressEntry{PosMs: posMs, Size: size, At: time.Now().Unix()}
		for len(videoProgress.items) > videoProgressMaxEntries {
			oldestKey, oldestAt := "", int64(0)
			for k, v := range videoProgress.items {
				if oldestKey == "" || v.At < oldestAt {
					oldestKey, oldestAt = k, v.At
				}
			}
			delete(videoProgress.items, oldestKey)
		}
	} else {
		if !had {
			videoProgress.mu.Unlock()
			return
		}
		delete(videoProgress.items, clean)
	}
	videoProgress.mu.Unlock()

	scheduleVideoProgressWrite()
}

func scheduleVideoProgressWrite() {
	videoProgress.writeWG.Add(1)
	go func() {
		defer videoProgress.writeWG.Done()
		// One writer at a time, each writing the newest state, so a slow write never lands last.
		videoProgress.writeMu.Lock()
		defer videoProgress.writeMu.Unlock()
		videoProgress.mu.Lock()
		raw, err := json.Marshal(videoProgress.items)
		videoProgress.mu.Unlock()
		if err != nil {
			files.LogWarnf("marshal video progress failed: %v", err)
			return
		}
		dir := files.AppDataDir()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			files.LogWarnf("create video progress dir failed: %v", err)
			return
		}
		target := filepath.Join(dir, videoProgressFile)
		if err := files.WriteFileAtomic(target, raw, 0o600); err != nil {
			files.LogWarnf("write video progress failed: %v", err)
		}
	}()
}

// FlushVideoProgress waits for any pending asynchronous video-progress.json writes to finish.
func FlushVideoProgress() {
	videoProgress.writeWG.Wait()
}

// MoveVideoProgress re-keys persisted video playback positions when a file or folder moves.
func MoveVideoProgress(oldPath, newPath string) {
	if strings.TrimSpace(oldPath) == "" || strings.TrimSpace(newPath) == "" || videoProgressDisabled() {
		return
	}
	cleanOld := filepath.Clean(oldPath)
	cleanNew := filepath.Clean(newPath)
	if cleanOld == cleanNew {
		return
	}
	sepPrefix := cleanOld + string(filepath.Separator)

	videoProgress.mu.Lock()
	loadVideoProgressLocked()
	moved := false
	keys := make([]string, 0, len(videoProgress.items))
	for k := range videoProgress.items {
		keys = append(keys, k)
	}
	for _, k := range keys {
		ck := filepath.Clean(k)
		var next string
		switch {
		case ck == cleanOld:
			next = cleanNew
		case strings.HasPrefix(ck, sepPrefix):
			next = filepath.Join(cleanNew, strings.TrimPrefix(ck, sepPrefix))
		default:
			continue
		}
		entry := videoProgress.items[k]
		delete(videoProgress.items, k)
		videoProgress.items[next] = entry
		moved = true
	}
	videoProgress.mu.Unlock()
	if moved {
		scheduleVideoProgressWrite()
	}
}

// DeleteVideoProgress removes persisted playback positions for path (and descendants if directory).
func DeleteVideoProgress(path string) {
	if strings.TrimSpace(path) == "" || videoProgressDisabled() {
		return
	}
	cleanTarget := filepath.Clean(path)
	sepPrefix := cleanTarget + string(filepath.Separator)

	videoProgress.mu.Lock()
	loadVideoProgressLocked()
	removed := false
	for k := range videoProgress.items {
		ck := filepath.Clean(k)
		if ck == cleanTarget || strings.HasPrefix(ck, sepPrefix) {
			delete(videoProgress.items, k)
			removed = true
		}
	}
	videoProgress.mu.Unlock()
	if removed {
		scheduleVideoProgressWrite()
	}
}
