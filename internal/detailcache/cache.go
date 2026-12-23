// Package detailcache shares short-lived detail cards and HotelsCombined
// offers among trvl processes using a single private directory.
package detailcache

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"time"

	"github.com/MikkoParkkola/trvl/internal/filelock"
)

const (
	// TTL is measured from the last successful read or write of this key.
	TTL        = 10 * time.Minute
	maxEntries = 512
	maxBytes   = 64_000
)

func validKey(key string) bool {
	if !(len(key) == 34 && (key[:2] == "d_" || key[:2] == "p_") || len(key) == 66 && key[:2] == "h_") {
		return false
	}
	for _, c := range key[2:] {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func lockDir(create bool) (string, func()) {
	dir := os.Getenv("TRVL_DETAIL_CACHE_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "", nil
		}
		dir = filepath.Join(home, ".trvl", "cache", "details")
	}
	if create && os.MkdirAll(dir, 0o700) != nil {
		return "", nil
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return "", nil
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		// Only tighten an empty directory created with the common 0755
		// default. Never make a read-only location writable.
		if !create || info.Mode().Perm() != 0o755 {
			return "", nil
		}
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 0 || os.Chmod(dir, 0o700) != nil {
			return "", nil
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	unlock, err := filelock.Lock(ctx, filepath.Join(dir, ".lock"))
	if err != nil {
		return "", nil
	}
	return dir, unlock
}

// sweep runs under the directory lock. A replacement uses its existing slot.
// No other card's idle deadline is renewed by inspecting its modification time.
func sweep(dir string, writing map[string]pending) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	cutoff := time.Now().Add(-TTL)
	var live []os.FileInfo
	for _, entry := range entries {
		if !validKey(entry.Name()) || !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return false
		}
		if !info.ModTime().After(cutoff) || info.Size() > maxBytes {
			if os.Remove(filepath.Join(dir, entry.Name())) != nil {
				return false
			}
		} else if _, replacing := writing[entry.Name()]; writing != nil && !replacing {
			live = append(live, info)
		}
	}
	if excess := len(live) + len(writing) - maxEntries; excess > 0 {
		// Reading a page writes its detail cards. Evict older cards before
		// breaking a continuation chain by removing one of its chunks.
		sort.Slice(live, func(i, j int) bool {
			a, b := live[i], live[j]
			if (a.Name()[:2] == "p_") != (b.Name()[:2] == "p_") {
				return b.Name()[:2] == "p_"
			}
			return a.ModTime().Before(b.ModTime())
		})
		for _, old := range live[:excess] {
			if os.Remove(filepath.Join(dir, old.Name())) != nil {
				return false
			}
		}
	}
	return true
}

// Put atomically replaces a card. A false return leaves the caller free to
// return the original source references instead of advertising a broken ID.
func Put(key string, value any) bool {
	return PutMany(Item{Key: key, Value: value})[0]
}

// Item is a single independent JSON record in a batch.
type Item struct {
	Key   string
	Value any
}

type pending struct {
	index int
	data  []byte
}

// PutMany takes one lock and scans the directory once per search. Results
// correspond to input positions. For a repeated key the last valid value wins.
func PutMany(items ...Item) []bool {
	return putMany(false, items)
}

// RefreshMany records authoritative observations. A nil value or one that
// cannot be stored invalidates the previous observation under the same lock.
// Ordinary Put calls keep the previous card on rejected replacement.
func RefreshMany(items ...Item) {
	putMany(true, items)
}

func putMany(refresh bool, items []Item) []bool {
	saved := make([]bool, len(items))
	writing := make(map[string]pending)
	discard := make(map[string]bool)
	for i, item := range items {
		if !validKey(item.Key) {
			continue
		}
		if refresh {
			delete(writing, item.Key)
			discard[item.Key] = true
			if item.Value == nil {
				continue
			}
		}
		if _, present := writing[item.Key]; !present && len(writing) == maxEntries {
			continue
		}
		data, err := json.Marshal(item.Value)
		if err == nil && len(data) <= maxBytes {
			writing[item.Key] = pending{index: i, data: data}
			delete(discard, item.Key)
		}
	}
	if len(writing) == 0 && len(discard) == 0 {
		return saved
	}
	dir, unlock := lockDir(true)
	if unlock == nil {
		return saved
	}
	defer unlock()
	for key := range discard {
		removeObservation(dir, key)
	}
	if !sweep(dir, writing) {
		return saved
	}
	for key, value := range writing {
		saved[value.index] = writeEntry(dir, key, value.data)
		if refresh && !saved[value.index] {
			removeObservation(dir, key)
		}
	}
	return saved
}

func removeObservation(dir, key string) {
	path := filepath.Join(dir, key)
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
		_ = os.Remove(path)
	}
}

func writeEntry(dir, key string, data []byte) bool {
	tmp, err := os.CreateTemp(dir, ".pending-")
	if err != nil {
		return false
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if tmp.Close() != nil || err != nil {
		return false
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, key)) == nil
}

// Get decodes a live card and renews that card only. Mutual exclusion with
// Put keeps expiration, eviction and renewal consistent across processes.
func Get(key string, target any) bool {
	if !validKey(key) {
		return false
	}
	dir, unlock := lockDir(false)
	if unlock == nil {
		return false
	}
	defer unlock()
	if !sweep(dir, nil) {
		return false
	}
	path := filepath.Join(dir, key)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxBytes || time.Since(info.ModTime()) >= TTL {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, target) != nil {
		return false
	}
	now := time.Now()
	return os.Chtimes(path, now, now) == nil
}
