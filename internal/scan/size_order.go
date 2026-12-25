package scan

import "math/bits"

// radixSortSizes orders large snapshots by descending size. It skips constant
// bits, including the low bits shared by block-aligned allocations.
func radixSortSizes(entries []SizedNode) []SizedNode {
	const digitBits = 11
	const digits = 1 << digitBits
	const sign = uint64(1) << 63
	first := uint64(entries[0].Size)
	var varying uint64
	for _, entry := range entries[1:] {
		varying |= uint64(entry.Size) ^ first
	}
	scratch := make([]SizedNode, len(entries))
	for shift, end := bits.TrailingZeros64(varying), bits.Len64(varying); shift < end; shift += digitBits {
		var offsets [digits]int
		for _, entry := range entries {
			digit := (uint64(entry.Size) ^ sign) >> shift & (digits - 1)
			offsets[digit]++
		}
		var start int
		for i := digits - 1; i >= 0; i-- {
			start, offsets[i] = start+offsets[i], start
		}
		for _, entry := range entries {
			digit := (uint64(entry.Size) ^ sign) >> shift & (digits - 1)
			scratch[offsets[digit]] = entry
			offsets[digit]++
		}
		entries, scratch = scratch, entries
	}
	return entries
}
