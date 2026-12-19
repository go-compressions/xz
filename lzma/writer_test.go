package lzma_test

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/go-compressions/xz/lzma"
)

// writerCorpus builds deterministic inputs that exercise literals, short and
// long matches, repeated distances, and incompressible data.
func writerCorpus(t testing.TB) map[string][]byte {
	rng := rand.New(rand.NewSource(1))
	m := map[string][]byte{
		"empty":  {},
		"one":    {'a'},
		"two":    []byte("ab"),
		"zeros":  make([]byte, 300000),
		"abcabc": bytes.Repeat([]byte("abc"), 50000),
	}
	r := make([]byte, 70000)
	rng.Read(r)
	m["random"] = r
	words := []string{"the", "quick", "brown", "fox", "jumps", "over", "lazy", "dog", "lzma", "xz", "\n", " ", "firmware", "kernel"}
	var txt bytes.Buffer
	for txt.Len() < 400000 {
		txt.WriteString(words[rng.Intn(len(words))])
		txt.WriteByte(' ')
	}
	m["words"] = txt.Bytes()
	mix := make([]byte, 0, 200000)
	for len(mix) < 200000 {
		if rng.Intn(3) == 0 {
			b := make([]byte, rng.Intn(300)+1)
			rng.Read(b)
			mix = append(mix, b...)
		} else if len(mix) > 10 {
			s := rng.Intn(len(mix) - 1)
			n := rng.Intn(400) + 1
			if s+n > len(mix) {
				n = len(mix) - s
			}
			mix = append(mix, mix[s:s+n]...)
		}
	}
	m["mix"] = mix
	if exe, err := os.Executable(); err == nil {
		if b, err := os.ReadFile(exe); err == nil && len(b) > 0 {
			if len(b) > 1<<20 {
				b = b[:1<<20]
			}
			m["live-testbinary"] = b
		}
	}
	for _, f := range []string{"../README.md", "writer.go", "lzma.go"} {
		if b, err := os.ReadFile(filepath.FromSlash(f)); err == nil {
			m["live-"+filepath.Base(f)] = b
		}
	}
	return m
}

// goldenFile maps "<input>/<preset>" to the SHA-256 of what
// `xz --format=lzma -T1 -<preset>` (liblzma 5.8.4) produced for the
// deterministic inputs of writerCorpus (those not named live-*). It lets the
// byte-identity check run where xz is not installed. Regenerate with
// `go test ./lzma -run TestWriterMatchesXZ -update-golden` (needs xz).
const goldenFile = "testdata/lzma-alone-golden.txt"

// goldenData is embedded: the emulated CI lanes run the compiled test binary
// outside the source tree.
//
//go:embed testdata/lzma-alone-golden.txt
var goldenData string

var updateGolden = flag.Bool("update-golden", false, "rewrite "+goldenFile+" from the xz command")

func goldenKeys() []string {
	var keys []string
	for name := range writerCorpus(nil) {
		if strings.HasPrefix(name, "live-") {
			continue
		}
		for p := 0; p <= 9; p++ {
			keys = append(keys, fmt.Sprintf("%s/-%d", name, p))
		}
		for _, p := range []int{0, 3, 6, 9} {
			keys = append(keys, fmt.Sprintf("%s/-%de", name, p))
		}
	}
	sort.Strings(keys)
	return keys
}

func parseArg(k string) (name string, preset int, ext bool) {
	i := strings.LastIndex(k, "/-")
	name, arg := k[:i], k[i+2:]
	if strings.HasSuffix(arg, "e") {
		ext, arg = true, arg[:len(arg)-1]
	}
	preset, _ = strconv.Atoi(arg)
	return
}

// Extra golden entries pin what the preset grid cannot: non-default
// lc/lp/pb (a wrong literal or position mask changes the stream) and an input
// longer than the window of a small dictionary (a window move that mishandles
// offsets changes it). Keys read "<input>/-<preset>[e],lc=,lp=,pb=,dict=";
// xz is given the same through --lzma1.
type extraSpec struct {
	input      string
	preset     int
	ext        bool
	lc, lp, pb int
	dictSize   uint32
}

