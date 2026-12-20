package lzmacore

const (
	// fastIn is the input one symbol can consume: liblzma's LZMA_IN_REQUIRED
	// (20) plus a margin. While at least this many bytes are buffered, no bit
	// of the symbol can need a refill, so the fast loop reads the buffer with
	// no end test of its own.
	fastIn = 24
	// fastOut is the output one symbol can write: the longest match.
	fastOut = matchMinLen + 8 + 8 + 256 - 1
)

// noFast turns the fast loop off. Only tests set it, to decode a stream with
// the careful loop alone and compare.
var noFast bool

// fastHook, when set (tests only), is called each time the fast loop passes
// its entry guards and starts, so a test can tell a decode that ran it from
// one that did not.
var fastHook func()

var updateLiteralTable = [numStates]uint8{0, 0, 0, 0, 1, 2, 3, 4, 5, 6, 4, 5}

// fast is the non-resumable fast mode of liblzma's lzma_decoder.c
// (rc_is_fast_allowed): while enough input is buffered for one symbol and
// enough room is left for the longest match, a symbol needs no refill, no
// output limit test and no declared-size test, so range, code and the input
// and output positions live in locals and the literal decoder is written out
// in place. Everything else (matches, repeats, every error) goes through
// matchSym, the same code the careful loop runs, so the two cannot differ.
//
// progress is false when the margins do not hold and nothing was decoded;
// otherwise at least one symbol was, and done tells decode to return.
func (d *Decoder) fast(limit int) (progress, done bool, st status, err error) {
	if noFast {
		return
	}
	w := &d.win
	rc := &d.rc
	wpos := w.pos
	ip := rc.pos
	in := rc.in
	if wpos == 0 || ip > len(in)-fastIn {
		return
	}
	if fastHook != nil {
		fastHook()
	}
	wEnd := limit - fastOut
	if d.known {
		if d.unpack < fastOut {
			return
		}
		if rest := d.unpack - fastOut; wEnd >= wpos && rest < uint64(wEnd-wpos) {
			wEnd = wpos + int(rest)
		}
	}
	inEnd := len(in) - fastIn
	buf := w.buf
	rng, code := rc.rng, rc.code
	lc := d.lc
	lpMask, pbMask := d.lpMask, d.pbMask
	tbase := w.total - uint32(wpos)
	s := d.state
	synced := wpos

	// rc.err is set only by the match code; testing it here, rather than in a
	// block of its own after that code, stops the loop on a refused stream.
	for wpos <= wEnd && ip <= inEnd && rc.err == nil {
		progress = true
		posState := (tbase + uint32(wpos)) & pbMask
		p := &d.isMatch[(s<<numPosBitsMax+posState)%uint32(len(d.isMatch))]
		v := uint32(*p)
		bound := (rng >> numBitModelTotalBits) * v
		if code >= bound {
			*p = uint16(v - v>>numMoveBits)
			code -= bound
			rng -= bound
			if rng < topValue {
				rng <<= 8
				code = code<<8 | uint32(in[ip])
				ip++
			}
			// A match, a repeat or a short repeat: the shared code.
			rc.rng, rc.code, rc.pos = rng, code, ip
			w.pos, w.total = wpos, tbase+uint32(wpos)
			d.unpack -= uint64(wpos - synced)
			d.state = s
			var mdone bool
			mdone, st, err = d.matchSym(posState, limit)
			if mdone {
				return true, true, st, err
			}
			s = d.state
			wpos = w.pos
			rng, code, ip = rc.rng, rc.code, rc.pos
			in, inEnd = rc.in, len(rc.in)-fastIn
			buf = w.buf
			synced = wpos
			tbase = w.total - uint32(wpos)
			continue
		}
		*p = uint16(v + (1<<numBitModelTotalBits-v)>>numMoveBits)
		rng = bound
		if rng < topValue {
			rng <<= 8
			code = code<<8 | uint32(in[ip])
			ip++
		}

		// Literal.
		ls := ((tbase+uint32(wpos))&lpMask)<<lc + uint32(buf[wpos-1])>>(8-lc)
		if int(ls) >= d.litStates {
			d.growLiterals(ls)
		}
		probs := d.litProbs[litBlock*ls : litBlock*ls+litBlock]
		sym := uint32(1)
		if s >= 7 {
			src := wpos - int(d.rep0) - 1
			if src < 0 {
				src += len(buf)
			}
			matchByte := uint32(buf[src])
			matchBit := (matchByte >> 7) & 1
			i := (1+matchBit)<<8 + sym
			v := uint32(probs[i])
			for {
				bound := (rng >> numBitModelTotalBits) * v
				bit := uint32((uint64(code)-uint64(bound))>>63) ^ 1
				mask := 0 - bit
				rng &= mask
				bound ^= mask
				bound -= mask
				rng += bound
				code += bound & mask
				probs[i] = uint16(v - (v+(^mask&bitModelOffset))>>numMoveBits)
				if sym < 0x80 {
					matchByte <<= 1
					next := (matchByte >> 7) & 1
					i = (1+next)<<8 + sym<<1
					v0, v1 := uint32(probs[i]), uint32(probs[i+1])
					v = v0 ^ (v0^v1)&mask
					i += bit
				}
				if rng < topValue {
					rng <<= 8
					code = code<<8 | uint32(in[ip])
					ip++
				}
				sym = sym<<1 | bit
				if matchBit != bit || sym >= 0x100 {
					break
				}
				matchBit = (matchByte >> 7) & 1
			}
		}
		if sym < 0x100 {
			// Assembly where there is some; otherwise sym comes back unchanged
			// and the Go loop below runs.
			rc.rng, rc.code, rc.pos = rng, code, ip
			sym = fastTree(rc, probs, sym)
			rng, code, ip = rc.rng, rc.code, rc.pos
		}
		if sym < 0x100 {
			m := sym
			v := uint32(probs[m])
			for {
				bound := (rng >> numBitModelTotalBits) * v
				n := m << 1
				v0, v1 := uint32(probs[n&0x1ff]), uint32(probs[(n+1)&0x1ff])
				nv, np, nr, nc, nm := v0, v+(1<<numBitModelTotalBits-v)>>numMoveBits, bound, code, n
				if code >= bound {
					nv, np, nr, nc, nm = v1, v-v>>numMoveBits, rng-bound, code-bound, n+1
				}
				probs[m] = uint16(np)
				v, rng, code, m = nv, nr, nc, nm
				if rng < topValue {
					rng <<= 8
					code = code<<8 | uint32(in[ip])
					ip++
				}
				if n >= 0x100 {
					break
				}
			}
			sym = m
		}
		buf[wpos] = byte(sym)
		wpos++
		s = uint32(updateLiteralTable[s%numStates])
	}

	rc.rng, rc.code, rc.pos = rng, code, ip
	w.pos, w.total = wpos, tbase+uint32(wpos)
	d.unpack -= uint64(wpos - synced)
	d.state = s
	return
}
