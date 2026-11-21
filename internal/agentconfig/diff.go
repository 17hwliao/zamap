package agentconfig

import (
	"fmt"
	"strings"
)

// unifiedDiff renders a compact line diff. Configurations are small, so an
// O(n*m) LCS is acceptable and avoids another dependency.
func unifiedDiff(before, after, path string) string {
	left := splitLines(before)
	right := splitLines(after)
	if len(left) > 4000 || len(right) > 4000 {
		return fmt.Sprintf("--- %s\n+++ %s\n(diff omitted: file too large)\n", path, path)
	}
	lcs := make([][]int, len(left)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(right)+1)
	}
	for i := len(left) - 1; i >= 0; i-- {
		for j := len(right) - 1; j >= 0; j-- {
			if left[i] == right[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else if lcs[i+1][j] >= lcs[i][j+1] {
				lcs[i][j] = lcs[i+1][j]
			} else {
				lcs[i][j] = lcs[i][j+1]
			}
		}
	}
	var out strings.Builder
	fmt.Fprintf(&out, "--- %s\n+++ %s\n", path, path)
	i, j := 0, 0
	for i < len(left) && j < len(right) {
		switch {
		case left[i] == right[j]:
			fmt.Fprintf(&out, " %s\n", left[i])
			i++
			j++
		case lcs[i+1][j] >= lcs[i][j+1]:
			fmt.Fprintf(&out, "-%s\n", left[i])
			i++
		default:
			fmt.Fprintf(&out, "+%s\n", right[j])
			j++
		}
	}
	for ; i < len(left); i++ {
		fmt.Fprintf(&out, "-%s\n", left[i])
	}
	for ; j < len(right); j++ {
		fmt.Fprintf(&out, "+%s\n", right[j])
	}
	return out.String()
}

func splitLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}
