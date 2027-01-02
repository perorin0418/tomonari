package infrastructure

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
	ssapp "github.com/perorin0418/tomonari/internal/syncset/application"
	ssdomain "github.com/perorin0418/tomonari/internal/syncset/domain"
	ssinfra "github.com/perorin0418/tomonari/internal/syncset/infrastructure"
)

// この中の部品は、受入基準を手元で確かめる試験の場です。複数の PC を、同じ時計・同じ S3/SNS/SQS の差し替えで動かします
// （spec/detail/features.md）。

// EntryDir は、試験の場の PC で項目の記載を置くフォルダーです。
const EntryDir = "/tomonari/entries"

// ExcludeDir は、試験の場の PC で除外の記載を置くフォルダーです。
const ExcludeDir = "/tomonari/excludes"

// TestArgon2 は、試験で使う軽い鍵の作り方です。
func TestArgon2() Argon2Factory { return Argon2Factory{Time: 1, Memory: 1024, Threads: 1} }

// CountingNotifier は、頼まれたデスクトップ通知を数えます。
type CountingNotifier struct {
	mu     sync.Mutex
	Bodies []string
}

// Notify は通知を覚えます。
func (n *CountingNotifier) Notify(title, body string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.Bodies = append(n.Bodies, title+"："+body)
	return nil
}

// Count は通知の回数です。
func (n *CountingNotifier) Count() int { n.mu.Lock(); defer n.mu.Unlock(); return len(n.Bodies) }

// EventLog は、写しが頼んだ通知を覚えます。
type EventLog struct {
	mu         sync.Mutex
	Overwrites []domain.OverwriteNoticeRequested
	Pendings   []domain.PendingChoiceNoticeRequested
	Folders    []domain.FolderNoticeRequested
}

// FolderNoticeRequested は、フォルダーの項目の通知の頼みを覚えます。
func (l *EventLog) FolderNoticeRequested(e domain.FolderNoticeRequested) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.Folders = append(l.Folders, e)
}

// OverwriteNoticeRequested は、上書きの通知の頼みを覚えます。
func (l *EventLog) OverwriteNoticeRequested(e domain.OverwriteNoticeRequested) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.Overwrites = append(l.Overwrites, e)
}

// PendingChoiceNoticeRequested は、選び待ちの通知の頼みを覚えます。
func (l *EventLog) PendingChoiceNoticeRequested(e domain.PendingChoiceNoticeRequested) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.Pendings = append(l.Pendings, e)
}

// World は試験の場です。
type World struct {
	Cloud   *MemoryCloud
	Clock   *FakeClock
	Factory Argon2Factory
	Devices []*Device
	Elapsed time.Duration
}

// NewWorld は試験の場を作ります。
func NewWorld() *World {
	w := &World{Cloud: NewMemoryCloud(), Clock: NewFakeClock(time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)), Factory: TestArgon2()}
	w.Cloud.Clock = w.Clock
	return w
}

// Device は試験の場の 1 台の PC です。
type Device struct {
	Name      string
	Clock     *DeviceClock // この PC の時計（Ahead で進み・遅れを表す）
	FS        *MemoryFS
	Gate      *NetGate
	Trouble   *VaultTrouble
	Engine    *application.Engine
	Keys      *application.KeyService
	Vault     *application.VaultSetup // 保管庫の設定（画面と端末の設定の口）
	Settings  *MemorySettings
	List      *ssapp.Service
	BadNotes  *CountingNotifier
	Events    *EventLog
	Autostart *FakeAutostart
	KeyStore  *MemoryKeyStore
	Stopped   bool // 常駐が止まっている
	Tolerant  bool // 見回りの誤り（読めないファイルなど）があっても続ける。本物の常駐と同じ
	world     *World
}

