package lzmaenc

// Port of lzma_encoder_optimum_normal.c (price-based optimal parsing).

func (e *Encoder) literalPrice(pos uint32, prevByte byte, matchMode bool, matchByte, symbol uint32) uint32 {
	sub := e.literalSubcoder(pos, prevByte)
	if !matchMode {
		return rcBittreePrice(sub, 8, symbol)
	}
	var price uint32
	offset := uint32(0x100)
	symbol += 1 << 8
	for {
		matchByte <<= 1
		matchBit := matchByte & offset
		idx := offset + matchBit + symbol>>8
		bit := (symbol >> 7) & 1
		price += rcBitPrice(sub[idx], bit)
		symbol <<= 1
		offset &^= matchByte ^ symbol
		if symbol >= 1<<16 {
			break
		}
	}
	return price
}

func (l *lengthEncoder) price(ln, posState uint32) uint32 {
	return l.prices[posState][ln-matchLenMin]
}

func (e *Encoder) shortRepPrice(state, posState uint32) uint32 {
	return rcBit0Price(e.isRep0[state]) + rcBit0Price(e.isRep0Long[state][posState])
}

func (e *Encoder) pureRepPrice(repIndex, state, posState uint32) uint32 {
	var price uint32
	if repIndex == 0 {
		price = rcBit0Price(e.isRep0[state])
		price += rcBit1Price(e.isRep0Long[state][posState])
	} else {
		price = rcBit1Price(e.isRep0[state])
		if repIndex == 1 {
			price += rcBit0Price(e.isRep1[state])
		} else {
			price += rcBit1Price(e.isRep1[state])
			price += rcBitPrice(e.isRep2[state], repIndex-2)
		}
	}
	return price
}

func (e *Encoder) repPrice(repIndex, ln, state, posState uint32) uint32 {
	return e.repLenEncoder.price(ln, posState) + e.pureRepPrice(repIndex, state, posState)
}

func (e *Encoder) distLenPrice(dist, ln, posState uint32) uint32 {
	ds := getDistState(ln)
	var price uint32
	if dist < fullDistances {
		price = e.distPrices[ds][dist]
	} else {
		slot := getDistSlot(dist)
		price = e.distSlotPrices[ds][slot] + e.alignPrices[dist&alignMask]
	}
	return price + e.matchLenEncoder.price(ln, posState)
}

func (e *Encoder) fillDistPrices() {
	for ds := 0; ds < distStates; ds++ {
		sp := &e.distSlotPrices[ds]
		for slot := uint32(0); slot < e.distTableSize; slot++ {
			sp[slot] = rcBittreePrice(e.distSlot[ds][:], distSlotBits, slot)
		}
		for slot := uint32(distModelEnd); slot < e.distTableSize; slot++ {
			sp[slot] += rcDirectPrice((slot>>1 - 1) - alignBits)
		}
		for i := 0; i < distModelStart; i++ {
			e.distPrices[ds][i] = sp[i]
		}
	}
	for i := uint32(distModelStart); i < fullDistances; i++ {
		slot := getDistSlot(i)
		footer := slot>>1 - 1
		base := (2 | slot&1) << footer
		price := rcBittreeReversePrice(e.distSpecial[:], int(base)-int(slot)-1, footer, i-base)
		for ds := 0; ds < distStates; ds++ {
			e.distPrices[ds][i] = price + e.distSlotPrices[ds][slot]
		}
	}
	e.matchPriceCnt = 0
}

func (e *Encoder) fillAlignPrices() {
	for i := uint32(0); i < alignSize; i++ {
		e.alignPrices[i] = rcBittreeReversePrice(e.distAlign[:], 0, alignBits, i)
	}
	e.alignPriceCnt = 0
}

func (o *optimal) makeLiteral() {
	o.backPrev = ^uint32(0)
	o.prev1IsLit = false
}

func (o *optimal) makeShortRep() {
	o.backPrev = 0
	o.prev1IsLit = false
}

