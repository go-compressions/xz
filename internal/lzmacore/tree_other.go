//go:build !amd64

package lzmacore

// useTreeAsm is never true here; it is a variable so shared tests compile.
var useTreeAsm = false

func (rc *rangeDec) direct(numBits uint) uint32 { return rc.directGo(numBits) }

func (rc *rangeDec) treeFrom(probs []uint16, m, top uint32) uint32 {
	return rc.treeFromGo(probs, m, top)
}

func (rc *rangeDec) reverse(probs []uint16, numBits uint) uint32 {
	return rc.reverseGo(probs, numBits)
}

// fastTree has no assembly to call: the caller's Go loop does the work.
func fastTree(rc *rangeDec, probs []uint16, sym uint32) uint32 { return sym }
