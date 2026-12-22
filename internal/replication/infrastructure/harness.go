package infrastructure

import (
	"bytes"
	"fmt"
	"path"
	"sync"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
	ssapp "github.com/perorin0418/tomonari/internal/syncset/application"
	ssinfra "github.com/perorin0418/tomonari/internal/syncset/infrastructure"
)

// この中の部品は、受入基準を手元で確かめる試験の場です。複数の PC を、同じ時計・同じ S3/SNS/SQS の差し替えで動かします
// （spec/detail/features.md）。

// EntryDir は、試験の場の PC で項目の記載を置くフォルダーです。
const EntryDir = "/tomonari/entries"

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

// EventLog は、写しの公開のイベントを覚え、ほかの受け口にも渡します。
type EventLog struct {
	mu       sync.Mutex
	Detected []domain.Conflict
	Resolved []domain.ConflictId
	Withdrew []domain.ConflictId
	Rejected []domain.Conflict
	Forward  domain.Events
}

func (l *EventLog) ConflictDetected(c domain.Conflict) {
	l.mu.Lock()
	l.Detected = append(l.Detected, c)
	l.mu.Unlock()
	if l.Forward != nil {
		l.Forward.ConflictDetected(c)
	}
}
func (l *EventLog) ConflictResolved(id domain.ConflictId) {
	l.mu.Lock()
	l.Resolved = append(l.Resolved, id)
	l.mu.Unlock()
	if l.Forward != nil {
		l.Forward.ConflictResolved(id)
	}
}
func (l *EventLog) ConflictWithdrawn(id domain.ConflictId) {
	l.mu.Lock()
	l.Withdrew = append(l.Withdrew, id)
	l.mu.Unlock()
	if l.Forward != nil {
		l.Forward.ConflictWithdrawn(id)
	}
}
func (l *EventLog) ResolutionRejected(c domain.Conflict) {
	l.mu.Lock()
	l.Rejected = append(l.Rejected, c)
	l.mu.Unlock()
	if l.Forward != nil {
		l.Forward.ResolutionRejected(c)
	}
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
	return &World{Cloud: NewMemoryCloud(), Clock: NewFakeClock(time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)), Factory: TestArgon2()}
}

// Device は試験の場の 1 台の PC です。
type Device struct {
	Name      string
	FS        *MemoryFS
	Gate      *NetGate
	Trouble   *VaultTrouble
	Engine    *application.Engine
	Keys      *application.KeyService
	List      *ssapp.Service
	BadNotes  *CountingNotifier
	Events    *EventLog
	Autostart *FakeAutostart
	KeyStore  *MemoryKeyStore
	Stopped   bool // 常駐が止まっている
	world     *World
}

// NewDevice は、まだ設定していない PC を作ります。
func (w *World) NewDevice(name string) *Device {
	d := &Device{Name: name, FS: NewMemoryFS(w.Clock), Gate: &NetGate{}, Trouble: &VaultTrouble{Clock: w.Clock}, BadNotes: &CountingNotifier{}, Events: &EventLog{}, Autostart: &FakeAutostart{}, KeyStore: &MemoryKeyStore{}, world: w}
	vault := MemoryVault{Cloud: w.Cloud, Gate: d.Gate, Trouble: d.Trouble}
	notices := MemoryNotices{Cloud: w.Cloud, Gate: d.Gate, Trouble: d.Trouble}
	d.List = &ssapp.Service{
		Entries:   ssinfra.DirStore{FS: d.FS, Dir: EntryDir},
		Locations: &ssinfra.MemoryLocations{},
		Notifier:  d.BadNotes,
		Memory:    &ssinfra.MemoryNotified{},
	}
	d.Keys = &application.KeyService{Vault: vault, Notices: notices, Factory: w.Factory, Store: d.KeyStore}
	d.Engine = &application.Engine{
		Vault: vault, Notices: notices, FS: d.FS, Clock: w.Clock, Store: &application.MemoryStateStore{},
		Events: d.Events, EntryDir: EntryDir, Autostart: d.Autostart, Every: d.Trouble.Every,
		Items: func() ([]domain.SyncItem, error) {
			items, _, err := d.List.Reload()
			return items, err
		},
	}
	w.Devices = append(w.Devices, d)
	return d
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
			if err := dev.Engine.Tick(true); err != nil {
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

// Stopped は、項目のぶつかりで止まっているかを返します。
func (d *Device) IsStopped(name string) bool {
	for _, c := range d.Engine.Conflicts() {
		if string(c.Item) == name {
			return true
		}
	}
	return false
}

// Conflict は、項目のぶつかりを返します。
func (d *Device) Conflict(name string, kind domain.Kind) (domain.Conflict, bool) {
	for _, c := range d.Engine.Conflicts() {
		if string(c.Item) == name && c.Kind == kind {
			return c, true
		}
	}
	return domain.Conflict{}, false
}

// SeenOf は、ぶつかりの版の識別を並べます（選んだ結果に添える）。
func SeenOf(c domain.Conflict) []string {
	var ids []string
	for _, v := range c.Versions {
		ids = append(ids, v.ID)
	}
	return ids
}

// VersionAt は、ぶつかりの中の、置き場所 place の版を返します。
func VersionAt(c domain.Conflict, place string) (domain.FileVersion, bool) {
	for _, v := range c.Versions {
		if v.Place == place {
			return v, true
		}
	}
	return domain.FileVersion{}, false
}

// Offline・Online はネットを切る・つなぐ。
func (d *Device) Offline() { d.Gate.Offline = true }

// Online はネットをつなぎます。
func (d *Device) Online() { d.Gate.Offline = false }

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

// ResolveEmpty は、中身の無い選んだ結果を渡します（停止のあいだ断られることを確かめる）。
func (d *Device) ResolveEmpty() error { return d.Engine.Resolve(domain.Resolution{}) }

// PutSealed は、d の鍵で暗号化した中身を、保管庫の名前 key に条件なしで置きます（ほかの PC が書いた中身・壊れた中身を表す）。
func (w *World) PutSealed(d *Device, key string, plain []byte) error {
	b, err := d.Engine.Cipher.Seal(plain)
	if err != nil {
		return err
	}
	_, err = d.Engine.Vault.Put(key, b, domain.PutOptions{})
	return err
}
