package detailcache

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	card = "d_0123456789abcdef0123456789abcdef"
	hc   = "h_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

func testDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "details")
	t.Setenv("TRVL_DETAIL_CACHE_DIR", dir)
	return dir
}

func age(t *testing.T, path string, elapsed time.Duration) time.Time {
	t.Helper()
	past := time.Now().Add(-elapsed)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	return modified(t, path)
}

func modified(t *testing.T, path string) time.Time {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.ModTime()
}

func TestSlidingExpirationByKey(t *testing.T) {
	if TTL != 10*time.Minute {
		t.Fatalf("idle TTL = %v", TTL)
	}
	for _, pair := range [][2]string{{card, hc}, {hc, card}} {
		dir := testDir(t)
		active, idle := filepath.Join(dir, pair[0]), filepath.Join(dir, pair[1])
		if !Put(pair[0], []int{1}) || !Put(pair[1], []int{2}) {
			t.Fatal("put failed")
		}
		before := age(t, active, 9*time.Minute)
		untouched := age(t, idle, 9*time.Minute)
		var got []int
		if !Get(pair[0], &got) || len(got) != 1 || got[0] != 1 || !modified(t, active).After(before) {
			t.Fatal("successful read did not renew active key")
		}
		if !modified(t, idle).Equal(untouched) {
			t.Fatal("reading one key touched another")
		}
		var bad string
		if Get(pair[1], &bad) || !modified(t, idle).Equal(untouched) {
			t.Fatal("failed decode renewed idle key")
		}
		age(t, idle, TTL+time.Second)
		if !Get(pair[0], &got) {
			t.Fatal("active key disappeared")
		}
		if _, err := os.Stat(idle); !os.IsNotExist(err) {
			t.Fatalf("expired key was not swept on read: %v", err)
		}
		age(t, active, TTL)
		if Get(pair[0], &got) {
			t.Fatal("expired key revived")
		}
		if !Put(pair[0], "again") {
			t.Fatal("reinsert failed")
		}
		age(t, active, TTL+time.Second)
		if !Put(pair[1], "new") {
			t.Fatal("write failed")
		}
		if _, err := os.Stat(active); !os.IsNotExist(err) {
			t.Fatalf("expired key was not swept on write: %v", err)
		}
	}
}

func TestPrivateFallbackAndSizeLimit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TRVL_DETAIL_CACHE_DIR", "")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	value := strings.Repeat("x", 64_000-2) // two JSON quotes
	if !Put(hc, value) || Put(hc, value+"!") || Put(hc, make(chan int)) {
		t.Fatal("size or serialization limit not enforced")
	}
	var read string
	if !Get(hc, &read) || read != value {
		t.Fatal("rejected replacement damaged the old value")
	}
	dir := filepath.Join(home, ".trvl", "cache", "details")
	path := filepath.Join(dir, hc)
	for name, mode := range map[string]os.FileMode{dir: 0o700, path: 0o600} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != mode {
			t.Errorf("%s permissions %o want %o", name, info.Mode().Perm(), mode)
		}
	}
	if err := os.WriteFile(path, []byte(`"`+value+"!"+`"`), 0o600); err != nil {
		t.Fatal(err)
	}
	if Get(hc, &read) {
		t.Fatal("oversize disk entry accepted")
	}
}

