package lzmaenc

import (
	"encoding/binary"
	"hash/crc32"
	"math/bits"
)

// Match finder kinds (liblzma lzma_match_finder, the subset used by presets).
const (
	MFHC3 = 0x03
	MFHC4 = 0x04
	MFBT4 = 0x14
)

const (
	hash2Size     = 1 << 10
	hash3Size     = 1 << 16
	fix3HashSize  = hash2Size
	fix4HashSize  = hash2Size + hash3Size
	hash2Mask     = hash2Size - 1
	hash3Mask     = hash3Size - 1
	emptyHash     = 0
	mustNormalize = 0xFFFFFFFF
	memcmpExtra   = 8

	// DictSizeMin and DictSizeMax are liblzma's LZMA_DICT_SIZE_MIN and the
	// encoder limit (1.5 GiB, IS_ENC_DICT_SIZE_VALID).
	DictSizeMin = 4096
	DictSizeMax = 1<<30 + 1<<29
)

var hashTable = crc32.IEEETable

type match struct {
	len  uint32
	dist uint32
}

// mfParams are the LZ-layer options (lzma_lz_options).
type mfParams struct {
	beforeSize  uint32
	dictSize    uint32
	afterSize   uint32
	matchLenMax uint32
	niceLen     uint32
	kind        int
	depth       uint32
}

// matchFinder is liblzma's lzma_mf: the sliding window plus the hash tables.
type matchFinder struct {
	buffer         []byte
	size           uint32
	keepSizeBefore uint32
	keepSizeAfter  uint32
	matchLenMax    uint32
	niceLen        uint32
	depth          uint32
	kind           int
	isBT           bool
	sink           uint32 // see touch

	offset    uint32
	readPos   uint32
	readAhead uint32

	// hits counts the performance early-outs taken (hitHC*): they leave the
	// output unchanged, so a test can only see them through these counters.
	hits       [numHits]uint64
	readLimit  uint32
	writePos   uint32
	pending    uint32
	finishing  bool
	cyclicPos  uint32
	cyclicSize uint32
	hashMask   uint32
	hashCount  uint32
	sonsCount  uint32
	hash       []uint32
	son        []uint32
}

func hashBytes(kind int) uint32 {
	switch kind {
	case MFHC3:
		return 3
	default:
		return 4
	}
}

// newMatchFinder allocates the window and tables. It is lz_encoder_prepare
// plus lz_encoder_init. 32-bit overflow review: the dictionary size is
// validated against DictSizeMax first, so the window size (about 1.5 times the
// dictionary plus 512 KiB, at most about 2.25 GiB) and the table element counts
// (hash <= 2^24+2^10 for 3-byte hashes, <= 2^29+2^16+2^10 for 4-byte hashes,
// see hashMask; sons <= 2*(1.5 GiB+1)) fit in uint32. Their SUM in
// bytes is then checked against the platform int below, once.
func newMatchFinder(p mfParams) (*matchFinder, error) {
	if p.dictSize < DictSizeMin || p.dictSize > DictSizeMax || p.niceLen > p.matchLenMax {
		return nil, ErrDictSize
	}
	mf := &matchFinder{kind: p.kind, isBT: p.kind&0x10 != 0}
	mf.keepSizeBefore = p.beforeSize + p.dictSize
	mf.keepSizeAfter = p.afterSize + p.matchLenMax
	// liblzma halves reserve above 1<<30; dictSize/2 <= 0.75 GiB, never.
	reserve := p.dictSize / 2
	reserve += (p.beforeSize+p.matchLenMax+p.afterSize)/2 + 1<<19
	mf.size = mf.keepSizeBefore + reserve + mf.keepSizeAfter
	mf.matchLenMax = p.matchLenMax
	mf.niceLen = p.niceLen
	mf.cyclicSize = p.dictSize + 1

	hb := hashBytes(p.kind)
	hs := hashMask(p.dictSize, hb)
	mf.hashMask = hs
	hs++
	if hb > 2 {
		hs += hash2Size
	}
	if hb > 3 {
		hs += hash3Size
	}
	mf.hashCount = hs
	mf.sonsCount = mf.cyclicSize
	if mf.isBT {
		mf.sonsCount *= 2
	}
	mf.depth = p.depth
	if mf.depth == 0 {
		if mf.isBT {
			mf.depth = 16 + mf.niceLen/2
		} else {
			mf.depth = 4 + mf.niceLen/4
		}
	}

	if uint64(mf.size)+memcmpExtra+4*uint64(mf.hashCount)+4*uint64(mf.sonsCount) > uint64(maxInt) {
		return nil, ErrDictSize
	}
	mf.buffer = make([]byte, int(mf.size)+memcmpExtra)
	mf.hash = make([]uint32, mf.hashCount)
	mf.son = make([]uint32, mf.sonsCount)
	mf.offset = mf.cyclicSize
	return mf, nil
}

