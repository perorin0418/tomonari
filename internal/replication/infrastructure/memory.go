package infrastructure

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// この中の部品は、手元の試験のための差し替えです（spec/detail/features.md の「受入基準の検査のしかた」）。
// 2 台の PC を、1 つの試験の場で同じ時計を使う 2 つの常駐で表します。

// FakeClock は進められる時計です。
type FakeClock struct {
	mu sync.Mutex
	t  time.Time
}

// NewFakeClock は時計を作ります。
func NewFakeClock(t time.Time) *FakeClock { return &FakeClock{t: t} }

// Now は今の時刻です。
func (c *FakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }

// Advance は時計を進めます。
func (c *FakeClock) Advance(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

// DeviceClock は、共有の時計から Ahead だけ進んだ（遅れた）、1 台の PC の時計です。
type DeviceClock struct {
	Base  *FakeClock
	Ahead time.Duration
}

// Now は、この PC の時計が示す時刻です。
func (c *DeviceClock) Now() time.Time { return c.Base.Now().Add(c.Ahead) }

// NetGate は、PC ごとのネットのつながりです。
type NetGate struct {
	Offline atomic.Bool
	// Hang は、応答が返らない形で切れていることです。呼び出しは、時間の上限まで待ってから誤りになります。
	Hang atomic.Bool
	// Auth は、AWS の認証に失敗することです。
	Auth atomic.Bool
}

// err は、つながっていないときの誤りです。
func (g *NetGate) err() error {
	if g.Auth.Load() {
		return fmt.Errorf("%w：%w", domain.ErrOffline, domain.ErrAuth)
	}
	return domain.ErrOffline
}

// off は、つながっていないかを返します。応答が返らないときは、limit だけ時計を進めます。
func (g *NetGate) off(c *FakeClock, limit time.Duration) bool {
	if g == nil {
		return false
	}
	if g.Hang.Load() {
		c.Advance(limit)
		return true
	}
	return g.Offline.Load() || g.Auth.Load()
}

// MemoryCloud は、試験の場の S3・SNS・SQS です（全 PC で共有）。
type MemoryCloud struct {
	mu            sync.Mutex
	Clock         *FakeClock // 保管庫の時計
	objects       map[string]domain.VaultObject
	seq           int
	Rules         map[string]int
	TopicCount    int
	Notifications []string // バケットの知らせの設定（名前）
	queues        map[string][]string
	subs          map[string]string // 購読 → キュー
	Muted         map[string]bool   // 知らせが届かないキュー（SQS の知らせの欠けを表す）
	Writes        int               // 書き込みの回数（中身が増えた・変わったかを見る）
	Ops           []string          // 書き込みとキューの削除の順（"put:<名前>"・"delete-queue:<キュー>"）
}

// NewMemoryCloud は空のバケットを作ります。
func NewMemoryCloud() *MemoryCloud {
	return &MemoryCloud{objects: map[string]domain.VaultObject{}, queues: map[string][]string{}, subs: map[string]string{}, Rules: map[string]int{}}
}

// NotificationName は、tomonari のバケットの知らせの設定の名前です。
const NotificationName = "tomonari-changes"

func (c *MemoryCloud) publish(key string) {
	if c.TopicCount == 0 || !contains(c.Notifications, NotificationName) {
		return
	}
	if !slices.ContainsFunc(watchedPrefixes, func(w watchedPrefix) bool { return strings.HasPrefix(key, w.prefix) }) {
		return
	}
	for _, q := range c.subs {
		if _, ok := c.queues[q]; ok && !c.Muted[q] {
			c.queues[q] = append(c.queues[q], key)
		}
	}
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// Objects は、保管庫のすべての中身を返します（試験で平文を探すため）。
func (c *MemoryCloud) Objects() map[string]domain.VaultObject {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string]domain.VaultObject{}
	for k, v := range c.objects {
		out[k] = v
	}
	return out
}

// QueueNames は、今あるキューの名前を返します。
func (c *MemoryCloud) QueueNames() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for q := range c.queues {
		out = append(out, q)
	}
	sort.Strings(out)
	return out
}

// SubscriptionCount は、購読の数を返します。
func (c *MemoryCloud) SubscriptionCount() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.subs) }

