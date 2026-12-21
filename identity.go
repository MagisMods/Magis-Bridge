package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// An identity is optional. It lets people recognize the same sender again and
// decide whom to trust. Without one, shares stay unsigned as before.
type ownerCard struct {
	Name, Key, Sig string
}
type person struct {
	Key, Name string
	Trust     string // trusted or blocked
	Added     int64
}

const (
	trusted = "trusted"
	blocked = "blocked"
)

// officialKeys is set at build time to a comma separated list of identity keys.
// Only they may use a reserved name once the list is not empty.
var officialKeys = ""
var reservedNames = []string{"magis", "magisbridge", "magismods", "magisbridgeofficial", "magismodsofficial"}

var ident struct {
	sync.Mutex
	loaded bool
	dir    string
	Name   string
	key    ed25519.PrivateKey
	people map[string]person
}

// loadIdentity is called with ident locked.
func loadIdentity() {
	if ident.loaded {
		return
	}
	ident.loaded = true
	ident.people = map[string]person{}
	if ident.dir == "" {
		d, e := os.UserConfigDir()
		if e != nil {
			return
		}
		ident.dir = filepath.Join(d, "MagisBridge")
	}
	var saved struct {
		Name string
		Seed []byte
	}
	if b := smallFile(filepath.Join(ident.dir, "identity.dat"), 64<<10); b != nil {
		if b, e := protect(b, false); e == nil && json.Unmarshal(b, &saved) == nil && len(saved.Seed) == ed25519.SeedSize && cleanName(saved.Name) == saved.Name {
			ident.Name, ident.key = saved.Name, ed25519.NewKeyFromSeed(saved.Seed)
		}
	}
	var list []person
	if b := smallFile(filepath.Join(ident.dir, "people.json"), 4<<20); b != nil && json.Unmarshal(b, &list) == nil {
		for _, p := range list {
			if validKey(p.Key) && (p.Trust == trusted || p.Trust == blocked) {
				p.Name = cleanName(p.Name)
				ident.people[p.Key] = p
			}
		}
	}
}
func saveIdentity(name string, key ed25519.PrivateKey) error {
	b, _ := json.Marshal(struct {
		Name string
		Seed []byte
	}{name, key.Seed()})
	b, e := protect(b, true)
	if e == nil {
		e = writeAtomic(filepath.Join(ident.dir, "identity.dat"), b)
	}
	if e == nil {
		ident.Name, ident.key = name, key
	}
	return e
}
func savePeople() error {
	list := make([]person, 0, len(ident.people))
	for _, p := range ident.people {
		list = append(list, p)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Key < list[j].Key })
	b, e := json.Marshal(list)
	if e != nil {
		return e
	}
	return writeAtomic(filepath.Join(ident.dir, "people.json"), b)
}
func validKey(k string) bool {
	b, e := hex.DecodeString(k)
	return e == nil && len(b) == ed25519.PublicKeySize && hex.EncodeToString(b) == k
}

// fingerprint is a short form for comparing over a call or chat.
func fingerprint(key string) string {
	h := sha256.Sum256([]byte("magis-fingerprint-1\n" + key))
	x := strings.ToUpper(hex.EncodeToString(h[:8]))
	return x[:4] + "-" + x[4:8] + "-" + x[8:12] + "-" + x[12:]
}

// cleanName keeps visible characters only, so a name cannot imitate another
// one with hidden or direction-changing characters.
func cleanName(s string) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r == ' ' || unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r) || strings.ContainsRune("-_.'!&+", r) {
			return r
		}
		return -1
	}, s)), " ")
	for utf8.RuneCountInString(s) > 40 {
		_, n := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-n]
	}
	return strings.TrimSpace(s)
}

