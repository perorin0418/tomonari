package application

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// この中は、選び待ちで見せる差分の作り方です（端末と画面が同じものを使う。REQ-0009-01・REQ-0009-11）。

// Describe は、中身を、行ごとの差分に使える文字列にするか、UTF-8 として読めなければ大きさと SHA-256 を返します。
func Describe(v PendingSide) (text string, isText bool) {
	if !v.Exists {
		return "（無い）", false
	}
	if utf8.Valid(v.Content) {
		return string(v.Content), true
	}
	return fmt.Sprintf("（UTF-8 として読めない中身：%d バイト、SHA-256 %s）", len(v.Content), hashOf(v.Content)), false
}

// UnifiedDiff は、2 つの版の行ごとの差分（unified 形式）を作ります。
func UnifiedDiff(aName, bName string, a, b PendingSide) string {
	at, aok := Describe(a)
	bt, bok := Describe(b)
	if !aok || !bok {
		return fmt.Sprintf("--- %s\n+++ %s\n%s%s", aName, bName, prefixed("- ", at), prefixed("+ ", bt))
	}
	al, bl := splitLines(at), splitLines(bt)
	ops := lcsOps(al, bl)
	var sb strings.Builder
	fmt.Fprintf(&sb, "--- %s\n+++ %s\n", aName, bName)
	// まとまりごとに、前後 3 行を添えて出す。
	const ctx = 3
	type hunk struct{ start, end int }
	var hunks []hunk
	for i, op := range ops {
		if op.kind == ' ' {
			continue
		}
		s, e := i-ctx, i+ctx+1
		if s < 0 {
			s = 0
		}
		if e > len(ops) {
			e = len(ops)
		}
		if len(hunks) > 0 && s <= hunks[len(hunks)-1].end {
			hunks[len(hunks)-1].end = e
		} else {
			hunks = append(hunks, hunk{s, e})
		}
	}
	for _, h := range hunks {
		aStart, bStart, aLen, bLen := 0, 0, 0, 0
		for i := 0; i < h.start; i++ {
			if ops[i].kind != '+' {
				aStart++
			}
			if ops[i].kind != '-' {
				bStart++
			}
		}
		for i := h.start; i < h.end; i++ {
			if ops[i].kind != '+' {
				aLen++
			}
			if ops[i].kind != '-' {
				bLen++
			}
		}
		fmt.Fprintf(&sb, "@@ -%d,%d +%d,%d @@\n", aStart+1, aLen, bStart+1, bLen)
		for i := h.start; i < h.end; i++ {
			fmt.Fprintf(&sb, "%c%s\n", ops[i].kind, ops[i].line)
		}
	}
	return sb.String()
}

// prefixed は、すべての行の頭に mark を付けます。
func prefixed(mark, s string) string {
	var sb strings.Builder
	for _, l := range strings.Split(strings.TrimSuffix(s, "\n"), "\n") {
		sb.WriteString(mark + l + "\n")
	}
	return sb.String()
}

// noNewline は、末尾に改行が無いことを示す行です。末尾の改行だけが違う版も、違いとして示すために付けます。
const noNewline = "\n\\ （ファイルの末尾に改行がありません）"

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	body, ok := strings.CutSuffix(s, "\n")
	if !ok {
		body = s
	}
	lines := strings.Split(body, "\n")
	if !ok {
		lines[len(lines)-1] += noNewline
	}
	return lines
}

type op struct {
	kind byte
	line string
}

// maxDiffCells は、行の対応を調べる表の大きさの上限です。画面は常駐の中で差分を作るので、大きなファイルでメモリを使い切らないためです。
const maxDiffCells = 4_000_000

// lcsOps は、行ごとの違いを求めます。前後の同じ行を除いても大きすぎるときは、残りを「全部消して全部足す」とします。
func lcsOps(a, b []string) []op {
	var head, tail []op
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		head = append(head, op{' ', a[0]})
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		tail = append(tail, op{' ', a[len(a)-1]})
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	slices.Reverse(tail)
	if len(a)*len(b) > maxDiffCells {
		for _, l := range a {
			head = append(head, op{'-', l})
		}
		for _, l := range b {
			head = append(head, op{'+', l})
		}
		return append(head, tail...)
	}
	return append(append(head, lcsTable(a, b)...), tail...)
}

func lcsTable(a, b []string) []op {
	n, m := len(a), len(b)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	var out []op
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			out = append(out, op{' ', a[i]})
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			out = append(out, op{'-', a[i]})
			i++
		default:
			out = append(out, op{'+', b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		out = append(out, op{'-', a[i]})
	}
	for ; j < m; j++ {
		out = append(out, op{'+', b[j]})
	}
	return out
}
