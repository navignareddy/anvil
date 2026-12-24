package replica

import "slices"

func sortedIndexes(m map[uint64]proposal) []uint64 {
	ks := make([]uint64, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}
