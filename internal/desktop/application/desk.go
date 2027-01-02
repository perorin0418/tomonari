package application

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/perorin0418/tomonari/internal/desktop/domain"
	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	ssapp "github.com/perorin0418/tomonari/internal/syncset/application"
	uapp "github.com/perorin0418/tomonari/internal/update/application"
)

// Desk は、画面から行う操作の口です。どの操作も上流の口を呼び、断られたら上流の理由をそのまま返します。
type Desk struct {
	Engine *rapp.Engine
	Vault  *rapp.VaultSetup
	Items  *ssapp.Service
	// Update は、自動アップデートの様子を読みます（INV-0308）。
	Update   func() uapp.Status
	Hostname func() (string, error)
	// OpenFile は、OS の既定のアプリでファイルを開きます。
	OpenFile func(path string) error
	// PickFile は、ファイルを選ぶ窓を出し、選んだパスを返します（やめたら空）。
	PickFile func() (string, error)
	// PickFolder は、フォルダーを選ぶ窓を出し、選んだパスを返します（やめたら空）。
	PickFolder func() (string, error)
	LogPath    string
	// Browser は、ブラウザーの画面（gui-serve）の部品です。トレイの画面では nil です。
	Browser *Browser
	// Sleep は、比べ終わるのを待つ部品です（試験で差し替える。無ければ本物の時計）。
	Sleep func(time.Duration)

	mu       sync.Mutex
	deleting map[string]bool // 消す口の答えを待っている項目（その間は、もう一度押しても呼ばない）
}

// Deleting は、消す口の答えを待つ間に見せる文です（spec/detail/model-replication.md の消す操作の待ち方）。
const Deleting = "消しています"

// params は、画面の操作に添える値です。
type params struct {
	Name       string            `json:"name"`
	Path       string            `json:"path"`
	Shared     bool              `json:"shared"`
	Location   string            `json:"location"`
	Token      string            `json:"token"`
	Overwrite  bool              `json:"overwrite"`
	Version    string            `json:"version"`
	Yes        bool              `json:"yes"`
	Bucket     string            `json:"bucket"`
	Region     string            `json:"region"`
	Profile    string            `json:"profile"`
	Passphrase domain.Passphrase `json:"passphrase"`
	Again      domain.Passphrase `json:"again"`
	Names      []string          `json:"names"`
	Tokens     map[string]string `json:"tokens"`   // 見せた項目ごとの、見せた版の識別
	Kind       string            `json:"kind"`     // file・folder
	Excludes   []string          `json:"excludes"` // 除外の指定
	File       string            `json:"file"`     // 除外の記載の名前か、フォルダーの中のファイルのパス
	Paths      []string          `json:"paths"`    // 消す操作で選んだ、フォルダーの中のパス（無ければ中のすべて）
	All        bool              `json:"all"`      // 対象外のファイルをすべて出す
	Together   bool              `json:"together"` // 一緒に消したものをまとめて戻す
	Watch      bool              `json:"watch"`    // 開いた画面が、共有の中身を見られるようになったかを見直すだけ
}

// operations は、画面から呼べる操作です。端末のコマンドと同じ名前を付けます（AC-0010-18）。
// 下のかたまりは、画面だけが使います（比べ終わるのを待つ・消す前に確かめる・一覧を見せたと返す・ログを開く・選ぶ窓を出す・
// 前の版や違うファイルの中身を見る）。
var operations = map[string]func(d *Desk, p params) (any, error){
	"status":       (*Desk).status,
	"start-now":    (*Desk).startNow,
	"item exclude": (*Desk).exclude,
	"item unexclude": func(d *Desk, p params) (any, error) {
		_, err := d.Items.RemoveExcludes(p.Name, p.Excludes...)
		return nil, err
	},
	"item discard-exclude": (*Desk).discardExclude,
	"item list":            (*Desk).items,
	"item add":             (*Desk).addItem,
	"item remove":          func(d *Desk, p params) (any, error) { _, err := d.Items.Remove(p.Name); return nil, err },
	"item set-location":    (*Desk).setLocation,
	"item unset-location":  func(d *Desk, p params) (any, error) { _, err := d.Items.UnsetLocation(p.Name, p.Path); return nil, err },
	"item delete":          (*Desk).deleteFile,
	"pending":              (*Desk).pending,
	"choose":               (*Desk).choose,
	"versions":             (*Desk).versions,
	"restore":              (*Desk).restore,
	"devices":              (*Desk).devices,
	"remove-device":        func(d *Desk, p params) (any, error) { return nil, d.Engine.RemoveOther(p.Name) },
	"leave":                func(d *Desk, p params) (any, error) { return nil, d.Engine.Leave(p.Yes) },
	"setup":                (*Desk).setup,
	"join":                 (*Desk).join,

	"await":        (*Desk).await,
	"delete-check": (*Desk).deleteCheck,
	"delete-list":  (*Desk).deleteList,
	"shown":        (*Desk).shown,
	"log":          (*Desk).showLog,
	"browse": func(d *Desk, p params) (any, error) {
		if p.Kind == folderKind {
			return d.PickFolder()
		}
		return d.PickFile()
	},
	"pending file": (*Desk).pendingFile,
	"version":      (*Desk).version,

	"screen": func(d *Desk, _ params) (any, error) { return d.screen(), nil }, // 画面の種類と、種類で変わる文
	"quit":   (*Desk).quit,                                                    // 常駐の終了（ブラウザーの画面だけ。トレイではメニューから行う）
}

