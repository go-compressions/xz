package xz_test

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/go-compressions/xz/lzma"
)

var (
	lzmaCorpusOnce sync.Once
	lzmaCorpusRaw  int
	lzmaCorpusPkd  []byte
)

// lzmaCorpus compresses once, with this library's preset-6 encoder (whose
// output is byte-identical to xz --format=lzma), the file named by
// XZBENCH_FILE, else the go command of the running toolchain, else the test
// binary itself: a Go executable, the corpus of the performance audit.
func lzmaCorpus(b *testing.B) ([]byte, int) {
	lzmaCorpusOnce.Do(func() {
		path := os.Getenv("XZBENCH_FILE")
		if path == "" {
			path = filepath.Join(runtime.GOROOT(), "bin", "go")
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			exe, _ := os.Executable()
			if raw, err = os.ReadFile(exe); err != nil {
				return
			}
		}
		var out bytes.Buffer
		w, err := lzma.NewWriter(&out)
		if err != nil {
			return
		}
		if _, err = w.Write(raw); err != nil {
			return
		}
		if err = w.Close(); err != nil {
			return
		}
		lzmaCorpusRaw, lzmaCorpusPkd = len(raw), out.Bytes()
	})
	if lzmaCorpusPkd == nil {
		b.Skip("no corpus")
	}
	return lzmaCorpusPkd, lzmaCorpusRaw
}

// BenchmarkLZMADecode decodes the corpus through lzma.NewReader (an in-memory
// source, as xz.NewReader over a byte slice).
func BenchmarkLZMADecode(b *testing.B) {
	pkd, raw := lzmaCorpus(b)
	b.SetBytes(int64(raw))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		r, err := lzma.NewReader(bytes.NewReader(pkd))
		if err != nil {
			b.Fatal(err)
		}
		if n, err := io.Copy(io.Discard, r); err != nil || int(n) != raw {
			b.Fatal(n, err)
		}
	}
}