// DeleteQueueOutside は、AWS の側でキューを消したことを表します（AC-0006-17）。
func (c *MemoryCloud) DeleteQueueOutside(q string) { c.mu.Lock(); delete(c.queues, q); c.mu.Unlock() }

// MemoryVault は、PC ごとのネットのつながりを通して MemoryCloud の S3 を使います。
type MemoryVault struct {
	Cloud   *MemoryCloud
	Gate    *NetGate
	Trouble *VaultTrouble
	Clock   domain.Clock // この PC の時計

	ctx context.Context
}

// ClockSkew は、この PC の時計が保管庫の時計よりどれだけ進んでいるかです。
func (v MemoryVault) ClockSkew() (time.Duration, bool) {
	if v.Gate != nil && (v.Gate.Offline.Load() || v.Gate.Hang.Load() || v.Gate.Auth.Load()) || v.Clock == nil || v.Cloud.Clock == nil {
		return 0, false
	}
	return v.Clock.Now().Sub(v.Cloud.Clock.Now()), true
}

// VaultTrouble は、保管庫につながるのに起きる困りごとです（印だけ読み出せない・送りが長引く）。
// 時計を進めるのは長引く送りの側で、1 秒ごとにやり取りの見張りを 1 回ずつ動かすので、結果は PC の速さによりません。
type VaultTrouble struct {
	Clock      *FakeClock
	MarkErr    error                       // 印の読み取りの誤り（権限が無いなど）
	MarkHang   bool                        // 印の読み取りだけが応答しない（5 秒で打ち切られる）
	SendTime   time.Duration               // 設定ファイルを送り終えるまでの長さ
	OnSend     func(elapsed time.Duration) // 送っている間、1 秒ごとに呼ぶ
	Cuts       int                         // 打ち切られた送りの数
	MarkGets   int                         // 印を読もうとした回数
	MarkOKAt   time.Time                   // 最後に印を読み出せた時刻
	SendOnly   string                      // 長引かせる送りの名前の頭（空なら設定ファイルの f/）
	NoticeTime time.Duration               // 知らせの設定（SNS）の応答までの長さ
	OnMarkRead func()                      // 印を読み出せたときに呼ぶ
	GetErr     func(key string) error      // 読み取りの誤り
	ReplyErr   func(key string) error      // 書けたのに、応答だけが誤りになる（途切れる・自動で送り直して条件に外れる）
	NoticeErr  func(op string) error       // 知らせの呼び出しの誤り（"subscribe" など）
	DeleteErr  func(key string) error      // 消すときの誤り
	PutErr     func(key string) error      // 送りの誤り（送る前に見る。nil なら送る）
	AfterPut   func(key string)            // 書けた直後に呼ぶ（応答を返す前。その間に起きることを表す）
	// Hang は、その名前の読み書きの返事が返らないことです。呼び出しに付いた期限（無ければ 30 秒）だけ試験の時計を進めて、
	// 応答が無い誤りを返します。
	Hang func(key string) bool
	// Latency は、1 回の読み書きにかかる長さです（op は "get"・"put"）。過ぎる間、1 秒ごとに OnWait を呼びます。
	Latency func(op, key string) time.Duration
	OnWait  func(op, key string, elapsed time.Duration)
	waiting bool

	tick chan time.Time
}

// Every は、やり取りの見張りの間隔を、本物の時計の代わりに刻みます。
func (t *VaultTrouble) Every(time.Duration) (<-chan time.Time, func()) {
	t.tick = make(chan time.Time)
	return t.tick, func() {}
}

// Tick は、やり取りの見張りを 1 回動かします。見張りがいなければ、何もしません。
func (t *VaultTrouble) Tick() {
	select {
	case t.tick <- t.Clock.Now():
	case <-time.After(20 * time.Millisecond):
	}
}

func (t *VaultTrouble) getMark() error {
	t.MarkGets++
	if t.MarkHang {
		t.Clock.Advance(5 * time.Second)
		return fmt.Errorf("%w（%w）", domain.ErrOffline, domain.ErrNoAnswer)
	}
	if t.MarkErr == nil {
		t.MarkOKAt = t.Clock.Now()
		if t.OnMarkRead != nil {
			defer t.OnMarkRead()
		}
	}
	return t.MarkErr
}

