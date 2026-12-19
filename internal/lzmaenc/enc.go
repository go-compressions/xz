package lzmaenc

import "math/bits"

// LZMA constants (lzma_common.h).
const (
	matchLenMin  = 2
	matchLenMax  = 273
	reps         = 4
	states       = 12
	litStates    = 7
	posStatesMax = 16

	lenLowBits     = 3
	lenLowSymbols  = 1 << lenLowBits
	lenMidBits     = 3
	lenMidSymbols  = 1 << lenMidBits
	lenHighBits    = 8
	lenHighSymbols = 1 << lenHighBits
	lenSymbols     = lenLowSymbols + lenMidSymbols + lenHighSymbols

	distStates     = 4
	distSlotBits   = 6
	distSlots      = 1 << distSlotBits
	distModelStart = 4
	distModelEnd   = 14
	fullDistances  = 1 << (distModelEnd / 2)
	alignBits      = 4
	alignSize      = 1 << alignBits
	alignMask      = alignSize - 1

	opts = 1 << 12

	// LoopInputMax is the most input bytes one encoding loop can consume
	// (OPTS + 1); it is the match finder's "after" size.
	loopInputMax = opts + 1
)

// Options configures an Encoder (lzma_options_lzma, less the preset dict).
type Options struct {
	LC, LP, PB uint32
	DictSize   uint32
	NiceLen    uint32
	MF         int // MFHC3, MFHC4 or MFBT4
	Depth      uint32
	Fast       bool // mode fast (optimum_fast) instead of normal
}

type lengthEncoder struct {
	choice, choice2 uint16
	low             [posStatesMax][lenLowSymbols]uint16
	mid             [posStatesMax][lenMidSymbols]uint16
	high            [lenHighSymbols]uint16
	prices          [posStatesMax][lenSymbols]uint32
	tableSize       uint32
	counters        [posStatesMax]uint32
}

func (l *lengthEncoder) reset(numPosStates uint32, fast bool) {
	l.choice, l.choice2 = probInit, probInit
	for i := range l.low {
		for j := range l.low[i] {
			l.low[i][j] = probInit
			l.mid[i][j] = probInit
		}
	}
	for i := range l.high {
		l.high[i] = probInit
	}
	if !fast {
		for ps := uint32(0); ps < numPosStates; ps++ {
			l.updatePrices(ps)
		}
	}
}

func (l *lengthEncoder) updatePrices(posState uint32) {
	tableSize := l.tableSize
	l.counters[posState] = tableSize
	a0 := rcBit0Price(l.choice)
	a1 := rcBit1Price(l.choice)
	b0 := a1 + rcBit0Price(l.choice2)
	b1 := a1 + rcBit1Price(l.choice2)
	prices := &l.prices[posState]
	var i uint32
	for ; i < tableSize && i < lenLowSymbols; i++ {
		prices[i] = a0 + rcBittreePrice(l.low[posState][:], lenLowBits, i)
	}
	for ; i < tableSize && i < lenLowSymbols+lenMidSymbols; i++ {
		prices[i] = b0 + rcBittreePrice(l.mid[posState][:], lenMidBits, i-lenLowSymbols)
	}
	for ; i < tableSize; i++ {
		prices[i] = b1 + rcBittreePrice(l.high[:], lenHighBits, i-lenLowSymbols-lenMidSymbols)
	}
}

type optimal struct {
	state      uint32
	prev1IsLit bool
	prev2      bool
	posPrev2   uint32
	backPrev2  uint32
	price      uint32
	posPrev    uint32
	backPrev   uint32
	backs      [reps]uint32
}

// Early-out counters: shortcuts that never change the output (only the work
// done) are counted so a test can assert they are taken.
const (
	hitHCChain  = iota // hc chain walk reached lenLimit
	hitHC3Full         // hc3: first candidate already lenLimit long
	hitHC4Full         // hc4: 2/3-byte candidate already lenLimit long
	hitFastEnd         // fast parser: last byte of input
	hitFastNice        // fast parser: main match >= niceLen
	hitNormEnd         // normal parser: last byte of input
	hitNormLit         // normal parser: nothing to match, plain literal
	numHits
)

