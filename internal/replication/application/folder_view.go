package application

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/perorin0418/tomonari/internal/replication/domain"
	ssdomain "github.com/perorin0418/tomonari/internal/syncset/domain"
)

// ここは、フォルダーの項目の様子を、端末・画面・トレイに同じ文で出すための口です（REL-0005）。

// SkipShown は、飛ばしたものを、指定なしで見せる数です（REQ-0013-07）。
const SkipShown = 20

// FolderPlaceView は、置き場所のフォルダー 1 つの様子です。
type FolderPlaceView struct {
	Location string
	Trouble  string // 起きていることと直し方（無ければ空）
	Unknown  bool   // 見分けられない置き場所
	Waiting  string // 最初の分を送っている PC の名前（待っていなければ空）
	Skipped  []domain.Skip
}

// FolderView は、フォルダーの項目 1 つの様子です。
type FolderView struct {
	Name      domain.ItemName
	Damaged   string // この PC の中の覚えを読めない理由
	Pending   bool   // 選び待ち
	Left      int    // 届け残りのファイルの数
	Restoring int    // まとめて戻している途中の、残りの数
	Unread    string
	Sealed    []string // 復号できない除外の記載の名前
	Patterns  []string // そのうち、どの指定のものかが分かるもの（Sealed と同じ並び。分からなければ空）
	Places    []FolderPlaceView
}

// FolderNote は、様子の文 1 つと、その種類です。
type FolderNote struct {
	Kind NoteKind
	Text string
}

// NoteKind は、様子の文の種類です（画面が、文を読み解かずに出し分けるため）。
type NoteKind int

// 様子の文の種類。
const (
	NoteEvent   NoteKind = iota // 起きていること（届け残りなど）
	NoteStopped                 // 止めていること
	NoteWaiting                 // 最初の分を待っていること
	NoteTrait                   // 置き場所の性質（見分けられない）
)

// SkippedFile は、対象外のファイル 1 つです。
type SkippedFile struct{ Location, Path, Reason string }

// Notes は、対象外のファイルを除いた様子の文です。tray は画面で見せるかです。
func (v FolderView) Notes(tray bool) []FolderNote {
	if v.Damaged != "" {
		out := []FolderNote{{NoteStopped, "この PC の中の同期の覚えを読めないので、同期を止めています（" + v.Damaged + "）。置き場所の指定をすべて外して、もう一度指定すると、初めから比べ直します（ほかの PC にあるファイルは、ここで消していても戻ります）"}}
		if len(v.Sealed) > 0 {
			out = append(out, FolderNote{NoteStopped, sealedText(v.Name, v.Sealed, v.Patterns, tray)})
		}
		return out
	}
	var out []FolderNote
	add := func(k NoteKind, text string) { out = append(out, FolderNote{k, text}) }
	if v.Pending {
		add(NoteStopped, "この PC のファイルと共有のファイルが違うので、選ぶまで同期を待っています")
	}
	if v.Unread != "" {
		add(NoteStopped, v.Unread+"ので、同期を待っています")
	}
	if len(v.Sealed) > 0 {
		add(NoteStopped, sealedText(v.Name, v.Sealed, v.Patterns, tray))
	}
	if v.Left > 0 {
		add(NoteEvent, fmt.Sprintf("届け終えていないファイルが %d 個あります", v.Left))
	}
	if v.Restoring > 0 {
		add(NoteEvent, fmt.Sprintf("まとめて戻す途中で止まっています（残り %d 個）。同じ操作をもう一度すると続けられます", v.Restoring))
	}
	for _, p := range v.Places {
		if p.Trouble != "" {
			add(NoteStopped, p.Trouble)
		}
		if p.Waiting != "" {
			how := fmt.Sprintf("待たずに始めるには tomonari start-now %s %s", v.Name, p.Location)
			if tray {
				how = "待たずに始めることもできます"
			}
			add(NoteWaiting, fmt.Sprintf("%s は、%s が最初の分を送り終えるのを待っています。%s", p.Location, p.Waiting, how))
		}
		if p.Unknown {
			add(NoteTrait, unknownText(p.Location))
		}
	}
	return out
}

// SkippedFiles は、対象外のファイルです。all が偽なら、項目ごとに初めの 20 件と、残りの件数にします（REQ-0013-07）。
func (v FolderView) SkippedFiles(all bool) (shown []SkippedFile, rest int) {
	if v.Damaged != "" {
		return nil, 0
	}
	for _, p := range v.Places {
		for _, s := range p.Skipped {
			if !all && len(shown) == SkipShown {
				rest++
				continue
			}
			shown = append(shown, SkippedFile{p.Location, s.Path, s.Reason})
		}
	}
	return shown, rest
}

