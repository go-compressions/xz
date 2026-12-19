package lzma

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/go-compressions/xz/internal/lzmaenc"
)

// Dictionary size bounds accepted by [NewWriterConfig]. The upper bound is
// liblzma's LZMA_DICT_SIZE_MAX (1.5 GiB). The encoder allocates a window of
// about 1.5 times the dictionary size plus 512 KiB, and match-finder tables;
// the total is roughly 7.75 to 11.63 times the dictionary size (measured:
// preset 6, 97.5 MB; preset 9, 705.7 MB), so a caller that takes the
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
// lzma_lzma_preset() and lzma_options_lzma. Build it with [PresetWriterConfig]
// or [DefaultWriterConfig], then change the fields you want; a WriterConfig
// built any other way (the zero value, a literal) is refused by
// [NewWriterConfig], so that WriterConfig{Preset: 9} cannot silently mean
// lc=lp=pb=0. An explicit lc=lp=pb=0 is expressed by setting the three fields
// to 0 on a config built by one of the constructors.
type WriterConfig struct {
	// fromPreset records that the config came from a constructor, which set
	// lc, lp and pb from the preset.
	fromPreset bool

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
	c, _ := PresetWriterConfig(6, false)
	return c
}

// PresetWriterConfig returns the full configuration of a preset (0 to 9), as
// xz's -0 .. -9 with the optional e suffix: lc=3, lp=0, pb=2 and the preset's
// dictionary size (DictSize 0). It fails with [ErrWriterConfig] for a preset
// outside 0 to 9.
func PresetWriterConfig(preset int, extreme bool) (WriterConfig, error) {
	if preset < 0 || preset > 9 {
		return WriterConfig{}, fmt.Errorf("%w: preset %d outside 0 to 9", ErrWriterConfig, preset)
	}
	o, _ := lzmaenc.PresetOptions(uint32(preset), extreme)
	return WriterConfig{fromPreset: true, Preset: preset, Extreme: extreme,
		LC: int(o.LC), LP: int(o.LP), PB: int(o.PB)}, nil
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

// NewWriterConfig returns a Writer with the given configuration, which must
// come from [PresetWriterConfig] or [DefaultWriterConfig]. It fails with an
// error wrapping [ErrWriterConfig] (and, for the dictionary size and lc+lp,
// the encoder's own error) otherwise.
func NewWriterConfig(w io.Writer, c WriterConfig) (*Writer, error) {
	if !c.fromPreset {
		return nil, fmt.Errorf("%w: not built by PresetWriterConfig or DefaultWriterConfig", ErrWriterConfig)
	}
	// The ranges are checked on the int values: converting first to uint32
	// would drop the high bits of 1<<32+6 and turn it into preset 6.
	if c.Preset < 0 || c.Preset > 9 || c.LC < 0 || c.LC > 4 || c.LP < 0 || c.LP > 4 || c.PB < 0 || c.PB > 4 {
		return nil, fmt.Errorf("%w: preset %d, lc %d, lp %d, pb %d", ErrWriterConfig, c.Preset, c.LC, c.LP, c.PB)
	}
	o, _ := lzmaenc.PresetOptions(uint32(c.Preset), c.Extreme)
	if c.DictSize != 0 {
		o.DictSize = c.DictSize
	}
	o.LC, o.LP, o.PB = uint32(c.LC), uint32(c.LP), uint32(c.PB)
	// lzmaenc.New enforces lc+lp <= 4 and the dictionary range.
	enc, err := lzmaenc.New(o)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrWriterConfig, err)
	}
	z := &Writer{w: w, enc: enc}
	z.header[0] = byte((o.PB*5+o.LP)*9 + o.LC)
	binary.LittleEndian.PutUint32(z.header[1:], lzmaenc.HeaderDictSize(o.DictSize))
	for i := 5; i < 13; i++ {
		z.header[i] = 0xff
	}
	return z, nil
}

// put writes b to the underlying writer, which must take all of it.
func (z *Writer) put(b []byte) error {
	n, err := z.w.Write(b)
	if err != nil {
		return err
	}
	if n < len(b) {
		return io.ErrShortWrite
	}
	return nil
}

func (z *Writer) drain() error {
	if !z.wrote {
		z.wrote = true
		if err := z.put(z.header[:]); err != nil {
			return err
		}
	}
	if out := z.enc.Output(); len(out) > 0 {
		if err := z.put(out); err != nil {
			return err
		}
	}
	return nil
}

// Write compresses p. It feeds the encoder one window at a time and hands the
// output to the underlying writer after each, so the memory held for pending
// output is bounded by about one window (the dictionary size plus a few
// hundred KiB) whatever len(p) is, and an error of the underlying writer is
// seen before the rest of p is compressed. On an error it returns the number
// of bytes of p consumed by the encoder in the windows before the failing one.
// It is not a count of bytes whose output reached the underlying writer (the
// range coder holds back a few bytes), and the bytes of the failing window were
// consumed too but are not counted. The error is sticky.
func (z *Writer) Write(p []byte) (int, error) {
	if z.err != nil {
		return 0, z.err
	}
	if z.closed {
		return 0, ErrWriterClosed
	}
	done := 0
	for done < len(p) {
		n := z.enc.Feed(p[done:])
		if err := z.drain(); err != nil {
			z.err = err
			return done, err
		}
		done += n
	}
	return done, nil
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
