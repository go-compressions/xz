package lzmacore

import (
	"bytes"
	"math/rand"
	"strings"
	"testing"
)

// decodeBoth decodes stream with the fast loop on and off and fails the test
// when the output or the error differs in any way.
func decodeBoth(t testing.TB, stream []byte, bufSize int) ([]byte, error) {
	t.Helper()
	noFast = true
	slow, slowErr := decodeAlone(stream, 1<<24, bufSize)
	noFast = false
	fast, fastErr := decodeAlone(stream, 1<<24, bufSize)
	// The same again with the assembly bit loops off.
	asm := useTreeAsm
	useTreeAsm = false
	plain, plainErr := decodeAlone(stream, 1<<24, bufSize)
	useTreeAsm = asm
	if !bytes.Equal(plain, fast) || (plainErr == nil) != (fastErr == nil) ||
		(plainErr != nil && plainErr.Error() != fastErr.Error()) {
		t.Fatalf("assembly differs from Go: %d bytes %v against %d bytes %v", len(fast), fastErr, len(plain), plainErr)
	}
	if !bytes.Equal(slow, fast) {
		t.Fatalf("output differs: careful %d bytes, fast %d bytes", len(slow), len(fast))
	}
	if (slowErr == nil) != (fastErr == nil) || (slowErr != nil && slowErr.Error() != fastErr.Error()) {
		t.Fatalf("error differs: careful %v, fast %v", slowErr, fastErr)
	}
	return fast, fastErr
}

func fastSeedStreams() [][]byte {
	var out [][]byte
	type props struct{ lc, lp, pb uint }
	for i, p := range []props{{3, 0, 2}, {0, 0, 0}, {8, 4, 4}, {1, 2, 3}} {
		for _, mode := range []string{"known", "marker"} {
			r := rand.New(rand.NewSource(int64(i)))
			e := newSymEnc(p.lc, p.lp, p.pb)
			randomScript(e, r, 6000, 3000)
			size := uint64(len(e.hist))
			if mode == "marker" {
				e.marker()
				size = unknownSize
			}
			out = append(out, aloneStream(p.lc, p.lp, p.pb, 4096, size, e.finish()))
		}
	}
	return out
}

// The fast loop and the careful loop agree on every valid stream, on every
// truncation of it and on streams with a flipped byte, whatever the read size.
func TestFastMatchesCareful(t *testing.T) {
	defer func() { noFast = false }()
	r := rand.New(rand.NewSource(7))
	for _, s := range fastSeedStreams() {
		for _, bs := range []int{1, 4096, 1 << 17} {
			got, err := decodeBoth(t, s, bs)
			if err != nil {
				t.Fatalf("valid stream: %v (%d bytes out)", err, len(got))
			}
		}
		for i := 0; i < 40; i++ {
			cut := 13 + r.Intn(len(s)-13)
			decodeBoth(t, s[:cut], 4096)
		}
		for i := 0; i < 80; i++ {
			c := bytes.Clone(s)
			c[13+r.Intn(len(c)-13)] ^= byte(1 + r.Intn(255))
			decodeBoth(t, c, 1<<17)
		}
	}
}

