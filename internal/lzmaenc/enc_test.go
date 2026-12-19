package lzmaenc

import (
	"errors"
	"testing"
)

func TestNewRejectsBadOptions(t *testing.T) {
	good, _ := PresetOptions(1, false)
	good.LC, good.LP, good.PB = 3, 0, 2
	mut := func(f func(*Options)) Options { o := good; f(&o); return o }
	bad := map[string]struct {
		o   Options
		err error
	}{
		"lc":        {mut(func(o *Options) { o.LC = 5 }), ErrOptions},
		"lp":        {mut(func(o *Options) { o.LP = 5; o.LC = 0 }), ErrOptions},
		"lc+lp":     {mut(func(o *Options) { o.LC, o.LP = 3, 2 }), ErrOptions},
		"pb":        {mut(func(o *Options) { o.PB = 5 }), ErrOptions},
		"nice low":  {mut(func(o *Options) { o.NiceLen = 1 }), ErrOptions},
		"nice high": {mut(func(o *Options) { o.NiceLen = 274 }), ErrOptions},
		"mf":        {mut(func(o *Options) { o.MF = 0x99 }), ErrOptions},
		"dict low":  {mut(func(o *Options) { o.DictSize = DictSizeMin - 1 }), ErrDictSize},
		"dict high": {mut(func(o *Options) { o.DictSize = DictSizeMax + 1 }), ErrDictSize},
	}
	for name, c := range bad {
		if _, err := New(c.o); !errors.Is(err, c.err) {
			t.Errorf("%s: err %v, want %v", name, err, c.err)
		}
	}
	// Boundaries that must be accepted.
	for name, o := range map[string]Options{
		"lc4":       mut(func(o *Options) { o.LC, o.LP = 4, 0 }),
		"lp4":       mut(func(o *Options) { o.LC, o.LP = 0, 4 }),
		"pb4":       mut(func(o *Options) { o.PB = 4 }),
		"nice2":     mut(func(o *Options) { o.NiceLen = 2 }),
		"nice273":   mut(func(o *Options) { o.NiceLen = 273 }),
		"dict-min":  mut(func(o *Options) { o.DictSize = DictSizeMin }),
		"hc3":       mut(func(o *Options) { o.MF = MFHC3 }),
		"bt4":       mut(func(o *Options) { o.MF = MFBT4 }),
		"bt4 deep":  mut(func(o *Options) { o.MF = MFBT4; o.Fast = false; o.Depth = 5 }),
		"nice=dict": mut(func(o *Options) { o.DictSize = DictSizeMin; o.NiceLen = 273 }),
	} {
		if _, err := New(o); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestMatchFinderRefusesOversize(t *testing.T) {
	old := maxInt
	defer func() { maxInt = old }()
	p := mfParams{dictSize: DictSizeMin, matchLenMax: matchLenMax, niceLen: 64, kind: MFBT4,
		beforeSize: opts, afterSize: loopInputMax}
	mf, err := newMatchFinder(p)
	if err != nil {
		t.Fatal(err)
	}
	// The guard checks the SUM of the three allocations, not each: maxInt
	// just below the sum must refuse although each table alone fits, and the
	// sum itself must accept.
	sum := int(mf.size) + memcmpExtra + 4*int(mf.hashCount) + 4*int(mf.sonsCount)
	for _, part := range []int{int(mf.size) + memcmpExtra, 4 * int(mf.hashCount), 4 * int(mf.sonsCount)} {
		if part > sum-1 {
			t.Fatalf("part %d does not fit below the sum %d", part, sum)
		}
	}
	maxInt = sum - 1
	if _, err := newMatchFinder(p); !errors.Is(err, ErrDictSize) {
		t.Errorf("maxInt = sum-1 accepted: %v", err)
	}
	maxInt = sum
	if _, err := newMatchFinder(p); err != nil {
		t.Fatalf("maxInt = sum: %v", err)
	}
}

func TestMatchFinderRejectsNiceLenAboveMax(t *testing.T) {
	_, err := newMatchFinder(mfParams{dictSize: DictSizeMin, matchLenMax: 10, niceLen: 11, kind: MFBT4,
		beforeSize: opts, afterSize: loopInputMax})
	if !errors.Is(err, ErrDictSize) {
		t.Fatalf("niceLen > matchLenMax: %v", err)
	}
}

func TestPresetTable(t *testing.T) {
	type row struct {
		fast  bool
		mf    int
		nice  uint32
		depth uint32
		dict  uint32
	}
	want := []row{
		{true, MFHC3, 128, 4, 1 << 18},
		{true, MFHC4, 128, 8, 1 << 20},
		{true, MFHC4, 273, 24, 1 << 21},
		{true, MFHC4, 273, 48, 1 << 22},
		{false, MFBT4, 16, 0, 1 << 22},
		{false, MFBT4, 32, 0, 1 << 23},
		{false, MFBT4, 64, 0, 1 << 23},
		{false, MFBT4, 64, 0, 1 << 24},
		{false, MFBT4, 64, 0, 1 << 25},
		{false, MFBT4, 64, 0, 1 << 26},
	}
	for lvl, w := range want {
		o, ok := PresetOptions(uint32(lvl), false)
		if !ok || o.Fast != w.fast || o.MF != w.mf || o.NiceLen != w.nice || o.Depth != w.depth || o.DictSize != w.dict ||
			o.LC != 3 || o.LP != 0 || o.PB != 2 {
			t.Errorf("preset %d: %+v", lvl, o)
		}
		e, _ := PresetOptions(uint32(lvl), true)
		wantNice, wantDepth := uint32(273), uint32(512)
		if lvl == 3 || lvl == 5 {
			wantNice, wantDepth = 192, 0
		}
		if e.Fast || e.MF != MFBT4 || e.NiceLen != wantNice || e.Depth != wantDepth || e.DictSize != w.dict {
			t.Errorf("preset %de: %+v", lvl, e)
		}
	}
	noPanic(t, "preset 10", func() {
		if _, ok := PresetOptions(10, false); ok {
			t.Error("preset 10 accepted")
		}
	})
}

// noPanic runs f and turns a panic into a test failure, so that a broken
// invariant is reported as an assertion about what was being checked.
func noPanic(t *testing.T, what string, f func()) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("%s: panicked: %v", what, r)
		}
	}()
	f()
}