// hang は、返事が返らない呼び出しを表します。ctx の期限（本物の時計で残っている長さ）だけ、試験の時計を進めます。
func (t *VaultTrouble) hang(ctx context.Context, key string) error {
	if t.Hang == nil || !t.Hang(key) {
		return nil
	}
	wait := 30 * time.Second
	if ctx != nil {
		if dl, ok := ctx.Deadline(); ok {
			wait = time.Until(dl).Round(time.Second)
		}
	}
	t.Clock.Advance(wait)
	return fmt.Errorf("%w（%w）", domain.ErrOffline, domain.ErrNoAnswer)
}

// send は、送り終えるまで時計を進めます。途中で打ち切られたら、その誤りを返します。
func (t *VaultTrouble) send(ctx context.Context) error {
	return t.wait(ctx, func() time.Duration { return t.SendTime })
}

func (t *VaultTrouble) wait(ctx context.Context, length func() time.Duration) error {
	if ctx == nil {
		return nil
	}
	for start := t.Clock.Now(); t.Clock.Now().Sub(start) < length(); {
		t.Clock.Advance(time.Second)
		if t.OnSend != nil {
			t.OnSend(t.Clock.Now().Sub(start))
		}
		for i := 0; i < 2; i++ { // 2 回目が受け取られたら、1 回目の見張りは終わっている
			select {
			case t.tick <- t.Clock.Now():
			case <-ctx.Done():
				t.Cuts++
				return ctx.Err()
			}
		}
	}
	return nil
}

// slow は、1 回の読み書きにかかる時間だけ時計を進めます。待っている間に OnWait の中で起きたやり取りは、時間を取りません。
func (t *VaultTrouble) slow(ctx context.Context, op, key string) error {
	if t == nil || t.Latency == nil || t.waiting {
		return nil
	}
	t.waiting = true
	defer func() { t.waiting = false }()
	for start, d := t.Clock.Now(), t.Latency(op, key); ; {
		left := d - t.Clock.Now().Sub(start)
		if left <= 0 {
			return nil
		}
		t.Clock.Advance(min(left, time.Second))
		if t.OnWait != nil {
			t.OnWait(op, key, t.Clock.Now().Sub(start))
		}
		if ctx != nil && ctx.Err() != nil {
			t.Cuts++
			return fmt.Errorf("%w：%v", domain.ErrOffline, ctx.Err())
		}
	}
}

func (t *VaultTrouble) sendPrefix() string {
	if t.SendOnly != "" {
		return t.SendOnly
	}
	return "f/"
}

// WithContext は、ctx が終わると呼び出しをやめる保管庫を返します。
func (v MemoryVault) WithContext(ctx context.Context) domain.Vault {
	v.ctx = ctx
	return v
}

func (v MemoryVault) off() bool { return v.Gate.off(v.Cloud.Clock, callTimeout) }

// Get は中身を読みます。
func (v MemoryVault) Get(key string) (domain.VaultObject, error) {
	if v.Gate != nil && v.Gate.Hang.Load() && strings.HasPrefix(key, "u/") {
		v.Cloud.Clock.Advance(5 * time.Second) // 印の読み取りは、短く打ち切る
		return domain.VaultObject{}, fmt.Errorf("%w（%w）", domain.ErrOffline, domain.ErrNoAnswer)
	}
	if v.off() {
		return domain.VaultObject{}, v.Gate.err()
	}
	if v.Trouble != nil && strings.HasPrefix(key, "u/") {
		if err := v.Trouble.getMark(); err != nil {
			return domain.VaultObject{}, err
		}
	}
	if v.Trouble != nil {
		if err := v.Trouble.hang(v.ctx, key); err != nil {
			return domain.VaultObject{}, err
		}
	}
	if v.Trouble != nil && v.Trouble.GetErr != nil {
		if err := v.Trouble.GetErr(key); err != nil {
			return domain.VaultObject{}, err
		}
	}
	if err := v.Trouble.slow(v.ctx, "get", key); err != nil {
		return domain.VaultObject{}, err
	}
	c := v.Cloud
	c.mu.Lock()
	defer c.mu.Unlock()
	o, ok := c.objects[key]
	if !ok {
		return domain.VaultObject{}, domain.ErrNotFound
	}
	o.Data = append([]byte(nil), o.Data...)
	return o, nil
}

