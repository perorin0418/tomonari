package application

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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
	// Sleep は、比べ終わるのを待つ部品です（試験で差し替える。無ければ本物の時計）。
	Sleep func(time.Duration)
}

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
	Missing    string            `json:"missing"`  // 無くなっていたファイルの選び方（restore・delete）
	All        bool              `json:"all"`      // 対象外のファイルをすべて出す
	Together   bool              `json:"together"` // 一緒に消したものをまとめて戻す
}

// operations は、画面から呼べる操作です。端末のコマンドと同じ名前を付けます（AC-0010-18）。
// 下のかたまりは、画面だけが使います（比べ終わるのを待つ・一覧を見せたと返す・ログを開く・選ぶ窓を出す・前の版や違うファイルの中身を見る）。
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
	"pending":              (*Desk).pending,
	"choose":               (*Desk).choose,
	"versions":             (*Desk).versions,
	"restore":              (*Desk).restore,
	"devices":              (*Desk).devices,
	"remove-device":        func(d *Desk, p params) (any, error) { return nil, d.Engine.RemoveOther(p.Name) },
	"leave":                func(d *Desk, p params) (any, error) { return nil, d.Engine.Leave(p.Yes) },
	"setup":                (*Desk).setup,
	"join":                 (*Desk).join,

	"await": (*Desk).await,
	"shown": (*Desk).shown,
	"log":   func(d *Desk, p params) (any, error) { return nil, d.OpenLog() },
	"browse": func(d *Desk, p params) (any, error) {
		if p.Kind == folderKind {
			return d.PickFolder()
		}
		return d.PickFile()
	},
	"pending file": (*Desk).pendingFile,
	"version":      (*Desk).version,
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
	if !ok {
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
	h := healthOf(d.Engine.Health())
	h.Folders = "" // 項目ごとの Notes に、詳しく出す
	m := d.Engine.Membership()
	v := StatusView{Icon: h.Icon(), Title: h.Title(), Reading: h.NoticesOnly, Lines: h.Lines(), Joined: !h.NotJoined && !h.Removed, Removed: h.Removed,
		Device: m.Name, Queue: d.Engine.QueueLength(), LastFull: timeOf(d.Engine.LastFull()), Update: d.update(), Problems: []ProblemView{}, List: []ItemView{}, Troubles: []string{}, Log: d.LogPath}
	if v.Device == "" {
		v.Device, _ = d.Hostname()
	}
	v.Troubles = append(v.Troubles, d.Engine.Troubles()...)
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
	v.Problems = l.Problems
	for _, it := range l.Items {
		if it.State != "removed" {
			v.Items++
			v.List = append(v.List, it)
			if len(it.Locations) > 0 {
				v.Placed++
			}
		}
	}
	v.Pending = len(d.Engine.PendingNames())
	return v, nil
}

func (d *Desk) update() UpdateView {
	if d.Update == nil {
		return UpdateView{}
	}
	return updateOf(d.Update())
}

func (d *Desk) items(p params) (any, error) {
	all := p.All
	items, problems, err := d.Items.List()
	if err != nil {
		return nil, err
	}
	out := ItemsView{Items: []ItemView{}, Problems: []ProblemView{}}
	folders, err := d.Engine.Folders()
	if err != nil {
		return nil, err
	}
	pending, fixable, hints := d.Engine.PendingNames(), map[domain.ItemName]bool{}, map[domain.ItemName]string{}
	for _, p := range problems {
		if p.Fixable() {
			fixable[domain.ItemName(p.Item)], hints[domain.ItemName(p.Item)] = true, string(p.Hint)
		}
	}
	for _, it := range items {
		v := ItemView{Name: domain.ItemName(it.Name), State: string(it.State), Locations: []string{}, Pending: slices.Contains(pending, rapp.ItemName(it.Name)), Fixable: fixable[domain.ItemName(it.Name)],
			Kind: string(it.Kind), Again: string(it.Kind), Hint: hints[domain.ItemName(it.Name)], Excludes: []string{}, Notes: append([]string{}, ssapp.KindNotes(it)...), Waiting: []WaitingPlace{}, Sealed: []string{}, Traits: []string{}, Skipped: []SkippedView{}}
		v.Stopped = string(it.State) == "listed" && len(v.Notes) > 0 // 種類の合わない置き場所は、同期していない（REQ-0011-14）
		if v.State == "removed" && v.Kind == "file" && len(it.KindMismatched) > 0 {
			v.Again = "folder" // 前の版の PC が外すと、種類の印の無い記載になる（REQ-0011-02）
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
		v := ProblemView{Title: p.Title(), File: p.FileName, Item: domain.ItemName(p.Item), Reason: p.Reason, Remedy: ssapp.Remedy(p, true)}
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
		out.Refused = err.Error() // 項目はもう全 PC の一覧に入っている：足せなかったとは言わない
		return out, nil
	}
	out.Warnings = d.warnings(p.Kind, p.Name, p.Path)
	return out, nil
}

// setLocation は、置き場所を指定し、項目が一覧から外されていればそれも返します（外れている間は同期しない）。
func (d *Desk) setLocation(p params) (any, error) {
	ev, err := d.Items.SetLocation(p.Name, p.Path)
	v := ItemView{Name: domain.ItemName(ev.ItemName), State: string(ev.State), Kind: string(ev.Kind)}
	if err == nil {
		v.Warnings = d.warnings(v.Kind, p.Name, p.Path)
	}
	return v, err
}

func (d *Desk) pending(params) (any, error) {
	rep, err := d.Engine.PendingChoices()
	if err != nil {
		return nil, err
	}
	return pendingOf(rep), nil
}

// await は、参加か置き場所の指定の後に、いまの操作に関わる項目を保管庫と比べ終えるまで、30 秒まで待ちます（INV-0307）。
func (d *Desk) await(p params) (any, error) {
	rep, err := d.Engine.AwaitChoices(itemNames(p.Names), d.Sleep)
	if err != nil {
		return nil, err
	}
	out := pendingOf(rep)
	out.Joined = d.Engine.Joined()
	if len(out.Waiting) > 0 {
		out.Later = "比べ終わったら、違いがあればタスクトレイの tomonari の「選ぶのを待っている項目」から選べます"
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
	return nil, d.Engine.Choose(rapp.ItemName(p.Name), rapp.Choice{Shared: p.Shared, Location: p.Location, Token: p.Token, Overwrite: p.Overwrite, Missing: p.Missing})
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
