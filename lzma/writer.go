package lzma

import (
	"encoding/binary"
	"errors"
	"io"

	"github.com/go-compressions/xz/internal/lzmaenc"
)

// Dictionary size bounds accepted by [NewWriterConfig]. The upper bound is
// liblzma's LZMA_DICT_SIZE_MAX (1.5 GiB). The encoder allocates a window of
// about the dictionary size plus match-finder tables (roughly 9 times the
// dictionary size for the binary-tree finder), so a caller that takes the
// dictionary size from untrusted input must lower it itself.
const (
	MinDictSize = lzmaenc.DictSizeMin
	MaxDictSize = lzmaenc.DictSizeMax
)

// ErrWriterConfig reports an invalid [WriterConfig].
var ErrWriterConfig = errors.New("lzma: invalid writer configuration")

// ErrWriterClosed is returned by Write after Close.
var ErrWriterClosed = errors.New("lzma: write to closed Writer")

// WriterConfig selects the encoder parameters, mirroring liblzma's
// lzma_lzma_preset() and lzma_options_lzma. Fields are used as given: start
// from [DefaultWriterConfig], not from the zero value (which is preset 0 with
// lc=lp=pb=0).
type WriterConfig struct {
	// Preset is the compression level, 0 (fast) to 9 (best).
	Preset int
	// Extreme selects liblzma's LZMA_PRESET_EXTREME variant of the preset
	// (slower, slightly smaller output).
	Extreme bool
	// DictSize overrides the preset's dictionary size, in bytes, within
	// [MinDictSize, MaxDictSize]. Zero keeps the preset's.
	DictSize uint32
	// LC, LP and PB are the literal-context bits, literal-position bits and
	// position bits: LC, LP <= 4, LC+LP <= 4, PB <= 4.
	LC, LP, PB int
}

// DefaultWriterConfig returns preset 6 with lc=3, lp=0, pb=2, the defaults of
// xz and liblzma.
func DefaultWriterConfig() WriterConfig {
	return WriterConfig{Preset: 6, LC: 3, LP: 0, PB: 2}
}

// Writer compresses to the legacy .lzma (LZMA-alone) format. The header
// records an unknown uncompressed size and the stream ends with an
// end-of-payload marker, exactly as `xz --format=lzma` writes it. Output
// depends only on the configuration and the bytes written, never on how Write
// calls split them.
type Writer struct {
	w      io.Writer
	enc    *lzmaenc.Encoder
	header [13]byte
	wrote  bool
	closed bool
	err    error
}

// NewWriter returns a Writer with [DefaultWriterConfig].
func NewWriter(w io.Writer) (*Writer, error) {
	return NewWriterConfig(w, DefaultWriterConfig())
}

// NewWriterConfig returns a Writer with the given configuration.
func NewWriterConfig(w io.Writer, c WriterConfig) (*Writer, error) {
	if c.Preset < 0 || c.Preset > 9 || c.LC < 0 || c.LP < 0 || c.PB < 0 ||
		c.LC > 4 || c.LP > 4 || c.PB > 4 {
		return nil, ErrWriterConfig
	}
	o, _ := lzmaenc.PresetOptions(uint32(c.Preset), c.Extreme)
	if c.DictSize != 0 {
		if c.DictSize < MinDictSize || c.DictSize > MaxDictSize {
			return nil, ErrWriterConfig
		}
		o.DictSize = c.DictSize
	}
	o.LC, o.LP, o.PB = uint32(c.LC), uint32(c.LP), uint32(c.PB)
	enc, err := lzmaenc.New(o)
	if err != nil {
		return nil, ErrWriterConfig
	}
	z := &Writer{w: w, enc: enc}
	z.header[0] = byte((o.PB*5+o.LP)*9 + o.LC)
	binary.LittleEndian.PutUint32(z.header[1:], lzmaenc.HeaderDictSize(o.DictSize))
	for i := 5; i < 13; i++ {
		z.header[i] = 0xff
	}
	return z, nil
}

func (z *Writer) drain() error {
	if !z.wrote {
		z.wrote = true
		if _, err := z.w.Write(z.header[:]); err != nil {
			return err
		}
	}
	if out := z.enc.Output(); len(out) > 0 {
		if _, err := z.w.Write(out); err != nil {
			return err
		}
	}
	return nil
}

// Write compresses p. Output reaches the underlying writer as the encoder
// produces it.
func (z *Writer) Write(p []byte) (int, error) {
	if z.err != nil {
		return 0, z.err
	}
	if z.closed {
		return 0, ErrWriterClosed
	}
	z.enc.Write(p)
	if err := z.drain(); err != nil {
		z.err = err
		return 0, err
	}
	return len(p), nil
}

// Close finishes the stream (end-of-payload marker). It does not close the
// underlying writer.
func (z *Writer) Close() error {
	if z.err != nil {
		return z.err
	}
	if z.closed {
		return nil
	}
	z.closed = true
	z.enc.Finish()
	if err := z.drain(); err != nil {
		z.err = err
		return err
	}
	return nil
}