// Put は、条件付きで中身を書きます。
func (v MemoryVault) Put(key string, data []byte, opt domain.PutOptions) (string, error) {
	if v.off() {
		return "", v.Gate.err()
	}
	if v.Trouble != nil {
		if err := v.Trouble.hang(v.ctx, key); err != nil {
			return "", err
		}
	}
	if v.Trouble != nil && v.Trouble.PutErr != nil {
		if err := v.Trouble.PutErr(key); err != nil {
			return "", err
		}
	}
	if v.Trouble != nil && strings.HasPrefix(key, v.Trouble.sendPrefix()) {
		if err := v.Trouble.send(v.ctx); err != nil {
			return "", err
		}
	}
	if err := v.Trouble.slow(v.ctx, "put", key); err != nil {
		return "", err
	}
	c := v.Cloud
	c.mu.Lock()
	defer c.mu.Unlock()
	cur, ok := c.objects[key]
	if opt.IfNoneMatch && ok {
		return "", domain.ErrPrecondition
	}
	if opt.IfMatch != "" && (!ok || cur.Version != opt.IfMatch) {
		return "", domain.ErrPrecondition
	}
	c.seq++
	ver := fmt.Sprintf("v%d", c.seq)
	tags := map[string]string{}
	for k, t := range opt.Tags {
		tags[k] = t
	}
	o := domain.VaultObject{Key: key, Version: ver, Data: append([]byte(nil), data...), Tags: tags}
	if c.Clock != nil {
		o.ModTime = c.Clock.Now()
	}
	c.objects[key] = o
	c.Writes++
	c.Ops = append(c.Ops, "put:"+key)
	c.publish(key)
	if v.Trouble != nil && v.Trouble.AfterPut != nil {
		c.mu.Unlock()
		v.Trouble.AfterPut(key)
		c.mu.Lock()
	}
	if v.Trouble != nil && v.Trouble.ReplyErr != nil {
		if err := v.Trouble.ReplyErr(key); err != nil {
			return "", err
		}
	}
	return ver, nil
}

// Delete は中身を消します。
func (v MemoryVault) Delete(key string) error { return v.DeleteIf(key, "") }

// DeleteIf は、中身がこの版のときだけ消します（版が空なら、いつでも消す）。
func (v MemoryVault) DeleteIf(key, version string) error {
	if v.off() {
		return v.Gate.err()
	}
	if v.Trouble != nil && v.Trouble.DeleteErr != nil {
		if err := v.Trouble.DeleteErr(key); err != nil {
			return err
		}
	}
	c := v.Cloud
	c.mu.Lock()
	defer c.mu.Unlock()
	if cur, ok := c.objects[key]; ok {
		if version != "" && cur.Version != version {
			return domain.ErrPrecondition
		}
		delete(c.objects, key)
		c.Writes++
		c.publish(key)
	}
	return nil
}

// List は、接頭辞で中身の名前を並べます。
func (v MemoryVault) List(prefix string) ([]string, error) {
	m, err := v.ListVersions(prefix)
	if err != nil {
		return nil, err
	}
	return slices.Sorted(maps.Keys(m)), nil
}

// ListVersions は、接頭辞で並べて、名前ごとの版の識別を返します。
func (v MemoryVault) ListVersions(prefix string) (map[string]string, error) {
	if v.off() {
		return nil, v.Gate.err()
	}
	if v.Trouble != nil && v.Trouble.GetErr != nil && strings.HasPrefix(prefix, "x/") {
		if err := v.Trouble.GetErr(prefix); err != nil {
			return nil, err
		}
	}
	c := v.Cloud
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string]string{}
	for k, o := range c.objects {
		if strings.HasPrefix(k, prefix) {
			out[k] = o.Version
		}
	}
	return out, nil
}

// EnsureExpiryRules は、期限切れの設定を足します。
func (v MemoryVault) EnsureExpiryRules(rules map[string]int) error {
	if v.off() {
		return v.Gate.err()
	}
	c := v.Cloud
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, n := range rules {
		c.Rules[k] = n
	}
	return nil
}

