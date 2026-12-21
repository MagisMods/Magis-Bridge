package main

import (
	"os"
	"testing"
)

func BenchmarkScan(b *testing.B) {
	d := b.TempDir()
	data := make([]byte, 256<<20)
	if e := os.WriteFile(d+"/game.pak", data, 0600); e != nil {
		b.Fatal(e)
	}
	b.SetBytes(int64(len(data)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		v, e := prepareFolder(d, nil)
		if e != nil {
			b.Fatal(e)
		}
		if e = recheck(v, nil); e != nil {
			b.Fatal(e)
		}
	}
}