// plainName folds common lookalikes, so "Mag1s M0ds" counts as "magismods".
func plainName(s string) string {
	return strings.Map(func(r rune) rune {
		switch r = unicode.ToLower(r); r {
		case '0', 'о', 'ο':
			return 'o'
		case '1', 'l', '!', '|', 'і', 'ι', 'ı', 'í', 'ì':
			return 'i'
		case '5', '$', 'ѕ':
			return 's'
		case '3', 'е', 'ё', 'é', 'è':
			return 'e'
		case '4', '@', 'а', 'α', 'á', 'à':
			return 'a'
		case 'м':
			return 'm'
		case 'ԁ':
			return 'd'
		case 'ɡ', '9':
			return 'g'
		}
		if r >= 'a' && r <= 'z' {
			return r
		}
		return -1
	}, s)
}
func isOfficial(key string) bool {
	return key != "" && slices.Contains(strings.Split(strings.ReplaceAll(officialKeys, " ", ""), ","), key)
}
func reserved(name, key string) bool {
	if officialKeys == "" || isOfficial(key) {
		return false
	}
	for _, r := range reservedNames {
		if plainName(name) == plainName(r) {
			return true
		}
	}
	return false
}

// ownerText covers the address, so a signature cannot be moved to another link.
func ownerText(key, name string, m *nativeMeta) []byte {
	b, _ := json.Marshal([]any{"magis-owner-1", revokedID(key), name, m.Name, m.Size, m.Hash, m.Version, m.Expires})
	return b
}
func signOwner(key string, m *nativeMeta) *ownerCard {
	ident.Lock()
	defer ident.Unlock()
	loadIdentity()
	if ident.key == nil {
		return nil
	}
	return &ownerCard{ident.Name, hex.EncodeToString(ident.key.Public().(ed25519.PublicKey)), base64.StdEncoding.EncodeToString(ed25519.Sign(ident.key, ownerText(key, ident.Name, m)))}
}
func verifyKey(key, sig string, text []byte) bool {
	k, e := hex.DecodeString(key)
	s, f := base64.StdEncoding.DecodeString(sig)
	return e == nil && f == nil && len(k) == ed25519.PublicKeySize && len(s) == ed25519.SignatureSize && ed25519.Verify(k, text, s)
}

type ownerView struct{ Name, Key, Trust string }

// checkOwner verifies who signed a share. A wrong signature or a blocked
// sender stops the download. A sender without an identity is fine.
func checkOwner(key string, m *nativeMeta) (v ownerView, e error) {
	o := m.Owner
	if o == nil {
		return v, nil
	}
	if !validKey(o.Key) || cleanName(o.Name) != o.Name || o.Name == "" || !verifyKey(o.Key, o.Sig, ownerText(key, o.Name, m)) {
		return v, fmt.Errorf("The sender's signature is not valid. Nothing was downloaded.")
	}
	v = ownerView{o.Name, o.Key, trustOf(o.Key)}
	if v.Trust == blocked {
		return v, fmt.Errorf("You blocked this sender. Unblock them in Settings to download.")
	}
	if reserved(o.Name, o.Key) {
		return v, fmt.Errorf("This sender uses a reserved name without permission. Nothing was downloaded.")
	}
	return v, nil
}
func trustOf(key string) string {
	ident.Lock()
	defer ident.Unlock()
	loadIdentity()
	return ident.people[key].Trust
}

// Backups are encrypted with a password chosen by the user.
type identityBackup struct {
	Type       string
	Salt, Data []byte
}

