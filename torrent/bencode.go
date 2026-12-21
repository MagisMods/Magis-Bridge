// Package torrent is a separate BitTorrent engine for Magis Bridge. It is not
// connected to the app yet. It is original code written from the published
// protocol documents (BEP 3, 9, 15, 20, 23 and 27) and uses only Go's standard
// library.
package torrent

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
)

// Bencoded values are int64, string, []any and map[string]any.
var errBencode = errors.New("invalid bencoding")

const maxDepth = 32

type decoder struct {
	b     []byte
	at    int
	depth int
	spans map[string][2]int // where each top-level value starts and ends
}

// decode reads one complete value and refuses anything after it.
func decode(b []byte) (any, map[string][2]int, error) {
	d := &decoder{b: b, spans: map[string][2]int{}}
	v, e := d.value()
	if e == nil && d.at != len(b) {
		e = errBencode
	}
	return v, d.spans, e
}
func (d *decoder) value() (any, error) {
	if d.at >= len(d.b) || d.depth > maxDepth {
		return nil, errBencode
	}
	switch c := d.b[d.at]; {
	case c == 'i':
		d.at++
		return d.number('e')
	case c >= '0' && c <= '9':
		return d.text()
	case c == 'l':
		d.at++
		d.depth++
		defer func() { d.depth-- }()
		out := []any{}
		for d.at < len(d.b) && d.b[d.at] != 'e' {
			v, e := d.value()
			if e != nil {
				return nil, e
			}
			out = append(out, v)
		}
		if d.at >= len(d.b) {
			return nil, errBencode
		}
		d.at++
		return out, nil
	case c == 'd':
		d.at++
		d.depth++
		defer func() { d.depth-- }()
		out := map[string]any{}
		last, first := "", true
		for d.at < len(d.b) && d.b[d.at] != 'e' {
			k, e := d.text()
			if e != nil {
				return nil, e
			}
			if !first && k <= last { // keys must be sorted and unique
				return nil, errBencode
			}
			last, first = k, false
			start := d.at
			v, e := d.value()
			if e != nil {
				return nil, e
			}
			if d.depth == 1 {
				d.spans[k] = [2]int{start, d.at}
			}
			out[k] = v
		}
		if d.at >= len(d.b) {
			return nil, errBencode
		}
		d.at++
		return out, nil
	}
	return nil, errBencode
}
func (d *decoder) number(end byte) (int64, error) {
	n := bytes.IndexByte(d.b[d.at:min(len(d.b), d.at+21)], end)
	if n < 1 {
		return 0, errBencode
	}
	s := string(d.b[d.at : d.at+n])
	v, e := strconv.ParseInt(s, 10, 64)
	if e != nil || strconv.FormatInt(v, 10) != s { // no "+1", "01" or "-0"
		return 0, errBencode
	}
	d.at += n + 1
	return v, nil
}
func (d *decoder) text() (string, error) {
	n, e := d.number(':')
	if e != nil || n < 0 || n > int64(len(d.b)-d.at) {
		return "", errBencode
	}
	s := string(d.b[d.at : d.at+int(n)])
	d.at += int(n)
	return s, nil
}

func encode(v any) []byte {
	var b bytes.Buffer
	write(&b, v)
	return b.Bytes()
}
func write(b *bytes.Buffer, v any) {
	switch x := v.(type) {
	case int:
		fmt.Fprintf(b, "i%de", x)
	case int64:
		fmt.Fprintf(b, "i%de", x)
	case string:
		fmt.Fprintf(b, "%d:%s", len(x), x)
	case []any:
		b.WriteByte('l')
		for _, y := range x {
			write(b, y)
		}
		b.WriteByte('e')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteByte('d')
		for _, k := range keys {
			write(b, k)
			write(b, x[k])
		}
		b.WriteByte('e')
	default:
		panic("torrent: unsupported value")
	}
}

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }
func num(m map[string]any, k string) int64 {
	if n, ok := m[k].(int64); ok {
		return n
	}
	return math.MinInt64
}