// encodeAll feeds data to a new encoder and returns it finished.
func encodeAll(t *testing.T, o Options, data []byte) *Encoder {
	t.Helper()
	e, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	noPanic(t, "encode", func() {
		e.Write(data)
		e.Finish()
	})
	return e
}

func TestNewReportsMatchFinderFailure(t *testing.T) {
	old := maxInt
	defer func() { maxInt = old }()
	maxInt = 1 << 10 // far below any window
	o, _ := PresetOptions(6, false)
	if e, err := New(o); !errors.Is(err, ErrDictSize) || e != nil {
		t.Fatalf("New with a window that does not fit: %v, %v", e, err)
	}
}

// repeatedBlocks is pseudo-random data where long runs are copies of earlier
// stretches, so hash candidates collide and the chain walk finds full matches.
func repeatedBlocks() []byte {
	x := uint32(99)
	next := func(n int) int {
		x = x*1664525 + 1013904223
		return int(x>>8) % n
	}
	var d []byte
	for len(d) < 200000 {
		if len(d) < 1000 || next(3) == 0 {
			for i := next(300) + 1; i > 0; i-- {
				d = append(d, byte(next(256)))
			}
			continue
		}
		s := next(len(d) - 400)
		d = append(d, d[s:s+next(400)+1]...)
	}
	return d
}

// TestShortcutsAreTaken asserts the performance early-outs fire: they leave
// the output unchanged, so only their counters can show they exist.
func TestShortcutsAreTaken(t *testing.T) {
	zeros := make([]byte, 100000)
	rnd := make([]byte, 5000)
	x := uint32(12345)
	for i := range rnd {
		x = x*1664525 + 1013904223
		rnd[i] = byte(x >> 24)
	}
	for _, c := range []struct {
		name   string
		level  uint32
		data   []byte
		hit    int
		mfHits bool
	}{
		{"fast end", 1, []byte("abc"), hitFastEnd, false},
		{"fast nice", 1, append(append([]byte{}, rnd[:2000]...), rnd[100:900]...), hitFastNice, false},
		{"norm end", 6, []byte("abc"), hitNormEnd, false},
		{"norm literal", 6, rnd, hitNormLit, false},
		{"hc3 full", 0, zeros, hitHC3Full, true},
		{"hc4 full", 1, zeros, hitHC4Full, true},
		{"hc chain", 1, repeatedBlocks(), hitHCChain, true},
	} {
		o, _ := PresetOptions(c.level, false)
		e := encodeAll(t, o, c.data)
		got := e.hits[c.hit]
		if c.mfHits {
			got = e.mf.hits[c.hit]
		}
		if got == 0 {
			t.Errorf("%s: early-out never taken", c.name)
		}
	}
}

func TestHeaderDictSize(t *testing.T) {
	for in, want := range map[uint32]uint32{
		4096: 4096, 4097: 6144, 6144: 6144, 6145: 8192, 1 << 23: 1 << 23,
		1<<23 + 1: 1<<23 + 1<<22, 100000: 131072, 1 << 30: 1 << 30, 1<<30 + 1<<29: 1<<30 + 1<<29,
		1<<31 + 1: 1<<31 + 1<<30, 1<<32 - 1: 1<<32 - 1, 1<<31 + 1<<30 + 1: 1<<32 - 1,
	} {
		if got := HeaderDictSize(in); got != want {
			t.Errorf("HeaderDictSize(%d) = %d, want %d", in, got, want)
		}
	}
}

func TestGetDistSlot(t *testing.T) {
	for d, want := range map[uint32]uint32{0: 0, 1: 1, 2: 2, 3: 3, 4: 4, 5: 4, 6: 5, 7: 5, 8: 6, 12: 7, 1<<31 - 1: 61, 1 << 31: 62, 1<<32 - 1: 63} {
		if got := getDistSlot(d); got != want {
			t.Errorf("getDistSlot(%d) = %d, want %d", d, got, want)
		}
	}
}

func TestStateTransitions(t *testing.T) {
	for s := uint32(0); s < 12; s++ {
		lit := s < 7
		m, l, r, sr := updateMatch(s), updateLongRep(s), updateShortRep(s), updateLiteral(s)
		if lit && (m != 7 || l != 8 || r != 9) || !lit && (m != 10 || l != 11 || r != 11) {
			t.Errorf("state %d: %d %d %d", s, m, l, r)
		}
		want := map[bool]uint32{true: 0}[s < 4]
		switch {
		case s < 4:
			want = 0
		case s < 10:
			want = s - 3
		default:
			want = s - 6
		}
		if sr != want {
			t.Errorf("updateLiteral(%d) = %d, want %d", s, sr, want)
		}
	}
	if getDistState(2) != 0 || getDistState(5) != 3 || getDistState(6) != 3 || getDistState(273) != 3 {
		t.Error("getDistState")
	}
}
