package core

import (
	"bytes"
	"slices"
	"strings"
	"unicode/utf8"
)

// An edit replaces the half-open range [start,end) of the base.
type edit struct {
	start, end int
	lines      []string
}

func textLines(data []byte) ([]string, bool) {
	if len(data) > 2<<20 || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 || bytes.Count(data, []byte("\n")) > 50000 {
		return nil, false
	}
	lines := strings.SplitAfter(string(data), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines, true
}

// Longest-common-subsequence alignment with a bounded table. Refuse large
// inputs for manual review rather than allowing quadratic memory growth.
func edits(base, next []string) ([]edit, bool) {
	n, m := len(base), len(next)
	if n+1 > 2000000/(m+1) {
		return nil, false
	}
	dp := make([]int, (n+1)*(m+1))
	index := func(i, j int) int { return i*(m+1) + j }
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if base[i] == next[j] {
				dp[index(i, j)] = 1 + dp[index(i+1, j+1)]
			} else {
				dp[index(i, j)] = max(dp[index(i+1, j)], dp[index(i, j+1)])
			}
		}
	}
	var result []edit
	for i, j := 0, 0; i < n || j < m; {
		if i < n && j < m && base[i] == next[j] {
			i++
			j++
			continue
		}
		start, k := i, j
		for i < n || j < m {
			if i < n && j < m && base[i] == next[j] {
				break
			}
			if i < n && (j == m || dp[index(i+1, j)] >= dp[index(i, j+1)]) {
				i++
			} else {
				j++
			}
		}
		result = append(result, edit{start, i, next[k:j]})
	}
	return result, true
}

func mergeText(base, ours, theirs []byte) ([]byte, bool) {
	b, ok := textLines(base)
	if !ok {
		return nil, false
	}
	l, ok := textLines(ours)
	if !ok {
		return nil, false
	}
	r, ok := textLines(theirs)
	if !ok {
		return nil, false
	}
	left, ok := edits(b, l)
	if !ok {
		return nil, false
	}
	right, ok := edits(b, r)
	if !ok {
		return nil, false
	}
	all := append(left, right...)
	slices.SortFunc(all, func(a, b edit) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return a.end - b.end
	})
	pos := 0
	var out strings.Builder
	for i, e := range all {
		if i > 0 {
			prev := all[i-1]
			if e.start == prev.start && e.end == prev.end {
				if slices.Equal(e.lines, prev.lines) {
					continue
				}
				return nil, false
			}
			if e.start < pos {
				return nil, false
			}
		}
		out.WriteString(strings.Join(b[pos:e.start], ""))
		out.WriteString(strings.Join(e.lines, ""))
		pos = e.end
	}
	out.WriteString(strings.Join(b[pos:], ""))
	return []byte(out.String()), true
}