// Encoder is liblzma's lzma_lzma1_encoder together with its match finder.
// It produces a raw LZMA1 stream (range coder bytes, no header); the stream
// is terminated with an end-of-payload marker by Finish.
type Encoder struct {
	mf *matchFinder
	rc rangeEncoder

	fast bool
	hits [numHits]uint64

	state uint32
	reps  [reps]uint32

	matches            [matchLenMax + 1]match
	matchesCount       uint32
	longestMatchLength uint32

	isInitialized bool
	uncompSize    uint64

	posMask            uint32
	literalContextBits uint32
	literalMask        uint32
	literal            []uint16
	isMatch            [states][posStatesMax]uint16
	isRep              [states]uint16
	isRep0             [states]uint16
	isRep1             [states]uint16
	isRep2             [states]uint16
	isRep0Long         [states][posStatesMax]uint16
	distSlot           [distStates][distSlots]uint16
	distSpecial        [fullDistances - distModelEnd]uint16
	distAlign          [alignSize]uint16
	matchLenEncoder    lengthEncoder
	repLenEncoder      lengthEncoder

	distPrices     [distStates][fullDistances]uint32
	distTableSize  uint32
	matchPriceCnt  uint32
	alignPriceCnt  uint32
	distSlotPrices [distStates][distSlots]uint32
	alignPrices    [alignSize]uint32

	optsEndIndex     uint32
	optsCurrentIndex uint32
	opts             [opts + 1]optimal
}

// New validates o and returns an encoder ready to receive input.
func New(o Options) (*Encoder, error) {
	if o.LC > 4 || o.LP > 4 || o.LC+o.LP > 4 || o.PB > 4 {
		return nil, ErrOptions
	}
	if o.NiceLen < matchLenMin || o.NiceLen > matchLenMax {
		return nil, ErrOptions
	}
	if o.MF != MFHC3 && o.MF != MFHC4 && o.MF != MFBT4 {
		return nil, ErrOptions
	}
	// DictSize is range-checked by newMatchFinder, which owns the window.
	niceLen := max(hashBytes(o.MF), o.NiceLen)
	mf, err := newMatchFinder(mfParams{
		beforeSize:  opts,
		dictSize:    o.DictSize,
		afterSize:   loopInputMax,
		matchLenMax: matchLenMax,
		niceLen:     niceLen,
		kind:        o.MF,
		depth:       o.Depth,
	})
	if err != nil {
		return nil, err
	}
	e := &Encoder{mf: mf, fast: o.Fast}
	if !o.Fast {
		logSize := uint32(0)
		for uint32(1)<<logSize < o.DictSize {
			logSize++
		}
		e.distTableSize = logSize * 2
		e.matchLenEncoder.tableSize = niceLen + 1 - matchLenMin
		e.repLenEncoder.tableSize = niceLen + 1 - matchLenMin
	}
	e.literal = make([]uint16, 0x300<<(o.LC+o.LP))
	e.posMask = 1<<o.PB - 1
	e.literalContextBits = o.LC
	e.literalMask = (0x100 << o.LP) - (0x100 >> o.LC)
	e.reset(o)
	return e, nil
}

func (e *Encoder) reset(o Options) {
	e.rc.reset()
	e.state = 0
	e.reps = [reps]uint32{}
	for i := range e.literal {
		e.literal[i] = probInit
	}
	for i := range e.isMatch {
		for j := range e.isMatch[i] {
			e.isMatch[i][j] = probInit
			e.isRep0Long[i][j] = probInit
		}
		e.isRep[i], e.isRep0[i], e.isRep1[i], e.isRep2[i] = probInit, probInit, probInit, probInit
	}
	for i := range e.distSpecial {
		e.distSpecial[i] = probInit
	}
	for i := range e.distSlot {
		for j := range e.distSlot[i] {
			e.distSlot[i][j] = probInit
		}
	}
	for i := range e.distAlign {
		e.distAlign[i] = probInit
	}
	e.matchLenEncoder.reset(1<<o.PB, e.fast)
	e.repLenEncoder.reset(1<<o.PB, e.fast)
	e.matchPriceCnt = ^uint32(0) / 2
	e.alignPriceCnt = ^uint32(0) / 2
	e.optsEndIndex = 0
	e.optsCurrentIndex = 0
}