func (s extraSpec) key() string {
	e := ""
	if s.ext {
		e = "e"
	}
	return fmt.Sprintf("%s/-%d%s,lc=%d,lp=%d,pb=%d,dict=%d", s.input, s.preset, e, s.lc, s.lp, s.pb, s.dictSize)
}

func (s extraSpec) xzArgs() []string {
	e := ""
	if s.ext {
		e = "e"
	}
	return []string{fmt.Sprintf("--lzma1=preset=%d%s,lc=%d,lp=%d,pb=%d,dict=%d", s.preset, e, s.lc, s.lp, s.pb, s.dictSize)}
}

func (s extraSpec) config() lzma.WriterConfig {
	c := cfg(s.preset, s.ext)
	c.LC, c.LP, c.PB, c.DictSize = s.lc, s.lp, s.pb, s.dictSize
	return c
}

func extraSpecs() []extraSpec {
	var out []extraSpec
	for _, lcp := range [][3]int{{1, 3, 0}, {4, 0, 4}, {0, 4, 1}, {0, 0, 0}} {
		for _, p := range []int{0, 3, 6} {
			out = append(out, extraSpec{"mix", p, false, lcp[0], lcp[1], lcp[2], 65536})
		}
	}
	out = append(out, extraSpec{"mix", 3, true, 2, 2, 3, 65536})
	for _, p := range []int{0, 3, 6} {
		out = append(out, extraSpec{"big", p, false, 3, 0, 2, 4096})
	}
	out = append(out, extraSpec{"big", 9, true, 3, 0, 2, 4096})
	return out
}

// bigInput is about 1.3 MiB of literals and repeats, longer than the window of
// a 4096-byte dictionary (about 520 KiB) so that the window moves twice.
func bigInput() []byte {
	rng := rand.New(rand.NewSource(7))
	b := make([]byte, 0, 1400000)
	for len(b) < 1300000 {
		if rng.Intn(4) == 0 || len(b) < 64 {
			lit := make([]byte, rng.Intn(200)+1)
			rng.Read(lit)
			b = append(b, lit...)
		} else {
			n := rng.Intn(300) + 2
			d := rng.Intn(min(len(b), 3000)) + 1
			for i := 0; i < n; i++ {
				b = append(b, b[len(b)-d])
			}
		}
	}
	return b
}