// MemoryNotices は、PC ごとのネットのつながりを通して MemoryCloud の SNS・SQS を使います。
type MemoryNotices struct {
	Cloud   *MemoryCloud
	Gate    *NetGate
	Trouble *VaultTrouble

	ctx context.Context
}

// WithContext は、ctx が終わると呼び出しをやめる知らせを返します。
func (n MemoryNotices) WithContext(ctx context.Context) domain.Notices {
	n.ctx = ctx
	return n
}

func (n MemoryNotices) off() bool { return n.Gate.off(n.Cloud.Clock, callTimeout) }

// EnsureTopicAndBucketNotification は、トピックとバケットの知らせの設定を、無ければ作ります。
func (n MemoryNotices) EnsureTopicAndBucketNotification() error {
	if n.off() {
		return n.Gate.err()
	}
	if n.Trouble != nil {
		if err := n.Trouble.wait(n.ctx, func() time.Duration { return n.Trouble.NoticeTime }); err != nil {
			return err
		}
	}
	c := n.Cloud
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.TopicCount == 0 {
		c.TopicCount = 1
	}
	if !contains(c.Notifications, NotificationName) {
		c.Notifications = append(c.Notifications, NotificationName) // ほかの設定は残す
	}
	return nil
}

// CreateQueue はキューを作ります。
func (n MemoryNotices) CreateQueue(name string) (string, error) {
	if n.off() {
		return "", n.Gate.err()
	}
	c := n.Cloud
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.queues[name]; !ok {
		c.queues[name] = nil
	}
	return name, nil
}

// SameAccount は、いつも同じ AWS アカウントです（別のアカウントは FakeProfile で表す）。
func (n MemoryNotices) SameAccount(string) (bool, error) {
	if n.off() {
		return false, n.Gate.err()
	}
	return true, nil
}

// DeleteQueue はキューを消します。
func (n MemoryNotices) DeleteQueue(q string) error {
	if n.off() {
		return n.Gate.err()
	}
	c := n.Cloud
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.queues, q)
	c.Ops = append(c.Ops, "delete-queue:"+q)
	return nil
}

// Subscribe は、キューをトピックに購読させます。
func (n MemoryNotices) Subscribe(q string) (string, error) {
	if n.off() {
		return "", n.Gate.err()
	}
	if n.Trouble != nil && n.Trouble.NoticeErr != nil {
		if err := n.Trouble.NoticeErr("subscribe"); err != nil {
			return "", err
		}
	}
	c := n.Cloud
	c.mu.Lock()
	defer c.mu.Unlock()
	sub := "sub-" + q
	c.subs[sub] = q
	return sub, nil
}

// Unsubscribe は購読をやめます。
func (n MemoryNotices) Unsubscribe(sub string) error {
	if n.off() {
		return n.Gate.err()
	}
	c := n.Cloud
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.subs, sub)
	return nil
}

// Receive は、キューに届いた知らせを読みます（待たない）。
func (n MemoryNotices) Receive(q string, _ time.Duration) ([]string, error) {
	if n.off() {
		return nil, n.Gate.err()
	}
	c := n.Cloud
	c.mu.Lock()
	defer c.mu.Unlock()
	msgs, ok := c.queues[q]
	if !ok {
		return nil, domain.ErrQueueMissing
	}
	c.queues[q] = nil
	return msgs, nil
}

// QueueExists は、キューがあるかを返します。
func (n MemoryNotices) QueueExists(q string) (bool, error) {
	if n.off() {
		return false, n.Gate.err()
	}
	c := n.Cloud
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.queues[q]
	return ok, nil
}

