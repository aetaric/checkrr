package check

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	bolt "go.etcd.io/bbolt"
)

// Snapshot existing flags so a scan never prunes a problem it just found.
// true means the file passed this scan.
func (c *Checkrr) badFilesUnder(root string) (map[string]bool, error) {
	files := make(map[string]bool)
	err := c.DB.View(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte("Checkrr-files")).ForEach(func(k, _ []byte) error {
			path := string(k)
			rel, err := filepath.Rel(root, path)
			if err == nil && filepath.IsLocal(rel) {
				files[path] = false
			}
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

func (c *Checkrr) pruneBadFiles(files map[string]bool) error {
	// Keep filesystem calls outside the write transaction. Lstat also
	// preserves a symlink whose target is temporarily unavailable.
	var resolved []string
	for path, healthy := range files {
		if !healthy {
			if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
				continue
			}
		}
		resolved = append(resolved, path)
	}
	if len(resolved) == 0 {
		return nil
	}

	return c.DB.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("Checkrr-files"))
		for _, path := range resolved {
			if err := b.Delete([]byte(path)); err != nil {
				return err
			}
		}
		return nil
	})
}