// Operations は、画面から呼べる操作の名前です。
func Operations() []string {
	var out []string
	for name := range operations {
		out = append(out, name)
	}
	return out
}

// Do は、操作を行います。
func (d *Desk) Do(op string, args json.RawMessage) (any, error) {
	run, ok := operations[op]
	if !ok || !d.offers(op) {
		return nil, fmt.Errorf("知らない操作です：%s", op)
	}
	var p params
	if len(args) > 0 {
		if err := json.Unmarshal(args, &p); err != nil {
			return nil, errors.New("画面からの頼みを読めません") // 合言葉が混ざりうるので、中身は出さない
		}
	}
	return run(d, p)
}

func (d *Desk) status(p params) (any, error) {
	src := d.source()
	h := healthOf(src.Health())
	h.Folders = "" // 項目ごとの Notes に、詳しく出す
	v := StatusView{Icon: h.Icon(), Title: h.Title(), Reading: h.NoticesOnly, Lines: h.Lines(), Joined: !h.NotJoined && !h.Removed, Removed: h.Removed,
		Device: src.Name(), Queue: src.QueueLength(), LastFull: timeOf(src.LastFull()), Update: d.update(), Problems: []ProblemView{}, List: []ItemView{}, Troubles: []string{}, Log: d.LogPath}
	if v.Device == "" {
		v.Device, _ = d.Hostname()
	}
	v.Troubles = append(v.Troubles, src.Troubles()...)
	if d.Browser != nil {
		d.browserStatus(src.Health(), &v)
	}
	set, ok, err := d.Vault.Current()
	if err != nil {
		v.Troubles = append(v.Troubles, "保管庫の設定を読めません。設定を入れ直してください（"+err.Error()+"）") // 画面から直せるよう、残りは見せる
	}
	v.SetUp, v.Bucket, v.Region, v.Profile = ok && err == nil, set.Bucket, set.Region, set.Profile
	list, err := d.items(params{All: p.All})
	if err != nil {
		v.Troubles = append(v.Troubles, err.Error())
		v.Unlisted, list = true, ItemsView{Problems: []ProblemView{}}
	}
	l := list.(ItemsView)
	if d.Browser != nil {
		if t := d.Items.PeekTrouble(); t != "" {
			v.Troubles = append(v.Troubles, t)
		}
		v.CompareHere = !src.Health().Running && v.Joined
	}
	v.Problems = l.Problems
	for _, it := range l.Items {
		if it.State != string(ssapp.Removed) {
			v.Items++
			v.List = append(v.List, it)
			if len(it.Locations) > 0 {
				v.Placed++
			}
		}
	}
	v.Pending = len(src.PendingNames())
	v.CompareHere = v.CompareHere && v.Placed > 0 && v.Pending == 0
	v.Uncopyable = []UncopyableView{}
	for _, u := range h.Uncopyable {
		v.Uncopyable = append(v.Uncopyable, UncopyableView{Item: u.Item, Path: u.Path, Reason: u.Reason, Fix: u.Fix})
	}
	return v, nil
}

// deleteCheck は、「ファイルを消す」を押したときに、写しの確かめの口を呼びます（INV-0311）。答えはそのまま返します。
func (d *Desk) deleteCheck(p params) (any, error) {
	if d.busy(p.Name) {
		return DeleteCheckView{Kind: "busy", Text: Deleting}, nil
	}
	c := d.Engine.PreviewDelete(rapp.ItemName(p.Name), p.Paths...)
	return DeleteCheckView{Kind: string(c.Kind), Text: c.Text, Token: c.Token, Ask: c.Ask}, nil // 窓を出すかは写しが決める
}

// deleteFile は、確かめの窓で「消す」を選んだときに、写しの消す口を呼びます。答えを待つ間にもう一度頼まれても、呼びません。
func (d *Desk) deleteFile(p params) (any, error) {
	d.mu.Lock()
	if d.deleting[p.Name] {
		d.mu.Unlock()
		return DeleteView{Kind: "busy", Text: Deleting}, nil
	}
	if d.deleting == nil {
		d.deleting = map[string]bool{}
	}
	d.deleting[p.Name] = true
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.deleting, p.Name)
		d.mu.Unlock()
	}()
	ans := d.Engine.DeleteFile(rapp.ItemName(p.Name), p.Token, p.Paths...)
	return DeleteView{Kind: string(ans.Kind), Text: ans.Text, Refused: ans.Refused, Partial: ans.Partial}, nil
}

