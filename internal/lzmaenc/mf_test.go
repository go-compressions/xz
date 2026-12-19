package lzmaenc

import (
	"bytes"
	"math/rand"
	"testing"
)

// testInput is compressible data with literals, near and far matches.
func testInput(n int, seed int64) []byte {
	rng := rand.New(rand.NewSource(seed))
	var data []byte
	for len(data) < n {
		if rng.Intn(3) == 0 || len(data) < 10 {
			b := make([]byte, rng.Intn(100)+1)
			rng.Read(b)
			data = append(data, b...)
		} else {
			d := rng.Intn(min(len(data), 70000)) + 1
			s := len(data) - d
			for i := 0; i < rng.Intn(300)+2; i++ {
				data = append(data, data[s+i])
			}
		}
	}
	return data
}

// The output must not depend on where the 32-bit position wraps: start the
// offset so that normalisation happens after k bytes. Without normalisation
// the stored positions overflow and the matches change.
func TestNormalizeKeepsOutput(t *testing.T) {
	data := testInput(150000, 4)
	run := func(o Options, k uint32) (out []byte, normalized bool) {
		e, err := New(o)
		if err != nil {
			t.Fatal(err)
		}
		if k != 0 {
			e.mf.offset = mustNormalize - k
		}
		start := e.mf.offset
		e.Write(data)
		e.Finish()
		return append([]byte{}, e.Output()...), k != 0 && e.mf.offset+e.mf.readPos < start
	}
	for _, kind := range []int{MFHC3, MFHC4, MFBT4} {
		for _, dict := range []uint32{4096, 65536} {
			for _, fast := range []bool{true, false} {
				o := Options{LC: 3, PB: 2, DictSize: dict, MF: kind, Fast: fast, NiceLen: 64, Depth: 16}
				want, _ := run(o, 0)
				for _, k := range []uint32{1, 4097, 100001} {
					got, n := run(o, k)
					if !n {
						t.Errorf("kind %#x dict %d k %d: never normalised", kind, dict, k)
					}
					if !bytes.Equal(got, want) {
						t.Errorf("kind %#x dict %d fast %v k %d: output differs", kind, dict, fast, k)
					}
				}
			}
		}
	}
}

func TestHashMask(t *testing.T) {
	for _, c := range []struct{ dict, hb, want uint32 }{
		{DictSizeMin, 3, 0xFFFF},
		{DictSizeMin, 4, 0xFFFF},
		{1 << 20, 4, 1<<19 - 1},
		{1<<20 + 1, 4, 1<<20 - 1},
		{1 << 24, 3, 1<<23 - 1},
		{1<<24 + 1, 3, 1<<24 - 1},
		{1 << 25, 4, 1<<24 - 1},
		{1<<25 + 1, 3, 1<<24 - 1}, // hc3: capped
		{1<<25 + 1, 4, 1<<24 - 1}, // hc4/bt4: halved from 2^25-1
		{1 << 26, 3, 1<<24 - 1},
		{1 << 26, 4, 1<<24 - 1},
		{DictSizeMax, 3, 1<<24 - 1},
		{DictSizeMax, 4, 1<<29 - 1},
	} {
		if got := hashMask(c.dict, c.hb); got != c.want {
			t.Errorf("hashMask(%d, %d) = %#x, want %#x", c.dict, c.hb, got, c.want)
		}
	}
}

func TestDefaultDepth(t *testing.T) {
	for _, c := range []struct {
		kind  int
		depth uint32
	}{{MFHC3, 4 + 64/4}, {MFHC4, 4 + 64/4}, {MFBT4, 16 + 64/2}} {
		mf, err := newMatchFinder(mfParams{dictSize: DictSizeMin, matchLenMax: matchLenMax,
			niceLen: 64, kind: c.kind, beforeSize: opts, afterSize: loopInputMax})
		if err != nil {
			t.Fatal(err)
		}
		if mf.depth != c.depth {
			t.Errorf("kind %#x: default depth %d, want %d", c.kind, mf.depth, c.depth)
		}
	}
}

// Feed consumes at most about one window, so the pending output stays bounded
// by it however much a caller passes in one call.
func TestFeedBoundsPendingOutput(t *testing.T) {
	rng := rand.New(rand.NewSource(9))
	data := make([]byte, 4<<20)
	rng.Read(data)
	e, err := New(Options{LC: 3, PB: 2, DictSize: DictSizeMin, MF: MFHC3, Fast: true, NiceLen: 32, Depth: 4})
	if err != nil {
		t.Fatal(err)
	}
	var calls, maxOut, total int
	for p := data; len(p) > 0; {
		n := e.Feed(p)
		if n <= 0 || n > len(p) {
			t.Fatalf("Feed returned %d for %d bytes", n, len(p))
		}
		p = p[n:]
		calls++
		out := e.Output()
		maxOut = max(maxOut, len(out))
		total += len(out)
	}
	if calls < 4 {
		t.Errorf("4 MiB went through %d Feed calls; the window is far smaller", calls)
	}
	if maxOut > 2<<20 {
		t.Errorf("one Feed left %d bytes pending", maxOut)
	}
	if total < len(data)/2 {
		t.Errorf("only %d bytes came out for %d random bytes", total, len(data))
	}
}