func (e *Encoder) backward(cur uint32) (lenRes, backRes uint32) {
	o := &e.opts
	e.optsEndIndex = cur
	posMem := o[cur].posPrev
	backMem := o[cur].backPrev
	for {
		if o[cur].prev1IsLit {
			o[posMem].makeLiteral()
			o[posMem].posPrev = posMem - 1
			if o[cur].prev2 {
				o[posMem-1].prev1IsLit = false
				o[posMem-1].posPrev = o[cur].posPrev2
				o[posMem-1].backPrev = o[cur].backPrev2
			}
		}
		posPrev := posMem
		backCur := backMem
		backMem = o[posPrev].backPrev
		posMem = o[posPrev].posPrev
		o[posPrev].backPrev = backCur
		o[posPrev].posPrev = cur
		cur = posPrev
		if cur == 0 {
			break
		}
	}
	e.optsCurrentIndex = o[0].posPrev
	return o[0].posPrev, o[0].backPrev
}

// helper1 returns lenEnd, or ^0 with (back,len) set when the symbol is final.
func (e *Encoder) helper1(position uint32) (lenEnd, backRes, lenRes uint32) {
	mf := e.mf
	niceLen := mf.niceLen
	const none = ^uint32(0)

	var lenMain, matchesCount uint32
	if mf.readAhead == 0 {
		matchesCount, lenMain = mf.find(e.matches[:])
	} else {
		lenMain = e.longestMatchLength
		matchesCount = e.matchesCount
	}

	bufAvail := min(mf.avail()+1, matchLenMax)
	if bufAvail < 2 {
		e.hits[hitNormEnd]++
		return none, none, 1
	}
	buf := mf.buffer
	b := int(mf.readPos) - 1

	var repLens [reps]uint32
	var repMaxIndex uint32
	for i := uint32(0); i < reps; i++ {
		back := b - int(e.reps[i]) - 1
		if buf[b] != buf[back] || buf[b+1] != buf[back+1] {
			repLens[i] = 0
			continue
		}
		repLens[i] = mf.memcmplen(b, back, 2, bufAvail)
		if repLens[i] > repLens[repMaxIndex] {
			repMaxIndex = i
		}
	}

	if repLens[repMaxIndex] >= niceLen {
		l := repLens[repMaxIndex]
		mf.skip(l - 1)
		return none, repMaxIndex, l
	}
	if lenMain >= niceLen {
		d := e.matches[matchesCount-1].dist + reps
		mf.skip(lenMain - 1)
		return none, d, lenMain
	}

	currentByte := buf[b]
	matchByte := buf[b-int(e.reps[0])-1]

	if lenMain < 2 && currentByte != matchByte && repLens[repMaxIndex] < 2 {
		e.hits[hitNormLit]++
		return none, none, 1
	}

	o := &e.opts
	o[0].state = e.state
	posState := position & e.posMask

	var prevByte byte
	prevByte = buf[b-1]
	o[1].price = rcBit0Price(e.isMatch[e.state][posState]) +
		e.literalPrice(position, prevByte, !isLiteralState(e.state), uint32(matchByte), uint32(currentByte))
	o[1].makeLiteral()

	matchPrice := rcBit1Price(e.isMatch[e.state][posState])
	repMatchPrice := matchPrice + rcBit1Price(e.isRep[e.state])

	if matchByte == currentByte {
		shortRepPrice := repMatchPrice + e.shortRepPrice(e.state, posState)
		if shortRepPrice < o[1].price {
			o[1].price = shortRepPrice
			o[1].makeShortRep()
		}
	}

	lenEnd = max(lenMain, repLens[repMaxIndex])
	if lenEnd < 2 {
		return none, o[1].backPrev, 1
	}

	o[1].posPrev = 0
	for i := 0; i < reps; i++ {
		o[0].backs[i] = e.reps[i]
	}

	l := lenEnd
	for {
		o[l].price = rcInfinityPrice
		l--
		if l < 2 {
			break
		}
	}

	for i := uint32(0); i < reps; i++ {
		repLen := repLens[i]
		if repLen < 2 {
			continue
		}
		price := repMatchPrice + e.pureRepPrice(i, e.state, posState)
		for {
			curAndLen := price + e.repLenEncoder.price(repLen, posState)
			if curAndLen < o[repLen].price {
				o[repLen].price = curAndLen
				o[repLen].posPrev = 0
				o[repLen].backPrev = i
				o[repLen].prev1IsLit = false
			}
			repLen--
			if repLen < 2 {
				break
			}
		}
	}

	normalMatchPrice := matchPrice + rcBit0Price(e.isRep[e.state])
	l = 2
	if repLens[0] >= 2 {
		l = repLens[0] + 1
	}
	if l <= lenMain {
		i := uint32(0)
		for l > e.matches[i].len {
			i++
		}
		for ; ; l++ {
			dist := e.matches[i].dist
			curAndLen := normalMatchPrice + e.distLenPrice(dist, l, posState)
			if curAndLen < o[l].price {
				o[l].price = curAndLen
				o[l].posPrev = 0
				o[l].backPrev = dist + reps
				o[l].prev1IsLit = false
			}
			if l == e.matches[i].len {
				i++
				if i == matchesCount {
					break
				}
			}
		}
	}
	return lenEnd, 0, 0
}

