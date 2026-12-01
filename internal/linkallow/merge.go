package linkallow

// UnionIDs returns sorted unique positive IDs from all slices (order not guaranteed).
func UnionIDs(parts ...[]int64) []int64 {
	set := make(map[int64]struct{})
	for _, part := range parts {
		for _, id := range part {
			if id > 0 {
				set[id] = struct{}{}
			}
		}
	}
	out := make([]int64, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	return out
}