// Lines は、端末に出す様子の文です。rest は、出していない対象外のファイルの件数です。
func (v FolderView) Lines(all bool) (lines []string, rest int) {
	for _, n := range v.Notes(false) {
		lines = append(lines, n.Text)
	}
	shown, rest := v.SkippedFiles(all)
	for _, s := range shown {
		lines = append(lines, fmt.Sprintf("対象外のファイル：%s/%s（%s）", strings.TrimSuffix(s.Location, "/"), s.Path, s.Reason))
	}
	if rest > 0 {
		lines = append(lines, fmt.Sprintf("ほか %d 件", rest))
	}
	return lines, rest
}

func unknownText(root string) string {
	return root + " は、ドライブが外れたことと消したことを見分けられない場所なので、ここで消したファイルは、ほかの置き場所では消えません（追加と書き換えは届きます）"
}

// placeText は、置き場所で起きていることと、直し方の文です。無ければ空です。
func placeText(p *domain.FolderPlace, root string) string {
	switch {
	case p.Mode == domain.PlaceDriveLost:
		return root + " のドライブが外れているので、この置き場所の同期を止めています（ほかの置き場所のファイルは消しません）。つなぎ直すと続けます。別のドライブに替えたなら、置き場所を指定し直してください"
	case p.Mode == domain.PlaceStopped:
		return root + " のファイルがすべて無くなったので、この置き場所への書き込みを止めています（ほかの置き場所のファイルは消しません）。ドライブをつなぎ直すか、使わないなら置き場所の指定を外してください"
	case p.Mode == domain.PlaceOverlapped:
		return root + " は、ほかの項目の置き場所と重なっているので、同期を止めています。どちらかの置き場所を変えてください"
	case p.Error != "":
		return root + " を読めないので、この置き場所の同期を止めています：" + p.Error
	}
	return ""
}

// sealedText は、復号できない除外の記載があることと、直し方の文です。
func sealedText(name domain.ItemName, files, patterns []string, tray bool) string {
	var which []string
	for i, f := range files {
		if patterns[i] != "" {
			f += "＝" + patterns[i]
		}
		which = append(which, f)
	}
	how := "tomonari item discard-exclude " + string(name) + " " + files[0] + " で、その記載を捨てられます"
	if tray {
		how = "画面の「同期する項目」で、その記載を捨てられます"
	}
	return fmt.Sprintf("%s の除外の指定のうち %d つ（%s）を、共有の中身から読めないので、このフォルダーの同期を止めています。正しい記載を持つ PC がつながると直ります。直らなければ、%s（その除外に当たっていたファイルは送られるようになります）",
		name, len(files), strings.Join(which, "、"), how)
}

// sealedNames は、復号できない除外の記載の名前と、この PC の記載から分かる指定を、同じ並びで返します。
func (e *Engine) sealedNames(f *domain.FolderReplica, keys []string) (names, patterns []string) {
	if len(keys) == 0 {
		return nil, nil
	}
	known := map[string]string{}
	for file := range e.excludeFiles(f.Item) {
		if b, err := e.FS.Read(path.Join(e.excludeDir(f.Item), file)); err == nil {
			known[e.excludeKey(f.Item, file)], _ = ssdomain.ExcludeText(string(f.Item), file, b)
		}
	}
	for _, k := range keys {
		names, patterns = append(names, sealedName(k, f.Sealed[k])), append(patterns, known[k])
	}
	return names, patterns
}

// trayLines は、トレイのメニューに出す文です。
func trayLines(f *domain.FolderReplica) []string {
	var out []string
	if f.Removed || f.State == domain.Untracked {
		return nil
	}
	if f.Damaged != "" {
		out = append(out, string(f.Item)+"：この PC の中の同期の覚えを読めないので止めています")
	}
	if len(f.Sealed) > 0 {
		out = append(out, string(f.Item)+"：除外の指定を読めないので止めています")
	}
	if f.Damaged != "" {
		return out
	}
	for _, root := range slices.Sorted(maps.Keys(f.Places)) {
		switch p := f.Places[root]; {
		case p.Mode == domain.PlaceDriveLost:
			out = append(out, string(f.Item)+"：ドライブが外れているので止めています（"+root+"）")
		case p.Mode == domain.PlaceStopped:
			out = append(out, string(f.Item)+"：ファイルがすべて無くなったので、書き込みを止めています（"+root+"）")
		case p.WaitingOn != "":
			out = append(out, string(f.Item)+"："+p.WaitingOn+" が最初の分を送り終えるのを待っています")
		}
	}
	return out
}

