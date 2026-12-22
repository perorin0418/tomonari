package domain

import "errors"

// FailedVersion は、入れ替えに失敗した版の覚えです（INV-0508）。
type FailedVersion struct {
	Version   AppVersion
	Withdrawn bool // リリースから取り下げられた
}

// Blocks は、この覚えのために版 v が同期を止めるかを返します。失敗した版以上に入れ替わるまで止めます（INV-0508）。
func (f FailedVersion) Blocks(v AppVersion) bool { return v.OlderThan(f.Version) }

// Situation は、求める版の印と比べるときの、この PC の様子です。
type Situation struct {
	Version          AppVersion
	MarkKnown        bool             // 印を一度でも読めた
	Required         *RequiredVersion // 読めた印。無い・読めないときは nil
	MarkErr          error            // 印が読めない理由
	SawUnknownFormat bool             // この実行ファイルは、知らない新しい形の印を読んで止まった（REQ-0007-10）
	Qualification    Qualification    // 分かっている資格
	Failed           *FailedVersion
}

// Verdict は、比べた結果です。
type Verdict string

// 比べた結果。先に書いたものほど優先します（前に知らない形の印を読んで止まった版の unknown-format だけは、older の次）。
const (
	VerdictFailed        Verdict = "failed"         // 失敗した版より古い：止める（INV-0508）
	VerdictNoMark        Verdict = "no-mark"        // 印を一度も読めていない：確かめを続ける
	VerdictUnknownFormat Verdict = "unknown-format" // 知らない新しい形の印：止める（INV-0509）
	VerdictCorrupt       Verdict = "corrupt"        // 壊れた印：資格のある PC の置き直しを待つ（INV-0509）
	VerdictOlder         Verdict = "older"          // 印より古い：止める（INV-0502）
	VerdictSame          Verdict = "same"           // 印と同じ：印を書かずに同期する（INV-0503）
	VerdictRaise         Verdict = "raise"          // 印より新しく資格がある：印を上げる（INV-0501）
	VerdictAsk           Verdict = "ask"            // 印より新しく資格が分からない：確かめる（INV-0503）
	VerdictUnqualified   Verdict = "unqualified"    // 印より新しいが資格が無い：印を変えずに同期する（INV-0501）
)

// Judge は、印・失敗の覚え・資格から、次にどうするかを決めます。
func (s Situation) Judge() Verdict {
	switch {
	case s.Failed != nil && s.Failed.Blocks(s.Version):
		return VerdictFailed
	case !s.MarkKnown:
		return VerdictNoMark
	case errors.Is(s.MarkErr, ErrUnknownMarkFormat):
		return VerdictUnknownFormat
	case s.Required != nil && s.Version.OlderThan(s.Required.Version):
		return VerdictOlder
	case s.SawUnknownFormat:
		return VerdictUnknownFormat // 印が読める形に戻っても、新しい版に入れ替えるまで再開しない
	case s.MarkErr != nil:
		return VerdictCorrupt
	case s.Required != nil && s.Version.Compare(s.Required.Version) == 0:
		return VerdictSame
	}
	switch s.Qualification {
	case Qualified:
		return VerdictRaise
	case Unknown:
		return VerdictAsk
	}
	return VerdictUnqualified
}

// MayRestoreMark は、壊れた印を置き直してよい版かを返します。壊れる前に読んだ印（lastReadable）以上の版だけです（INV-0509）。
func MayRestoreMark(v AppVersion, lastReadable string) bool {
	return lastReadable != "" && !v.OlderThan(ParseVersion(lastReadable))
}

// ReplaceFloors は、入れ替える先の版の下限です。印の版以上で、失敗した版以上（取り下げられたら、それより新しいもの）です（POL-0501・INV-0508）。
func ReplaceFloors(required *RequiredVersion, failed *FailedVersion) []Floor {
	var floors []Floor
	if required != nil {
		floors = append(floors, Floor{AtLeast: &required.Version})
	}
	if failed != nil {
		if failed.Withdrawn {
			floors = append(floors, Floor{Above: &failed.Version})
		} else {
			floors = append(floors, Floor{AtLeast: &failed.Version})
		}
	}
	return floors
}