// NewDevice は、まだ設定していない PC を作ります。
func (w *World) NewDevice(name string) *Device {
	clock := &DeviceClock{Base: w.Clock}
	d := &Device{Name: name, Clock: clock, FS: NewMemoryFS(clock), Gate: &NetGate{}, Trouble: &VaultTrouble{Clock: w.Clock}, BadNotes: &CountingNotifier{}, Events: &EventLog{}, Autostart: &FakeAutostart{}, KeyStore: &MemoryKeyStore{}, world: w}
	vault := MemoryVault{Cloud: w.Cloud, Gate: d.Gate, Trouble: d.Trouble, Clock: clock}
	notices := MemoryNotices{Cloud: w.Cloud, Gate: d.Gate, Trouble: d.Trouble}
	d.List = &ssapp.Service{
		Entries:   ssinfra.DirStore{FS: d.FS, Dir: EntryDir},
		Locations: &ssinfra.MemoryLocations{},
		Notifier:  d.BadNotes,
		Memory:    &ssinfra.MemoryNotified{},
		Excludes: func(itemFile string) ssapp.EntryStore {
			return ssinfra.DirStore{FS: d.FS, Dir: path.Join(ExcludeDir, itemFile)}
		},
		Kinds:    &ssinfra.MemoryKinds{},
		Own:      []string{path.Dir(EntryDir)},
		Platform: ssdomain.Linux, // 試験の置き場所は、どの OS で動かしても / で始まるパス
	}
	d.Keys = &application.KeyService{Vault: vault, Notices: notices, Factory: w.Factory, Store: d.KeyStore}
	d.Engine = &application.Engine{
		Vault: vault, Notices: notices, FS: d.FS, Clock: clock, Store: &application.MemoryStateStore{},
		Events: d.Events, EntryDir: EntryDir, ExcludeDir: ExcludeDir, Autostart: d.Autostart, Every: d.Trouble.Every,
		Mono: w.Clock, // PC の時計（Ahead）を合わせ直しても進み方の変わらない時計
		Items: func() ([]domain.SyncItem, error) {
			items, _, err := d.List.Reload()
			return items, err
		},
		BadEntries: d.List.HasBadEntry,
	}
	d.List.TellUnset(func(name string) error { return d.Engine.PlacesChanged(domain.ItemName(name)) })
	d.Settings = &MemorySettings{Keys: d.Keys}
	d.Vault = &application.VaultSetup{Engine: d.Engine, Opener: d.Settings}
	w.Devices = append(w.Devices, d)
	return d
}

// NewBlankDevice は、まだ設定していない PC で、保管庫の部品を持たずに常駐を動かした様子を作ります（トレイだけが出ている PC）。
func (w *World) NewBlankDevice(name string) *Device {
	d := w.NewDevice(name)
	d.Engine.Vault, d.Engine.Notices, d.Engine.Cipher = nil, nil, nil
	d.Engine.Reconnect = d.Vault.Connect
	return d
}

// Terminal は、d と同じ PC で打つ端末のコマンド（別のプロセス）を表します。PC の中の状態・設定・鍵・ファイルを共にします。
func (w *World) Terminal(d *Device) *Device {
	c := *d
	vault := MemoryVault{Cloud: w.Cloud, Gate: d.Gate, Trouble: d.Trouble, Clock: d.Clock}
	notices := MemoryNotices{Cloud: w.Cloud, Gate: d.Gate, Trouble: d.Trouble}
	c.Engine = &application.Engine{
		Vault: vault, Notices: notices, FS: d.FS, Clock: d.Clock, Store: sharedStore{d.Engine}, Events: d.Events, EntryDir: EntryDir, ExcludeDir: ExcludeDir,
		Autostart: d.Autostart, Items: d.Engine.Items, DaemonRunning: d.Engine.DaemonRunning, HoldForUpdate: d.Engine.HoldForUpdate,
		Mono: d.Engine.Mono,
	}
	if k, err := d.Keys.Load(); err == nil {
		c.Engine.Cipher = k
	}
	c.Vault = &application.VaultSetup{Engine: c.Engine, Opener: d.Settings}
	return &c
}

