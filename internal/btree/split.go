package btree

// split divides entries into groups that each fit in one page. It prefers two
// groups of similar size and falls back to filling pages from the left, which
// is needed when a large pair lands in the middle of a full leaf.
func split(kind uint16, entries []entry) [][]entry {
	total := 0
	for _, e := range entries {
		total += entrySize(kind, e)
	}
	const room = PageSize - headerSize
	if total <= room {
		return [][]entry{entries}
	}

	best, bestGap := 0, total
	left := 0
	for i := 1; i < len(entries); i++ {
		left += entrySize(kind, entries[i-1])
		right := total - left
		if left > room || right > room {
			continue
		}
		if gap := max(left, right) - min(left, right); gap < bestGap {
			best, bestGap = i, gap
		}
	}
	if best > 0 {
		return [][]entry{entries[:best], entries[best:]}
	}

	var groups [][]entry
	start, used := 0, 0
	for i, e := range entries {
		size := entrySize(kind, e)
		if used+size > room {
			groups = append(groups, entries[start:i])
			start, used = i, 0
		}
		used += size
	}
	return append(groups, entries[start:])
}