// IsFolder は、フォルダーの項目として写しているかを返します。
func (e *Engine) IsFolder(name domain.ItemName) bool {
	done, err := e.begin()
	if err != nil {
		return false
	}
	defer done()
	return e.folderNamed(name) != nil
}

// Folders は、フォルダーの項目の様子を、名前の順に返します。何も変えません（REL-0005）。
func (e *Engine) Folders() ([]FolderView, error) {
	done, err := e.begin()
	if err != nil {
		return nil, err
	}
	defer done()
	if e.st.Membership.State != domain.Joined {
		return nil, nil
	}
	var out []FolderView
	for _, f := range e.folderList() {
		if f.Removed || f.State == domain.Untracked {
			continue
		}
		out = append(out, e.viewOf(f))
	}
	return out, nil
}

func (e *Engine) viewOf(f *domain.FolderReplica) FolderView {
	v := FolderView{Name: f.Item, Damaged: f.Damaged, Pending: f.State == domain.AwaitingChoice, Left: f.Left, Unread: f.Unread}
	v.Sealed, v.Patterns = e.sealedNames(f, slices.Sorted(maps.Keys(f.Sealed)))
	if f.Restore != nil {
		v.Restoring = len(f.Restore.Rest)
	}
	for _, root := range slices.Sorted(maps.Keys(f.Places)) {
		p := f.Places[root]
		v.Places = append(v.Places, FolderPlaceView{Location: root, Trouble: placeText(p, root), Unknown: p.Unknown && p.Mode == domain.PlaceUsable,
			Waiting: p.WaitingOn, Skipped: slices.Clone(p.Skipped)})
	}
	return v
}

// UnknownPlace は、置き場所が、ドライブが外れたことを見分けられない場所なら、指定した結果と一緒に示す文を返します（REQ-0015-07）。
func (e *Engine) UnknownPlace(_, location string) []string {
	if fs, ok := e.FS.(domain.FolderFS); ok {
		if _, known := fs.Drive(location); !known {
			return []string{unknownText(location)}
		}
	}
	return nil
}

// ExcludeNothingText は、除外を足しても、いま同期をやめるファイルも、戻せなくなる版も無いときの文です。
const ExcludeNothingText = "いま当てはまるファイルはありません。今後できるファイルも、当てはまれば同期しません。"

// ExcludeCountText は、除外を足す前に見せる文です。端末と画面で同じ文を使います（REQ-0012-07）。
func (e *Engine) ExcludeCountText(name domain.ItemName, patterns []string) (string, error) {
	n, err := e.CountExcluded(name, patterns)
	switch {
	case errors.Is(err, ErrCountOffline), errors.Is(err, errCountUnseen):
		return err.Error() + "。", nil
	case errors.Is(err, ErrNotJoined):
		return "この PC はまだ同期に加わっていないので、同期をやめるファイルの数は分かりません。保管庫に残っている中身は消えて、戻せなくなります。", nil
	case err != nil:
		return "", err
	}
	if n.Files == 0 && n.Versions == 0 {
		return ExcludeNothingText, nil
	}
	text := fmt.Sprintf("この除外を足すと、%d 個のファイルの同期をやめます（どの PC のファイルもそのまま残ります）。", n.Files) + namesText(n.Names, n.Files) + "\n\n保管庫の中身はすぐ消えます。"
	if n.Versions > 0 {
		text += fmt.Sprintf("いま戻せる %d 個の版も戻せなくなります。", n.Versions)
	} else {
		text += "戻せなくなる前の版はありません。"
	}
	return text, nil
}

// namesText は、続ける前に見せる文に付ける、ファイルの名前です（多ければ残りは数だけ）。
func namesText(names []string, all int) string {
	if len(names) == 0 {
		return ""
	}
	s := "\n\n" + strings.Join(names, "\n")
	if rest := all - len(names); rest > 0 {
		s += fmt.Sprintf("\nほか %d 個", rest)
	}
	return s
}

// StartNowText は、最初の分を待たずに始める前に見せる文です（REQ-0014-11）。
const StartNowText = "待たずに始めると、いま届いている分とだけ比べます。まだ届いていないファイルは、後で違う中身が届いても選ばせずに、更新時刻の新しい方にします。送っている PC の側で、選ぶことになることもあります。"
