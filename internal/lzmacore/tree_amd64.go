package lzmacore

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