// OfflineDeleteNote は、選ぶ窓の一覧を、つながっていないので覚えている分から作ったときに添える文です。
const OfflineDeleteNote = "つながっていないので、消す操作はできません"

// deleteList は、フォルダーの項目の「ファイルを消す」を押したときに、写しの中のファイルの一覧を読む口を呼びます（INV-0311）。
func (d *Desk) deleteList(p params) (any, error) {
	l, err := d.Engine.ListDeletable(rapp.ItemName(p.Name))
	if err != nil {
		return nil, err
	}
	v := DeletableView{Paths: append([]string{}, l.Paths...)}
	switch {
	case l.Refused != "":
		v.Refused = l.Refused // 消せない理由（一覧は空）
	case l.Offline:
		v.Note = OfflineDeleteNote
	}
	return v, nil
}

func (d *Desk) busy(name string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.deleting[name]
}

func (d *Desk) update() UpdateView {
	if d.Update == nil {
		return UpdateView{}
	}
	return updateOf(d.Update())
}

func (d *Desk) items(p params) (any, error) {
	all := p.All
	src := d.source()
	list := d.Items.List
	if d.Browser != nil {
		list = d.Items.Peek // 読み直すだけで、記載も通知の覚えも書かない
	}
	items, problems, err := list()
	if err != nil {
		return nil, err
	}
	out := ItemsView{Items: []ItemView{}, Problems: []ProblemView{}}
	folders, err := src.Folders()
	if err != nil {
		return nil, err
	}
	pending, fixable, hints := src.PendingNames(), map[domain.ItemName]bool{}, map[domain.ItemName]string{}
	for _, p := range problems {
		if p.Fixable() {
			fixable[domain.ItemName(p.Item)], hints[domain.ItemName(p.Item)] = true, string(p.Hint)
		}
	}
	for _, it := range items {
		v := ItemView{Name: domain.ItemName(it.Name), State: string(it.State), Locations: []string{}, Pending: slices.Contains(pending, rapp.ItemName(it.Name)), Fixable: fixable[domain.ItemName(it.Name)],
			Kind: string(it.Kind), Again: []string{}, Hint: hints[domain.ItemName(it.Name)], Excludes: []string{}, Notes: append([]string{}, ssapp.KindNotes(it)...), Waiting: []WaitingPlace{}, Sealed: []string{}, Skipped: []SkippedView{}}
		v.Stopped = string(it.State) == "listed" && len(v.Notes) > 0 // 種類の合わない置き場所は、同期していない（REQ-0011-14）
		for _, k := range it.Again {
			v.Again = append(v.Again, string(k))
		}
		for _, x := range it.Excludes {
			v.Excludes = append(v.Excludes, string(x))
		}
		if i := slices.IndexFunc(folders, func(f rapp.FolderView) bool { return string(f.Name) == string(it.Name) }); i >= 0 {
			v.describe(folders[i], all)
		}
		for _, l := range it.Locations {
			v.Locations = append(v.Locations, string(l))
		}
		out.Items = append(out.Items, v)
	}
	for _, p := range problems {
		v := ProblemView{Title: p.Title(), File: p.FileName, Item: domain.ItemName(p.Item), Reason: p.Reason, Remedy: d.text(ssapp.Remedy(p, true))}
		if p.Exclude && !p.Unread && p.Kind != ssapp.NotRewritten {
			v.Discard = p.FileName
		}
		out.Problems = append(out.Problems, v)
	}
	return out, nil
}

func (d *Desk) addItem(p params) (any, error) {
	if p.Kind != fileKind && p.Kind != folderKind {
		return ItemAdded{}, errChooseKind // 種類はパスから決めない（INV-0309）
	}
	added, err := d.Items.AddItem(p.Name, ssapp.ItemKind(p.Kind), p.Excludes...)
	if err != nil {
		return ItemAdded{}, err
	}
	out := ItemAdded{}
	for _, x := range added.Inherited {
		out.Inherited = append(out.Inherited, string(x))
	}
	if p.Path == "" {
		return out, nil
	}
	if _, err := d.Items.SetLocation(p.Name, p.Path); err != nil {
		out.Refused = d.text(err.Error()) // 項目はもう全 PC の一覧に入っている：足せなかったとは言わない
		return out, nil
	}
	return out, nil
}

