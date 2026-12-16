package redact

import "sort"

// spans are the parts of one text to hide, found on the text as it is, so no
// rule sees another's Marker: a known value that is the start of a longer key
// leaves that key's prefix for its shape to find.
type spans [][2]int

func (sp *spans) add(i, j int) {
	if i < j {
		*sp = append(*sp, [2]int{i, j})
	}
}

// apply is s with each part, overlapping parts merged, replaced by one
// Marker.
func (sp spans) apply(s string) string {
	if len(sp) == 0 {
		return s
	}
	sort.Slice(sp, func(a, b int) bool { return sp[a][0] < sp[b][0] })
	out := make([]byte, 0, len(s))
	last := 0
	for k := 0; k < len(sp); {
		i, j := sp[k][0], sp[k][1]
		for k++; k < len(sp) && sp[k][0] < j; k++ {
			j = max(j, sp[k][1])
		}
		out = append(out, s[last:i]...)
		out = append(out, Marker...)
		last = j
	}
	return string(append(out, s[last:]...))
}