// State transitions (lzma_common.h).
func updateLiteral(s uint32) uint32 {
	switch {
	case s <= 3:
		return 0
	case s <= 9:
		return s - 3
	}
	return s - 6
}

func updateMatch(s uint32) uint32 {
	if s < litStates {
		return 7
	}
	return 10
}

func updateLongRep(s uint32) uint32 {
	if s < litStates {
		return 8
	}
	return 11
}

func updateShortRep(s uint32) uint32 {
	if s < litStates {
		return 9
	}
	return 11
}

func isLiteralState(s uint32) bool { return s < litStates }

// getDistSlot is get_dist_slot (fastpos.h).
func getDistSlot(dist uint32) uint32 {
	if dist < 4 {
		return dist
	}
	i := uint32(bits.Len32(dist)) - 1
	return i<<1 + (dist>>(i-1))&1
}

func getDistState(len uint32) uint32 {
	if len < 6 {
		return len - matchLenMin
	}
	return distStates - 1
}

func (e *Encoder) literalSubcoder(pos uint32, prevByte byte) []uint16 {
	idx := 3 * (((pos<<8 + uint32(prevByte)) & e.literalMask) << e.literalContextBits)
	return e.literal[idx : idx+0x300 : idx+0x300]
}

func (e *Encoder) lengthEnc(l *lengthEncoder, posState, ln uint32) {
	ln -= matchLenMin
	if ln < lenLowSymbols {
		e.rc.bit(&l.choice, 0)
		e.rc.bittree(l.low[posState][:], lenLowBits, ln)
	} else {
		e.rc.bit(&l.choice, 1)
		ln -= lenLowSymbols
		if ln < lenMidSymbols {
			e.rc.bit(&l.choice2, 0)
			e.rc.bittree(l.mid[posState][:], lenMidBits, ln)
		} else {
			e.rc.bit(&l.choice2, 1)
			ln -= lenMidSymbols
			e.rc.bittree(l.high[:], lenHighBits, ln)
		}
	}
	if !e.fast {
		l.counters[posState]--
		if l.counters[posState] == 0 {
			l.updatePrices(posState)
		}
	}
}

func (e *Encoder) literalSym(position uint32) {
	mf := e.mf
	at := int(mf.readPos - mf.readAhead)
	cur := uint32(mf.buffer[at])
	var prev byte
	if at > 0 {
		prev = mf.buffer[at-1]
	}
	sub := e.literalSubcoder(position, prev)
	if isLiteralState(e.state) {
		e.state = updateLiteral(e.state)
		e.rc.bittree(sub, 8, cur)
		return
	}
	e.state = updateLiteralMatched(e.state)
	matchByte := uint32(mf.buffer[at-int(e.reps[0])-1])
	offset := uint32(0x100)
	symbol := cur + 0x100
	for {
		matchByte <<= 1
		matchBit := matchByte & offset
		idx := offset + matchBit + symbol>>8
		bit := (symbol >> 7) & 1
		e.rc.bit(&sub[idx], bit)
		symbol <<= 1
		offset &^= matchByte ^ symbol
		if symbol >= 1<<16 {
			break
		}
	}
}

func updateLiteralMatched(s uint32) uint32 {
	if s <= 9 {
		return s - 3
	}
	return s - 6
}

func (e *Encoder) matchSym(posState, distance, ln uint32) {
	e.state = updateMatch(e.state)
	e.lengthEnc(&e.matchLenEncoder, posState, ln)
	slot := getDistSlot(distance)
	ds := getDistState(ln)
	e.rc.bittree(e.distSlot[ds][:], distSlotBits, slot)
	if slot >= distModelStart {
		footer := slot>>1 - 1
		base := (2 | slot&1) << footer
		reduced := distance - base
		if slot < distModelEnd {
			e.rc.bittreeReverse(e.distSpecial[:], int(base)-int(slot)-1, footer, reduced)
		} else {
			e.rc.direct(reduced>>alignBits, footer-alignBits)
			e.rc.bittreeReverse(e.distAlign[:], 0, alignBits, reduced&alignMask)
			e.alignPriceCnt++
		}
	}
	e.reps[3] = e.reps[2]
	e.reps[2] = e.reps[1]
	e.reps[1] = e.reps[0]
	e.reps[0] = distance
	e.matchPriceCnt++
}

