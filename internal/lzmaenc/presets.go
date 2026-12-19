package lzmaenc

// HeaderDictSize rounds a dictionary size up to 2^n or 2^n+2^(n-1), as
// alone_encoder.c does for the .lzma header (the encoder itself keeps the
// unrounded size).
func HeaderDictSize(d uint32) uint32 {
	d--
	d |= d >> 2
	d |= d >> 3
	d |= d >> 4
	d |= d >> 8
	d |= d >> 16
	if d != ^uint32(0) {
		d++
	}
	return d
}

// PresetOptions returns the options of liblzma's lzma_lzma_preset(level) or
// level|LZMA_PRESET_EXTREME (lzma_encoder_presets.c). ok is false for a level
// above 9.
func PresetOptions(level uint32, extreme bool) (o Options, ok bool) {
	if level > 9 {
		return Options{}, false
	}
	dictPow2 := [...]uint32{18, 20, 21, 22, 22, 23, 23, 24, 25, 26}
	o = Options{LC: 3, LP: 0, PB: 2, DictSize: 1 << dictPow2[level]}
	if level <= 3 {
		o.Fast = true
		if level == 0 {
			o.MF = MFHC3
			o.NiceLen = 128
			o.Depth = 4
		} else {
			o.MF = MFHC4
			o.NiceLen = 128
			o.Depth = 8
			if level == 2 {
				o.NiceLen, o.Depth = 273, 24
			} else if level == 3 {
				o.NiceLen, o.Depth = 273, 48
			}
		}
	} else {
		o.MF = MFBT4
		o.Depth = 0
		switch level {
		case 4:
			o.NiceLen = 16
		case 5:
			o.NiceLen = 32
		default:
			o.NiceLen = 64
		}
	}
	if extreme {
		o.Fast = false
		o.MF = MFBT4
		if level == 3 || level == 5 {
			o.NiceLen, o.Depth = 192, 0
		} else {
			o.NiceLen, o.Depth = 273, 512
		}
	}
	return o, true
}
