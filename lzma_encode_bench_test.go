package xz_test

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/go-compressions/xz/lzma"
)

// BenchmarkLZMAEncode encodes the file named by XZBENCH_FILE, else the go
// command of the running toolchain (a Go executable, the corpus of the
// performance audit), at presets 0, 6 and 9. The size metric is the output
// size in bytes, so a speed change that grows the output is visible.
func BenchmarkLZMAEncode(b *testing.B) {
	path := os.Getenv("XZBENCH_FILE")
	if path == "" {
		path = filepath.Join(runtime.GOROOT(), "bin", "go")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		b.Skip("no corpus:", err)
	}
	for _, preset := range []int{0, 6, 9} {
		b.Run(fmt.Sprintf("p%d", preset), func(b *testing.B) {
			cfg, err := lzma.PresetWriterConfig(preset, false)
			if err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(raw)))
			b.ReportAllocs()
			var size int64
			for b.Loop() {
				cw := &countWriter{}
				w, err := lzma.NewWriterConfig(cw, cfg)
				if err != nil {
					b.Fatal(err)
				}
				if _, err := w.Write(raw); err != nil {
					b.Fatal(err)
				}
				if err := w.Close(); err != nil {
					b.Fatal(err)
				}
				size = cw.n
			}
			b.ReportMetric(float64(size), "out-bytes")
		})
	}
}

type countWriter struct{ n int64 }

func (c *countWriter) Write(p []byte) (int, error) { c.n += int64(len(p)); return len(p), nil }

var _ io.Writer = (*countWriter)(nil)
