// Package infrastructure は、ぶつかりの解決（conflict）の外の部品です。
// 差分の作り方・デスクトップ通知・覚えのファイル・写しの公開の口へのつなぎを受け持ちます。
package infrastructure

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/perorin0418/tomonari/internal/conflict/domain"
	rdomain "github.com/perorin0418/tomonari/internal/replication/domain"
)

// Describe は、版の中身を、行ごとの差分に使える文字列にするか、UTF-8 として読めなければ大きさと SHA-256 を返します（AC-0003-18）。
// SHA-256 は、写しが版の識別に入れたもの（h:<SHA-256>）を使います（ぶつかりの解決は暗号の部品を使わない。LAW-0006・LAW-0014）。
func Describe(v domain.FileVersion) (text string, isText bool) {
	if !v.Exists {
		return "（消した）", false
	}
	if utf8.Valid(v.Content) {
		return string(v.Content), true
	}
	return fmt.Sprintf("（UTF-8 として読めない中身：%d バイト、SHA-256 %s）", len(v.Content), strings.TrimPrefix(v.ID, "h:")), false
}

// UnifiedDiff は、2 つの版の行ごとの差分（unified 形式）を作ります。
func UnifiedDiff(aName, bName string, a, b domain.FileVersion) string {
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

func lcsOps(a, b []string) []op {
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

// Show は、ぶつかり 1 つを、置き場所ごとの版と、最初の版との行ごとの差分にして返します（AC-0003-06）。
func Show(c domain.Conflict) string {
	var sb strings.Builder
	kind := "設定ファイル"
	if domain.IsEntry(c) {
		kind = "項目の記載"
	}
	fmt.Fprintf(&sb, "■ %s（%s）\n  識別: %s\n  止めた時刻: %s\n", c.Item, kind, c.ID, c.At.Local().Format("2006-01-02 15:04:05"))
	for i, v := range c.Versions {
		_, isText := Describe(v)
		state := fmt.Sprintf("%d バイト", len(v.Content))
		if !v.Exists {
			state = "消した"
		} else if !isText {
			state += "・UTF-8 として読めない"
		}
		fmt.Fprintf(&sb, "  [%d] %s（%s）  版 %s\n", i+1, placeLabel(v.Place), state, shortID(v.ID))
	}
	if len(c.Versions) > 0 {
		base := c.Versions[0]
		for i, v := range c.Versions[1:] {
			if v.ID == base.ID {
				continue
			}
			sb.WriteString("\n")
			sb.WriteString(UnifiedDiff(fmt.Sprintf("[1] %s", placeLabel(base.Place)), fmt.Sprintf("[%d] %s", i+2, placeLabel(v.Place)), base, v))
		}
	}
	return sb.String()
}

func placeLabel(p string) string {
	if p == rdomain.PlaceVault {
		return "保管庫の版"
	}
	return p
}

func shortID(id string) string {
	if len(id) > 14 {
		return id[:14]
	}
	return id
}