// MemoryFS は、試験の場の 1 台の PC のファイルです（更新時刻は時計から取る）。
// フォルダー・マウントの表・ファイルの識別を持ち、ほかのプログラムの割り込みと、書き込みの途中の失敗を表せます
// （spec/detail/features.md の「試験の場の作り方」）。フォルダーの項目の試験で使う様子は memTree が持ちます。
type MemoryFS struct {
	ListErr func(dir string) error // フォルダーを開くときの誤り
	mu      sync.Mutex
	Clock   domain.Clock
	files   map[string]memFile // パス → いま見えているファイル
	made    map[string]bool    // 設定ファイルを書くときに作ったフォルダー（memTree の dirs とは別に持ち、フォルダーの項目の並べ方を変えない）
	// mounts は、付いているマウント（マウント先 → ファイルシステムの種類）です。/ は ext4 で、いつも付いています。
	mounts map[string]string
	// hidden は、外したマウントの中身です（付け直すと、また見えます）。shadow は、マウントを付けたことで隠れた、下の中身です。
	hidden, shadow map[string]memLayer
	ino            uint64
	// FailWrite は、書けない置き場所です（試験で、書き込みの失敗を表す）。
	FailWrite map[string]bool
	// FailRead は、読めないファイルです（権限が無い、ファイルでない）。
	FailRead map[string]bool
	// FailStat は、様子も見られないファイルです（親フォルダーの権限が無い）。
	FailStat map[string]bool
	// FailMkdir は、作れないフォルダー（とその下）です（Windows でドライブを外した）。
	FailMkdir map[string]bool
	// PartialWrite は、その置き場所への書き込みが、指定のバイト数を書いたところで失敗することです（空き不足）。
	PartialWrite map[string]int
	// NoMounts は、マウントを見分けない PC です（Windows）。
	NoMounts bool
	// NoLink は、ハードリンクが使えない（EPERM など）ので、無いときだけ作る形で開いて書くことです。
	NoLink bool
	// BeforeLink は、無いときだけ置く書き方で、名前を付ける直前に呼びます（ほかのプログラムの割り込みを表す）。
	BeforeLink func(p string)
	// BeforeCleanup は、無いときだけ作る形で書いて途中で失敗し、書きかけを片付ける直前に呼びます。
	BeforeCleanup func(p string)
	hang          map[string]chan struct{}

	memTree
}

type memFile struct {
	data []byte
	mod  time.Time
	exec bool
	ino  uint64 // ファイルの識別（作り直すと変わる）
}

// memLayer は、マウント 1 つの下にある、見えていない中身です。
type memLayer struct {
	files map[string]memFile
	dirs  map[string]bool // memTree の dirs の分
	made  map[string]bool
}

// NewMemoryFS はファイルの場を作ります。
func NewMemoryFS(clock domain.Clock) *MemoryFS {
	return &MemoryFS{Clock: clock, files: map[string]memFile{}, made: map[string]bool{}, mounts: map[string]string{"/": "ext4"},
		hidden: map[string]memLayer{}, shadow: map[string]memLayer{}, memTree: newMemTree()}
}

// mountOf は、パスを含む、付いているマウントのマウント先です（いちばん長く一致するもの）。
func (f *MemoryFS) mountOf(p string) string {
	best := "/"
	for mp := range f.mounts {
		if (p == mp || strings.HasPrefix(p, strings.TrimSuffix(mp, "/")+"/")) && len(mp) > len(best) {
			best = mp
		}
	}
	return best
}

func (f *MemoryFS) dirExists(d string) bool {
	d = path.Clean(d)
	if d == "/" || d == "." {
		return true
	}
	if _, ok := f.mounts[d]; ok {
		return true
	}
	return f.made[d] || f.isDir(d)
}

func (f *MemoryFS) mkdirAll(d string) error {
	d = path.Clean(d)
	if f.dirExists(d) {
		return nil
	}
	if err := f.mkdirAll(path.Dir(d)); err != nil {
		return err
	}
	for bad := range f.FailMkdir {
		if d == bad || strings.HasPrefix(d, bad+"/") {
			return fmt.Errorf("フォルダー %s を作れません（ドライブがありません）", d)
		}
	}
	f.made[d] = true
	return nil
}

func (f *MemoryFS) put(p string, b []byte, mod time.Time, ino uint64) {
	if ino == 0 {
		f.ino++
		ino = f.ino
	}
	f.files[p] = memFile{data: append([]byte(nil), b...), mod: mod, exec: f.files[p].exec, ino: ino}
}

