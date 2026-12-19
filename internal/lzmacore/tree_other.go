//go:build !amd64

package lzmacore

// useTreeAsm is never true here; it is a variable so tests can set it.
var useTreeAsm = false

func treeFromAsm(rc *rangeDec, probs *uint16, m, top uint32) uint32 {
	panic("lzmacore: no assembly on this architecture")
}

func reverseAsm(rc *rangeDec, probs *uint16, numBits uint32) uint32 {
	panic("lzmacore: no assembly on this architecture")
}

func directAsm(rc *rangeDec, numBits uint32) (uint32, bool) {
	panic("lzmacore: no assembly on this architecture")
}
