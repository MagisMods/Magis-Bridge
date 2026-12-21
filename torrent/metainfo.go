package torrent

import (
	"crypto/sha1"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Hash [20]byte

func (h Hash) String() string { return hex.EncodeToString(h[:]) }

type File struct {
	Path   []string // below the torrent's own folder; empty for a single file
	Length int64
	Pad    bool // filler between files, never written to disk
	Offset int64
}
type Info struct {
	Name        string
	PieceLength int64
	Pieces      []Hash
	Files       []File
	Length      int64
	Private     bool
	Single      bool
}
type Torrent struct {
	Info
	InfoHash Hash
	Trackers [][]string // tiers
	raw      []byte     // exact info bytes; the hash covers them
}

var ErrV2 = errors.New("this is a v2-only torrent, which is not supported yet")

const (
	maxMeta   = 32 << 20
	maxFiles  = 100000
	maxPieces = 2 << 20
	maxTotal  = 1 << 44
)

// Parse reads a .torrent file.
func Parse(b []byte) (*Torrent, error) {
	if len(b) > maxMeta {
		return nil, errors.New("torrent file is too large")
	}
	v, spans, e := decode(b)
	if e != nil {
		return nil, e
	}
	top, ok := v.(map[string]any)
	span, has := spans["info"]
	if !ok || !has {
		return nil, errors.New("torrent has no info section")
	}
	t, e := ParseInfo(b[span[0]:span[1]])
	if e != nil {
		return nil, e
	}
	if tiers, ok := top["announce-list"].([]any); ok {
		for _, x := range tiers {
			list, _ := x.([]any)
			var tier []string
			for _, y := range list {
				if s, ok := y.(string); ok && validTracker(s) && len(tier) < 20 {
					tier = append(tier, s)
				}
			}
			if len(tier) > 0 && len(t.Trackers) < 20 {
				t.Trackers = append(t.Trackers, tier)
			}
		}
	}
	if s := str(top, "announce"); len(t.Trackers) == 0 && validTracker(s) {
		t.Trackers = [][]string{{s}}
	}
	return t, nil
}

// ParseInfo reads the info section alone, as received from peers for a magnet.
func ParseInfo(raw []byte) (*Torrent, error) {
	v, _, e := decode(raw)
	m, ok := v.(map[string]any)
	if e != nil || !ok {
		return nil, errBencode
	}
	pieces := str(m, "pieces")
	if num(m, "meta version") == 2 && pieces == "" {
		return nil, ErrV2
	}
	t := &Torrent{raw: append([]byte(nil), raw...), InfoHash: sha1.Sum(raw)}
	t.Name, t.PieceLength, t.Private = str(m, "name"), num(m, "piece length"), num(m, "private") == 1
	if !safePart(t.Name) || t.PieceLength < 1<<10 || t.PieceLength > 64<<20 || len(pieces) == 0 || len(pieces)%20 != 0 || len(pieces)/20 > maxPieces {
		return nil, errors.New("invalid torrent fields")
	}
	list, many := m["files"].([]any)
	if n := num(m, "length"); !many {
		if n < 0 {
			return nil, errors.New("torrent has no files")
		}
		t.Single, t.Files, t.Length = true, []File{{Length: n}}, n
	} else {
		if len(list) == 0 || len(list) > maxFiles || n >= 0 {
			return nil, errors.New("invalid file list")
		}
		seen := map[string]bool{}
		dirs := map[string]bool{}
		for _, x := range list {
			d, _ := x.(map[string]any)
			f := File{Length: num(d, "length"), Pad: strings.Contains(str(d, "attr"), "p"), Offset: t.Length}
			parts, _ := d["path"].([]any)
			if f.Length < 0 || f.Length > maxTotal || len(parts) == 0 || len(parts) > 32 || strings.Contains(str(d, "attr"), "l") {
				return nil, errors.New("invalid file entry")
			}
			key := ""
			for i, p := range parts {
				s, _ := p.(string)
				if !safePart(s) {
					return nil, fmt.Errorf("unsafe file name %q", s)
				}
				f.Path = append(f.Path, s)
				key += "/" + strings.ToLower(s) // Windows ignores case
				if i < len(parts)-1 {
					dirs[key] = true
				}
			}
			if !f.Pad {
				if seen[key] {
					return nil, errors.New("two files have the same name")
				}
				seen[key] = true
			}
			t.Length += f.Length
			if t.Length > maxTotal {
				return nil, errors.New("torrent is too large")
			}
			t.Files = append(t.Files, f)
		}
		for k := range seen {
			if dirs[k] {
				return nil, errors.New("a file and a folder have the same name")
			}
		}
	}
	if t.Length > maxTotal || int64(len(pieces)/20) != (t.Length+t.PieceLength-1)/t.PieceLength {
		return nil, errors.New("piece count does not match the size")
	}
	for i := 0; i < len(pieces); i += 20 {
		t.Pieces = append(t.Pieces, Hash([]byte(pieces[i:i+20])))
	}
	return t, nil
}

// safePart accepts one name that is safe on Windows and Linux.
func safePart(s string) bool {
	if s == "" || s == "." || s == ".." || len(s) > 240 || !utf8.ValidString(s) || strings.ContainsAny(s, `<>:"/\|?*`) || strings.HasSuffix(s, ".") || strings.HasSuffix(s, " ") {
		return false
	}
	if strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
		return false
	}
	stem, _, _ := strings.Cut(strings.ToUpper(s), ".")
	switch stem = strings.TrimRight(stem, " "); stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return false
	}
	r := []rune(stem)
	return !(len(r) == 4 && (string(r[:3]) == "COM" || string(r[:3]) == "LPT") && strings.ContainsRune("0123456789¹²³", r[3]))
}
func validTracker(s string) bool {
	u, e := url.Parse(s)
	return e == nil && len(s) < 2048 && u.Hostname() != "" && u.User == nil && (u.Scheme == "http" || u.Scheme == "https" || u.Scheme == "udp" && u.Port() != "")
}

