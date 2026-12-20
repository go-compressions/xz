# Changelog

Versions are `vMAJOR.MINOR.PATCH`; below v1 a breaking change bumps the MINOR.

## Unreleased (planned v0.4.3)

### Changed

- LZMA1 encoder match finder: the tree walk keeps the two bytes it compares in
  registers, the skip walk is its own function, and the hash slot of the next
  position is read while the current one is walked. The output is
  byte-identical to the previous encoder's and there is no API change. No speed
  gain is claimed: two independent interleaved measurements (one core, 17 MB
  executable) disagree on the size of the effect, and for most presets it is
  within the gap between two copies of the same binary (up to 6%). The encoder
  stays slower than `xz` (about 13% at preset 6). Refs #11.

## v0.4.2

### Changed

- LZMA and LZMA2 decoding is about 20% faster on amd64 (262 ms to 210 ms for a
  17 MB executable compressed by `xz -6`, one core; `xz -dc` takes 142 ms). A
  fast decode loop keeps the range coder state in locals while enough input
  and output room remain, and amd64 assembly decodes bit trees, reverse bit
  trees and direct bits with conditional moves. Output and error text are
  unchanged (differential tests and fuzzing against the careful loop); other
  architectures run the Go code. No API change. Refs #11.

## Unreleased

### Added

- `lzma.NewWriter`, `lzma.NewWriterConfig`, `lzma.WriterConfig`,
  `lzma.DefaultWriterConfig`, `lzma.PresetWriterConfig`: an LZMA1 encoder
  writing the legacy `.lzma` ("LZMA alone") format. A port of liblzma 5.8.4
  (range encoder, hc3/hc4/bt4 match finders, fast and normal parsers, presets 0
  to 9 and extreme); its output is byte-identical to
  `xz --format=lzma -T1 -<preset>` (checked for presets 0 to 9 and 0e, 3e, 6e,
  9e, non-default lc/lp/pb, and inputs longer than the window). A
  `WriterConfig` not built by a constructor is refused. Refs #11 (step
  1: LZMA2 and the `.xz` writer follow and reuse `internal/lzmaenc`).
- `FuzzWriterRoundTrip`, golden SHA-256 sums of the xz output
  (`lzma/testdata/lzma-alone-golden.txt`), a dictionary-size bomb test.

## v0.3.1 and earlier

See the git history and the release notes on GitHub.