// sharedStore は、常駐とコマンドが同じ状態のファイルを使うことを表します。
type sharedStore struct{ daemon *application.Engine }

func (s sharedStore) Load() (*application.State, error) { return s.daemon.Store.Load() }

func (s sharedStore) Save(st *application.State) error {
	if err := s.daemon.Store.Save(st); err != nil {
		return err
	}
	return s.daemon.Load() // 常駐は、次に始めるときにファイルが変わったことに気づいて読み直す
}

// Restart は、d の常駐を、PC の中に残したものだけを引き継いで動かし直した PC を返します。
func (w *World) Restart(d *Device) *Device {
	old := d.Engine
	d.Engine = &application.Engine{
		Vault: old.Vault, Notices: old.Notices, Cipher: old.Cipher, FS: old.FS, Clock: old.Clock, Store: old.Store, Events: old.Events,
		Items: old.Items, EntryDir: old.EntryDir, ExcludeDir: old.ExcludeDir, Autostart: old.Autostart, Every: old.Every, Reconnect: old.Reconnect,
		Mono: old.Mono, StatTimeout: old.StatTimeout,
	}
	d.Vault.Engine = d.Engine
	return d
}

// AuthFail は、AWS の認証の失敗を始める・終えます。
func (d *Device) AuthFail(on bool) { d.Gate.Auth.Store(on) }

// TestSettings は、試験の場の保管庫の設定です。
func TestSettings() application.Settings {
	return application.Settings{Bucket: "tomonari-test", Region: "ap-northeast-1"}
}

// MemorySettings は、試験のための、保管庫の設定の置き場所です。
type MemorySettings struct {
	Keys  *application.KeyService
	Saved application.Settings
	Set   bool
	// Profiles は、この PC の AWS の設定にあるプロファイルです（"" は標準の探し方。nil なら、どの名前でも同じ認証情報）。
	Profiles map[string]*FakeProfile
	Opened   []string // 作った接続のプロファイル名
}

// Settings は、残した設定を返します。
func (m *MemorySettings) Settings() (application.Settings, bool, error) { return m.Saved, m.Set, nil }

// Save は、設定を残します。
func (m *MemorySettings) Save(s application.Settings) error { m.Saved, m.Set = s, true; return nil }

// Open は、試験の場の保管庫の部品を返します。
func (m *MemorySettings) Open(s application.Settings) (*application.KeyService, error) {
	m.Opened = append(m.Opened, s.Profile)
	if m.Profiles == nil {
		return m.Keys, nil
	}
	p := m.Profiles[s.Profile]
	if p == nil {
		return nil, fmt.Errorf("AWS のプロファイル「%s」が見つかりません", s.Profile)
	}
	return p.keys(m.Keys), nil
}

// KeysOnly は、鍵を読むだけの部品を返します。
func (m *MemorySettings) KeysOnly(application.Settings) *application.KeyService {
	return &application.KeyService{Factory: m.Keys.Factory, Store: m.Keys.Store}
}

// Setup は合言葉を入れます。
func (d *Device) Setup(pass string) error {
	c, err := d.Keys.Setup(domain.Passphrase(pass))
	if err != nil {
		return err
	}
	d.Engine.Cipher = c
	return nil
}

// Join は PC を加えます。
func (d *Device) Join() error { return d.Engine.Join(d.Name) }

// AddDevice は、合言葉を入れて加えた PC を作ります。
func (w *World) AddDevice(name, pass string) *Device {
	d := w.NewDevice(name)
	if err := d.Setup(pass); err != nil {
		panic(err)
	}
	if err := d.Join(); err != nil {
		panic(err)
	}
	return d
}