// Each way a stream can overrun its declared size is refused with its own
// message, in the careful loop and in the fast one (long enough inputs so the
// fast loop is the one running when the stream overruns).
func TestOverrunMessages(t *testing.T) {
	defer func() { noFast = false }()
	r := rand.New(rand.NewSource(3))
	noise := func(e *symEnc, n int) {
		for i := 0; i < n; i++ {
			e.lit(byte(r.Intn(256)))
		}
	}
	cases := []struct {
		name string
		size uint64
		f    func(e *symEnc)
		want string
	}{
		{"literal short", 100, func(e *symEnc) { noise(e, 101) }, "literal after declared end"},
		// Far more input than the declared size needs: the fast loop is
		// entered with less than fastOut bytes left to produce and must not
		// run past them.
		{"literal far", 100, func(e *symEnc) { noise(e, 500) }, "literal after declared end"},
		{"literal far 2", 200, func(e *symEnc) { noise(e, 600) }, "literal after declared end"},
		{"literal long", 1000, func(e *symEnc) { noise(e, 1001) }, "literal after declared end"},
		{"match at end", 100, func(e *symEnc) { noise(e, 100); e.match(1, 2) }, "match after declared end"},
		{"rep at end", 100, func(e *symEnc) { noise(e, 100); e.rep(0, 2) }, "match after declared end"},
		{"match too long short", 100, func(e *symEnc) { noise(e, 99); e.match(1, 5) }, "match exceeds declared size"},
		{"match too long", 1000, func(e *symEnc) { noise(e, 998); e.match(1, 5) }, "match exceeds declared size"},
		{"marker early", 1000, func(e *symEnc) { noise(e, 500); e.marker() }, "end marker before declared size"},
		{"beyond window", unknownSize, func(e *symEnc) {
			noise(e, 100)
			e.skipCopy = true
			e.match(200, 2)
		}, "match distance beyond the dictionary"},
	}
	for _, c := range cases {
		for _, off := range []bool{false, true} {
			noFast = off
			s := build(3, 0, 2, 4096, c.size, c.f)
			out, err := decodeAlone(s, 1<<20, 4096)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s (noFast=%v): got %v, want %q", c.name, off, err, c.want)
			}
			// A refused stream never yields more than it declared.
			if c.size != unknownSize && uint64(len(out)) > c.size {
				t.Errorf("%s (noFast=%v): %d bytes out, declared %d", c.name, off, len(out), c.size)
			}
		}
	}
}

// After the end marker the decoder stops: the bytes that follow are not
// decoded, however many there are (the cases reach the fast loop's 24-byte
// input margin, so the loop is still running when the marker is met).
func TestEndMarkerThenTrailing(t *testing.T) {
	defer func() { noFast = false }()
	r := rand.New(rand.NewSource(11))
	for _, trailing := range []int{0, 1, 24, 25, 64, 1000} {
		for _, n := range []int{50, 500, 3000} {
			e := newSymEnc(3, 0, 2)
			for i := 0; i < n; i++ {
				e.lit(byte(r.Intn(256)))
			}
			want := bytes.Clone(e.hist)
			e.marker()
			body := e.finish()
			for i := 0; i < trailing; i++ {
				body = append(body, byte(r.Intn(256)))
			}
			s := aloneStream(3, 0, 2, 4096, unknownSize, body)
			for _, off := range []bool{false, true} {
				noFast = off
				out, err := decodeAlone(s, 1<<20, 4096)
				if err != nil || !bytes.Equal(out, want) {
					t.Fatalf("n=%d trailing=%d noFast=%v: %d bytes out (want %d), err %v", n, trailing, off, len(out), len(want), err)
				}
			}
		}
	}
}

// noFast really keeps the fast loop out, and the loop really runs on a long
// stream and stays out of one too short for its input margin.
func TestFastLoopEngagement(t *testing.T) {
	defer func() { noFast = false; fastHook = nil }()
	runs := 0
	fastHook = func() { runs++ }
	long := fastSeedStreams()[0]
	noFast = true
	if _, err := decodeAlone(long, 1<<24, 4096); err != nil || runs != 0 {
		t.Fatalf("noFast: %d fast runs, err %v", runs, err)
	}
	noFast = false
	if _, err := decodeAlone(long, 1<<24, 4096); err != nil || runs == 0 {
		t.Fatalf("fast loop never ran on a long stream (err %v)", err)
	}
	// Fewer input bytes than the margin: the careful loop does everything.
	r := rand.New(rand.NewSource(5))
	short := build(3, 0, 2, 4096, 10, func(e *symEnc) {
		for i := 0; i < 10; i++ {
			e.lit(byte(r.Intn(256)))
		}
	})
	runs = 0
	if _, err := decodeAlone(short, 1<<20, 4096); err != nil || runs != 0 {
		t.Fatalf("short stream: %d fast runs, err %v", runs, err)
	}
}

func FuzzFastVsCareful(f *testing.F) {
	for _, s := range fastSeedStreams() {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, stream []byte) {
		defer func() { noFast = false }()
		decodeBoth(t, stream, 4096)
	})
}
