package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

// Removed links are remembered as hashes, so peers that ask later learn the
// link is gone instead of assuming the sender is offline.
var revoked struct {
	sync.Mutex
	path string
	list []string
}

func loadRevoked() {
	d, e := os.UserConfigDir()
	if e != nil {
		return
	}
	revoked.Lock()
	defer revoked.Unlock()
	revoked.path = filepath.Join(d, "MagisBridge", "revoked.json")
	if b, e := os.ReadFile(revoked.path); e == nil && len(b) < 1<<20 {
		json.Unmarshal(b, &revoked.list)
	}
}
func revokedID(key string) string {
	h := sha256.Sum256([]byte("revoked\n" + key))
	return hex.EncodeToString(h[:16])
}
func rememberRevoked(key string) {
	revoked.Lock()
	defer revoked.Unlock()
	revoked.list = append(revoked.list, revokedID(key))
	revoked.list = revoked.list[max(0, len(revoked.list)-1000):]
	if b, e := json.Marshal(revoked.list); e == nil && revoked.path != "" {
		writeAtomic(revoked.path, b)
	}
}
func isRevoked(key string) bool {
	revoked.Lock()
	defer revoked.Unlock()
	return len(key) <= 48 && slices.Contains(revoked.list, revokedID(key))
}