// setLocation は、置き場所を指定し、項目が一覧から外されていればそれも返します（外れている間は同期しない）。
func (d *Desk) setLocation(p params) (any, error) {
	ev, err := d.Items.SetLocation(p.Name, p.Path)
	return ItemView{Name: domain.ItemName(ev.ItemName), State: string(ev.State), Kind: string(ev.Kind)}, err
}

func (d *Desk) pending(p params) (any, error) {
	if d.Browser != nil {
		return d.browserPending(p.Watch)
	}
	rep, err := d.Engine.PendingChoices()
	if err != nil {
		return nil, err
	}
	return pendingOf(rep), nil
}

// await は、参加か置き場所の指定の後に、いまの操作に関わる項目を保管庫と比べ終えるまで、30 秒まで待ちます（INV-0307）。
func (d *Desk) await(p params) (any, error) {
	wait := d.Engine.AwaitChoices
	if d.Browser != nil {
		wait = d.Engine.AwaitChoicesAlone // 常駐が動いていなくても、違うファイルを選べる
	}
	names := itemNames(p.Names)
	rep, err := wait(names, d.Sleep)
	if err != nil {
		return nil, err
	}
	if rep, err = d.withRecorded(rep, names); err != nil {
		return nil, err
	}
	out := pendingOf(rep)
	out.Joined = d.Engine.Joined()
	if len(out.Waiting) > 0 {
		out.Later = d.later()
	}
	return out, nil
}

func itemNames(names []string) []rapp.ItemName {
	var out []rapp.ItemName
	for _, n := range names {
		out = append(out, rapp.ItemName(n))
	}
	return out
}

// shown は、選び待ちの一覧を見せたことを写しに返します。
func (d *Desk) shown(p params) (any, error) {
	var seen []rapp.Seen
	for _, n := range itemNames(p.Names) {
		seen = append(seen, rapp.Seen{Name: n, Token: p.Tokens[string(n)]})
	}
	return nil, d.Engine.MarkPendingShown(seen...)
}

func (d *Desk) choose(p params) (any, error) {
	if p.Token == "" {
		p.Token = rapp.NotSeen // 画面が共有の中身を見せられなかったときは、見せ直させる
	}
	return nil, d.Engine.Choose(rapp.ItemName(p.Name), rapp.Choice{Shared: p.Shared, Location: p.Location, Token: p.Token, Overwrite: p.Overwrite})
}

func (d *Desk) versions(p params) (any, error) {
	name := rapp.ItemName(p.Name)
	if d.Engine.IsFolder(name) {
		vs, err := d.Engine.VersionsIn(name, p.File)
		return versionsOf(vs), err
	}
	vs, err := d.Engine.Versions(name)
	return versionsOf(vs), err
}

// version は、前の版の中身と、いまの共有の中身との違いを返します。
func (d *Desk) version(p params) (any, error) {
	old, now, err := d.Engine.CompareVersion(rapp.ItemName(p.Name), p.Version)
	if err != nil {
		return nil, err
	}
	was, is := sideOf(old), sideOf(now)
	v := ContentView{Binary: was.Binary || is.Binary, Same: now.Exists && string(old.Content) == string(now.Content)}
	if !v.Binary {
		if !now.Exists {
			now = rapp.PendingSide{Exists: true} // 消した後：すべての行が入る
		}
		v.Diff = rapp.UnifiedDiff("いまの中身", "この版", now, old)
	}
	return v, nil
}

func (d *Desk) devices(params) (any, error) {
	ds, err := d.Engine.Devices()
	if err != nil {
		return nil, err
	}
	out := []DeviceView{}
	for _, v := range ds {
		out = append(out, DeviceView{Name: v.Name, Self: v.Self, LastFull: timeOf(v.LastFull)})
	}
	return out, nil
}

// setup は、合言葉を写しの口へそのまま渡します。ここには残しません（INV-0302）。
func (d *Desk) setup(p params) (any, error) {
	return nil, d.Vault.Setup(rapp.Settings{Bucket: p.Bucket, Region: p.Region, Profile: p.Profile}, rapp.Passphrase(p.Passphrase), rapp.Passphrase(p.Again))
}

func (d *Desk) join(p params) (any, error) {
	name, err := d.Engine.DeviceName(p.Name, d.Hostname)
	if err != nil {
		return nil, err
	}
	return nil, d.Engine.Join(name)
}

// OpenLog は、常駐が書いているログを開きます（REQ-0010-12）。
func (d *Desk) OpenLog() error { return d.OpenFile(d.LogPath) }

// showLog は、ログを見せます。トレイは OS のアプリで開き、ブラウザーは末尾を答えに入れます（REQ-0XFB3YT0-11）。
func (d *Desk) showLog(params) (any, error) {
	if d.Browser == nil {
		return nil, d.OpenLog()
	}
	text, err := d.Browser.Log()
	if err != nil {
		return nil, err
	}
	return LogView{Path: d.LogPath, Text: text}, nil
}
