// Package lzmaenc is a port of the liblzma (xz-utils, 0BSD) LZMA1 encoder:
// range encoder, price tables, hash-chain and binary-tree match finders and
// the "fast" and "normal" optimum parsers. The output is byte-identical to
// liblzma for the same options.
//
// The deferred range encoder queue, the order of price-table refreshes and
// every tie-break are ported as they are in liblzma, because they decide
// which symbol is chosen and therefore the exact bytes produced.
package lzmaenc

const (
	rcTopValue          = 1 << 24
	rcBitModelTotalBits = 11
	rcBitModelTotal     = 1 << rcBitModelTotalBits
	rcMoveBits          = 5
	rcMoveReducingBits  = 4
	rcBitPriceShiftBits = 4
	rcPriceTableSize    = rcBitModelTotal >> rcMoveReducingBits
	rcInfinityPrice     = 1 << 30
	rcSymbolsMax        = 53

	probInit = rcBitModelTotal / 2
)

const (
	rcBit0 = iota
	rcBit1
	rcDirect0
	rcDirect1
	rcFlush
)

// rcPrices is liblzma's lzma_rc_prices, regenerated as price_tablegen.c does.
var rcPrices [rcPriceTableSize]uint8

func init() {
	for i := uint32(1<<rcMoveReducingBits) / 2; i < rcBitModelTotal; i += 1 << rcMoveReducingBits {
		w := i
		bitCount := uint32(0)
		for j := 0; j < rcBitPriceShiftBits; j++ {
			w *= w
			bitCount <<= 1
			for w >= 1<<16 {
				w >>= 1
				bitCount++
			}
		}
		rcPrices[i>>rcMoveReducingBits] = uint8(rcBitModelTotalBits<<rcBitPriceShiftBits - 15 - bitCount)
	}
}

func rcBitPrice(prob uint16, bit uint32) uint32 {
	return uint32(rcPrices[(uint32(prob)^((0-bit)&(rcBitModelTotal-1)))>>rcMoveReducingBits])
}

func rcBit0Price(prob uint16) uint32 {
	return uint32(rcPrices[prob>>rcMoveReducingBits])
}

func rcBit1Price(prob uint16) uint32 {
	return uint32(rcPrices[(prob^(rcBitModelTotal-1))>>rcMoveReducingBits])
}

func rcBittreePrice(probs []uint16, bitLevels, symbol uint32) uint32 {
	price := uint32(0)
	symbol += 1 << bitLevels
	for {
		bit := symbol & 1
		symbol >>= 1
		price += rcBitPrice(probs[symbol], bit)
		if symbol == 1 {
			return price
		}
	}
}

// rcBittreeReversePrice prices probs[off+1...]; off may be -1 relative to
// the start of the underlying array, as in liblzma's dist_special use.
func rcBittreeReversePrice(probs []uint16, off int, bitLevels, symbol uint32) uint32 {
	price := uint32(0)
	modelIndex := uint32(1)
	for {
		bit := symbol & 1
		symbol >>= 1
		price += rcBitPrice(probs[off+int(modelIndex)], bit)
		modelIndex = modelIndex<<1 + bit
		bitLevels--
		if bitLevels == 0 {
			return price
		}
	}
}

func rcDirectPrice(bits uint32) uint32 { return bits << rcBitPriceShiftBits }

// rangeEncoder is liblzma's lzma_range_encoder: symbols are queued by the
// rc* methods and only applied (probabilities updated, bytes produced) by
// encode. Prices computed between the two see the probabilities as they were
// before the queued symbols.
type rangeEncoder struct {
	low       uint64
	cacheSize uint64
	rng       uint32
	cache     uint8
	outTotal  uint64
	count     int
	pos       int
	symbols   [rcSymbolsMax]uint8
	probs     [rcSymbolsMax]*uint16
	out       []byte
}

func (rc *rangeEncoder) reset() {
	rc.low = 0
	rc.cacheSize = 1
	rc.rng = 0xFFFFFFFF
	rc.cache = 0
	rc.outTotal = 0
	rc.count = 0
	rc.pos = 0
}

func (rc *rangeEncoder) forget() { rc.count = 0 }

func (rc *rangeEncoder) bit(prob *uint16, bit uint32) {
	rc.symbols[rc.count] = uint8(bit)
	rc.probs[rc.count] = prob
	rc.count++
}

func (rc *rangeEncoder) bittree(probs []uint16, bitCount, symbol uint32) {
	modelIndex := uint32(1)
	for {
		bitCount--
		bit := (symbol >> bitCount) & 1
		rc.bit(&probs[modelIndex], bit)
		modelIndex = modelIndex<<1 + bit
		if bitCount == 0 {
			return
		}
	}
}

func (rc *rangeEncoder) bittreeReverse(probs []uint16, off int, bitCount, symbol uint32) {
	modelIndex := uint32(1)
	for {
		bit := symbol & 1
		symbol >>= 1
		rc.bit(&probs[off+int(modelIndex)], bit)
		modelIndex = modelIndex<<1 + bit
		bitCount--
		if bitCount == 0 {
			return
		}
	}
}

func (rc *rangeEncoder) direct(value, bitCount uint32) {
	for {
		bitCount--
		rc.symbols[rc.count] = uint8(rcDirect0 + (value>>bitCount)&1)
		rc.count++
		if bitCount == 0 {
			return
		}
	}
}

func (rc *rangeEncoder) flush() {
	for i := 0; i < 5; i++ {
		rc.symbols[rc.count] = rcFlush
		rc.count++
	}
}

func (rc *rangeEncoder) shiftLow() {
	if uint32(rc.low) < 0xFF000000 || uint32(rc.low>>32) != 0 {
		for {
			rc.out = append(rc.out, rc.cache+uint8(rc.low>>32))
			rc.outTotal++
			rc.cache = 0xFF
			rc.cacheSize--
			if rc.cacheSize == 0 {
				break
			}
		}
		rc.cache = uint8(rc.low >> 24)
	}
	rc.cacheSize++
	rc.low = (rc.low & 0x00FFFFFF) << 8
}

// encode applies the queued symbols, appending the produced bytes to rc.out.
func (rc *rangeEncoder) encode() {
	for rc.pos < rc.count {
		if rc.rng < rcTopValue {
			rc.shiftLow()
			rc.rng <<= 8
		}
		switch rc.symbols[rc.pos] {
		case rcBit0:
			p := rc.probs[rc.pos]
			prob := uint32(*p)
			rc.rng = (rc.rng >> rcBitModelTotalBits) * prob
			prob += (rcBitModelTotal - prob) >> rcMoveBits
			*p = uint16(prob)
		case rcBit1:
			p := rc.probs[rc.pos]
			prob := uint32(*p)
			bound := prob * (rc.rng >> rcBitModelTotalBits)
			rc.low += uint64(bound)
			rc.rng -= bound
			prob -= prob >> rcMoveBits
			*p = uint16(prob)
		case rcDirect0:
			rc.rng >>= 1
		case rcDirect1:
			rc.rng >>= 1
			rc.low += uint64(rc.rng)
		case rcFlush:
			rc.rng = 0xFFFFFFFF
			for {
				rc.shiftLow()
				rc.pos++
				if rc.pos >= rc.count {
					break
				}
			}
			rc.reset()
			return
		}
		rc.pos++
	}
	rc.count = 0
	rc.pos = 0
}
