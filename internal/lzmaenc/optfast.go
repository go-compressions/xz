package lzmaenc

import "bytes"

func changePair(smallDist, bigDist uint32) bool { return bigDist>>7 > smallDist }

// optimumFast is lzma_lzma_optimum_fast.
func (e *Encoder) optimumFast() (backRes, lenRes uint32) {
	mf := e.mf
	niceLen := mf.niceLen

	var lenMain, matchesCount uint32
	if mf.readAhead == 0 {
		matchesCount, lenMain = mf.find(e.matches[:])
	} else {
		lenMain = e.longestMatchLength
		matchesCount = e.matchesCount
	}

	buf := mf.buffer
	b := int(mf.readPos) - 1
	bufAvail := min(mf.avail()+1, matchLenMax)
	if bufAvail < 2 {
		e.hits[hitFastEnd]++
		return ^uint32(0), 1
	}

	var repLen, repIndex uint32
	for i := uint32(0); i < reps; i++ {
		back := b - int(e.reps[i]) - 1
		if buf[b] != buf[back] || buf[b+1] != buf[back+1] {
			continue
		}
		l := mf.memcmplen(b, back, 2, bufAvail)
		if l >= niceLen {
			mf.skip(l - 1)
			return i, l
		}
		if l > repLen {
			repIndex = i
			repLen = l
		}
	}

	if lenMain >= niceLen {
		e.hits[hitFastNice]++
		d := e.matches[matchesCount-1].dist + reps
		mf.skip(lenMain - 1)
		return d, lenMain
	}

	var backMain uint32
	if lenMain >= 2 {
		backMain = e.matches[matchesCount-1].dist
		for matchesCount > 1 && lenMain == e.matches[matchesCount-2].len+1 {
			if !changePair(e.matches[matchesCount-2].dist, backMain) {
				break
			}
			matchesCount--
			lenMain = e.matches[matchesCount-1].len
			backMain = e.matches[matchesCount-1].dist
		}
		if lenMain == 2 && backMain >= 0x80 {
			lenMain = 1
		}
	}

	if repLen >= 2 {
		if repLen+1 >= lenMain ||
			(repLen+2 >= lenMain && backMain > 1<<9) ||
			(repLen+3 >= lenMain && backMain > 1<<15) {
			mf.skip(repLen - 1)
			return repIndex, repLen
		}
	}

	if lenMain < 2 || bufAvail <= 2 {
		return ^uint32(0), 1
	}

	e.matchesCount, e.longestMatchLength = mf.find(e.matches[:])
	if e.longestMatchLength >= 2 {
		newDist := e.matches[e.matchesCount-1].dist
		if (e.longestMatchLength >= lenMain && newDist < backMain) ||
			(e.longestMatchLength == lenMain+1 && !changePair(backMain, newDist)) ||
			(e.longestMatchLength > lenMain+1) ||
			(e.longestMatchLength+1 >= lenMain && lenMain >= 3 && changePair(newDist, backMain)) {
			return ^uint32(0), 1
		}
	}

	b++
	limit := max(2, lenMain-1)
	for i := 0; i < reps; i++ {
		back := b - int(e.reps[i]) - 1
		if bytes.Equal(buf[b:b+int(limit)], buf[back:back+int(limit)]) {
			return ^uint32(0), 1
		}
	}

	mf.skip(lenMain - 2)
	return backMain + reps, lenMain
}