// Step は時計を d だけ進め、動いている PC の常駐に見回りをさせます。
// 2 分までは 0.5 秒ずつ、それより長いときは 1 時間ずつ進めます（日数のかかる受入基準のため）。
func (w *World) Step(d time.Duration) {
	inc := 500 * time.Millisecond
	if d > 2*time.Minute {
		inc = time.Hour
	}
	for t := time.Duration(0); t < d; t += inc {
		step := inc
		if d-t < inc {
			step = d - t
		}
		w.Clock.Advance(step)
		w.Elapsed += step
		for _, dev := range w.Devices {
			if dev.Stopped {
				continue
			}
			if err := dev.Engine.Tick(true); err != nil && !dev.Tolerant {
				panic(fmt.Sprintf("%s の見回り：%v", dev.Name, err))
			}
		}
	}
}

// Until は、cond が成り立つまで最長 max だけ進め、かかった時間を返します。
func (w *World) Until(max time.Duration, cond func() bool) (time.Duration, bool) {
	start := w.Elapsed
	for w.Elapsed-start <= max {
		if cond() {
			return w.Elapsed - start, true
		}
		w.Step(500 * time.Millisecond)
	}
	return w.Elapsed - start, cond()
}

// Settle は、しばらく（10 秒）進めます。
func (w *World) Settle() { w.Step(10 * time.Second) }

// Write は、利用者がファイルを書いたことを表します。
func (d *Device) Write(p string, content string) { _ = d.FS.Write(p, []byte(content)) }

// WriteBytes は、利用者がファイルを書いたことを表します。
func (d *Device) WriteBytes(p string, b []byte) { _ = d.FS.Write(p, b) }

// Remove は、利用者がファイルを消したことを表します。
func (d *Device) Remove(p string) { _ = d.FS.Remove(p) }

// Read は、ファイルの中身を返します。
func (d *Device) Read(p string) (string, bool) {
	fi, _ := d.FS.Stat(p)
	if !fi.Exists {
		return "", false
	}
	b, _ := d.FS.Read(p)
	return string(b), true
}

// Has は、ファイルの中身が want と同じかを返します。
func (d *Device) Has(p, want string) bool {
	got, ok := d.Read(p)
	return ok && got == want
}

// HasBytes は、ファイルの中身が want とバイト単位で同じかを返します。
func (d *Device) HasBytes(p string, want []byte) bool {
	fi, _ := d.FS.Stat(p)
	if !fi.Exists {
		return false
	}
	b, _ := d.FS.Read(p)
	return bytes.Equal(b, want)
}

// Missing は、ファイルが無いかを返します。
func (d *Device) Missing(p string) bool {
	fi, _ := d.FS.Stat(p)
	return !fi.Exists
}

// EntryPath は、項目の記載のファイルのパスです。
func EntryPath(file string) string { return path.Join(EntryDir, file) }

// AddItem は項目を足し、置き場所を指定します（置き場所は 0 個でもよい）。
func (d *Device) AddItem(name string, locs ...string) {
	if _, err := d.List.Add(name); err != nil {
		panic(err)
	}
	for _, l := range locs {
		if _, err := d.List.SetLocation(name, l); err != nil {
			panic(err)
		}
	}
}

// SetLocation は置き場所を指定します。
func (d *Device) SetLocation(name, loc string) error {
	_, err := d.List.SetLocation(name, loc)
	return err
}

// ItemState は、この PC の一覧での項目の状態です（無ければ空）。
func (d *Device) ItemState(name string) string {
	items, _, err := d.List.List()
	if err != nil {
		return ""
	}
	for _, it := range items {
		if string(it.Name) == name {
			return string(it.State)
		}
	}
	return ""
}

// Pending は、項目の選び待ちを返します。
func (d *Device) Pending(name string) (application.PendingItem, bool) {
	rep, err := d.Engine.PendingChoices()
	if err != nil {
		panic(err)
	}
	for _, it := range rep.Items {
		if string(it.Name) == name {
			return it, true
		}
	}
	return application.PendingItem{}, false
}

// IsPending は、項目が選び待ちかを返します。
func (d *Device) IsPending(name string) bool { _, ok := d.Pending(name); return ok }

// ChooseLocal は、選び待ちで、手元の置き場所 loc の中身を選びます。
func (d *Device) ChooseLocal(name, loc string) error {
	return d.Engine.Choose(domain.ItemName(name), application.Choice{Location: loc})
}

