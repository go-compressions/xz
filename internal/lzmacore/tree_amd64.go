package lzmacore

import "github.com/go-compressions/xz/internal/xerr"

// The dispatchers below live in the per-architecture files so that the
// assembly branches exist only where they can run: the 100% coverage gate
// runs on every architecture, and a branch no test can reach there would
// fail it.

func (rc *rangeDec) direct(numBits uint) uint32 {
	if useTreeAsm && numBits > 0 && numBits <= 32 && rc.pos+int(numBits) <= len(rc.in) {
		if asmHook != nil {
			asmHook("direct")
		}
		res, bad := directAsm(rc, uint32(numBits))
		if bad {
			rc.fail(xerr.Corrupt("invalid range coder state"))
		}
		return res
	}
	return rc.directGo(numBits)
}

// treeFrom continues a bit tree from node m until m reaches top.
func (rc *rangeDec) treeFrom(probs []uint16, m, top uint32) uint32 {
	probs = probs[:top]
	if useTreeAsm && m != 0 && m < top && top <= 0x100 && top&(top-1) == 0 && rc.pos+8 <= len(rc.in) {
		if asmHook != nil {
			asmHook("tree")
		}
		return treeFromAsm(rc, &probs[0], m, top)
	}
	return rc.treeFromGo(probs, m, top)
}

// reverse is BitTreeReverseDecode.
func (rc *rangeDec) reverse(probs []uint16, numBits uint) uint32 {
	if useTreeAsm && numBits-1 < 8 && len(probs) >= 1<<numBits && rc.pos+int(numBits) <= len(rc.in) {
		if asmHook != nil {
			asmHook("reverse")
		}
		return reverseAsm(rc, &probs[0], uint32(numBits))
	}
	return rc.reverseGo(probs, numBits)
}

// fastTree finishes a literal's bit tree from node sym (< 0x100) in assembly
// when it can, returning the node reached; otherwise it returns sym and the
// caller's Go loop does the work. The fast loop guarantees 8 input bytes.
func fastTree(rc *rangeDec, probs []uint16, sym uint32) uint32 {
	if useTreeAsm {
		return treeFromAsm(rc, &probs[0], sym, 0x100)
	}
	return sym
}

// useTreeAsm selects the assembly bit-tree loop; tests turn it off to
// compare the two.
var useTreeAsm = true

// treeFromAsm is rangeDec.treeFrom in assembly (tree_amd64.s). Its caller
// guarantees that top is a power of two no larger than 0x100, that
// 1 <= m < top, that probs holds top entries and that rc.in holds 8 bytes
// from rc.pos.
//
//go:noescape
func treeFromAsm(rc *rangeDec, probs *uint16, m, top uint32) uint32

// reverseAsm is rangeDec.reverse in assembly. Its caller guarantees
// 1 <= numBits <= 8, that probs holds 1<<numBits entries and that rc.in
// holds numBits bytes from rc.pos.
//
//go:noescape
func reverseAsm(rc *rangeDec, probs *uint16, numBits uint32) uint32

// directAsm is rangeDec.direct in assembly. bad reports that code equalled
// range after some bit. Its caller guarantees 1 <= numBits and that rc.in
// holds numBits bytes from rc.pos.
//
//go:noescape
func directAsm(rc *rangeDec, numBits uint32) (res uint32, bad bool)