// take は、point の下（point 自身は含まない）の、いま見えている中身を取り出します。
func (f *MemoryFS) take(point string) memLayer {
	in := func(p string) bool { return strings.HasPrefix(p, strings.TrimSuffix(point, "/")+"/") }
	l := memLayer{files: map[string]memFile{}, dirs: map[string]bool{}, made: map[string]bool{}}
	for p, m := range f.files {
		if in(p) {
			l.files[p] = m
			delete(f.files, p)
		}
	}
	for p := range f.dirs {
		if in(p) {
			l.dirs[p] = true
			delete(f.dirs, p)
		}
	}
	for p := range f.made {
		if in(p) {
			l.made[p] = true
			delete(f.made, p)
		}
	}
	return l
}

// restore は、取り出しておいた中身を、また見えるようにします。
func (f *MemoryFS) restore(l memLayer) {
	for p, m := range l.files {
		f.files[p] = m
	}
	for p := range l.dirs {
		f.dirs[p] = true
	}
	for p := range l.made {
		f.made[p] = true
	}
}

// Stat はファイルの様子を返します。
func (f *MemoryFS) Stat(p string) (domain.LocalFile, error) {
	f.mu.Lock()
	h := f.hang[p]
	f.mu.Unlock()
	if h != nil {
		<-h // 返らない（止まったネットワークのマウント）
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.FailStat[p] {
		return domain.LocalFile{}, fmt.Errorf("%s を見られません（権限がありません）", p)
	}
	m, ok := f.files[p]
	if !ok {
		return domain.LocalFile{}, nil
	}
	return domain.LocalFile{Exists: true, Size: int64(len(m.data)), ModTime: m.mod}, nil
}

// HangStat は、p の様子を問い合わせても返らないようにします。返す関数で元に戻します。
func (f *MemoryFS) HangStat(p string) (release func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.hang == nil {
		f.hang = map[string]chan struct{}{}
	}
	ch := make(chan struct{})
	f.hang[p] = ch
	var once sync.Once
	return func() {
		once.Do(func() {
			f.mu.Lock()
			delete(f.hang, p)
			f.mu.Unlock()
			close(ch)
		})
	}
}

// MountOf は、設定ファイルのフォルダー（無ければ、いちばん近くにある上のフォルダー）を含むマウントを返します。
func (f *MemoryFS) MountOf(p string) (domain.MountRecord, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.NoMounts {
		return domain.MountRecord{}, false, nil
	}
	d := path.Dir(path.Clean(p))
	for !f.dirExists(d) {
		d = path.Dir(d)
	}
	mp := f.mountOf(d)
	return domain.MountRecord{Point: mp, Type: f.mounts[mp]}, true, nil
}

// Mount は、マウント先にファイルシステムを付けます（前にそこに付いていたファイルが、また見えます）。
func (f *MemoryFS) Mount(point, typ string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	point = path.Clean(point)
	if err := f.mkdirAll(point); err != nil {
		panic(err)
	}
	if _, ok := f.mounts[point]; !ok {
		f.shadow[point] = f.take(point)
		f.restore(f.hidden[point])
		delete(f.hidden, point)
	}
	f.mounts[point] = typ
}

// Unmount は、マウントを外します（その下のファイルとフォルダーは見えなくなります）。
func (f *MemoryFS) Unmount(point string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	point = path.Clean(point)
	if _, ok := f.mounts[point]; !ok || point == "/" {
		return
	}
	f.hidden[point] = f.take(point)
	f.restore(f.shadow[point])
	delete(f.shadow, point)
	delete(f.mounts, point)
}

// DirExists は、フォルダーがあるかを返します。
func (f *MemoryFS) DirExists(d string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dirExists(d)
}

// Read は中身を読みます。
func (f *MemoryFS) Read(p string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.FailRead[p] {
		return nil, fmt.Errorf("%s を読めません（権限がありません）", p)
	}
	m, ok := f.files[p]
	if !ok {
		return nil, fmt.Errorf("%s がありません", p)
	}
	return append([]byte(nil), m.data...), nil
}

// Write は、利用者がいま書いたことを表します（更新時刻は、この PC の時計）。
func (f *MemoryFS) Write(p string, b []byte) error { return f.WriteAt(p, b, f.Clock.Now()) }

// Rewrite は、更新時刻を変えずに中身を書きます。
func (f *MemoryFS) Rewrite(p string, b []byte) error {
	fi, err := f.Stat(p)
	if err != nil {
		return err
	}
	return f.WriteAt(p, b, fi.ModTime)
}

// WriteAt は、更新時刻を決めて中身を書きます。フォルダーが無ければ作ります。
func (f *MemoryFS) WriteAt(p string, b []byte, mod time.Time) error {
	if mod.IsZero() {
		mod = f.Clock.Now()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.FailWrite[p] {
		return fmt.Errorf("%s に書けません（権限がありません）", p)
	}
	if err := f.mkdirAll(path.Dir(p)); err != nil {
		return err
	}
	f.put(p, b, mod, 0)
	return nil
}

// CreateNew は、同じ名前のファイルが無いときだけ置きます（OSFS と同じ手順：別名で書いてから名前を付ける。
// NoLink なら、無いときだけ作る形で開いて書く）。
func (f *MemoryFS) CreateNew(p string, b []byte, mod time.Time) error {
	if mod.IsZero() {
		mod = f.Clock.Now()
	}
	f.mu.Lock()
	if f.FailWrite[p] {
		f.mu.Unlock()
		return fmt.Errorf("%s に書けません（権限がありません）", p)
	}
	if err := f.mkdirAll(path.Dir(p)); err != nil {
		f.mu.Unlock()
		return err
	}
	n, partial := f.PartialWrite[p]
	if f.NoLink {
		if _, ok := f.files[p]; ok {
			f.mu.Unlock()
			return domain.ErrExists
		}
		if !partial {
			f.put(p, b, mod, 0)
			f.mu.Unlock()
			return nil
		}
		f.put(p, b[:min(n, len(b))], f.Clock.Now(), 0)
		ino := f.files[p].ino
		hook := f.BeforeCleanup
		f.mu.Unlock()
		if hook != nil {
			hook(p)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if m, ok := f.files[p]; ok && m.ino == ino {
			delete(f.files, p) // 自分が作った書きかけだけを消す
		}
		return fmt.Errorf("%s に書き終えられません（空きがありません）", p)
	}
	tmp := path.Join(path.Dir(p), "~"+path.Base(p)+".tomonari~")
	if partial {
		f.mu.Unlock()
		return fmt.Errorf("%s に書き終えられません（空きがありません）", tmp)
	}
	f.put(tmp, b, mod, 0)
	hook := f.BeforeLink
	f.mu.Unlock()
	if hook != nil {
		hook(p)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.files[tmp]
	if !ok {
		return fmt.Errorf("%s がありません（マウントが外れたかもしれません）：%w", tmp, fs.ErrNotExist) // 名前を付ける元が無い（link(2) の ENOENT）
	}
	delete(f.files, tmp)
	if _, ok := f.files[p]; ok {
		return domain.ErrExists
	}
	f.files[p] = t
	return nil
}

// Remove はファイルを消します。
func (f *MemoryFS) Remove(p string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.files, p)
	return nil
}

// List は、フォルダーの直下のファイル名を返します。
func (f *MemoryFS) List(dir string) ([]string, error) {
	if f.ListErr != nil {
		if err := f.ListErr(path.Clean(dir)); err != nil {
			return nil, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for p := range f.files {
		if path.Dir(p) == path.Clean(dir) {
			out = append(out, path.Base(p))
		}
	}
	sort.Strings(out)
	return out, nil
}

// MemoryKeyStore は、試験の鍵の置き場所です。
type MemoryKeyStore struct{ Key []byte }

// Load は鍵を返します。
func (m *MemoryKeyStore) Load() ([]byte, error) {
	if m.Key == nil {
		return nil, domain.ErrNotFound
	}
	return m.Key, nil
}

// Save は鍵を覚えます。
func (m *MemoryKeyStore) Save(k []byte) error { m.Key = append([]byte(nil), k...); return nil }

// FakeAutostart は、自動起動の登録の差し替えです。
type FakeAutostart struct {
	Registered bool
	Starts     int // すぐに起動させた回数
}

// Start は起動します。
func (a *FakeAutostart) Start() error { a.Starts++; return nil }

// Register は登録します。
func (a *FakeAutostart) Register() error { a.Registered = true; return nil }

// Unregister は登録を消します。
func (a *FakeAutostart) Unregister() error { a.Registered = false; return nil }