func TestWriterGolden(t *testing.T) {
	corpus := writerCorpus(t)
	corpus["big"] = bigInput()
	if *updateGolden {
		xz := xzPath(t)
		var b strings.Builder
		for _, k := range goldenKeys() {
			name, p, ext := parseArg(k)
			arg := fmt.Sprintf("-%d", p)
			if ext {
				arg += "e"
			}
			sum := sha256.Sum256(xzCompress(t, xz, []string{arg}, corpus[name]))
			fmt.Fprintf(&b, "%s %x\n", k, sum)
		}
		for _, s := range extraSpecs() {
			sum := sha256.Sum256(xzCompress(t, xz, s.xzArgs(), corpus[s.input]))
			fmt.Fprintf(&b, "%s %x\n", s.key(), sum)
		}
		if err := os.WriteFile(filepath.FromSlash(goldenFile), []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(goldenData), "\n") {
		f := strings.Fields(line)
		want[f[0]] = f[1]
	}
	keys := goldenKeys()
	if len(want) != len(keys)+len(extraSpecs()) {
		t.Fatalf("golden has %d entries, corpus needs %d", len(want), len(keys)+len(extraSpecs()))
	}
	for _, s := range extraSpecs() {
		t.Run(s.key(), func(t *testing.T) {
			// Under -short the emulated lanes run this: keep the big input
			// to the two cheapest presets.
			if testing.Short() && s.input == "big" && s.preset > 3 {
				t.Skip("short")
			}
			sum := sha256.Sum256(compress(t, s.config(), corpus[s.input], 0))
			if got := fmt.Sprintf("%x", sum); got != want[s.key()] {
				t.Fatalf("output differs from xz: sha256 %s, want %s", got, want[s.key()])
			}
		})
	}
	for _, k := range keys {
		name, p, ext := parseArg(k)
		if testing.Short() && (len(corpus[name]) > 100000 && p%3 != 0) {
			continue
		}
		t.Run(k, func(t *testing.T) {
			sum := sha256.Sum256(compress(t, cfg(p, ext), corpus[name], 0))
			if got := fmt.Sprintf("%x", sum); got != want[k] {
				t.Fatalf("output differs from xz: sha256 %s, want %s", got, want[k])
			}
		})
	}
}

func compress(t testing.TB, c lzma.WriterConfig, data []byte, chunk int) []byte {
	// A panic inside the encoder is reported as a failed comparison of this
	// input, not as a crash that hides which check broke.
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("encoder panicked on %d bytes with %+v: %v", len(data), c, r)
		}
	}()
	var out bytes.Buffer
	w, err := lzma.NewWriterConfig(&out, c)
	if err != nil {
		t.Fatal(err)
	}
	if chunk <= 0 {
		chunk = len(data) + 1
	}
	for p := data; len(p) > 0; {
		n := min(chunk, len(p))
		if _, err := w.Write(p[:n]); err != nil {
			t.Fatal(err)
		}
		p = p[n:]
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func cfg(preset int, extreme bool) lzma.WriterConfig {
	c := lzma.DefaultWriterConfig()
	c.Preset, c.Extreme = preset, extreme
	return c
}

func xzPath(t testing.TB) string {
	p, err := exec.LookPath("xz")
	if err != nil {
		t.Skip("xz not installed")
	}
	return p
}

func TestWriterRoundTrip(t *testing.T) {
	for name, data := range writerCorpus(t) {
		for _, p := range []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9} {
			t.Run(fmt.Sprintf("%s/p%d", name, p), func(t *testing.T) {
				z := compress(t, cfg(p, false), data, 0)
				r, err := lzma.NewReader(bytes.NewReader(z))
				if err != nil {
					t.Fatal(err)
				}
				got, err := io.ReadAll(r)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, data) {
					t.Fatalf("round trip mismatch (%d vs %d bytes)", len(got), len(data))
				}
			})
		}
	}
}

func xzCompress(t testing.TB, xz string, args []string, data []byte) []byte {
	cmd := exec.Command(xz, append([]string{"--format=lzma", "-T1", "-c"}, args...)...)
	cmd.Stdin = bytes.NewReader(data)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("xz: %v: %s", err, errb.String())
	}
	return out.Bytes()
}

// TestWriterMatchesXZ is the oracle: the port must be byte-identical to
// `xz --format=lzma -N` (liblzma 5.8.x) on every preset.
func TestWriterMatchesXZ(t *testing.T) {
	xz := xzPath(t)
	for name, data := range writerCorpus(t) {
		for p := 0; p <= 9; p++ {
			for _, ext := range []bool{false, true} {
				if ext && (testing.Short() || len(data) > 450000 || p%3 != 0) {
					continue
				}
				arg := fmt.Sprintf("-%d", p)
				if ext {
					arg += "e"
				}
				t.Run(fmt.Sprintf("%s/%s", name, arg), func(t *testing.T) {
					want := xzCompress(t, xz, []string{arg}, data)
					got := compress(t, cfg(p, ext), data, 0)
					if !bytes.Equal(got, want) {
						t.Fatalf("differs from xz %s: got %d bytes, want %d (first diff at %d)",
							arg, len(got), len(want), firstDiff(got, want))
					}
				})
			}
		}
	}
}

