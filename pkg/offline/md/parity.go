package md

// RAID 6 arithmetic is in GF(2^8) with the polynomial x^8+x^4+x^3+x^2+1 and
// generator 2, as in the kernel's lib/raid6.

// mul2 multiplies a by the generator.
func mul2(a byte) byte {
	if a&0x80 != 0 {
		return a<<1 ^ 0x1d
	}
	return a << 1
}

// xorScaled adds g^exp * delta to dst.
func xorScaled(dst, delta []byte, exp int) {
	var table [256]byte
	for i := range table {
		v := byte(i)
		for range exp {
			v = mul2(v)
		}
		table[i] = v
	}
	for i, d := range delta {
		dst[i] ^= table[d]
	}
}
