package files

import (
	"os"
	"path/filepath"
	"testing"

	"block/internal/model"
)

func TestRecordHistorySnapshotBlankAndEffectiveDedup(t *testing.T) {
	tmp := t.TempDir()
	SetDataDirOverride(tmp)
	t.Cleanup(func() { SetDataDirOverride("") })

	notePath := filepath.Join(tmp, "note.md")

	// 1. Blank-only content should not create a snapshot or history directory.
	snap, err := RecordHistorySnapshot(notePath, "  \n\t\r\n\n ", "blank")
	if err != nil {
		t.Fatalf("unexpected error for blank content: %v", err)
	}
	if snap != nil {
		t.Fatalf("expected nil snapshot for blank content, got %+v", snap)
	}
	if _, statErr := os.Stat(historyRootDir()); !os.IsNotExist(statErr) {
		t.Fatalf("expected no history dir for blank content, stat err=%v", statErr)
	}

	// 2. First meaningful snapshot preserves original blank lines on disk.
	orig := "First paragraph\n\nSecond paragraph\n"
	first, err := RecordHistorySnapshot(notePath, orig, "v1")
	if err != nil || first == nil {
		t.Fatalf("expected first snapshot, got snap=%+v err=%v", first, err)
	}
	if first.EffectiveHash == "" {
		t.Fatalf("expected EffectiveHash to be populated")
	}
	readBack, err := ReadHistorySnapshot(notePath, first.ID)
	if err != nil {
		t.Fatalf("ReadHistorySnapshot failed: %v", err)
	}
	if readBack != orig {
		t.Fatalf("expected original markdown with blank lines preserved, got %q", readBack)
	}

	// 3. Adding/removing blank lines or CRLF differences should deduplicate and keep timestamp.
	variant := "\r\nFirst paragraph\r\n\r\n\r\nSecond paragraph\n\n   \n"
	dup, err := RecordHistorySnapshot(notePath, variant, "v2-blank-only")
	if err != nil || dup == nil {
		t.Fatalf("expected dedup snapshot, got snap=%+v err=%v", dup, err)
	}
	if dup.ID != first.ID || dup.Timestamp != first.Timestamp {
		t.Fatalf("expected same snapshot and timestamp (%s, %d), got (%s, %d)", first.ID, first.Timestamp, dup.ID, dup.Timestamp)
	}

	// 4. Legacy snapshot without EffectiveHash should lazily compute and deduplicate.
	historyMu.Lock()
	idx, err := loadHistoryIndexLocked()
	if err != nil {
		historyMu.Unlock()
		t.Fatalf("loadHistoryIndexLocked: %v", err)
	}
	_, pageID, err := lookupHistoryKey(idx, notePath)
	if err != nil || pageID == "" {
		historyMu.Unlock()
		t.Fatalf("lookupHistoryKey: pageID=%q err=%v", pageID, err)
	}
	metas, err := loadHistoryMetasLocked(pageID)
	if err != nil || len(metas) != 1 {
		historyMu.Unlock()
		t.Fatalf("loadHistoryMetasLocked: len=%d err=%v", len(metas), err)
	}
	metas[0].EffectiveHash = ""
	if err := saveHistoryMetasLocked(pageID, metas); err != nil {
		historyMu.Unlock()
		t.Fatalf("saveHistoryMetasLocked: %v", err)
	}
	historyMu.Unlock()

	evictHistorySnapCacheNote(filepath.Clean(historyRootDir()), "")
	legacyDup, err := RecordHistorySnapshot(notePath, "First paragraph\nSecond paragraph", "legacy-dedup")
	if err != nil || legacyDup == nil {
		t.Fatalf("expected legacy dedup snapshot, got snap=%+v err=%v", legacyDup, err)
	}
	if legacyDup.ID != first.ID || legacyDup.Timestamp != first.Timestamp {
		t.Fatalf("expected legacy dedup to keep (%s, %d), got (%s, %d)", first.ID, first.Timestamp, legacyDup.ID, legacyDup.Timestamp)
	}

	// 5. Real content change should record a new snapshot.
	updated, err := RecordHistorySnapshot(notePath, "First paragraph\n\nThird paragraph\n", "v3-real")
	if err != nil || updated == nil {
		t.Fatalf("expected new snapshot, got snap=%+v err=%v", updated, err)
	}
	if updated.ID == first.ID {
		t.Fatalf("expected distinct snapshot ID for real content change")
	}
	list, err := ListHistorySnapshots(notePath)
	if err != nil || len(list) != 2 {
		t.Fatalf("expected 2 snapshots, got len=%d err=%v", len(list), err)
	}
}

func TestDiffHistoryLinesFiltersBlankChanges(t *testing.T) {
	oldText := "Alpha\n\nBeta\n"
	newText := "\nAlpha\n\n\nGamma\n   \n"

	lines := DiffHistoryLines(oldText, newText)
	var deletes, inserts []string
	for _, dl := range lines {
		switch dl.Kind {
		case model.DiffDelete:
			deletes = append(deletes, dl.Text)
		case model.DiffInsert:
			inserts = append(inserts, dl.Text)
		}
	}
	if len(deletes) != 1 || deletes[0] != "Beta" {
		t.Fatalf("expected only Beta deleted, got %v", deletes)
	}
	if len(inserts) != 1 || inserts[0] != "Gamma" {
		t.Fatalf("expected only Gamma inserted, got %v", inserts)
	}
}