// ChooseShared は、選び待ちで、共有の中身を選びます。
func (d *Device) ChooseShared(name string) error {
	return d.Engine.Choose(domain.ItemName(name), application.Choice{Shared: true})
}

// PreviewDelete は、消す操作の確かめの口を呼びます。
func (d *Device) PreviewDelete(name string) application.DeletePreview {
	return d.Engine.PreviewDelete(domain.ItemName(name))
}

// DeleteFile は、消す操作の消す口を、確かめの口が返した版の識別 token を添えて呼びます。
func (d *Device) DeleteFile(name, token string) application.DeleteAnswer {
	return d.Engine.DeleteFile(domain.ItemName(name), token)
}

// Delete は、利用者が消す操作をしたことを表します（確かめの文を出して答えたところまで）。確かめの口が断る・消すファイルが無いと
// 答えたときは、消す口を呼ばずにその答えを返します。
func (d *Device) Delete(name string) application.DeleteAnswer {
	p := d.PreviewDelete(name)
	if !p.Ask {
		return application.DeleteAnswer{Kind: p.Kind, Text: p.Text, Refused: p.Refused}
	}
	return d.DeleteFile(name, p.Token)
}

// WriteAt は、更新時刻を決めてファイルを書いたことを表します（古い更新時刻のファイルで置き換えるなど）。
func (d *Device) WriteAt(p, content string, mod time.Time) { _ = d.FS.WriteAt(p, []byte(content), mod) }

// ModTime は、ファイルの更新時刻です。
func (d *Device) ModTime(p string) time.Time { fi, _ := d.FS.Stat(p); return fi.ModTime }

// Overwritten は、この PC で頼んだ上書きの通知のうち、項目 name・種類 kind のものの数です。
func (d *Device) Overwritten(name string, kind domain.OverwriteKind) int {
	d.Events.mu.Lock()
	defer d.Events.mu.Unlock()
	n := 0
	for _, e := range d.Events.Overwrites {
		if string(e.Item) == name && e.Kind == kind {
			n++
		}
	}
	return n
}

// OverwriteNotices は、この PC で頼んだ上書きの通知の総数です。
func (d *Device) OverwriteNotices() int {
	d.Events.mu.Lock()
	defer d.Events.mu.Unlock()
	return len(d.Events.Overwrites)
}

// PendingNotices は、この PC で頼んだ選び待ちの通知の総数です。
func (d *Device) PendingNotices() int {
	d.Events.mu.Lock()
	defer d.Events.mu.Unlock()
	return len(d.Events.Pendings)
}

// Offline・Online はネットを切る・つなぐ。
func (d *Device) Offline() { d.Gate.Offline.Store(true) }

// Online はネットをつなぎます。
func (d *Device) Online() { d.Gate.Offline.Store(false) }

// VaultHasPlain は、保管庫のどこか（名前・中身・タグ）に、平文の s が含まれるかを返します。
func (w *World) VaultHasPlain(s string) bool {
	for k, o := range w.Cloud.Objects() {
		if bytes.Contains([]byte(k), []byte(s)) || bytes.Contains(o.Data, []byte(s)) {
			return true
		}
		for tk, tv := range o.Tags {
			if bytes.Contains([]byte(tk+tv), []byte(s)) {
				return true
			}
		}
	}
	return false
}

// PutSealed は、d の鍵で暗号化した中身を、保管庫の名前 key に条件なしで置きます（ほかの PC が書いた中身・壊れた中身を表す）。
func (w *World) PutSealed(d *Device, key string, plain []byte) error {
	b, err := d.Engine.Cipher.Seal(plain)
	if err != nil {
		return err
	}
	_, err = d.Engine.Vault.Put(key, b, domain.PutOptions{})
	return err
}

