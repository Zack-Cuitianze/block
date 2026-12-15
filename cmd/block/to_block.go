package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"block/assets"
	"block/internal/files"
)

// Only refresh an explicitly installed, untouched copy. Never follow a
// replacement symlink to write files elsewhere in the user's skill library.
func syncNoteSkill(install bool) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(home, ".agents", "skills", "to-block")
	const marker = ".block-managed.json"
	info, err := os.Lstat(dir)
	fresh := errors.Is(err, os.ErrNotExist)
	if fresh && !install {
		return nil
	}
	if !fresh && (err != nil || !info.IsDir() || files.IsSymlinkOrReparseInfo(info)) {
		return errors.New("unavailable to-block skill directory")
	}
	old := map[string]string{}
	if !fresh {
		raw, err := os.ReadFile(filepath.Join(dir, marker))
		if errors.Is(err, os.ErrNotExist) && !install {
			return nil
		}
		if err != nil || json.Unmarshal(raw, &old) != nil {
			return errors.New("to-block already exists and is not managed by Block")
		}
	}
	updates := map[string][]byte{}
	next := map[string]string{}
	for _, name := range []string{"markdown.md", "notes.py", "SKILL.md"} {
		asset := "skills/to-block/" + name
		body, err := assets.Read(asset)
		if err != nil {
			return err
		}
		next[name] = fmt.Sprintf("%x", sha256.Sum256(body))
		if !fresh {
			p := filepath.Join(dir, name)
			st, err := os.Lstat(p)
			if err != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 {
				return fmt.Errorf("preserving local to-block file %s", name)
			}
			current, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if bytes.Equal(current, body) {
				continue
			}
			if old[name] != fmt.Sprintf("%x", sha256.Sum256(current)) {
				return fmt.Errorf("preserving local edits to %s", name)
			}
		}
		updates[name] = body
	}
	if fresh {
		if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
			return err
		}
		if err := os.Mkdir(dir, 0700); err != nil {
			return err
		}
	}
	if len(updates) > 0 {
		for _, name := range []string{"markdown.md", "notes.py", "SKILL.md"} {
			if body, ok := updates[name]; ok {
				if err := files.WriteFileAtomic(filepath.Join(dir, name), body, 0600); err != nil {
					return err
				}
			}
		}
		meta, _ := json.Marshal(next)
		if err := files.WriteFileAtomic(filepath.Join(dir, marker), meta, 0600); err != nil {
			return err
		}
	}
	if install {
		fmt.Println(dir)
	}
	return nil
}
