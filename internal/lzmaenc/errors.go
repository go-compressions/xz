package lzmaenc

import "errors"

// ErrDictSize reports a dictionary size outside [DictSizeMin, DictSizeMax]
// (or one whose tables cannot be addressed on this platform).
var ErrDictSize = errors.New("lzmaenc: dictionary size out of range")

// ErrOptions reports invalid lc/lp/pb/nice_len options.
var ErrOptions = errors.New("lzmaenc: invalid options")
