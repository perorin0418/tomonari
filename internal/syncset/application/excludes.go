package application

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/perorin0418/tomonari/internal/syncset/domain"
)

// ErrExcludeOnFile は、ファイルの項目に除外を指定したことを表します。
var ErrExcludeOnFile = errors.New("除外は、フォルダーの項目にだけ指定できます")

// patterns は、利用者が入れた指定を確かめ、同じものをまとめます。
func patterns(raw []string) ([]domain.ExcludePattern, error) {
	var out []domain.ExcludePattern
	for _, r := range raw {
		p, err := domain.NewExcludePattern(r)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out, nil
}

// excludeRecord は、除外の記載のファイル 1 つを読んだ結果です。
type excludeRecord struct {
	file   string
	unread bool // 中身を読めない（権限が無いか、ファイルでない）
	domain.ExcludeRead
}

func (s *Service) readExcludes(name domain.ItemName, itemFile string) ([]excludeRecord, error) {
	if s.Excludes == nil {
		return nil, nil
	}
	files, err := s.Excludes(itemFile).List()
	if err != nil {
		return nil, err
	}
	var out []excludeRecord
	for _, f := range slices.Sorted(maps.Keys(files)) {
		r := excludeRecord{file: f, unread: files[f] == nil}
		if r.unread {
			r.Err = errors.New("記載のファイルを読めません（権限か、ファイルでないもの）")
		} else {
			r.ExcludeRead = domain.ReadExclude(name, f, files[f])
		}
		out = append(out, r)
	}
	return out, nil
}

func listedPatterns(recs []excludeRecord) []domain.ExcludePattern {
	var out []domain.ExcludePattern
	for _, r := range recs {
		if r.State() == domain.Listed {
			out = append(out, r.Entry.Pattern)
		}
	}
	slices.Sort(out)
	return out
}

func (s *Service) writeExclude(itemFile string, e domain.ExcludeEntry) error {
	if s.Excludes == nil {
		return errors.New("除外の記載の置き場所がありません")
	}
	return s.Excludes(itemFile).Write(e.Pattern.FileName(), e.Encode())
}

// fillExcludes は、一覧にあるフォルダーの項目に、除外を入れます。1 つでも読めなければ「読めない」とし、
// 読めた分だけを渡しません（POL-0006-BAD-EXCLUDE-STOPS-ITEM）。
func (s *Service) fillExcludes(it *domain.SyncItem, write bool, failed map[string]bool) ([]Problem, error) {
	recs, err := s.readExcludes(it.Name, it.EntryFile)
	if err != nil { // 除外のフォルダーを開けない：この項目だけを止める（POL-0006・E2E-0012）
		it.ExcludesUnreadable = true
		return []Problem{{FileName: it.EntryFile, Item: it.Name, Kind: domain.Unreadable, Reason: "除外の記載のフォルダーを読めない（" + err.Error() + "）", Unread: true, Exclude: true}}, nil
	}
	var problems []Problem
	for _, r := range recs {
		kind, reason := domain.Unreadable, ""
		switch {
		case r.Err != nil:
			reason = "除外の記載が読めない（" + r.Err.Error() + "）"
		case !r.Canonical && write:
			if werr := s.Excludes(it.EntryFile).Rewrite(r.file, r.Entry.Encode()); werr == nil {
				continue
			} else {
				kind, reason = domain.NotRewritten, "除外の記載を決まった書き方に書き直せない（"+werr.Error()+"）"
			}
		case !r.Canonical && !write && (failed[Problem{FileName: r.file, Item: it.Name, Kind: domain.NotRewritten, Exclude: true}.key()] || !rewritable(s.Excludes(it.EntryFile), r.file)):
			kind, reason = domain.NotRewritten, "除外の記載を決まった書き方に書き直せない"
		default:
			continue
		}
		problems = append(problems, Problem{FileName: r.file, Item: it.Name, Kind: kind, Reason: reason, Unread: r.unread, Exclude: true})
		it.UnreadableExcludes = append(it.UnreadableExcludes, r.file)
	}
	if it.ExcludesUnreadable = len(problems) > 0; !it.ExcludesUnreadable {
		it.Excludes = listedPatterns(recs)
	}
	return problems, nil
}

// folderItem は、除外を変えてよい、一覧にあるフォルダーの項目かを確かめ、記載のファイル名を返します。
func (s *Service) folderItem(rawName string) (domain.ItemName, string, error) {
	name, err := domain.NewItemName(rawName)
	if err != nil {
		return "", "", err
	}
	cur, file, err := s.read(name)
	switch {
	case err != nil:
		return "", "", err
	case cur.State() == domain.Invalid:
		return "", "", fmt.Errorf("項目 %s の記載に誤りがあります。先に tomonari item add --folder %s で直してください", name, name)
	case cur.State() != domain.Listed:
		return "", "", fmt.Errorf("%w：%s。先に tomonari item add --folder %s で足してください", ErrNotListed, name, name)
	case cur.Kind() != domain.FolderItem:
		return "", "", fmt.Errorf("%w（%s はファイルの項目です）", ErrExcludeOnFile, name)
	}
	return name, file, nil
}

// CheckExcludes は、除外を足せるかを、何も変えずに確かめ、新しく足すことになる指定を返します（足す前に数を示すため）。
func (s *Service) CheckExcludes(rawName string, raw ...string) ([]domain.ExcludePattern, error) {
	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	_, _, more, err := s.newExcludes(rawName, raw)
	return more, err
}

func (s *Service) newExcludes(rawName string, raw []string) (domain.ItemName, string, []domain.ExcludePattern, error) {
	want, err := patterns(raw)
	if err != nil {
		return "", "", nil, err
	}
	name, file, err := s.folderItem(rawName)
	if err != nil {
		return "", "", nil, err
	}
	recs, err := s.readExcludes(name, file)
	if err != nil {
		return "", "", nil, err
	}
	before := listedPatterns(recs)
	return name, file, slices.DeleteFunc(want, func(p domain.ExcludePattern) bool { return slices.Contains(before, p) }), nil
}

// AddExcludes は、すでにあるフォルダーの項目に除外を足します（REQ-0012-02・REQ-0012-05）。読めない記載も、同じ指定を足せば直ります。
// 同期をやめるファイルと戻せなくなる版の数を示して了承を得るのは、呼ぶ側です（REQ-0012-07）。
func (s *Service) AddExcludes(rawName string, raw ...string) (domain.SyncItemChanged, error) {
	return s.edit(func() (domain.SyncItemChanged, error) {
		name, file, more, err := s.newExcludes(rawName, raw)
		if err != nil {
			return domain.SyncItemChanged{}, err
		}
		for _, p := range more {
			if err := s.writeExclude(file, domain.ExcludeEntry{Item: name, Pattern: p}); err != nil {
				return domain.SyncItemChanged{}, err
			}
		}
		return s.changed(name, domain.Listed)
	})
}

// RemoveExcludes は、除外を外します。記載は消さず、外した印を付けます（POL-0005）。
func (s *Service) RemoveExcludes(rawName string, raw ...string) (domain.SyncItemChanged, error) {
	return s.edit(func() (domain.SyncItemChanged, error) {
		want, err := patterns(raw)
		if err != nil {
			return domain.SyncItemChanged{}, err
		}
		name, file, err := s.folderItem(rawName)
		if err != nil {
			return domain.SyncItemChanged{}, err
		}
		recs, err := s.readExcludes(name, file)
		if err != nil {
			return domain.SyncItemChanged{}, err
		}
		for _, p := range want {
			if !slices.ContainsFunc(recs, func(r excludeRecord) bool { return r.file == p.FileName() && r.State() != domain.Removed }) {
				return domain.SyncItemChanged{}, fmt.Errorf("項目 %s に除外「%s」は指定されていません", name, p)
			}
		}
		for _, p := range want {
			if err := s.writeExclude(file, domain.ExcludeEntry{Item: name, Pattern: p, Removed: true}); err != nil {
				return domain.SyncItemChanged{}, err
			}
		}
		return s.changed(name, domain.Listed)
	})
}

// ErrNoSuchExclude は、読めない除外の記載に、その名前のものが無いことを表します。
var ErrNoSuchExclude = errors.New("読めない除外の記載に、その名前のものはありません")

// DiscardExclude は、どの指定のものか分からない、読めない除外の記載を捨てます。消さずに、捨てたことを表す中身に書き換えます（POL-0006）。
func (s *Service) DiscardExclude(rawName, excludeFile string) (domain.SyncItemChanged, error) {
	return s.edit(func() (domain.SyncItemChanged, error) {
		name, file, err := s.folderItem(rawName)
		if err != nil {
			return domain.SyncItemChanged{}, err
		}
		recs, err := s.readExcludes(name, file)
		if err != nil {
			return domain.SyncItemChanged{}, err
		}
		if !slices.ContainsFunc(recs, func(r excludeRecord) bool { return r.file == excludeFile && r.Err != nil }) {
			return domain.SyncItemChanged{}, fmt.Errorf("%w：%s", ErrNoSuchExclude, excludeFile)
		}
		if err := s.Excludes(file).Write(excludeFile, domain.DiscardedExclude(name).Encode()); err != nil {
			return domain.SyncItemChanged{}, err
		}
		return s.changed(name, domain.Listed)
	})
}

func excludeRemedy(p Problem, tray bool) string {
	stops := "それまで、フォルダーの同期を止めています。"
	if p.Quiet {
		stops = "この PC には、このフォルダーを同期している置き場所がありません。"
	}
	switch {
	case p.Unread:
		return "tomonari の設定のフォルダーの excludes にある「" + p.FileName + "」を読めるようにしてください"
	case p.Kind == domain.NotRewritten:
		return "記載の中身は正しいので、tomonari の設定のフォルダーに書き込めるようにしてください（空き容量と権限）。書ければ自分で直ります"
	case tray:
		return stops + "画面の「同期する項目」で、項目 " + string(p.Item) + " に同じ指定を除外に足し直すか外すと直ります（どの指定か分からなければ、この記載を捨てられます）"
	}
	n := string(p.Item)
	return stops + "同じ指定を tomonari item exclude " + n + " '<指定>' で足し直すか、tomonari item unexclude " + n + " '<指定>' で外すと直ります。どの指定か分からなければ tomonari item discard-exclude " + n + " " + p.FileName + " で捨てられます"
}

func otherKind(k domain.ItemKind) domain.ItemKind {
	if k == domain.FolderItem {
		return domain.FileItem
	}
	return domain.FolderItem
}

// rememberKinds は、最後に正しく読めた種類を覚え、形の誤った記載に、種類の手がかりを添えます（INV-0009）。
func (s *Service) rememberKinds(files map[string][]byte, now map[string]string, problems []Problem, write bool) error {
	if s.Kinds != nil && write {
		old, err := s.Kinds.Kinds()
		if err != nil {
			return err
		}
		next := maps.Clone(now)
		for f, k := range old {
			if _, here := files[f]; here && next[f] == "" {
				next[f] = k
			}
		}
		if !maps.Equal(old, next) {
			_ = s.Kinds.SetKinds(next) // 書けなくても同期は続ける：次に読み直すときに、また書く
		}
	}
	for i, p := range problems {
		if p.Exclude || p.Item == "" {
			continue
		}
		cur := domain.ReadEntry(p.Item, files[p.FileName], true)
		h, _ := s.hints(p.Item, p.FileName, cur) // 除外のフォルダーを開けなくても、得られた手がかりだけで続ける（ほかの項目を止めない。E2E-0012）
		problems[i].Hint = h.Kind(cur)
	}
	return nil
}

// DiscardText は、読めない除外の記載を捨てると失われるものの文です。
const DiscardText = "この記載を捨てると、除外の指定が 1 つ失われます。その除外に当たっていたファイルは、保管庫とほかの PC へ送られるようになります。"

// KindNotes は、種類が合わない置き場所で起きていることと、直し方の文です（REQ-0011-14）。
func KindNotes(it ItemView) []string {
	now, before := "フォルダー", "ファイル"
	if it.Kind == domain.FileItem {
		now, before = before, now
	}
	var out []string
	for _, l := range it.KindMismatched {
		if it.State == domain.Removed { // 前の版の PC が外すと、種類の印の無い記載になる：替わったとは言えない
			again := fmt.Sprintf("続けるなら、%sの項目として足し直してください。使わないなら、この置き場所の指定を外してください", before)
			if it.Kind == domain.FolderItem { // フォルダーの書き方で外されたものは、ファイルとして足し直せない（INV-0009）
				again = fmt.Sprintf("この項目は%sの項目に替わっているので、この置き場所では続けられません。この置き場所の指定を外してください（%sとして同期するには、別の名前で足してください）", now, before)
			}
			out = append(out, fmt.Sprintf("%s は、項目 %s が一覧から外されているので、同期していません。%s", l, it.Name, again))
			continue
		}
		out = append(out, fmt.Sprintf("%s は、項目 %s が%sから%sの項目に替わって種類が合わないので、同期していません。%sだったときの、30 日間戻せる版も消えました。%sの置き場所を指定し直すか、この置き場所の指定を外してください", l, it.Name, before, now, before, now))
	}
	return out
}
