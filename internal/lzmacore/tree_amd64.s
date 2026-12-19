#include "go_asm.h"
#include "textflag.h"

// func treeFromAsm(rc *rangeDec, probs *uint16, m, top uint32) uint32
//
// The bit-tree loop of rangeDec.treeFrom, one bit per iteration, with the
// bit as a flag and conditional moves instead of a branch, as liblzma's
// rc_asm_bittree does. The caller guarantees: top is a power of two, at most
// 0x100; 1 <= m < top; probs holds top entries; and rc.in holds at least
// 8 bytes from rc.pos (a bit consumes at most one input byte).
//
// Both children of the node are loaded before the bit is known, so the next
// probability is picked by a conditional move, off the multiply chain. The
// last bit has no children, and is written apart so that nothing past
// probs[top-1] is read.
//
// AX rng, BX code, CX node m, DX bits left, SI probs, DI in, R8 pos,
// R9 probability, R10 bound, R11 2m, R12 child 0, R13 child 1, R14 and R15
// scratch.
TEXT ·treeFromAsm(SB), NOSPLIT, $0-28
	MOVQ rc+0(FP), R14
	MOVQ probs+8(FP), SI
	MOVL m+16(FP), CX
	MOVL top+20(FP), DX
	MOVL rangeDec_rng(R14), AX
	MOVL rangeDec_code(R14), BX
	MOVQ rangeDec_in(R14), DI
	MOVQ rangeDec_pos(R14), R8
	BSRL DX, DX
	BSRL CX, R15
	SUBL R15, DX
	MOVWLZX (SI)(CX*2), R9
	DECL DX
	JZ   last

loop:
	MOVL AX, R10
	SHRL $11, R10
	IMULL R9, R10
	LEAL (CX)(CX*1), R11
	MOVWLZX (SI)(R11*2), R12
	MOVWLZX 2(SI)(R11*2), R13
	MOVL $2048, R15
	SUBL R9, R15
	SHRL $5, R15
	ADDL R9, R15
	MOVL R9, R14
	SHRL $5, R14
	SUBL R14, R9
	MOVL AX, R14
	SUBL R10, R14
	MOVL BX, AX
	SUBL R10, AX
	CMPL BX, R10
	CMOVLCC AX, BX
	CMOVLCC R14, R10
	CMOVLCC R9, R15
	CMOVLCC R13, R12
	MOVW R15, (SI)(R11*1)
	LEAL 1(R11), CX
	MOVL R11, R14
	CMOVLCC CX, R14
	MOVL R14, CX
	MOVL R10, AX
	MOVL R12, R9
	CMPL AX, $0x1000000
	JAE  skip
	SHLL $8, AX
	SHLL $8, BX
	MOVBLZX (DI)(R8*1), R14
	ORL  R14, BX
	INCQ R8

skip:
	DECL DX
	JNZ  loop

last:
	MOVL AX, R10
	SHRL $11, R10
	IMULL R9, R10
	LEAL (CX)(CX*1), R11
	MOVL $2048, R15
	SUBL R9, R15
	SHRL $5, R15
	ADDL R9, R15
	MOVL R9, R14
	SHRL $5, R14
	SUBL R14, R9
	MOVL AX, R14
	SUBL R10, R14
	MOVL BX, AX
	SUBL R10, AX
	CMPL BX, R10
	CMOVLCC AX, BX
	CMOVLCC R14, R10
	CMOVLCC R9, R15
	MOVW R15, (SI)(R11*1)
	LEAL 1(R11), CX
	MOVL R11, R14
	CMOVLCC CX, R14
	MOVL R14, CX
	MOVL R10, AX
	CMPL AX, $0x1000000
	JAE  done
	SHLL $8, AX
	SHLL $8, BX
	MOVBLZX (DI)(R8*1), R14
	ORL  R14, BX
	INCQ R8

done:
	MOVQ rc+0(FP), R14
	MOVL AX, rangeDec_rng(R14)
	MOVL BX, rangeDec_code(R14)
	MOVQ R8, rangeDec_pos(R14)
	MOVL CX, ret+24(FP)
	RET