func firstDiff(a, b []byte) int {
	n := min(len(a), len(b))
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

// TestWriterXZDecodes round-trips through the reference decoder.
func TestWriterXZDecodes(t *testing.T) {
	xz := xzPath(t)
	for name, data := range writerCorpus(t) {
		for _, p := range []int{0, 6, 9} {
			t.Run(fmt.Sprintf("%s/p%d", name, p), func(t *testing.T) {
				z := compress(t, cfg(p, false), data, 0)
				cmd := exec.Command(xz, "-dc", "--format=lzma")
				cmd.Stdin = bytes.NewReader(z)
				var out bytes.Buffer
				cmd.Stdout = &out
				if err := cmd.Run(); err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(out.Bytes(), data) {
					t.Fatal("xz -dc mismatch")
				}
			})
		}
	}
}

// TestWriterChunkingIndependent checks that Write boundaries do not change
// the output.
func TestWriterChunkingIndependent(t *testing.T) {
	data := writerCorpus(t)["mix"]
	for _, p := range []int{1, 6} {
		for _, chunk := range []int{1, 7, 4096, 65537} {
			if chunk == 1 && testing.Short() {
				continue
			}
			got := compress(t, cfg(p, false), data[:60000], chunk)
			ref := compress(t, cfg(p, false), data[:60000], 0)
			if !bytes.Equal(got, ref) {
				t.Fatalf("preset %d chunk %d: output depends on chunking", p, chunk)
			}
		}
	}
}

// hugeInt returns v shifted left by 32 when int is 64 bits wide, and v
// unchanged otherwise: the 64-bit values that used to alias small ones when
// truncated to uint32 (a constant 1<<32+6 would not compile on 32-bit).
func hugeInt(v int) int {
	if strconv.IntSize == 64 {
		return v + 1<<(strconv.IntSize/2)
	}
	return v + 100 // out of range for every field on 32-bit
}

func TestWriterConfigErrors(t *testing.T) {
	mod := func(f func(c *lzma.WriterConfig)) lzma.WriterConfig {
		c := cfg(6, false)
		f(&c)
		return c
	}
	bad := map[string]lzma.WriterConfig{
		"preset 10":         mod(func(c *lzma.WriterConfig) { c.Preset = 10 }),
		"preset -1":         mod(func(c *lzma.WriterConfig) { c.Preset = -1 }),
		"preset max int":    mod(func(c *lzma.WriterConfig) { c.Preset = math.MaxInt }),
		"preset min int":    mod(func(c *lzma.WriterConfig) { c.Preset = math.MinInt }),
		"preset 2^32+6":     mod(func(c *lzma.WriterConfig) { c.Preset = hugeInt(6) }),
		"preset -(2^32)+6":  mod(func(c *lzma.WriterConfig) { c.Preset = 6 - hugeInt(0) }),
		"lc 5":              mod(func(c *lzma.WriterConfig) { c.LC = 5 }),
		"lc -1":             mod(func(c *lzma.WriterConfig) { c.LC = -1 }),
		"lc 2^32+3":         mod(func(c *lzma.WriterConfig) { c.LC = hugeInt(3) }),
		"lc min int":        mod(func(c *lzma.WriterConfig) { c.LC = math.MinInt }),
		"lp 5":              mod(func(c *lzma.WriterConfig) { c.LP = 5 }),
		"lp -1":             mod(func(c *lzma.WriterConfig) { c.LP = -1 }),
		"lp 2^32":           mod(func(c *lzma.WriterConfig) { c.LP = hugeInt(0) }),
		"pb 5":              mod(func(c *lzma.WriterConfig) { c.PB = 5 }),
		"pb -1":             mod(func(c *lzma.WriterConfig) { c.PB = -1 }),
		"pb 2^32+2":         mod(func(c *lzma.WriterConfig) { c.PB = hugeInt(2) }),
		"pb max int":        mod(func(c *lzma.WriterConfig) { c.PB = math.MaxInt }),
		"lc+lp 5":           mod(func(c *lzma.WriterConfig) { c.LC, c.LP = 4, 1 }),
		"dict 4095":         mod(func(c *lzma.WriterConfig) { c.DictSize = 4095 }),
		"dict max+1":        mod(func(c *lzma.WriterConfig) { c.DictSize = lzma.MaxDictSize + 1 }),
		"dict 2^31":         mod(func(c *lzma.WriterConfig) { c.DictSize = 1 << 31 }),
		"zero value":        {},
		"literal":           {Preset: 9, LC: 3, PB: 2},
		"literal with dict": {Preset: 6, LC: 3, PB: 2, DictSize: 4096},
	}
	for name, c := range bad {
		_, err := lzma.NewWriterConfig(io.Discard, c)
		if !errors.Is(err, lzma.ErrWriterConfig) {
			t.Errorf("%s: accepted or wrong error: %v", name, err)
		}
	}
	c := cfg(6, false)
	c.DictSize = 4096
	if _, err := lzma.NewWriterConfig(io.Discard, c); err != nil {
		t.Fatal(err)
	}
	// The cause is kept, not dropped.
	c.DictSize = 4095
	_, err := lzma.NewWriterConfig(io.Discard, c)
	if err == nil || err.Error() == lzma.ErrWriterConfig.Error() {
		t.Fatalf("the underlying error was dropped: %v", err)
	}
}

func TestPresetWriterConfig(t *testing.T) {
	for p := range 10 {
		for _, ext := range []bool{false, true} {
			c, err := lzma.PresetWriterConfig(p, ext)
			if err != nil {
				t.Fatal(err)
			}
			if c.Preset != p || c.Extreme != ext || c.LC != 3 || c.LP != 0 || c.PB != 2 || c.DictSize != 0 {
				t.Errorf("preset %d%v: %+v", p, ext, c)
			}
		}
	}
	for _, p := range []int{-1, 10, math.MaxInt, math.MinInt, hugeInt(6)} {
		if _, err := lzma.PresetWriterConfig(p, false); !errors.Is(err, lzma.ErrWriterConfig) {
			t.Errorf("preset %d: %v", p, err)
		}
	}
	if c := lzma.DefaultWriterConfig(); c.Preset != 6 || c.Extreme || c.LC != 3 || c.PB != 2 {
		t.Errorf("default: %+v", c)
	}
}

// An explicit lc=lp=pb=0 stays expressible, and differs from the preset's.
func TestWriterExplicitZeroLiteralParams(t *testing.T) {
	data := writerCorpus(t)["words"][:50000]
	c := cfg(6, false)
	c.LC, c.LP, c.PB = 0, 0, 0
	z := compress(t, c, data, 0)
	if z[0] != 0 {
		t.Fatalf("props byte %#x, want 0", z[0])
	}
	if bytes.Equal(z, compress(t, cfg(6, false), data, 0)) {
		t.Fatal("lc=lp=pb=0 gave the default stream")
	}
}

// shortWriter accepts one byte less than asked and reports success.
type shortWriter struct{ calls int }

func (s *shortWriter) Write(p []byte) (int, error) {
	s.calls++
	if len(p) == 0 {
		return 0, nil
	}
	return len(p) - 1, nil
}

func TestWriterShortWrite(t *testing.T) {
	// On the header.
	w, _ := lzma.NewWriter(&shortWriter{})
	if _, err := w.Write([]byte("abc")); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("Write = %v", err)
	}
	if err := w.Close(); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("Close = %v", err)
	}
	// On the output only: the header goes through whole.
	hdr := &headerThenShort{}
	w, _ = lzma.NewWriter(hdr)
	if _, err := w.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("Close = %v", err)
	}
	// On the output of a Write.
	hdr = &headerThenShort{}
	w, _ = lzma.NewWriter(hdr)
	big := make([]byte, 3<<20)
	rand.New(rand.NewSource(5)).Read(big)
	if _, err := w.Write(big); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("Write of random data = %v", err)
	}
}

