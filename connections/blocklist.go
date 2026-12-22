package connections

import (
	"sort"
	"strconv"
	"time"
)

// historyEntry is the part of an arr history record needed to find the download
// that produced a file. sonarr, radarr and lidarr all have their own record types,
// so each service converts its records into these.
type historyEntry struct {
	ID           int64
	SourceTitle  string
	Date         time.Time
	EventType    string
	DownloadID   string
	ImportedPath string
	FileID       string
}

// findGrabForFile works out which grab put a file on disk, so that release can be
// marked as failed (which blocklists it) instead of being grabbed again (#183).
//
// It takes the newest import event for the file, matched on file id or imported
// path, or the newest import event if nothing matches exactly. It then returns the
// grabbed event with the same download id. It returns false when there is nothing
// safe to blocklist: the file was imported from disk (no download id), or the grab
// is no longer in history.
func findGrabForFile(records []historyEntry, importEvents []string, fileID int64, arrPath string) (historyEntry, bool) {
	sorted := make([]historyEntry, len(records))
	copy(sorted, records)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].Date.After(sorted[j].Date)
	})

	isImport := func(eventType string) bool {
		for _, e := range importEvents {
			if eventType == e {
				return true
			}
		}
		return false
	}

	fileIDStr := strconv.FormatInt(fileID, 10)
	var imported *historyEntry
	for i := range sorted {
		rec := &sorted[i]
		if !isImport(rec.EventType) {
			continue
		}
		if (fileID != 0 && rec.FileID == fileIDStr) || (arrPath != "" && rec.ImportedPath == arrPath) {
			imported = rec
			break
		}
		if imported == nil {
			// newest import, used if nothing matches the file exactly
			imported = rec
		}
	}

	if imported == nil || imported.DownloadID == "" {
		return historyEntry{}, false
	}

	for _, rec := range sorted {
		if rec.EventType == "grabbed" && rec.DownloadID == imported.DownloadID {
			return rec, true
		}
	}
	return historyEntry{}, false
}