func (e *Encoder) helper2(rp *[reps]uint32, b int, lenEnd, position, cur, niceLen, bufAvailFull uint32) uint32 {
	mf := e.mf
	buf := mf.buffer
	o := &e.opts
	matchesCount := e.matchesCount
	newLen := e.longestMatchLength
	posPrev := o[cur].posPrev
	var state uint32

	if o[cur].prev1IsLit {
		posPrev--
		if o[cur].prev2 {
			state = o[o[cur].posPrev2].state
			if o[cur].backPrev2 < reps {
				state = updateLongRep(state)
			} else {
				state = updateMatch(state)
			}
		} else {
			state = o[posPrev].state
		}
		state = updateLiteral(state)
	} else {
		state = o[posPrev].state
	}

	if posPrev == cur-1 {
		if o[cur].backPrev == 0 {
			state = updateShortRep(state)
		} else {
			state = updateLiteral(state)
		}
	} else {
		var pos uint32
		if o[cur].prev1IsLit && o[cur].prev2 {
			posPrev = o[cur].posPrev2
			pos = o[cur].backPrev2
			state = updateLongRep(state)
		} else {
			pos = o[cur].backPrev
			if pos < reps {
				state = updateLongRep(state)
			} else {
				state = updateMatch(state)
			}
		}
		if pos < reps {
			rp[0] = o[posPrev].backs[pos]
			i := uint32(1)
			for ; i <= pos; i++ {
				rp[i] = o[posPrev].backs[i-1]
			}
			for ; i < reps; i++ {
				rp[i] = o[posPrev].backs[i]
			}
		} else {
			rp[0] = pos - reps
			for i := 1; i < reps; i++ {
				rp[i] = o[posPrev].backs[i-1]
			}
		}
	}

	o[cur].state = state
	for i := 0; i < reps; i++ {
		o[cur].backs[i] = rp[i]
	}
	curPrice := o[cur].price

	currentByte := buf[b]
	matchByte := buf[b-int(rp[0])-1]
	posState := position & e.posMask

	curAnd1Price := curPrice + rcBit0Price(e.isMatch[state][posState]) +
		e.literalPrice(position, buf[b-1], !isLiteralState(state), uint32(matchByte), uint32(currentByte))

	nextIsLiteral := false
	if curAnd1Price < o[cur+1].price {
		o[cur+1].price = curAnd1Price
		o[cur+1].posPrev = cur
		o[cur+1].makeLiteral()
		nextIsLiteral = true
	}

	matchPrice := curPrice + rcBit1Price(e.isMatch[state][posState])
	repMatchPrice := matchPrice + rcBit1Price(e.isRep[state])

	if matchByte == currentByte && !(o[cur+1].posPrev < cur && o[cur+1].backPrev == 0) {
		shortRepPrice := repMatchPrice + e.shortRepPrice(state, posState)
		if shortRepPrice <= o[cur+1].price {
			o[cur+1].price = shortRepPrice
			o[cur+1].posPrev = cur
			o[cur+1].makeShortRep()
			nextIsLiteral = true
		}
	}

	if bufAvailFull < 2 {
		return lenEnd
	}
	bufAvail := min(bufAvailFull, niceLen)

	if !nextIsLiteral && matchByte != currentByte {
		back := b - int(rp[0]) - 1
		limit := min(bufAvailFull, niceLen+1)
		lenTest := mf.memcmplen(b, back, 1, limit) - 1
		if lenTest >= 2 {
			state2 := updateLiteral(state)
			posStateNext := (position + 1) & e.posMask
			nextRepMatchPrice := curAnd1Price +
				rcBit1Price(e.isMatch[state2][posStateNext]) +
				rcBit1Price(e.isRep[state2])
			offset := cur + 1 + lenTest
			for lenEnd < offset {
				lenEnd++
				o[lenEnd].price = rcInfinityPrice
			}
			curAndLen := nextRepMatchPrice + e.repPrice(0, lenTest, state2, posStateNext)
			if curAndLen < o[offset].price {
				o[offset].price = curAndLen
				o[offset].posPrev = cur + 1
				o[offset].backPrev = 0
				o[offset].prev1IsLit = true
				o[offset].prev2 = false
			}
		}
	}

	startLen := uint32(2)
	for repIndex := uint32(0); repIndex < reps; repIndex++ {
		back := b - int(rp[repIndex]) - 1
		if buf[b] != buf[back] || buf[b+1] != buf[back+1] {
			continue
		}
		lenTest := mf.memcmplen(b, back, 2, bufAvail)
		for lenEnd < cur+lenTest {
			lenEnd++
			o[lenEnd].price = rcInfinityPrice
		}
		lenTestTemp := lenTest
		price := repMatchPrice + e.pureRepPrice(repIndex, state, posState)
		for {
			curAndLen := price + e.repLenEncoder.price(lenTest, posState)
			if curAndLen < o[cur+lenTest].price {
				o[cur+lenTest].price = curAndLen
				o[cur+lenTest].posPrev = cur
				o[cur+lenTest].backPrev = repIndex
				o[cur+lenTest].prev1IsLit = false
			}
			lenTest--
			if lenTest < 2 {
				break
			}
		}
		lenTest = lenTestTemp
		if repIndex == 0 {
			startLen = lenTest + 1
		}

		lenTest2 := lenTest + 1
		limit := min(bufAvailFull, lenTest2+niceLen)
		if lenTest2 < limit {
			lenTest2 = mf.memcmplen(b, back, lenTest2, limit)
		}
		lenTest2 -= lenTest + 1
		if lenTest2 >= 2 {
			state2 := updateLongRep(state)
			posStateNext := (position + lenTest) & e.posMask
			curAndLenLiteral := price + e.repLenEncoder.price(lenTest, posState) +
				rcBit0Price(e.isMatch[state2][posStateNext]) +
				e.literalPrice(position+lenTest, buf[b+int(lenTest)-1], true,
					uint32(buf[back+int(lenTest)]), uint32(buf[b+int(lenTest)]))
			state2 = updateLiteral(state2)
			posStateNext = (position + lenTest + 1) & e.posMask
			nextRepMatchPrice := curAndLenLiteral +
				rcBit1Price(e.isMatch[state2][posStateNext]) +
				rcBit1Price(e.isRep[state2])
			offset := cur + lenTest + 1 + lenTest2
			for lenEnd < offset {
				lenEnd++
				o[lenEnd].price = rcInfinityPrice
			}
			curAndLen := nextRepMatchPrice + e.repPrice(0, lenTest2, state2, posStateNext)
			if curAndLen < o[offset].price {
				o[offset].price = curAndLen
				o[offset].posPrev = cur + lenTest + 1
				o[offset].backPrev = 0
				o[offset].prev1IsLit = true
				o[offset].prev2 = true
				o[offset].posPrev2 = cur
				o[offset].backPrev2 = repIndex
			}
		}
	}

	if newLen > bufAvail {
		newLen = bufAvail
		matchesCount = 0
		for newLen > e.matches[matchesCount].len {
			matchesCount++
		}
		e.matches[matchesCount].len = newLen
		matchesCount++
	}

	if newLen >= startLen {
		normalMatchPrice := matchPrice + rcBit0Price(e.isRep[state])
		for lenEnd < cur+newLen {
			lenEnd++
			o[lenEnd].price = rcInfinityPrice
		}
		i := uint32(0)
		for startLen > e.matches[i].len {
			i++
		}
		for lenTest := startLen; ; lenTest++ {
			curBack := e.matches[i].dist
			curAndLen := normalMatchPrice + e.distLenPrice(curBack, lenTest, posState)
			if curAndLen < o[cur+lenTest].price {
				o[cur+lenTest].price = curAndLen
				o[cur+lenTest].posPrev = cur
				o[cur+lenTest].backPrev = curBack + reps
				o[cur+lenTest].prev1IsLit = false
			}
			if lenTest == e.matches[i].len {
				back := b - int(curBack) - 1
				lenTest2 := lenTest + 1
				limit := min(bufAvailFull, lenTest2+niceLen)
				if lenTest2 < limit {
					lenTest2 = mf.memcmplen(b, back, lenTest2, limit)
				}
				lenTest2 -= lenTest + 1
				if lenTest2 >= 2 {
					state2 := updateMatch(state)
					posStateNext := (position + lenTest) & e.posMask
					curAndLenLiteral := curAndLen +
						rcBit0Price(e.isMatch[state2][posStateNext]) +
						e.literalPrice(position+lenTest, buf[b+int(lenTest)-1], true,
							uint32(buf[back+int(lenTest)]), uint32(buf[b+int(lenTest)]))
					state2 = updateLiteral(state2)
					posStateNext = (posStateNext + 1) & e.posMask
					nextRepMatchPrice := curAndLenLiteral +
						rcBit1Price(e.isMatch[state2][posStateNext]) +
						rcBit1Price(e.isRep[state2])
					offset := cur + lenTest + 1 + lenTest2
					for lenEnd < offset {
						lenEnd++
						o[lenEnd].price = rcInfinityPrice
					}
					curAndLen = nextRepMatchPrice + e.repPrice(0, lenTest2, state2, posStateNext)
					if curAndLen < o[offset].price {
						o[offset].price = curAndLen
						o[offset].posPrev = cur + lenTest + 1
						o[offset].backPrev = 0
						o[offset].prev1IsLit = true
						o[offset].prev2 = true
						o[offset].posPrev2 = cur
						o[offset].backPrev2 = curBack + reps
					}
				}
				i++
				if i == matchesCount {
					break
				}
			}
		}
	}
	return lenEnd
}