// PieceSize is the length of piece i; the last one can be shorter.
func (t *Info) PieceSize(i int) int64 {
	return min(t.PieceLength, t.Length-int64(i)*t.PieceLength)
}

// Create makes a v1 torrent from a file or folder.
func Create(root string, pieceLength int64, trackers []string, private bool) (*Torrent, []byte, error) {
	root, e := filepath.Abs(root)
	if e != nil {
		return nil, nil, e
	}
	info := map[string]any{"name": filepath.Base(root), "piece length": pieceLength}
	if private {
		info["private"] = 1
	}
	var paths []string
	var files []any
	st, e := os.Lstat(root)
	if e != nil {
		return nil, nil, e
	}
	if st.Mode().IsRegular() {
		paths = []string{root}
		info["length"] = st.Size()
	} else {
		e = filepath.WalkDir(root, func(p string, d os.DirEntry, e error) error {
			if e != nil || d.IsDir() {
				return e
			}
			if !d.Type().IsRegular() {
				return fmt.Errorf("%s is not a regular file", p)
			}
			i, e := d.Info()
			if e != nil {
				return e
			}
			rel, _ := filepath.Rel(root, p)
			var parts []any
			for _, x := range strings.Split(filepath.ToSlash(rel), "/") {
				parts = append(parts, x)
			}
			paths = append(paths, p)
			files = append(files, map[string]any{"length": i.Size(), "path": parts})
			return nil
		})
		if e != nil {
			return nil, nil, e
		}
		info["files"] = files
	}
	if pieceLength < 16<<10 || pieceLength > 64<<20 || pieceLength&(pieceLength-1) != 0 {
		return nil, nil, errors.New("piece length must be a power of two between 16 KB and 64 MB")
	}
	var hashes []byte
	h, n := sha1.New(), int64(0)
	for _, p := range paths {
		f, e := os.Open(p)
		if e != nil {
			return nil, nil, e
		}
		for {
			var c int64
			c, e = io.CopyN(h, f, pieceLength-n)
			if n += c; n == pieceLength {
				hashes = h.Sum(hashes)
				h.Reset()
				n = 0
			}
			if e != nil {
				break
			}
		}
		f.Close()
		if e != io.EOF {
			return nil, nil, e
		}
	}
	if n > 0 {
		hashes = h.Sum(hashes)
	}
	info["pieces"] = string(hashes)
	top := map[string]any{"info": info, "created by": "Magis Bridge"}
	var tiers []any
	for _, x := range trackers {
		if !validTracker(x) {
			return nil, nil, fmt.Errorf("invalid tracker %q", x)
		}
		tiers = append(tiers, []any{x})
	}
	if len(trackers) > 0 {
		top["announce"], top["announce-list"] = trackers[0], tiers
	}
	b := encode(top)
	t, e := Parse(b)
	return t, b, e
}

type Magnet struct {
	InfoHash Hash
	Name     string
	Trackers []string
}

func ParseMagnet(s string) (m Magnet, e error) {
	u, e := url.Parse(s)
	if e != nil || u.Scheme != "magnet" || len(s) > 16<<10 {
		return m, errors.New("not a magnet link")
	}
	q, e := url.ParseQuery(u.RawQuery)
	if e != nil {
		return m, errors.New("not a magnet link")
	}
	found, v2 := false, false
	for _, x := range q["xt"] {
		if strings.HasPrefix(x, "urn:btmh:") {
			v2 = true
		}
		v, ok := strings.CutPrefix(x, "urn:btih:")
		if !ok {
			continue
		}
		b, bad := hex.DecodeString(v)
		if len(v) == 32 {
			b, bad = base32.StdEncoding.DecodeString(strings.ToUpper(v))
		}
		if bad != nil || len(b) != 20 {
			return m, errors.New("invalid magnet hash")
		}
		m.InfoHash, found = Hash(b), true
	}
	if !found {
		if v2 {
			return m, ErrV2
		}
		return m, errors.New("magnet has no hash")
	}
	m.Name = q.Get("dn")
	for _, x := range q["tr"] {
		if validTracker(x) && len(m.Trackers) < 50 {
			m.Trackers = append(m.Trackers, x)
		}
	}
	return m, nil
}
func (t *Torrent) Magnet() string {
	q := url.Values{"dn": {t.Name}}
	for _, tier := range t.Trackers {
		q["tr"] = append(q["tr"], tier...)
	}
	return "magnet:?xt=urn:btih:" + t.InfoHash.String() + "&" + q.Encode()
}
