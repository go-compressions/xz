package lzmacore

import (
	"fmt"
	"math/rand"
	"testing"
)

// asmCase is one random range decoder state and input.
type asmCase struct {
	rng, code uint32
	in        []byte
	pos       int
}

func (c asmCase) dec() *rangeDec {
	return &rangeDec{rng: c.rng, code: c.code, in: append([]byte(nil), c.in...), pos: c.pos}
}

func randCase(r *rand.Rand, tail int) asmCase {
	in := make([]byte, 16+r.Intn(8)+tail)
	r.Read(in)
	c := asmCase{rng: topValue + r.Uint32()%(1<<32-topValue), in: in, pos: r.Intn(5)}
	switch r.Intn(3) {
	case 0:
		c.code = r.Uint32() % c.rng
	case 1:
		c.code = r.Uint32()
	default:
		c.code = c.rng - 1 - r.Uint32()%4
	}
	if r.Intn(4) == 0 {
		c.rng = topValue + r.Uint32()%(1<<8) // forces many normalisations
		c.code %= c.rng
	}
	return c
}

func randProbs(r *rand.Rand, n int) []uint16 {
	p := make([]uint16, n)
	for i := range p {
		switch r.Intn(4) {
		case 0:
			p[i] = uint16(r.Intn(40))
		case 1:
			p[i] = uint16(2048 - r.Intn(40))
		default:
			p[i] = uint16(r.Intn(2048))
		}
	}
	return p
}

func sameState(t *testing.T, what string, a, b *rangeDec) {
	t.Helper()
	if a.rng != b.rng || a.code != b.code || a.pos != b.pos {
		t.Fatalf("%s: asm rng/code/pos %#x/%#x/%d, Go %#x/%#x/%d", what, a.rng, a.code, a.pos, b.rng, b.code, b.pos)
	}
	if fmt.Sprint(a.err) != fmt.Sprint(b.err) {
		t.Fatalf("%s: asm err %v, Go err %v", what, a.err, b.err)
	}
}

func TestTreeAsmMatchesGo(t *testing.T) {
	if !useTreeAsm {
		t.Skip("no assembly")
	}
	r := rand.New(rand.NewSource(1))
	for iter := 0; iter < 200000; iter++ {
		top := uint32(2) << r.Intn(8) // 2 .. 0x100
		c := randCase(r, 0)
		// Input of exactly pos+8 bytes sits on the guard boundary.
		if r.Intn(2) == 0 {
			c.in = c.in[:c.pos+8]
		}
		probs := randProbs(r, int(top))
		m := uint32(1) + r.Uint32()%(top-1)
		pa := append([]uint16(nil), probs...)
		pg := append([]uint16(nil), probs...)

		ra, rg := c.dec(), c.dec()
		useTreeAsm = true
		ga := ra.treeFrom(pa, m, top)
		useTreeAsm = false
		gg := rg.treeFrom(pg, m, top)
		useTreeAsm = true
		if ga != gg {
			t.Fatalf("top %d m %d: asm %d, Go %d", top, m, ga, gg)
		}
		sameState(t, "treeFrom", ra, rg)
		for i := range pa {
			if pa[i] != pg[i] {
				t.Fatalf("top %d m %d: prob %d asm %d, Go %d", top, m, i, pa[i], pg[i])
			}
		}
	}
}

func TestReverseAsmMatchesGo(t *testing.T) {
	if !useTreeAsm {
		t.Skip("no assembly")
	}
	r := rand.New(rand.NewSource(2))
	for iter := 0; iter < 200000; iter++ {
		n := uint(1 + r.Intn(8))
		c := randCase(r, 0)
		if r.Intn(2) == 0 {
			c.in = c.in[:c.pos+int(n)]
		}
		probs := randProbs(r, 1<<n)
		pa := append([]uint16(nil), probs...)
		pg := append([]uint16(nil), probs...)
		ra, rg := c.dec(), c.dec()
		useTreeAsm = true
		ga := ra.reverse(pa, n)
		useTreeAsm = false
		gg := rg.reverse(pg, n)
		useTreeAsm = true
		if ga != gg {
			t.Fatalf("n %d: asm %d, Go %d", n, ga, gg)
		}
		sameState(t, "reverse", ra, rg)
		for i := range pa {
			if pa[i] != pg[i] {
				t.Fatalf("n %d: prob %d asm %d, Go %d", n, i, pa[i], pg[i])
			}
		}
	}
}

