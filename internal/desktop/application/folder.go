package application

import (
	"errors"

	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	ssapp "github.com/perorin0418/tomonari/internal/syncset/application"
)

// ここは、フォルダーの項目の操作です（INV-0309）。規則も、見せる数と注意の文も、端末のコマンドと同じ口から受け取ります。

const (
	fileKind   = "file"
	folderKind = "folder"
)

var errChooseKind = errors.New("ファイルかフォルダーかを選んでください")

// errConfirm は、続ける前に、利用者に見せて了承を得る文です。画面は、了承を得たら yes を付けて呼び直します。
// count は、その操作で失うものがあるか（0 なら無い）を画面が見分けるための数です。
type errConfirm struct {
	text  string
	count int
}

func (e errConfirm) Error() string { return e.text }

func (v *ItemView) describe(f rapp.FolderView, all bool) {
	for _, n := range f.Notes(true) {
		switch n.Kind {
		case rapp.NoteWaiting: // Waiting で渡す
		case rapp.NoteTrait:
			v.Traits = append(v.Traits, n.Text)
		default:
			v.Notes = append(v.Notes, n.Text)
			v.Stopped = v.Stopped || n.Kind == rapp.NoteStopped
		}
	}
	skipped, rest := f.SkippedFiles(all)
	v.Rest = rest
	for _, s := range skipped {
		v.Skipped = append(v.Skipped, SkippedView{Location: s.Location, Path: s.Path, Reason: s.Reason})
	}
	v.Sealed = append(v.Sealed, f.Sealed...)
	for _, p := range f.Places {
		if p.Waiting != "" {
			v.Waiting = append(v.Waiting, WaitingPlace{Location: p.Location, Device: p.Waiting})
		}
	}
}

// warnings は、ドライブが外れたことを見分けられない置き場所の注意です（REQ-0015-07）。
func (d *Desk) warnings(kind, name, path string) []string {
	if kind != folderKind {
		return nil
	}
	return d.Engine.UnknownPlace(name, path)
}

func (d *Desk) startNow(p params) (any, error) {
	if !p.Yes {
		return nil, errConfirm{text: rapp.StartNowText}
	}
	return nil, d.Engine.StartNow(rapp.ItemName(p.Name), p.Path)
}

func (d *Desk) exclude(p params) (any, error) {
	more, err := d.Items.CheckExcludes(p.Name, p.Excludes...)
	if err != nil || len(more) == 0 {
		return nil, err
	}
	if !p.Yes {
		text, err := d.Engine.ExcludeCountText(rapp.ItemName(p.Name), p.Excludes)
		if err != nil {
			return nil, err
		}
		losing := 1 // 数えられないときも、失うものがあるとみなす
		if text == rapp.ExcludeNothingText {
			losing = 0
		}
		return nil, errConfirm{text: text, count: losing}
	}
	_, err = d.Items.AddExcludes(p.Name, p.Excludes...)
	return nil, err
}

func (d *Desk) discardExclude(p params) (any, error) {
	if !p.Yes {
		return nil, errConfirm{text: ssapp.DiscardText}
	}
	_, err := d.Items.DiscardExclude(p.Name, p.File)
	if errors.Is(err, ssapp.ErrNoSuchExclude) {
		err = d.Engine.DiscardSealed(rapp.ItemName(p.Name), p.File)
	}
	return nil, err
}

// Restored は、戻したファイルの数です。
type Restored struct {
	Files int `json:"files"`
}

func (d *Desk) restore(p params) (any, error) {
	name := rapp.ItemName(p.Name)
	switch {
	case !d.Engine.IsFolder(name):
		return Restored{Files: 1}, d.Engine.Restore(name, p.Version)
	case p.Version == "":
		return nil, rapp.ErrChooseMember
	case !p.Together:
		return Restored{Files: 1}, d.Engine.RestoreMember(name, p.Version)
	case !p.Yes:
		plan, err := d.Engine.PlanRestore(name, p.Version)
		if err != nil {
			return nil, err
		}
		return nil, errConfirm{text: plan.Text(), count: plan.Files}
	}
	n, err := d.Engine.RestoreTogether(name, p.Version)
	return Restored{Files: n}, err
}

// pendingFile は、選び待ちの、違うファイル 1 つの中身を返します。
func (d *Desk) pendingFile(p params) (any, error) {
	it, err := d.Engine.PendingFile(rapp.ItemName(p.Name), p.File)
	if err != nil {
		return nil, err
	}
	return pendingView(it), nil
}