// hashMask is the mask of the main hash table for a dictionary size and a
// hash width in bytes (3 or 4), as lz_encoder_prepare computes it: the
// smallest 2^k-1 covering half the dictionary, at least 0xFFFF. A mask above
// 2^24 is capped at 2^24-1 for 3-byte hashes (16 Mi entries) but only halved
// for 4-byte hashes, which reach 2^29-1 (512 Mi entries, 2 GiB) at the
// largest dictionary size.
func hashMask(dictSize, hb uint32) uint32 {
	hs := dictSize - 1
	hs |= hs >> 1
	hs |= hs >> 2
	hs |= hs >> 4
	hs |= hs >> 8
	hs >>= 1
	hs |= 0xFFFF
	if hs > 1<<24 {
		if hb == 3 {
			hs = 1<<24 - 1
		} else {
			hs >>= 1
		}
	}
	return hs
}

// maxInt is the largest int of the platform; a variable so that a test can
// stand in for a 32-bit platform.
var maxInt = int(^uint(0) >> 1)

func (mf *matchFinder) avail() uint32 { return mf.writePos - mf.readPos }

// moveWindow is move_window.
func (mf *matchFinder) moveWindow() {
	moveOffset := (mf.readPos - mf.keepSizeBefore) &^ 15
	moveSize := mf.writePos - moveOffset
	copy(mf.buffer, mf.buffer[moveOffset:moveOffset+moveSize])
	mf.offset += moveOffset
	mf.readPos -= moveOffset
	mf.readLimit -= moveOffset
	mf.writePos -= moveOffset
}

// fill is fill_window for the no-filter-chain case: copy as much of in as
// fits, then update readLimit. finish says the caller's action is FINISH.
// It returns the number of bytes consumed.
func (mf *matchFinder) fill(in []byte, finish bool) int {
	if mf.readPos >= mf.size-mf.keepSizeAfter {
		mf.moveWindow()
	}
	n := copy(mf.buffer[mf.writePos:mf.size], in)
	mf.writePos += uint32(n)
	clear(mf.buffer[mf.writePos : mf.writePos+memcmpExtra])

	if finish && n == len(in) {
		mf.finishing = true
		mf.readLimit = mf.writePos
	} else if mf.writePos > mf.keepSizeAfter {
		mf.readLimit = mf.writePos - mf.keepSizeAfter
	}
	return n
}

// memcmplen is lzma_memcmplen: the first index in [start, limit] at which
// buf[a+i] != buf[b+i] (limit if none). Reads up to memcmpExtra bytes beyond
// limit, which the buffer guarantees.
func (mf *matchFinder) memcmplen(a, b int, start, limit uint32) uint32 {
	return cmpLen(mf.buffer, a, b, start, limit)
}

func (mf *matchFinder) normalize() {
	subvalue := mustNormalize - mf.cyclicSize
	for i, v := range mf.hash {
		if v <= subvalue {
			mf.hash[i] = emptyHash
		} else {
			mf.hash[i] = v - subvalue
		}
	}
	for i, v := range mf.son {
		if v <= subvalue {
			mf.son[i] = emptyHash
		} else {
			mf.son[i] = v - subvalue
		}
	}
	mf.offset -= subvalue
}

func (mf *matchFinder) movePos() {
	mf.cyclicPos++
	if mf.cyclicPos == mf.cyclicSize {
		mf.cyclicPos = 0
	}
	mf.readPos++
	if mf.readPos+mf.offset == mustNormalize {
		mf.normalize()
	}
}

func (mf *matchFinder) movePending() {
	mf.readPos++
	mf.pending++
}

// find is lzma_mf_find: run the match finder at the current byte, extend the
// longest match up to matchLenMax and count one byte of read-ahead.
func (mf *matchFinder) find(matches []match) (count, lenBest uint32) {
	switch mf.kind {
	case MFHC3:
		count = mf.hc3Find(matches)
	case MFHC4:
		count = mf.hc4Find(matches)
	default:
		count = mf.bt4Find(matches)
	}
	if count > 0 {
		lenBest = matches[count-1].len
		if lenBest == mf.niceLen {
			limit := mf.avail() + 1
			if limit > mf.matchLenMax {
				limit = mf.matchLenMax
			}
			p1 := int(mf.readPos) - 1
			p2 := p1 - int(matches[count-1].dist) - 1
			lenBest = mf.memcmplen(p1, p2, lenBest, limit)
		}
	}
	mf.readAhead++
	return count, lenBest
}

