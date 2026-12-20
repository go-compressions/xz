# go-compressions/xz

[![CI](https://github.com/go-compressions/xz/actions/workflows/ci.yml/badge.svg)](https://github.com/go-compressions/xz/actions/workflows/ci.yml)
![coverage](https://img.shields.io/badge/coverage-100%25-brightgreen)

A pure-Go (`CGO_ENABLED=0`) **decoder** for `.xz`, raw **LZMA2** and `.lzma`
("LZMA alone") whose memory follows the decoded data, not the sizes a header
declares, and an **encoder** for `.lzma` (`lzma.NewWriter`, a port of liblzma
whose output is byte-identical to `xz --format=lzma`; see
[The `.lzma` encoder](#the-lzma-encoder)).

```go
import "github.com/go-compressions/xz"

r, err := xz.NewReader(file)          // one or several concatenated streams
if err != nil { /* ... */ }
_, err = io.Copy(dst, r)              // streaming: output is never buffered whole
```

It replaces the decode side of
[`github.com/ulikunitz/xz`](https://github.com/ulikunitz/xz) with the same
shape of API (`xz.NewReader`, `xz.ReaderConfig`, `lzma.NewReader`,
`lzma.NewReader2`), so a consumer swaps the import path.

## Why

`ulikunitz/xz` v0.5.17 allocates every LZMA2 dictionary whole, from the block
header: `lzmafilter.go:75-77` takes `max(ReaderConfig.DictCap, header)` (so
`DictCap` is a *minimum*) and `lzma/buffer.go:23` does `make([]byte, size+1)`.
A header of about a hundred bytes can ask for up to 4 GiB, and no option
bounds it. Measured with `go run ./internal/bombdemo` (44 bytes of data in one
block, the header declaring a large dictionary):

| declared dictionary | this library | ulikunitz/xz v0.5.17 |
|---|---|---|
| 1 GiB | 22 672 bytes allocated | 1 073 793 080 bytes |
| 1.5 GiB | 22 672 bytes allocated | 1 610 658 656 bytes |
| 4 GiB - 1 | 22 672 bytes allocated | not run (allocates 4 GiB by the code above) |

## Design

### Bibliography (opened before any code was written)

| Source | Used for | Licence |
|---|---|---|
| [`xz-file-format.txt`](https://tukaani.org/xz/xz-file-format.txt) (Lasse Collin) | the container: stream header/footer, block header, index, padding, checks, filter IDs, VLI, Delta, BCJ properties | public domain, may also be distributed under 0BSD (XZ Utils `COPYING`) |
| [`doc/lzma-file-format.txt`](https://github.com/tukaani-project/xz/blob/master/doc/lzma-file-format.txt) | the `.lzma` header | public domain / 0BSD (same) |
| LZMA SDK [`DOC/lzma-specification.txt`](https://github.com/jljusten/LZMA-SDK/blob/master/DOC/lzma-specification.txt) and its reference decoder [`LzmaSpec.cpp`](https://github.com/jljusten/LZMA-SDK/blob/master/CPP/7zip/Bundles/LzmaSpec/LzmaSpec.cpp) (Igor Pavlov, 2015-06-14) | the LZMA decoder: ported exactly, it is the equality oracle | public domain (header of the file) |
| XZ Utils [`liblzma/lzma/lzma2_decoder.c`](https://github.com/tukaani-project/xz/blob/master/src/liblzma/lzma/lzma2_decoder.c) | LZMA2 chunk control bytes: dictionary / state / properties resets, uncompressed chunks, chunk size checks | 0BSD (SPDX header) |
| XZ Utils `liblzma/simple/*.c`, `liblzma/delta/delta_decoder.c` | the Delta and BCJ filters (x86, PowerPC, IA-64, ARM, ARM Thumb, SPARC, ARM64, RISC-V) | 0BSD |
| XZ Utils [`tests/files`](https://github.com/tukaani-project/xz/tree/master/tests/files) and its README | 80 conformance files (25 good, 50 bad, 5 unsupported), embedded under `internal/testfiles/data/xz-utils` | 0BSD (README of that directory) |
| XZ Utils `liblzma/common/alone_encoder.c`, `lzma/lzma_encoder.c`, `lzma_encoder_optimum_fast.c`, `lzma_encoder_optimum_normal.c`, `lzma_encoder_presets.c`, `lzma/fastpos.h`, `lz/lz_encoder.c`, `lz/lz_encoder_mf.c` (hc3, hc4, bt4), `rangecoder/range_encoder.h` (5.8.4) | the `.lzma` encoder (`internal/lzmaenc`): ported function by function, it is the equality oracle | 0BSD (SPDX header) |
| Linux `lib/xz/xz_dec_bcj.c` (0BSD) and `fs/squashfs/xz_wrapper.c` (GPL-2.0-or-later, **read only, nothing copied**) | which filters squashfs images can use (below) | — |

All of it is public domain or 0BSD except the squashfs wrapper, which was only
read for the list of filters. The repository is BSD-3-Clause.

### The lazy window

The reference decoder (`COutWindow::Create(dictSize)`) allocates the whole
dictionary up front. That is the one place this port departs from it:

* the window starts at 16 KiB (or the dictionary size if smaller) and **doubles
  as `Pos` advances**, up to the dictionary size; it wraps only once it has
  reached it;
* growth happens only when the write position reaches the end of the buffer,
  so there is no per-byte check in the hot loop;
* a growth that would pass `MaxDictionary` fails with `ErrTooLarge` **before**
  anything is allocated, and the bytes decoded up to that point have already
  been delivered.

Why the output is unchanged: the reference's own check is
`CheckDistance(dist) = dist <= Pos || IsFull`. While the window is not full,
every distance the reference accepts points into bytes already written, at
`Pos - dist`; a buffer that holds exactly `[0, Pos)` contains all of them and
returns the same bytes. Once `Pos` reaches the dictionary size the window is
the dictionary size, wraps as in the reference, and from then on the two are
identical. A header declaring a 4 GiB dictionary over a few bytes of data
therefore allocates kilobytes. `TestRandomScripts` (symbol-level streams, dictionaries
4 KiB to 1 MiB, wrapping several times) and the 36 + 80 fixture files check this.

A second, smaller departure: the reference's `CheckDistance(rep0)` takes
`rep0 <= Pos`, which for `rep0 == Pos` reads one byte before the data
(`Buf[Size-1]`, uninitialised in the reference when the window is not full).
`LzmaDec.c` and liblzma refuse `rep0 >= Pos`; so does this decoder. (The
xz-utils test file `bad-1-lzma2-2.xz` exercises this.)

Everything else follows the reference: range decoder, probability tables,
literal / match / rep / short-rep coding, end marker, and the three
`unpackSize` modes (unknown size with mandatory marker, known size with an
optional marker, known size without marker, the LZMA2 chunk case).

Other allocations follow the data too: the literal probability tables of a
`.lzma` header with `lc+lp` up to 12 (6 MiB if fully used) grow with the highest
literal context actually seen; an LZMA2 chunk is read in 16 KiB steps whatever
its header claims (the format caps it at 64 KiB); block sizes and Index counts
are validated against what arrives and never used to size a buffer (the Index is
checked with a running SHA-256 of the records, in constant memory).

### Bounds

`ReaderConfig{MaxDictionary int; SingleStream bool}`. A zero `MaxDictionary` is
`DefaultMaxDictionary`, **256 MiB** (above the 64 MiB of `xz -9`). The ceiling is
exact: data that fits in it decodes, whatever dictionary the header declares;
one byte more is `ErrTooLarge` (`TestCeilingExactness`, byte for byte, both for
`.xz` and `.lzma`). `DictCap` is accepted and ignored so that code written for
`ulikunitz/xz` compiles; it was a *minimum* there.

Errors are typed and work with `errors.Is`: `ErrCorrupt` (every malformed
input), `ErrChecksum` and `ErrTruncated` (both are also `ErrCorrupt`;
`ErrTruncated` is also `io.ErrUnexpectedEOF`), `ErrTooLarge`, `ErrUnsupported`.
Nothing panics on input; a failure is sticky. Data of a block is delivered
before its check is verified; a failed check follows the data.

### Container

Stream header/footer with CRC32, block headers (up to 4 filters, CRC32,
padding), Index validation (record count, unpadded and uncompressed sizes,
padding, CRC32, Backward Size), Stream Padding and concatenated streams (or
`SingleStream`), checks None / CRC32 / CRC64 / SHA-256 (verified). Reserved check
types, unknown filter IDs, reserved flag bits and a filter chain the format
does not allow are `ErrUnsupported`, as liblzma reports them.

### Filters

| ID | Filter | Status |
|---|---|---|
| `0x21` | LZMA2 | yes |
| `0x03` | Delta | yes |
| `0x04` | BCJ x86 | yes |
| `0x05` | BCJ PowerPC | yes |
| `0x06` | BCJ IA-64 | yes |
| `0x07` | BCJ ARM | yes |
| `0x08` | BCJ ARM Thumb | yes |
| `0x09` | BCJ SPARC | yes |
| `0x0A` | BCJ ARM64 | yes (with start offsets) |
| `0x0B` | BCJ RISC-V | yes |

All eight BCJ filters and Delta are checked against fixtures written by the
`xz` command line tool (`go run ./internal/mkfixtures`), including chains of
three and four filters, start offsets, and the filter test files of XZ Utils.

**squashfs.** The kernel decodes squashfs XZ images with its XZ Embedded copy
(`fs/squashfs/xz_wrapper.c` calling `lib/xz`), whose BCJ filters in
`lib/xz/xz_dec_bcj.c` are x86, PowerPC, ARM, ARM Thumb, SPARC, ARM64 and RISC-V
(IA-64 was dropped with the architecture); `mksquashfs -Xbcj` writes x86, arm,
armthumb, powerpc, sparc and ia64. This decoder covers every one of them, so any
squashfs XZ image decodes, whichever filter its blocks use.

## API

```go
package xz
func NewReader(r io.Reader) (*Reader, error)
func (c ReaderConfig) NewReader(r io.Reader) (*Reader, error)
func (c *ReaderConfig) Verify() error
type ReaderConfig struct { MaxDictionary int; DictCap int /* ignored */; SingleStream bool }
const DefaultMaxDictionary = 256 << 20
var ErrCorrupt, ErrChecksum, ErrTruncated, ErrTooLarge, ErrUnsupported error

package lzma // .lzma and raw LZMA2 (7z, zip method 14)
func NewReader(r io.Reader) (*Reader, error)                    // .lzma
func (c ReaderConfig) NewReader(r io.Reader) (*Reader, error)
func (r *Reader) Header() Header
func NewReader2(r io.Reader) (*Reader2, error)                  // raw LZMA2
func (c Reader2Config) NewReader2(r io.Reader) (*Reader2, error)
type Reader2Config struct { DictCap int; MaxDictionary int }    // DictCap: the container's dictionary size
func DictCapFromProp(prop byte) (uint32, error)                  // the 7z / xz property byte
func (c Reader1Config) NewReader1(r io.Reader) (*Reader1, error) // headerless LZMA1 with end marker (lzip)
type Reader1Config struct { LC, LP, PB uint; DictCap, MaxDictionary int }
func (r *Reader1) Unconsumed() []byte                            // read-ahead left over after io.EOF

func NewWriter(w io.Writer) (*Writer, error)                     // .lzma, preset 6
func NewWriterConfig(w io.Writer, c WriterConfig) (*Writer, error)
func DefaultWriterConfig() WriterConfig                          // preset 6, lc=3 lp=0 pb=2
func PresetWriterConfig(preset int, extreme bool) (WriterConfig, error) // a preset's full config
func (w *Writer) Write(p []byte) (int, error)
func (w *Writer) Close() error                                   // flushes; does not close w
type WriterConfig struct { Preset int; Extreme bool; DictSize uint32; LC, LP, PB int }
const MinDictSize, MaxDictSize = 4096, 3 << 29
var ErrWriterConfig, ErrWriterClosed error
```

`Reader1` decodes the headerless LZMA1 coding inside an lzip member (lc, lp, pb
and the dictionary come from the container, the size is unknown, an end marker
ends the stream). The decoder reads ahead from its source, so the bytes that
follow the stream (the lzip trailer, the next member) are returned by
`Unconsumed` once `Read` has reported `io.EOF`; the caller pushes them back.

Both packages re-export the same error variables. All readers are streaming
`io.Reader`s. The `.xz` reader reads from the source exactly the bytes it uses
(no read-ahead); the `.lzma` reader buffers 32 KiB.

## The `.lzma` encoder

`lzma.NewWriter(w)` writes the legacy `.lzma` ("LZMA alone") format that U-Boot
and the Linux kernel decompressors read: a 13-byte header (properties byte
`(pb*5+lp)*9+lc`, the dictionary size rounded up to 2^n or 2^n+2^(n-1) as
`alone_encoder.c` does, an unknown uncompressed size of eight `0xFF`), then
LZMA1 data ended by an end-of-payload marker. A uImage `-C lzma` payload
(`IH_COMP_LZMA`) starts `5d 00` with the default `lc=3 lp=0 pb=2`.

`WriterConfig.Preset` 0 to 9 (plus `Extreme`) selects liblzma's presets
(`lzma_encoder_presets.c`): presets 0 to 3 use the fast parser with a hash chain
(hc3 for 0, hc4 for 1 to 3), 4 to 9 the normal (optimal) parser with the binary
tree match finder bt4. A non-zero `DictSize` overrides the preset's dictionary;
`LC`, `LP`, `PB` are used as given, including an explicit 0, so a configuration
is built from `PresetWriterConfig(preset, extreme)` (or `DefaultWriterConfig()`)
and then adjusted; a literal such as `WriterConfig{Preset: 9}`, which would
silently mean lc=lp=pb=0, is refused with `ErrWriterConfig`, as is every value
out of range (checked on the `int` before any narrowing). The output is
deterministic and independent of how the input is split across `Write` calls;
`Write` hands the underlying writer pieces of about one window, never the whole
of a large `p`, and reports `io.ErrShortWrite` if the writer drops bytes.

**Byte identity.** The encoder is a port of the liblzma 5.8.4 sources in the
bibliography, so its output is byte-for-byte what `xz --format=lzma -T1 -<preset>`
writes, not merely a valid stream. Checked on every synthetic input (empty, 1
byte, zeros, repeats, random, text, mixed) and on the test binary, README and
sources, for presets 0 to 9 and extreme 0e, 3e, 6e, 9e (the other
extreme presets are not checked against xz), plus non-default lc/lp/pb sets and a
1.3 MiB input through a 4 KiB dictionary (window moves) via `--lzma1=`: all
identical (`TestWriterMatchesXZ`, needs `xz`;
`TestWriterGolden` compares SHA-256 sums of the xz output committed in
`lzma/testdata/lzma-alone-golden.txt`, so CI lanes without `xz` still check it).
Each output also decodes with this module's decoder and with
`xz -dc --format=lzma`.

**Bounds.** `DictSize` is limited to 4 KiB to 1.5 GiB (`ErrWriterConfig`
above); the encoder's window (about 1.5 times the dictionary plus 512 KiB) and
its hash and tree tables are allocated from that, never from the input: in all
about 7.75 to 11.63 times the dictionary (97.5 MB at preset 6, 705.7 MB at
preset 9). The sizes are computed in `uint64`, and their SUM is compared with
the platform `int` before any `make`, so a 32-bit build refuses a configuration
whose tables do not fit (`ErrWriterConfig`) instead of wrapping; `TestWriterDictBomb` asserts the refusal
under a memory limit and `TestMatchFinderRefusesOversize` each clause of the
check against a lowered limit. `FuzzWriterRoundTrip` fuzzes arbitrary data and
configurations through encoder and decoder (corpus committed).

**Not yet.** The encoder is the first step of
[#11](https://github.com/go-compressions/xz/issues/11): raw LZMA2 and the `.xz`
container writer come next and reuse `internal/lzmaenc`. The match finder and
parser are chosen by the preset only (hc3, hc4, bt4); liblzma's other finders
(hc3/bt2/bt3 as options, `nice_len` and `depth` knobs) and multi-threading are
not offered. `internal/lzmaenc` is verified by
the byte-identity oracle and by `mutsweep` rather than the 100% coverage gate,
which counts `lzma/writer.go`.

Encoder performance: not measured in this change (the host's 1-minute load was
above 40, far over the limit of 8 below which a figure means something). The
table of presets 0, 6 and 9 against `xz --format=lzma -T1` is to be added when
the machine allows it.

## Tests

* **Fixtures from the C reference** (`xz` 5.8.4, `internal/mkfixtures`): 36 files
  (all checks, presets 0 and 9e, 4 KiB dictionary so the window wraps, lc/lp/pb
  variants, multi-block, stored chunks, empty, all filters, `.lzma`).
* **XZ Utils test files** (`tests/files`): every good file decodes (and equals
  `xz -dc` where `xz` is installed), every bad file is refused with a typed error,
  every unsupported file is `ErrUnsupported`.
* **Differential** against `ulikunitz/xz`'s own writer (10 configurations ×
  4 kinds of data: checks, block sizes, properties, match algorithms) and, as
  decoder oracle, against its reader.
* **Symbol-level LZMA encoder** (`internal/lzmacore/enc_test.go`) reaches every
  path of the decoder, valid or not: all `unpackSize` modes, every corruption
  branch, the end marker with trailing state, repeat/short-repeat in an empty
  window, distances beyond the data or the dictionary, matches crossing the
  declared size, and LZMA2 chunk sequences with every reset level.
* **Bombs** (`TestBomb*`, run in CI as compiled binaries under `ulimit -v` and
  `GOMEMLIMIT`): headers declaring 1, 1.5, 2, 3 and 4 GiB - 1 over tiny data
  (stored and LZMA-compressed) allocate < 1 MiB; ceilings refuse before
  allocating; block sizes and index counts of 2^62 are refused; a chunk that
  claims 64 KiB and delivers 10 bytes allocates nothing near 64 KiB.
* **Truncation and bit flips**: every proper prefix of a stream is an
  `ErrCorrupt`; flipping any byte never panics and never yields wrong data
  without an error under SHA-256.
* **Fuzzing**: `FuzzXZ`, `FuzzLZMA`, `FuzzLZMA2` (differential against
  `ulikunitz/xz` wherever both decode, output bounded, errors must be typed),
  seeds from every fixture; see the results below. Crashers are committed under
  `testdata/fuzz/` **and** written out as named unit tests, because the emulated CI
  lanes run away from `testdata/`.
* **100 % statement coverage**, gated in CI across the library packages, on
  amd64, arm64, windows and — through cross-compiled test binaries under QEMU —
  riscv64, ppc64le, s390x (big-endian) and loong64; plus 386 for 32-bit.

### Fuzzing results

100 s per target, 3 workers, on an Apple silicon laptop (`GOMEMLIMIT=3GiB`):

| target | executions | corpus after the run | crashers |
|---|---|---|---|
| `FuzzXZ` | 6.83 M | 232 | 0 |
| `FuzzLZMA` | 3.76 M | 306 | 0 |
| `FuzzLZMA2` | 5.96 M | 168 | 0 |

The only disagreements the seeds produced are on the *oracle's* side:
`ulikunitz/xz` v0.5.17 accepts at least two files that XZ Utils lists as `bad-`
(one with a non-minimal variable-length integer, one with an LZMA2 chunk whose
data exceeds its declared size) and this decoder refuses them, so the
differential only demands equal bytes where both decoders succeed. A weekly
workflow (`fuzz.yml`) keeps fuzzing; a crasher it finds is committed under
`testdata/fuzz/` and written out as a named unit test.

## Performance

`go run ./internal/benchxz -work <durable dir>` decodes a 64 MiB corpus (the Go
source tree and toolchain binaries of the installed Go, compressed once with
`xz -6 -T1`) with this library, with `ulikunitz/xz` v0.5.17 and with `xz -dc`
(C), single core, in interleaved rounds, and prints MB/s and ratios. It refuses
to run when the 1-minute load average is above 8, because the figure would
measure the machine.

Measured on 2026-11-02 (v0.3.1) on an Apple M4 Max, single core, at a 1-minute
load of 5.6 to 5.8 (below the tool's limit of 8), 5 interleaved rounds over the
64 MiB corpus, which `xz -6` compresses to 11,232,400 bytes:

| decoder | best MB/s | median MB/s |
|---|---|---|
| go-compressions/xz | 110.9 | 107.9 |
| ulikunitz/xz v0.5.17 | 69.1 | 68.8 |
| xz -dc (C) | 145.0 | 144.0 |

Ratios of the best round: this library / ulikunitz/xz = 1.60, this library /
`xz -dc` = 0.76.

The host ran all three decoders slower in this run than in the v0.3.0 one
(`xz -dc` 169.0 MB/s then), so compare the ratios, which come from the same
interleaved rounds, not MB/s across runs.

v0.3.1 decodes bit trees and matched literals branchless (liblzma's
`rc_c_bit`) and loads both candidates for the next probability before the bit
is known, letting the bit's mask pick one: the load leaves the per-bit
dependency chain. Against v0.3.0 (`abbench`, GOMAXPROCS=1, 8 rounds) that is
−3.5% (bit trees, p=0.000) then −2.8% (matched literals, p=0.002). Branchless
alone, without the preload, measured no change (p=0.195), as liblzma's header
predicts outside x86-64. v0.3.0 measured 1.50 × `ulikunitz/xz` and 0.68 ×
`xz -dc`.

v0.3.0 holds the range decoder's state in locals across bit trees, reverse
trees and matched literals, the way liblzma's `rc_bit` macros do; Go does not
inline the per-bit function, which the profile showed taking 59% of decode time.
Against v0.2.0 (`BenchmarkDecodeCorpus`, `abbench`, GOMAXPROCS=1, 8 rounds) that
is 22.7% less time per decode (p=0.000). The measurement before it, on
2026-11-01, was 87.5 MB/s, 1.17 × `ulikunitz/xz` and 0.53 × `xz -dc`.

The next change adds a decode loop that keeps range, code and the input and
output positions in locals while enough input and room remain (liblzma's
`rc_is_fast_allowed`), and, on amd64, assembly bit trees, reverse trees and
direct bits that pick each bit with conditional moves: Go compiles the
data-dependent branch of a bit to a real branch, which mispredicts on literal
bits. On amd64 (Ryzen 9 7950X, one core, Go 1.27.5, 2026-12-20, 1-minute load about
5, a 17 MB Go executable compressed by `xz -6`, process wall time, median of 9
interleaved rounds, A/A gap −0.5%) a decode went from 262 ms to 210 ms (−20%);
`xz` 5.8.3 decodes the same data in 142 ms, so this library is at 0.68 of it.
The loop is checked against the careful one by a differential test and a fuzz
target, and the assembly against the Go loops on random states; other
architectures run the Go code.

At 0.68 of the C reference it is still slower than the domain's reference tool,
which under the fleet's performance rule is an **open performance defect**. The
remaining profile points at the single-bit decodes of the main loop, match
copies into the window and CRC64; an arm64 range-decoder kernel, generated with
go-asmgen and checked against this pure-Go decoder, is the next step.

## Layout

```text
.                      package xz: container, checks, filter chain
lzma/                  package lzma: .lzma (reader and writer) and raw LZMA2
internal/lzmacore/     LZMA decoder (port of LzmaSpec.cpp), fast loop, amd64 bit-tree kernels, lazy window, LZMA2 chunks
internal/lzmaenc/      LZMA1 encoder (port of liblzma): range coder, hc3/hc4/bt4, fast and normal parsers
internal/filter/       Delta and BCJ filters
internal/xerr/         shared error values
internal/testfiles/    embedded fixtures (xz CLI + XZ Utils tests/files)
internal/mkfixtures/   regenerates the fixtures with the xz command line tool
internal/bombdemo/     the table above
internal/benchxz/      the benchmark below
```

## Licence

BSD-3-Clause. The code ported from the LZMA SDK reference decoder (public
domain) and from XZ Utils (0BSD) is credited in the sources.