func TestInvalidKeysAndCorruptEntries(t *testing.T) {
	dir := testDir(t)
	for _, key := range []string{"", "../" + card, "d_" + strings.Repeat("a", 31) + "/", card + "0", strings.ToUpper(card), "d_" + hc[2:], "h_" + card[2:], "h_" + strings.Repeat("g", 64)} {
		var value string
		if Put(key, "bad") || Get(key, &value) {
			t.Fatalf("accepted invalid key %q", key)
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("invalid key touched disk")
	}
	if !Put(card, "ok") {
		t.Fatal("put failed")
	}
	path := filepath.Join(dir, card)
	if err := os.WriteFile(path, []byte("not JSON"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := age(t, path, time.Minute)
	var got string
	if Get(card, &got) || !modified(t, path).Equal(before) {
		t.Fatal("corrupt data was accepted or renewed")
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(path, filepath.Join(dir, hc)); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(`"valid"`), 0o600); err != nil {
			t.Fatal(err)
		}
		if Get(hc, &got) {
			t.Fatal("followed symlink")
		}
	}
}

func TestSharedCapacityWithConcurrentWriters(t *testing.T) {
	dir := testDir(t)
	if !Put(hc, "oldest") || !Put(card, "protected") {
		t.Fatal("initial writes failed")
	}
	age(t, filepath.Join(dir, hc), 9*time.Minute)
	age(t, filepath.Join(dir, card), 8*time.Minute)
	// Seed all but two slots without a full sweep for each test record.
	for i := 0; i < 510; i++ {
		path := filepath.Join(dir, fmt.Sprintf("d_%032x", i))
		if err := os.WriteFile(path, []byte(`"ok"`), 0o600); err != nil {
			t.Fatal(err)
		}
		age(t, path, 5*time.Minute)
	}
	if !Put(card, "replaced") {
		t.Fatal("replacement failed")
	}
	if _, err := os.Stat(filepath.Join(dir, hc)); err != nil {
		t.Fatalf("replacement evicted unrelated record: %v", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Go(func() {
			key := fmt.Sprintf("h_%064x", i)
			if !Put(key, i) {
				t.Errorf("failed to write %q", key)
			}
		})
	}
	wg.Wait()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, entry := range entries {
		if validKey(entry.Name()) {
			count++
		} else if entry.Name() != ".lock" {
			t.Fatalf("unexpected file: %s", entry.Name())
		}
	}
	var got string
	if count != 512 || Get(hc, &got) || !Get(card, &got) || got != "replaced" {
		t.Fatalf("shared eviction failure: live=%d retained=%q", count, got)
	}
}

func TestPutManySharesCapacityAndPreservesIndexes(t *testing.T) {
	dir := testDir(t)
	if !Put(hc, "old") {
		t.Fatal("initial put failed")
	}
	items := []Item{
		{Key: card, Value: "first"},
		{Key: "../bad", Value: 1},
		{Key: hc, Value: "replaced"},
		{Key: card, Value: "last"},
		{Key: hc, Value: strings.Repeat("x", 64_000)},
	}
	for i := 0; i < 511; i++ {
		items = append(items, Item{Key: fmt.Sprintf("d_%032x", i), Value: i})
	}
	got := PutMany(items...)
	if len(got) != len(items) {
		t.Fatalf("got %d statuses, want %d", len(got), len(items))
	}
	for i, ok := range got {
		want := i == 2 || i == 3 || (i >= 5 && i < len(items)-1)
		if ok != want {
			t.Fatalf("item %d status %v, want %v", i, ok, want)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 513 { // 512 records plus the lock
		t.Fatalf("unexpected number of files %d: %v", len(entries), err)
	}
	var value string
	if !Get(card, &value) || value != "last" || !Get(hc, &value) || value != "replaced" {
		t.Fatal("duplicate key or replacement did not preserve the last valid value")
	}
}

func TestRefreshManyOnlyInvalidatesSupersededRecords(t *testing.T) {
	testDir(t)
	if !Put(card, "original") || !Put(hc, "old") {
		t.Fatal("failed to seed")
	}
	large := Item{Key: hc, Value: strings.Repeat("x", maxBytes)}
	fresh := Item{Key: hc, Value: "fresh"}
	var got string
	RefreshMany(fresh, large)
	if Get(hc, &got) {
		t.Fatal("retained a superseded quote")
	}
	RefreshMany(large, fresh)
	if !Get(hc, &got) || got != "fresh" {
		t.Fatal("discarded the later valid quote")
	}
	RefreshMany(Item{Key: hc})
	if Get(hc, &got) || !Get(card, &got) || got != "original" {
		t.Fatal("wrong key invalidated")
	}
}

func TestReadingCardsPreservesOlderPageChunks(t *testing.T) {
	dir := testDir(t)
	page := "p_" + strings.Repeat("e", 32)
	if !Put(page, "chunk") {
		t.Fatal("page write")
	}
	age(t, filepath.Join(dir, page), time.Minute)
	var cards []Item
	for i := 0; i < maxEntries-1; i++ {
		cards = append(cards, Item{Key: fmt.Sprintf("d_%032x", i), Value: i})
	}
	for _, saved := range PutMany(cards...) {
		if !saved {
			t.Fatal("card write")
		}
	}
	if !Put("d_"+strings.Repeat("f", 32), "new") {
		t.Fatal("new card write")
	}
	var got string
	if !Get(page, &got) || got != "chunk" {
		t.Fatal("detail write broke continuation")
	}
}