// skip is mf_skip.
func (mf *matchFinder) skip(amount uint32) {
	switch mf.kind {
	case MFHC3:
		mf.hc3Skip(amount)
	case MFHC4:
		mf.hc4Skip(amount)
	default:
		mf.bt4Skip(amount)
	}
	mf.readAhead += amount
}

// header computes len_limit; ok is false when the caller must return 0 / continue.
func (mf *matchFinder) header(lenMin uint32) (lenLimit uint32, ok bool) {
	lenLimit = mf.avail()
	if mf.niceLen <= lenLimit {
		lenLimit = mf.niceLen
	} else if lenLimit < lenMin {
		mf.movePending()
		return 0, false
	}
	return lenLimit, true
}

func (mf *matchFinder) hashes3(cur int) (h2, h uint32) {
	b := mf.buffer[cur : cur+3]
	temp := hashTable[b[0]] ^ uint32(b[1])
	return temp & hash2Mask, (temp ^ uint32(b[2])<<8) & mf.hashMask
}

// touch loads the big hash slot of the next position, so that its cache miss
// overlaps the tree walk of the current one instead of following it. The
// value is only folded into sink, which nothing reads: Go has no prefetch
// instruction, and a load whose result is dropped is removed.
func (mf *matchFinder) touch(next int) {
	_, _, h := mf.hashes4(next)
	mf.sink += mf.hash[fix4HashSize+h]
}

func (mf *matchFinder) hashes4(cur int) (h2, h3, h uint32) {
	b := mf.buffer[cur : cur+4]
	temp := hashTable[b[0]] ^ uint32(b[1])
	t3 := temp ^ uint32(b[2])<<8
	return temp & hash2Mask, t3 & hash3Mask, (t3 ^ hashTable[b[3]]<<5) & mf.hashMask
}

// hcFindFunc is hc_find_func; it appends to matches and returns the new count.
func (mf *matchFinder) hcFindFunc(lenLimit, pos uint32, cur int, curMatch uint32,
	matches []match, n uint32, lenBest uint32) uint32 {
	son := mf.son
	cyclicPos := mf.cyclicPos
	cyclicSize := mf.cyclicSize
	depth := mf.depth
	son[cyclicPos] = curMatch
	buf := mf.buffer
	for {
		delta := pos - curMatch
		if depth == 0 || delta >= cyclicSize {
			return n
		}
		depth--
		pb := cur - int(delta)
		idx := cyclicPos - delta
		if delta > cyclicPos {
			idx += cyclicSize
		}
		curMatch = son[idx]
		if buf[pb+int(lenBest)] == buf[cur+int(lenBest)] && buf[pb] == buf[cur] {
			l := mf.memcmplen(pb, cur, 1, lenLimit)
			if lenBest < l {
				lenBest = l
				matches[n] = match{len: l, dist: delta - 1}
				n++
				if l == lenLimit {
					mf.hits[hitHCChain]++
					return n
				}
			}
		}
	}
}

func (mf *matchFinder) hcSkipOne(curMatch uint32) {
	mf.son[mf.cyclicPos] = curMatch
	mf.movePos()
}

func (mf *matchFinder) hc3Find(matches []match) uint32 {
	lenLimit, ok := mf.header(3)
	if !ok {
		return 0
	}
	cur := int(mf.readPos)
	pos := mf.readPos + mf.offset
	h2, h := mf.hashes3(cur)
	delta2 := pos - mf.hash[h2]
	curMatch := mf.hash[fix3HashSize+h]
	mf.hash[h2] = pos
	mf.hash[fix3HashSize+h] = pos

	lenBest := uint32(2)
	n := uint32(0)
	if delta2 < mf.cyclicSize && mf.buffer[cur-int(delta2)] == mf.buffer[cur] {
		lenBest = mf.memcmplen(cur-int(delta2), cur, lenBest, lenLimit)
		matches[0] = match{len: lenBest, dist: delta2 - 1}
		n = 1
		if lenBest == lenLimit {
			mf.hits[hitHC3Full]++
			mf.hcSkipOne(curMatch)
			return 1
		}
	}
	n = mf.hcFindFunc(lenLimit, pos, cur, curMatch, matches, n, lenBest)
	mf.movePos()
	return n
}