// headerThenShort takes the first write (the header) whole, then drops a byte.
type headerThenShort struct{ calls int }

func (s *headerThenShort) Write(p []byte) (int, error) {
	s.calls++
	if s.calls == 1 {
		return len(p), nil
	}
	return len(p) - 1, nil
}

// recordWriter keeps the size of the largest single write and fails after
// failAfter bytes when failAfter > 0.
type recordWriter struct {
	maxWrite, total, failAfter int
}

func (r *recordWriter) Write(p []byte) (int, error) {
	r.maxWrite = max(r.maxWrite, len(p))
	r.total += len(p)
	if r.failAfter > 0 && r.total > r.failAfter {
		return 0, errBoom
	}
	return len(p), nil
}

// TestWriterBoundsBuffering: one large Write reaches the underlying writer in
// pieces of about one window, and an underlying error stops the compression
// of the rest of p.
func TestWriterBoundsBuffering(t *testing.T) {
	data := make([]byte, 6<<20)
	rand.New(rand.NewSource(3)).Read(data)
	c := cfg(0, false)
	c.DictSize = 4096
	rec := &recordWriter{}
	w, err := lzma.NewWriterConfig(rec, c)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := w.Write(data); n != len(data) || err != nil {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if rec.maxWrite > 2<<20 {
		t.Fatalf("one underlying write of %d bytes for a 6 MiB Write", rec.maxWrite)
	}
	rec = &recordWriter{failAfter: 1 << 20}
	w, _ = lzma.NewWriterConfig(rec, c)
	n, err := w.Write(data)
	if !errors.Is(err, errBoom) || n >= len(data)/2 {
		t.Fatalf("Write = %d, %v: the failure was seen only after most of p was compressed", n, err)
	}
}

// TestWriterDictBomb asserts a REFUSAL, before any allocation, for a
// dictionary size above the bound (as a caller forwarding an untrusted size
// would pass it), under a small memory limit.
func TestWriterDictBomb(t *testing.T) {
	old := debug.SetMemoryLimit(256 << 20)
	defer debug.SetMemoryLimit(old)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for _, d := range []uint32{lzma.MaxDictSize + 1, 1 << 31, 0xfffffffe, 0xffffffff} {
		c := cfg(9, true)
		c.DictSize = d
		if _, err := lzma.NewWriterConfig(io.Discard, c); !errors.Is(err, lzma.ErrWriterConfig) {
			t.Fatalf("dict %d: %v", d, err)
		}
	}
	runtime.ReadMemStats(&after)
	if grown := after.TotalAlloc - before.TotalAlloc; grown > 1<<20 {
		t.Fatalf("refusal allocated %d bytes", grown)
	}
}

func TestWriterHeader(t *testing.T) {
	z := compress(t, cfg(6, false), nil, 0)
	if !bytes.HasPrefix(z, []byte{0x5d, 0x00, 0x00, 0x80, 0x00, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}) {
		t.Fatalf("header % x", z[:13])
	}
}

func TestWriterClosed(t *testing.T) {
	w, _ := lzma.NewWriter(io.Discard)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("x")); err == nil {
		t.Fatal("write after close succeeded")
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

var errBoom = errors.New("boom")

// failWriter accepts ok writes, then fails every one, counting the attempts.
type failWriter struct {
	ok, calls int
}

func (f *failWriter) Write(p []byte) (int, error) {
	f.calls++
	if f.calls > f.ok {
		return 0, errBoom
	}
	return len(p), nil
}

func newFailing(t *testing.T, ok int) (*lzma.Writer, *failWriter) {
	t.Helper()
	f := &failWriter{ok: ok}
	w, err := lzma.NewWriter(f)
	if err != nil {
		t.Fatal(err)
	}
	return w, f
}

// TestWriterHeaderWriteFails: a failing underlying writer on the header is
// reported by Write, and stays reported (no further attempt) by Write and Close.
func TestWriterHeaderWriteFails(t *testing.T) {
	w, f := newFailing(t, 0)
	if n, err := w.Write([]byte("abc")); n != 0 || !errors.Is(err, errBoom) {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if n, err := w.Write([]byte("abc")); n != 0 || !errors.Is(err, errBoom) {
		t.Fatalf("second Write = %d, %v", n, err)
	}
	if err := w.Close(); !errors.Is(err, errBoom) {
		t.Fatalf("Close = %v", err)
	}
	if f.calls != 1 {
		t.Fatalf("%d writes attempted after the failure", f.calls)
	}
}

// TestWriterOutputWriteFailsOnClose: the header goes through, the final
// output does not.
func TestWriterOutputWriteFailsOnClose(t *testing.T) {
	w, f := newFailing(t, 1)
	if _, err := w.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); !errors.Is(err, errBoom) {
		t.Fatalf("Close = %v", err)
	}
	if err := w.Close(); !errors.Is(err, errBoom) {
		t.Fatalf("second Close = %v", err)
	}
	if f.calls != 2 {
		t.Fatalf("%d writes attempted, want 2", f.calls)
	}
}

// TestWriterOutputWriteFailsOnWrite: the encoder output of a large Write
// fails to reach the underlying writer.
func TestWriterOutputWriteFailsOnWrite(t *testing.T) {
	w, _ := newFailing(t, 1)
	data := writerCorpus(t)["random"]
	if n, err := w.Write(data); n != 0 || !errors.Is(err, errBoom) {
		t.Fatalf("Write = %d, %v", n, err)
	}
}

// TestWriterCloseTwice: the second Close writes nothing.
func TestWriterCloseTwice(t *testing.T) {
	var b bytes.Buffer
	w, _ := lzma.NewWriter(&b)
	if _, err := w.Write([]byte("hello hello hello")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	n := b.Len()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("second Close panicked: %v", r)
		}
	}()
	if err := w.Close(); err != nil || b.Len() != n {
		t.Fatalf("second Close = %v, %d extra bytes", err, b.Len()-n)
	}
}

func TestReaderConfigNegativeDictionary(t *testing.T) {
	c := lzma.ReaderConfig{MaxDictionary: -1}
	if err := c.Verify(); err == nil {
		t.Fatal("Verify accepted a negative MaxDictionary")
	}
	// A valid stream, so that only the configuration can make it fail.
	z := compress(t, cfg(6, false), []byte("hello"), 0)
	if _, err := c.NewReader(bytes.NewReader(z)); err == nil {
		t.Fatal("NewReader accepted a negative MaxDictionary")
	}
}

func TestWriterSmallDict(t *testing.T) {
	c := cfg(6, false)
	c.DictSize = 4096
	data := writerCorpus(t)["mix"]
	z := compress(t, c, data, 0)
	r, err := lzma.NewReader(bytes.NewReader(z))
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("small dict round trip: %v", err)
	}
	if xz, err := exec.LookPath("xz"); err == nil {
		cmd := exec.Command(xz, "--format=lzma", "-T1", "-c", "--lzma1=preset=6,dict=4096")
		cmd.Stdin = bytes.NewReader(data)
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(out.Bytes(), z) {
			t.Fatalf("dict=4096 differs from xz at %d", firstDiff(out.Bytes(), z))
		}
	}
}

func FuzzWriterRoundTrip(f *testing.F) {
	f.Add([]byte(""), uint8(6), uint8(0))
	f.Add([]byte("hello hello hello hello"), uint8(0), uint8(1))
	f.Add(bytes.Repeat([]byte("abcd"), 500), uint8(9), uint8(2))
	f.Fuzz(func(t *testing.T, data []byte, preset, flags uint8) {
		c := cfg(int(preset%10), flags&1 != 0)
		c.DictSize = 4096 << (flags >> 1 % 4)
		if flags&0x80 != 0 {
			c.LC, c.LP, c.PB = int(flags>>2)%3, int(flags>>4)%2, int(flags>>5)%5
		}
		z := compress(t, c, data, int(flags>>3)%50)
		r, err := lzma.NewReader(bytes.NewReader(z))
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("round trip failed: %v", err)
		}
	})
}