func (e *Encoder) repMatch(posState, rep, ln uint32) {
	if rep == 0 {
		e.rc.bit(&e.isRep0[e.state], 0)
		var b uint32
		if ln != 1 {
			b = 1
		}
		e.rc.bit(&e.isRep0Long[e.state][posState], b)
	} else {
		distance := e.reps[rep]
		e.rc.bit(&e.isRep0[e.state], 1)
		if rep == 1 {
			e.rc.bit(&e.isRep1[e.state], 0)
		} else {
			e.rc.bit(&e.isRep1[e.state], 1)
			e.rc.bit(&e.isRep2[e.state], rep-2)
			if rep == 3 {
				e.reps[3] = e.reps[2]
			}
			e.reps[2] = e.reps[1]
		}
		e.reps[1] = e.reps[0]
		e.reps[0] = distance
	}
	if ln == 1 {
		e.state = updateShortRep(e.state)
	} else {
		e.lengthEnc(&e.repLenEncoder, posState, ln)
		e.state = updateLongRep(e.state)
	}
}

func (e *Encoder) encodeSymbol(back, ln, position uint32) {
	posState := position & e.posMask
	if back == ^uint32(0) {
		e.rc.bit(&e.isMatch[e.state][posState], 0)
		e.literalSym(position)
	} else {
		e.rc.bit(&e.isMatch[e.state][posState], 1)
		if back < reps {
			e.rc.bit(&e.isRep[e.state], 1)
			e.repMatch(posState, back, ln)
		} else {
			e.rc.bit(&e.isRep[e.state], 0)
			e.matchSym(posState, back-reps, ln)
		}
	}
	e.mf.readAhead -= ln
}

func (e *Encoder) encodeEOPM(position uint32) {
	posState := position & e.posMask
	e.rc.bit(&e.isMatch[e.state][posState], 1)
	e.rc.bit(&e.isRep[e.state], 0)
	e.matchSym(posState, ^uint32(0), matchLenMin)
}

// Write feeds input and appends compressed bytes to the pending output.
func (e *Encoder) Write(p []byte) {
	for len(p) > 0 {
		p = p[e.Feed(p):]
	}
}

// Feed consumes a prefix of p (at most about one window), encodes what the
// window allows and returns the length of that prefix, at least 1 for a
// non-empty p. A caller that drains [Encoder.Output] between calls bounds the
// pending output by one window instead of by len(p).
func (e *Encoder) Feed(p []byte) int {
	n := e.mf.fill(p, false)
	e.run(false)
	return n
}

// Finish encodes the remaining input, the end-of-payload marker and flushes
// the range coder.
func (e *Encoder) Finish() {
	e.mf.fill(nil, true)
	e.run(true)
}

// Output returns the bytes produced so far and clears them. The returned
// slice is only valid until the next Write or Finish.
func (e *Encoder) Output() []byte {
	out := e.rc.out
	e.rc.out = e.rc.out[:0]
	return out
}

func (e *Encoder) run(finish bool) {
	mf := e.mf
	if !e.isInitialized {
		if mf.readPos == mf.readLimit {
			if !finish {
				return
			}
		} else {
			mf.skip(1)
			mf.readAhead = 0
			e.rc.bit(&e.isMatch[0][0], 0)
			e.rc.bittree(e.literal[0:0x300], 8, uint32(mf.buffer[0]))
			e.uncompSize++
		}
		e.isInitialized = true
	}
	e.rc.encode()
	for {
		if mf.readPos >= mf.readLimit {
			if !finish {
				return
			}
			if mf.readAhead == 0 {
				break
			}
		}
		var back, ln uint32
		if e.fast {
			back, ln = e.optimumFast()
		} else {
			back, ln = e.optimumNormal(uint32(e.uncompSize))
		}
		e.encodeSymbol(back, ln, uint32(e.uncompSize))
		e.uncompSize += uint64(ln)
		e.rc.encode()
	}
	e.encodeEOPM(uint32(e.uncompSize))
	e.rc.flush()
	e.rc.encode()
}