// optimumNormal is lzma_lzma_optimum_normal.
func (e *Encoder) optimumNormal(position uint32) (backRes, lenRes uint32) {
	mf := e.mf
	if e.optsEndIndex != e.optsCurrentIndex {
		cur := e.optsCurrentIndex
		lenRes = e.opts[cur].posPrev - cur
		backRes = e.opts[cur].backPrev
		e.optsCurrentIndex = e.opts[cur].posPrev
		return
	}

	if mf.readAhead == 0 {
		if e.matchPriceCnt >= 1<<7 {
			e.fillDistPrices()
		}
		if e.alignPriceCnt >= alignSize {
			e.fillAlignPrices()
		}
	}

	lenEnd, back, ln := e.helper1(position)
	if lenEnd == ^uint32(0) {
		return back, ln
	}

	rp := e.reps
	var cur uint32
	for cur = 1; cur < lenEnd; cur++ {
		e.matchesCount, e.longestMatchLength = mf.find(e.matches[:])
		if e.longestMatchLength >= mf.niceLen {
			break
		}
		lenEnd = e.helper2(&rp, int(mf.readPos)-1, lenEnd, position+cur, cur, mf.niceLen,
			min(mf.avail()+1, opts-1-cur))
	}
	ln, back = e.backward(cur)
	return back, ln
}