func (mf *matchFinder) hc3Skip(amount uint32) {
	for ; amount != 0; amount-- {
		if mf.avail() < 3 {
			mf.movePending()
			continue
		}
		cur := int(mf.readPos)
		pos := mf.readPos + mf.offset
		h2, h := mf.hashes3(cur)
		curMatch := mf.hash[fix3HashSize+h]
		mf.hash[h2] = pos
		mf.hash[fix3HashSize+h] = pos
		mf.hcSkipOne(curMatch)
	}
}

func (mf *matchFinder) hc4Find(matches []match) uint32 {
	lenLimit, ok := mf.header(4)
	if !ok {
		return 0
	}
	cur := int(mf.readPos)
	pos := mf.readPos + mf.offset
	h2, h3, h := mf.hashes4(cur)
	delta2 := pos - mf.hash[h2]
	delta3 := pos - mf.hash[fix3HashSize+h3]
	curMatch := mf.hash[fix4HashSize+h]
	mf.hash[h2] = pos
	mf.hash[fix3HashSize+h3] = pos
	mf.hash[fix4HashSize+h] = pos
	mf.touch(cur + 1)

	lenBest := uint32(1)
	n := uint32(0)
	if delta2 < mf.cyclicSize && mf.buffer[cur-int(delta2)] == mf.buffer[cur] {
		lenBest = 2
		matches[0] = match{len: 2, dist: delta2 - 1}
		n = 1
	}
	if delta2 != delta3 && delta3 < mf.cyclicSize && mf.buffer[cur-int(delta3)] == mf.buffer[cur] {
		lenBest = 3
		matches[n].dist = delta3 - 1
		n++
		delta2 = delta3
	}
	if n != 0 {
		lenBest = mf.memcmplen(cur-int(delta2), cur, lenBest, lenLimit)
		matches[n-1].len = lenBest
		if lenBest == lenLimit {
			mf.hits[hitHC4Full]++
			mf.hcSkipOne(curMatch)
			return n
		}
	}
	if lenBest < 3 {
		lenBest = 3
	}
	n = mf.hcFindFunc(lenLimit, pos, cur, curMatch, matches, n, lenBest)
	mf.movePos()
	return n
}

func (mf *matchFinder) hc4Skip(amount uint32) {
	for ; amount != 0; amount-- {
		if mf.avail() < 4 {
			mf.movePending()
			continue
		}
		cur := int(mf.readPos)
		pos := mf.readPos + mf.offset
		h2, h3, h := mf.hashes4(cur)
		curMatch := mf.hash[fix4HashSize+h]
		mf.hash[h2] = pos
		mf.hash[fix3HashSize+h3] = pos
		mf.hash[fix4HashSize+h] = pos
		mf.hcSkipOne(curMatch)
	}
}

// cmpLen is memcmplen over a local slice: the first index in [start, limit] at
// which buf[a+i] != buf[b+i] (limit if none). It is small enough to inline,
// and takes the buffer as an argument so the caller keeps it in a register.
func cmpLen(buf []byte, a, b int, start, limit uint32) uint32 {
	l := int(start)
	lim := int(limit)
	for l < lim {
		x := binary.LittleEndian.Uint64(buf[a+l:]) ^ binary.LittleEndian.Uint64(buf[b+l:])
		if x != 0 {
			l += bits.TrailingZeros64(x) >> 3
			break
		}
		l += 8
	}
	if l > lim {
		l = lim
	}
	return uint32(l)
}

// btFindFunc is bt_find_func: walk the binary tree of the current position,
// recording every match longer than lenBest.
func (mf *matchFinder) btFindFunc(lenLimit, pos uint32, cur int, curMatch uint32,
	matches []match, n uint32, lenBest uint32) uint32 {
	son := mf.son
	cyclicPos := mf.cyclicPos
	cyclicSize := mf.cyclicSize
	depth := mf.depth
	buf := mf.buffer

	ptr0 := int(cyclicPos<<1) + 1
	ptr1 := int(cyclicPos << 1)
	var len0, len1 uint32
	for {
		delta := pos - curMatch
		if depth == 0 || delta >= cyclicSize {
			son[ptr0] = emptyHash
			son[ptr1] = emptyHash
			return n
		}
		depth--
		idx := cyclicPos - delta
		if delta > cyclicPos {
			idx += cyclicSize
		}
		pair := int(idx << 1)
		pb := cur - int(delta)
		l := min(len0, len1)

		pv, cv := buf[pb+int(l)], buf[cur+int(l)]
		if pv == cv {
			l = cmpLen(buf, pb, cur, l+1, lenLimit)
			if lenBest < l {
				lenBest = l
				matches[n] = match{len: l, dist: delta - 1}
				n++
				if l == lenLimit {
					son[ptr1] = son[pair]
					son[ptr0] = son[pair+1]
					return n
				}
			}
			pv, cv = buf[pb+int(l)], buf[cur+int(l)]
		}

		if pv < cv {
			son[ptr1] = curMatch
			ptr1 = pair + 1
			curMatch = son[ptr1]
			len1 = l
		} else {
			son[ptr0] = curMatch
			ptr0 = pair
			curMatch = son[ptr0]
			len0 = l
		}
	}
}

