package textmerge

// MatchLines returns the index of each line of a in b, or -1 if unmatched.
// The result is monotone over the matched lines.
func MatchLines(a, b []string) []int {
	return MatchIndices(a, b, func(x, y *string) bool { return *x == *y }, func(x *string) string { return *x })
}

// MatchIndices compares unchanged edges and sparse edits directly. Only a
// dense middle needs to intern keys. Equal items must have identical keys
// and vice versa. In a tie the dense matcher prefers deleting from a.
func MatchIndices[T any](a, b []T, equal func(*T, *T) bool, key func(*T) string) []int {
	out := make([]int, len(a))
	start, endA, endB := 0, len(a), len(b)
	for start < endA && start < endB && equal(&a[start], &b[start]) {
		out[start] = start
		start++
	}
	for endA > start && endB > start && equal(&a[endA-1], &b[endB-1]) {
		endA--
		endB--
		out[endA] = endB
	}
	for i := start; i < endA; i++ {
		out[i] = -1
	}
	a, b = a[start:endA], b[start:endB]
	n, m := len(a), len(b)
	if n == 0 || m == 0 || n == 1 && m == 1 {
		return out
	}
	mid := out[start:endA]
	if n == 1 || m == 1 {
		for i := range a {
			for j := range b {
				if equal(&a[i], &b[j]) {
					mid[i] = start + j
					return out
				}
			}
		}
		return out
	}
	if n <= 65536/m || !matchSparse(mid, a, b, equal) {
		// Keep the work bound for completely unrelated documents.
		if n > 4_000_000/m {
			return out
		}
		ids := make(map[string]int)
		intern := func(items []T) []int {
			v := make([]int, len(items))
			for i := range items {
				k := key(&items[i])
				id, ok := ids[k]
				if !ok {
					id = len(ids)
					ids[k] = id
				}
				v[i] = id
			}
			return v
		}
		matchDense(mid, intern(a), intern(b))
	}
	if start > 0 {
		for i, j := range mid {
			if j >= 0 {
				mid[i] += start
			}
		}
	}
	return out
}

// A bounded Myers search handles distant edits without a quadratic matrix.
// trace[d][k] is the furthest x reached with k deletions and d-k insertions.
// A short edit script costs linear time even when its edits are pages apart.
func matchSparse[T any](out []int, a, b []T, equal func(*T, *T) bool) bool {
	const limit = 32
	n, m := len(a), len(b)
	if n-m > limit || m-n > limit {
		return false
	}
	var trace [limit + 1][limit + 1]int
	advance := func(d, k int) (int, int) {
		if k == 0 || (k < d && trace[d-1][k-1] < trace[d-1][k]) {
			return trace[d-1][k], k
		}
		return trace[d-1][k-1] + 1, k - 1
	}
	// The common prefix has already been removed.
	for d := 1; d <= limit; d++ {
		for k := 0; k <= d; k++ {
			x, _ := advance(d, k)
			y := x + d - 2*k
			for x < n && y < m && equal(&a[x], &b[y]) {
				x++
				y++
			}
			trace[d][k] = x
			if x != n || y != m {
				continue
			}
			for ; d > 0; d-- {
				first, prev := advance(d, k)
				for i := first; i < trace[d][k]; i++ {
					out[i] = i + d - 2*k
				}
				k = prev
			}
			return true
		}
	}
	return false
}

func matchDense(out, a, b []int) {
	n, m := len(a), len(b)
	// LCS only needs the next row of lengths. One bit per cell records
	// the direction for backtracking, preserving the old tie-break rule.
	row := make([]int32, m+1)
	down := make([]uint64, (n*m+63)/64)
	for i := n - 1; i >= 0; i-- {
		var diagonal int32
		for j := m - 1; j >= 0; j-- {
			below := row[j]
			switch {
			case a[i] == b[j]:
				row[j] = diagonal + 1
			case below >= row[j+1]:
				k := i*m + j
				down[k/64] |= 1 << (k % 64)
			default:
				row[j] = row[j+1]
			}
			diagonal = below
		}
	}
	for i, j := 0, 0; i < n && j < m; {
		k := i*m + j
		switch {
		case a[i] == b[j]:
			out[i] = j
			i++
			j++
		case down[k/64]&(1<<(k%64)) != 0:
			i++
		default:
			j++
		}
	}
}