// BreakExclude は、保管庫にただ 1 つある除外の記載を、正しく暗号化した、形の誤った中身に置き換えて、記載のファイル名を返します
// （ほかの PC が壊れた記載を届けたことを表す。手元だけを壊しても、保管庫の版で直るため）。
func (w *World) BreakExclude(d *Device) (string, error) {
	for k, o := range w.Cloud.Objects() {
		if !strings.HasPrefix(k, "x/") {
			continue
		}
		plain, err := d.Engine.Cipher.Open(o.Data)
		if err != nil {
			return "", err
		}
		env := map[string]any{}
		if err := json.Unmarshal(plain, &env); err != nil {
			return "", err
		}
		env["c"], env["t"], env["i"] = []byte("壊れた"), w.Clock.Now(), "bad"
		b, err := json.Marshal(env)
		if err != nil {
			return "", err
		}
		return env["q"].(string), w.PutSealed(d, k, b)
	}
	return "", errors.New("保管庫に除外の記載がありません")
}

// AddFolder は、フォルダーの項目を足し、置き場所を指定します（除外は AddFolderWith）。
func (d *Device) AddFolder(name string, locs ...string) { d.AddFolderWith(name, nil, locs...) }

// AddFolderWith は、除外を付けてフォルダーの項目を足し、置き場所を指定します。
func (d *Device) AddFolderWith(name string, excludes []string, locs ...string) {
	if _, err := d.List.AddItem(name, ssdomain.FolderItem, excludes...); err != nil {
		panic(err)
	}
	for _, l := range locs {
		d.FS.Mkdir(l)
		if err := d.SetLocation(name, l); err != nil {
			panic(err)
		}
	}
}

// Folder は、フォルダーの項目の様子です。
func (d *Device) Folder(name string) application.FolderView {
	vs, err := d.Engine.Folders()
	if err != nil {
		panic(err)
	}
	for _, v := range vs {
		if string(v.Name) == name {
			return v
		}
	}
	return application.FolderView{}
}

// PutOldTombstone は、前の tomonari の版（v0.2.0 以前）の PC が置く形の消した印を、保管庫に直接置きます（spec/detail/features.md の
// 「試験の場の作り方」。前の tomonari の版の PC は動かさない）。at は比べる時刻、deletedAt は期限を数える時刻です。before が空で
// なければ、その中身の消す前の版も backupAt の時刻で置きます（maker はその中身を作った PC の名前）。d の鍵で暗号化して、d から置きます。
func (w *World) PutOldTombstone(d *Device, name string, at, deletedAt time.Time, before, maker string, backupAt time.Time) error {
	seal := func(v any) ([]byte, error) {
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		return d.Engine.Cipher.Seal(b)
	}
	tag := func(from time.Time) map[string]string {
		return map[string]string{application.ExpireTagKey: fmt.Sprintf("expire-in-%d", domain.ExpiryTagDays(from, w.Clock.Now()))}
	}
	obj := string(d.Engine.Cipher.ObjectName("config", name))
	if before != "" {
		rec := map[string]any{"k": string(domain.ConfigFile), "n": name, "d": backupAt, "c": []byte(before), "w": string(domain.BeforeDelete), "m": maker}
		data, err := seal(rec)
		if err != nil {
			return err
		}
		key := "b/" + obj + "/" + string(d.Engine.Cipher.ObjectName("backup", fmt.Sprintf("%s|%d|old", name, backupAt.UnixNano())))
		if _, err := d.Engine.Vault.Put(key, data, domain.PutOptions{Tags: tag(backupAt)}); err != nil {
			return err
		}
	}
	env := map[string]any{"k": string(domain.ConfigFile), "n": name, "e": false, "d": deletedAt, "t": at.Truncate(time.Second).UTC(), "m": "old-pc", "i": fmt.Sprintf("old-%d", at.UnixNano())}
	data, err := seal(env)
	if err != nil {
		return err
	}
	_, err = d.Engine.Vault.Put("f/"+obj, data, domain.PutOptions{Tags: tag(deletedAt)})
	return err
}