func backupCipher(password string, salt []byte) (cipher.AEAD, error) {
	k, e := pbkdf2.Key(sha256.New, password, salt, 600000, 32)
	if e != nil {
		return nil, e
	}
	b, e := aes.NewCipher(k)
	if e != nil {
		return nil, e
	}
	return cipher.NewGCM(b)
}
func exportIdentity(password string) (string, error) {
	if utf8.RuneCountInString(password) < 8 {
		return "", fmt.Errorf("Use a backup password with at least 8 characters")
	}
	if ident.key == nil {
		return "", fmt.Errorf("Create an identity first")
	}
	salt, nonce := make([]byte, 16), make([]byte, 12)
	rand.Read(salt)
	rand.Read(nonce)
	c, e := backupCipher(password, salt)
	if e != nil {
		return "", e
	}
	raw, _ := json.Marshal(struct {
		Name string
		Seed []byte
	}{ident.Name, ident.key.Seed()})
	b, _ := json.Marshal(identityBackup{"magis-identity-1", salt, append(nonce, c.Seal(nil, nonce, raw, []byte("magis-identity-1"))...)})
	return base64.StdEncoding.EncodeToString(b), nil
}
func importIdentity(text, password string) (string, ed25519.PrivateKey, error) {
	wrong := fmt.Errorf("The backup text or its password is not correct")
	b, e := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(text), ""))
	var x identityBackup
	if e != nil || len(b) > 8192 || json.Unmarshal(b, &x) != nil || x.Type != "magis-identity-1" || len(x.Salt) != 16 || len(x.Data) < 28 {
		return "", nil, wrong
	}
	c, e := backupCipher(password, x.Salt)
	if e != nil {
		return "", nil, e
	}
	raw, e := c.Open(nil, x.Data[:12], x.Data[12:], []byte(x.Type))
	var v struct {
		Name string
		Seed []byte
	}
	if e != nil || json.Unmarshal(raw, &v) != nil || len(v.Seed) != ed25519.SeedSize || cleanName(v.Name) != v.Name || v.Name == "" {
		return "", nil, wrong
	}
	return v.Name, ed25519.NewKeyFromSeed(v.Seed), nil
}

func identityAction(w http.ResponseWriter, r *http.Request, action string) bool {
	if !strings.HasPrefix(action, "identity-") && action != "trust" {
		return false
	}
	ident.Lock()
	defer ident.Unlock()
	loadIdentity()
	var e error
	backup := ""
	switch action {
	case "identity-get":
	case "identity-save": // create, or rename and keep the key
		name := cleanName(r.FormValue("name"))
		key := ident.key
		own := ""
		if key == nil {
			_, key, _ = ed25519.GenerateKey(rand.Reader)
		}
		own = hex.EncodeToString(key.Public().(ed25519.PublicKey))
		switch {
		case len(name) < 2:
			e = fmt.Errorf("Enter a name with at least two letters or numbers")
		case reserved(name, own):
			e = fmt.Errorf("That name is reserved")
		default:
			e = saveIdentity(name, key)
		}
	case "identity-export":
		backup, e = exportIdentity(r.FormValue("password"))
	case "identity-import":
		var name string
		var key ed25519.PrivateKey
		if ident.key != nil && r.FormValue("replace") != "yes" {
			e = fmt.Errorf("Remove your current identity first")
		} else if name, key, e = importIdentity(r.FormValue("backup"), r.FormValue("password")); e == nil {
			e = saveIdentity(name, key)
		}
	case "identity-remove":
		if e = os.Remove(filepath.Join(ident.dir, "identity.dat")); e == nil || os.IsNotExist(e) {
			e, ident.Name, ident.key = nil, "", nil
		}
	case "trust":
		key := r.FormValue("key")
		switch t := r.FormValue("trust"); {
		case !validKey(key):
			e = fmt.Errorf("Unknown sender")
		case t == trusted || t == blocked:
			if len(ident.people) >= 2000 && ident.people[key].Key == "" {
				e = fmt.Errorf("The list is full")
				break
			}
			ident.people[key] = person{key, cleanName(r.FormValue("name")), t, time.Now().Unix()}
			e = savePeople()
		default:
			delete(ident.people, key)
			e = savePeople()
		}
	default:
		return false
	}
	if e != nil {
		http.Error(w, e.Error(), 400)
		return true
	}
	type row struct {
		person
		Fingerprint string
	}
	out := struct {
		Name, Key, Fingerprint, Backup string
		People                         []row
	}{Name: ident.Name, Backup: backup, People: []row{}}
	if ident.key != nil {
		out.Key = hex.EncodeToString(ident.key.Public().(ed25519.PublicKey))
		out.Fingerprint = fingerprint(out.Key)
	}
	for _, p := range ident.people {
		out.People = append(out.People, row{p, fingerprint(p.Key)})
	}
	sort.Slice(out.People, func(i, j int) bool { return out.People[i].Added > out.People[j].Added })
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
	return true
}
