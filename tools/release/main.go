// Command release creates the update signing key and signs release files.
//
//	go run ./tools/release keygen
//	MAGIS_UPDATE_KEY=... go run ./tools/release sign dist/MagisBridge.exe v1.3.0
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	if e := run(os.Args[1:]); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
func run(a []string) error {
	if len(a) == 1 && a[0] == "keygen" {
		pub, key, e := ed25519.GenerateKey(rand.Reader)
		if e != nil {
			return e
		}
		fmt.Println("Repository SECRET  MAGIS_UPDATE_KEY    (never share or commit this):")
		fmt.Println(base64.StdEncoding.EncodeToString(key.Seed()))
		fmt.Println("Repository VARIABLE MAGIS_UPDATE_PUBKEY (safe to publish):")
		fmt.Println(base64.StdEncoding.EncodeToString(pub))
		return nil
	}
	if len(a) == 3 && a[0] == "sign" {
		seed, e := base64.StdEncoding.DecodeString(strings.TrimSpace(os.Getenv("MAGIS_UPDATE_KEY")))
		if e != nil || len(seed) != ed25519.SeedSize {
			return fmt.Errorf("MAGIS_UPDATE_KEY is missing or malformed")
		}
		key := ed25519.NewKeyFromSeed(seed)
		if want := strings.TrimSpace(os.Getenv("MAGIS_UPDATE_PUBKEY")); want != "" && !strings.Contains(want, base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))) {
			return fmt.Errorf("MAGIS_UPDATE_KEY does not belong to MAGIS_UPDATE_PUBKEY")
		}
		b, e := os.ReadFile(a[1])
		if e != nil {
			return e
		}
		raw, _ := json.Marshal(map[string]any{"Version": a[2], "SHA256": fmt.Sprintf("%x", sha256.Sum256(b)), "Size": len(b)})
		dir := filepath.Dir(a[1])
		if e = os.WriteFile(filepath.Join(dir, "update.json"), raw, 0644); e != nil {
			return e
		}
		sig := ed25519.Sign(key, append([]byte("magis-bridge-update-1\n"), raw...))
		return os.WriteFile(filepath.Join(dir, "update.json.sig"), []byte(base64.StdEncoding.EncodeToString(sig)), 0644)
	}
	return fmt.Errorf("usage: release keygen | release sign <exe> <vX.Y.Z>")
}
