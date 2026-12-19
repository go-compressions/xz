# Changelog

Versions are `vMAJOR.MINOR.PATCH`; below v1 a breaking change bumps the MINOR.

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
