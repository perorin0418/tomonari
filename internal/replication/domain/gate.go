package domain

import "errors"

// MarkReason は、RequiredVersionChanged を出した理由です。
type MarkReason string

// RequiredVersionChanged を出した理由（POL-0140・POL-0142）。
const (
	MarkChanged     MarkReason = "changed"     // 前に読んだ印と違う
	MarkStarted     MarkReason = "started"     // 常駐が動き出した
	MarkReconnected MarkReason = "reconnected" // ネットがつながり直した
	MarkJoined      MarkReason = "joined"      // PC が加わった
	MarkUnreadable  MarkReason = "unreadable"  // 保管庫にはつながるのに、印を読み出せない誤りが続いた
)

// VersionMark は、保管庫に置いた求める版の印です。写しは中身を見ません（INV-0145）。
type VersionMark struct {
	Known   bool   // 一度でも読んだ（読めていなければ、印があるかどうかも分からない）
	Present bool   // 印がある
	Data    []byte // 復号した中身。復号できなければ nil
	Version string // 条件付きの書き込みに使う、保管庫での版
}

// SameAs は、保管庫の同じ版の印かを返します。
func (m VersionMark) SameAs(o VersionMark) bool {
	return m.Known == o.Known && m.Present == o.Present && m.Version == o.Version
}

// ErrMarkNotRead は、一度も読んでいない印には書けないことを表します。
var ErrMarkNotRead = errors.New("求める版の印をまだ読んでいません")

// WriteCondition は、読んだときから変わっていなければだけ書く条件です（条件付きの書き込み）。
func (m VersionMark) WriteCondition() (PutOptions, error) {
	switch {
	case !m.Known:
		return PutOptions{}, ErrMarkNotRead
	case m.Present:
		return PutOptions{IfMatch: m.Version}, nil
	}
	return PutOptions{IfNoneMatch: true}, nil
}

// RequiredVersionChanged は、求める版の印を読んだことを知らせる公開のイベントです（REL-0006）。
type RequiredVersionChanged struct {
	Mark       VersionMark
	Reason     MarkReason
	ReadFailed bool   // 保管庫にはつながるのに、読み出せなかった（Mark は中身が無い）
	HoldNumber uint64 // いちばん新しく自分で停止に入ったときの番号。停止を解く頼みに添える
}

// ErrHeld は、入れ替え待ちの停止のあいだ、書くコマンドを断ったことを表します（POL-0141）。
var ErrHeld = errors.New("入れ替え待ちの停止をしています")

// DefaultHoldReason は、止める理由をまだ渡されていないときの文です（POL-0141）。
const DefaultHoldReason = "求める版の印を確かめている"

// SyncGate は、入れ替え待ちの停止の口です。頼まれたとおりに止め、解きます（POL-0141・POL-0142）。
// 番号は、自分で停止に入るたびに 1 つ増えます。解く頼みは、それより古い番号なら無視します。
type SyncGate struct {
	Held   bool
	Reason string
	Number uint64
}

// SelfHold は、動き出した・つながり直した・加わったとき・印を読み出せない誤りが続いたときに、自分で停止に入ります。すでに理由を渡されていれば残します。
func (g *SyncGate) SelfHold() {
	g.Number++
	if !g.Held {
		g.Reason = ""
	}
	g.Held = true
}

// Hold は、頼まれて止めます。
func (g *SyncGate) Hold(reason string) { g.Held, g.Reason = true, reason }

// Release は、頼まれて停止を解きます。自分で停止に入る前の番号の頼みなら、解かずに false を返します。
func (g *SyncGate) Release(number uint64) bool {
	if number < g.Number {
		return false
	}
	g.Held, g.Reason = false, ""
	return true
}

// Why は、利用者のコマンドを断るときに示す理由です。
func (g SyncGate) Why() string {
	if g.Reason == "" {
		return DefaultHoldReason
	}
	return g.Reason
}