// btSkipFunc is bt_skip_func: btFindFunc without the matches.
func (mf *matchFinder) btSkipFunc(lenLimit, pos uint32, cur int, curMatch uint32) {
	son := mf.son
	cyclicPos := mf.cyclicPos
	cyclicSize := mf.cyclicSize
	depth := mf.depth
	buf := mf.buffer

	ptr0 := int(cyclicPos<<1) + 1
	ptr1 := int(cyclicPos << 1)
	var len0, len1 uint32
	for {
		delta := pos - curMatch
		if depth == 0 || delta >= cyclicSize {
			son[ptr0] = emptyHash
			son[ptr1] = emptyHash
			return
		}
		depth--
		idx := cyclicPos - delta
		if delta > cyclicPos {
			idx += cyclicSize
		}
		pair := int(idx << 1)
		pb := cur - int(delta)
		l := min(len0, len1)

		pv, cv := buf[pb+int(l)], buf[cur+int(l)]
		if pv == cv {
			l = cmpLen(buf, pb, cur, l+1, lenLimit)
			if l == lenLimit {
				son[ptr1] = son[pair]
				son[ptr0] = son[pair+1]
				return
			}
			pv, cv = buf[pb+int(l)], buf[cur+int(l)]
		}

		if pv < cv {
			son[ptr1] = curMatch
			ptr1 = pair + 1
			curMatch = son[ptr1]
			len1 = l
		} else {
			son[ptr0] = curMatch
			ptr0 = pair
			curMatch = son[ptr0]
			len0 = l
		}
	}
}

func (mf *matchFinder) bt4Find(matches []match) uint32 {
	lenLimit, ok := mf.header(4)
	if !ok {
		return 0
	}
	cur := int(mf.readPos)
	pos := mf.readPos + mf.offset
	h2, h3, h := mf.hashes4(cur)
	delta2 := pos - mf.hash[h2]
	delta3 := pos - mf.hash[fix3HashSize+h3]
	curMatch := mf.hash[fix4HashSize+h]
	mf.hash[h2] = pos
	mf.hash[fix3HashSize+h3] = pos
	mf.hash[fix4HashSize+h] = pos
	mf.touch(cur + 1)

	lenBest := uint32(1)
	n := uint32(0)
	if delta2 < mf.cyclicSize && mf.buffer[cur-int(delta2)] == mf.buffer[cur] {
		lenBest = 2
		matches[0] = match{len: 2, dist: delta2 - 1}
		n = 1
	}
	if delta2 != delta3 && delta3 < mf.cyclicSize && mf.buffer[cur-int(delta3)] == mf.buffer[cur] {
		lenBest = 3
		matches[n].dist = delta3 - 1
		n++
		delta2 = delta3
	}
	if n != 0 {
		lenBest = mf.memcmplen(cur, cur-int(delta2), lenBest, lenLimit)
		matches[n-1].len = lenBest
		if lenBest == lenLimit {
			mf.btSkipFunc(lenLimit, pos, cur, curMatch)
			mf.movePos()
			return n
		}
	}
	if lenBest < 3 {
		lenBest = 3
	}
	n = mf.btFindFunc(lenLimit, pos, cur, curMatch, matches, n, lenBest)
	mf.movePos()
	return n
}

func (mf *matchFinder) bt4Skip(amount uint32) {
	for ; amount != 0; amount-- {
		lenLimit, ok := mf.header(4)
		if !ok {
			continue
		}
		cur := int(mf.readPos)
		pos := mf.readPos + mf.offset
		h2, h3, h := mf.hashes4(cur)
		curMatch := mf.hash[fix4HashSize+h]
		mf.hash[h2] = pos
		mf.hash[fix3HashSize+h3] = pos
		mf.hash[fix4HashSize+h] = pos
		mf.btSkipFunc(lenLimit, pos, cur, curMatch)
		mf.movePos()
	}
}