func TestDirectAsmMatchesGo(t *testing.T) {
	if !useTreeAsm {
		t.Skip("no assembly")
	}
	r := rand.New(rand.NewSource(3))
	for iter := 0; iter < 200000; iter++ {
		n := uint(1 + r.Intn(26))
		c := randCase(r, 24)
		if r.Intn(2) == 0 {
			c.in = c.in[:c.pos+int(n)]
		}
		ra, rg := c.dec(), c.dec()
		useTreeAsm = true
		ga := ra.direct(n)
		useTreeAsm = false
		gg := rg.direct(n)
		useTreeAsm = true
		if ga != gg {
			t.Fatalf("n %d: asm %d, Go %d", n, ga, gg)
		}
		sameState(t, "direct", ra, rg)
	}
}

// TestAsmGuards covers the inputs the assembly must not see: too short an
// input (the Go loop must run and refill or fail as before).
func TestAsmGuards(t *testing.T) {
	probs := make([]uint16, 1024)
	for i := range probs {
		probs[i] = probInit
	}
	var hits []string
	asmHook = func(name string) { hits = append(hits, name) }
	defer func() { asmHook = nil }()
	// engaged reports whether call took the assembly routine, on an input of
	// inLen bytes and a range that makes every bit refill.
	engaged := func(inLen int, call func(rc *rangeDec)) bool {
		hits = hits[:0]
		rc := &rangeDec{rng: topValue, code: 0, in: make([]byte, inLen)}
		call(rc)
		return len(hits) > 0
	}
	cases := []struct {
		name     string
		minIn    int // the shortest input that takes the assembly
		call     func(rc *rangeDec)
		wantNone bool
	}{
		{"direct 1", 1, func(rc *rangeDec) { rc.direct(1) }, false},
		{"direct 5", 5, func(rc *rangeDec) { rc.direct(5) }, false},
		{"direct 32", 32, func(rc *rangeDec) { rc.direct(32) }, false},
		{"direct 0", 0, func(rc *rangeDec) { rc.direct(0) }, true},
		{"direct 33", 33, func(rc *rangeDec) { rc.direct(33) }, true},
		{"reverse 1", 1, func(rc *rangeDec) { rc.reverse(probs, 1) }, false},
		{"reverse 3", 3, func(rc *rangeDec) { rc.reverse(probs, 3) }, false},
		{"reverse 8", 8, func(rc *rangeDec) { rc.reverse(probs, 8) }, false},
		{"reverse 0", 0, func(rc *rangeDec) { rc.reverse(probs, 0) }, true},
		{"reverse 9", 9, func(rc *rangeDec) { rc.reverse(probs, 9) }, true},
		{"reverse short probs", 8, func(rc *rangeDec) { rc.reverse(probs[:7], 3) }, true},
		{"tree 3", 8, func(rc *rangeDec) { rc.tree(probs, 3) }, false},
		{"tree 8", 8, func(rc *rangeDec) { rc.tree(probs, 8) }, false},
		{"treeFrom 512", 8, func(rc *rangeDec) { rc.treeFrom(probs, 1, 512) }, true},
	}
	for _, c := range cases {
		long := engaged(c.minIn+16, c.call)
		if long == c.wantNone {
			t.Errorf("%s: assembly engaged=%v on a long input, want %v", c.name, long, !c.wantNone)
		}
		if c.wantNone {
			continue
		}
		if !engaged(c.minIn, c.call) {
			t.Errorf("%s: assembly not engaged at exactly %d input bytes", c.name, c.minIn)
		}
		if engaged(c.minIn-1, c.call) {
			t.Errorf("%s: assembly engaged with %d input bytes, one short", c.name, c.minIn-1)
		}
	}
	rc := &rangeDec{rng: topValue, code: 0, in: []byte{1, 2}}
	rc.direct(30)
	if rc.err == nil {
		t.Fatal("direct past the end of the input: no error")
	}
}