// func reverseAsm(rc *rangeDec, probs *uint16, numBits uint32) uint32
//
// rangeDec.reverse (BitTreeReverseDecode), the bit again a flag and
// conditional moves. The caller guarantees 1 <= numBits <= 8, probs holds
// 1<<numBits entries and rc.in holds numBits bytes from rc.pos.
//
// AX rng, BX code, CX node, DX bits left, SI probs, DI in, R8 pos,
// R9 probability, R10 bound, R11 R14 R15 scratch, R12 symbol, R13 1<<i.
TEXT ·reverseAsm(SB), NOSPLIT, $0-28
	MOVQ rc+0(FP), R14
	MOVQ probs+8(FP), SI
	MOVL numBits+16(FP), DX
	MOVL rangeDec_rng(R14), AX
	MOVL rangeDec_code(R14), BX
	MOVQ rangeDec_in(R14), DI
	MOVQ rangeDec_pos(R14), R8
	MOVL $1, CX
	MOVL $1, R13
	XORL R12, R12

rloop:
	MOVWLZX (SI)(CX*2), R9
	MOVL AX, R10
	SHRL $11, R10
	IMULL R9, R10
	MOVL $2048, R15
	SUBL R9, R15
	SHRL $5, R15
	ADDL R9, R15
	MOVL R9, R14
	SHRL $5, R14
	SUBL R14, R9
	MOVL AX, R14
	SUBL R10, R14
	MOVL BX, R11
	SUBL R10, R11
	CMPL BX, R10
	CMOVLCC R11, BX
	CMOVLCC R14, R10
	CMOVLCC R9, R15
	MOVW R15, (SI)(CX*2)
	LEAL (CX)(CX*1), R11
	LEAL 1(R11), R14
	CMOVLCC R14, R11
	MOVL R11, CX
	LEAL (R12)(R13*1), R14
	CMOVLCC R14, R12
	SHLL $1, R13
	MOVL R10, AX
	CMPL AX, $0x1000000
	JAE  rskip
	SHLL $8, AX
	SHLL $8, BX
	MOVBLZX (DI)(R8*1), R14
	ORL  R14, BX
	INCQ R8

rskip:
	DECL DX
	JNZ  rloop
	MOVQ rc+0(FP), R14
	MOVL AX, rangeDec_rng(R14)
	MOVL BX, rangeDec_code(R14)
	MOVQ R8, rangeDec_pos(R14)
	MOVL R12, ret+24(FP)
	RET

// func directAsm(rc *rangeDec, numBits uint32) (res uint32, bad bool)
//
// rangeDec.direct: numBits equiprobable bits. bad reports that, after some
// bit, code equalled rng (the reference's "invalid range coder state"); the
// decoding goes on as the reference does. The caller guarantees
// 1 <= numBits and that rc.in holds numBits bytes from rc.pos.
//
// AX rng, BX code, DX bits left, DI in, R8 pos, R12 result, R13 bad,
// R14 bit mask, R15 scratch.
TEXT ·directAsm(SB), NOSPLIT, $0-17
	MOVQ rc+0(FP), R14
	MOVL numBits+8(FP), DX
	MOVL rangeDec_rng(R14), AX
	MOVL rangeDec_code(R14), BX
	MOVQ rangeDec_in(R14), DI
	MOVQ rangeDec_pos(R14), R8
	XORL R12, R12
	XORL R13, R13

dloop:
	SHRL $1, AX
	SUBL AX, BX
	MOVL BX, R14
	SARL $31, R14
	MOVL AX, R15
	ANDL R14, R15
	ADDL R15, BX
	XORL R15, R15
	CMPL BX, AX
	SETEQ R15
	ORL  R15, R13
	CMPL AX, $0x1000000
	JAE  dskip
	SHLL $8, AX
	SHLL $8, BX
	MOVBLZX (DI)(R8*1), R15
	ORL  R15, BX
	INCQ R8

dskip:
	LEAL 1(R14)(R12*2), R12
	DECL DX
	JNZ  dloop
	MOVQ rc+0(FP), R14
	MOVL AX, rangeDec_rng(R14)
	MOVL BX, rangeDec_code(R14)
	MOVQ R8, rangeDec_pos(R14)
	MOVL R12, res+16(FP)
	MOVB R13, bad+20(FP)
	RET
