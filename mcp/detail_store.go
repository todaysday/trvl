package mcp

import (
	"crypto/rand"
	"encoding/hex"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/detailcache"
)

func (s *Server) saveDetail(entry map[string]any) string {
	return s.saveDetails([]map[string]any{entry})[0]
}

// saveDetails keeps the row positions stable even when some cards are too
// large or the disk is unavailable. Such rows retain their source references.
func (s *Server) saveDetails(entries []map[string]any) []string {
	items := make([]detailcache.Item, len(entries))
	for i, entry := range entries {
		if len(entry) == 0 {
			continue
		}
		var random [16]byte
		if _, err := rand.Read(random[:]); err != nil {
			continue
		}
		items[i] = detailcache.Item{Key: "d_" + hex.EncodeToString(random[:]), Value: entry}
	}
	ids := make([]string, len(entries))
	for i, saved := range detailcache.PutMany(items...) {
		if saved {
			ids[i] = items[i].Key
		}
	}
	return ids
}

func (s *Server) loadDetail(id string) (map[string]any, bool) {
	var entry map[string]any
	if !strings.HasPrefix(id, "d_") || !detailcache.Get(id, &entry) || len(entry) == 0 {
		return nil, false
	}
	return entry, true
}
