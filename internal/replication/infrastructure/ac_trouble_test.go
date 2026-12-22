package infrastructure_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// flakySettings は、保管庫の部品を作れないことがある設定です。
type flakySettings struct {
	*rinfra.MemorySettings
	err error
}

func (f *flakySettings) Open(s application.Settings) (*application.KeyService, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.MemorySettings.Open(s)
}

// lostKey は、読めないことがある鍵の置き場所です。
type lostKey struct {
	domain.KeyStore
	lost bool
}

func (l *lostKey) Load() ([]byte, error) {
	if l.lost {
		return nil, fmt.Errorf("%w（資格情報マネージャーが答えない）", domain.ErrNotFound)
	}
	return l.KeyStore.Load()
}

// POL-0106（加わっている PC で、保管庫の部品か鍵を用意できないまま常駐が始まったら、理由を示し、直れば起動し直さずに同期する）
func TestStartWithoutVaultParts(t *testing.T) {
	for _, keyLost := range []bool{false, true} {
		w, a, b := twoPCs(t)
		_ = b.Settings.Save(rinfra.TestSettings())
		b.Stopped = true
		set := &flakySettings{MemorySettings: b.Settings}
		key := &lostKey{KeyStore: b.Keys.Store}
		b.Keys.Store = key
		if keyLost {
			key.lost = true
		} else {
			set.err = errors.New("AWS の設定ファイルを読めません")
		}
		w.Restart(b)
		b.Vault = &application.VaultSetup{Engine: b.Engine, Opener: set}
		b.Engine.Vault, b.Engine.Notices, b.Engine.Cipher, b.Engine.Reconnect = nil, nil, nil, b.Vault.Connect
		b.Stopped, b.Tolerant = false, true
		a.Write(L1, "v2")
		w.Settle()
		h := b.Engine.Health()
		set.err, key.lost = nil, false
		took, ok := w.Until(time.Minute, func() bool { return b.Has(L1, "v2") && !b.Engine.Health().Offline })
		t.Logf("実際: 鍵を読めない=%v → つながっていない=%v「%s」、直ってから届くまで=%s（%v）", keyLost, h.Offline, h.OfflineText, took, ok)
		check(t, h.Offline && strings.Contains(h.OfflineText, "準備ができない") && ok, "理由を示さないか、直っても同期しません")
	}
}

// POL-0106（知らせの受け取りだけを断られたら、そのことを示し、1 分ごとの突き合わせで同期を続ける）
func TestNoticesRefused(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Stopped = true // 受け取りの結果は、下で直に渡す
	denied := errors.New("AccessDenied: sqs:ReceiveMessage")
	step := func(d time.Duration, err error) {
		for end := w.Clock.Now().Add(d); w.Clock.Now().Before(end); {
			w.Step(500 * time.Millisecond)
			_ = b.Engine.TickWith(application.Received{Done: true, Err: err})
		}
	}
	step(2*time.Second, denied)
	early := b.Engine.Health().Offline
	a.Write(L1, "v2")
	step(75*time.Second, denied)
	h, got := b.Engine.Health(), mustRead(b, L1)
	b.Write(L1, "v3")
	step(5*time.Second, denied)
	back := mustRead(a, L1)
	// 断られている間も、選び待ちを見て選べる（保管庫は読み書きできる）。
	b.Write(L2, "mine")
	_ = b.SetLocation("a", L2)
	step(5*time.Second, denied)
	it, waiting := b.Pending("a")
	_ = b.Engine.MarkPendingShown(application.Seen{Name: "a", Token: it.Token})
	chose := b.ChooseShared("a")
	step(5*time.Second, denied)
	t.Logf("実際: 選び待ち=%v、共有の中身が見える=%v、選んだ結果=%v、置き場所の中身=%q", waiting, it.SharedOK, chose, mustRead(b, L2))
	check(t, waiting && it.SharedOK && it.Token != "" && chose == nil && b.Has(L2, "v3"), "知らせを受け取れないだけで、選べません")
	step(time.Second, nil)
	healed := !b.Engine.Health().Offline
	t.Logf("実際: 2 秒後の印=%v、75 秒後の印=%v「%s」、届いた中身=%q、送った中身=%q、直った後に印が消えた=%v", early, h.Offline, h.OfflineText, got, back, healed)
	check(t, !early && h.Offline && strings.Contains(h.OfflineText, "知らせを受け取れない") && got == "v2" && back == "v3" && healed, "示さないか、同期が続きません")
}

// E2E-0007（見回りが保管庫の誤りで途中で終わっても、受け取った知らせの分を取りこぼさない。1 つの項目の誤りで、ほかの項目を止めない）
func TestNoticeNotLostOnVaultError(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Tolerant = true
	a.AddItem("z", L2)
	a.Write(L2, "z1")
	w.Settle()
	_ = b.SetLocation("z", L2)
	w.Settle()
	fails := 0
	b.Trouble.GetErr = func(key string) error {
		if strings.HasPrefix(key, "f/") && fails == 0 {
			fails++
			return errors.New("503 Slow Down")
		}
		return nil
	}
	a.Write(L1, "v2")
	a.Write(L2, "z2")
	took, ok := w.Until(65*time.Second, func() bool { return b.Has(L1, "v2") && b.Has(L2, "z2") })
	t.Logf("実際: 誤り=%d 回、両方が届くまで=%s（%v）", fails, took, ok)
	check(t, fails == 1 && ok, "1 分以内に届きません")
}

// E2E-0007（1 つの項目の記載を保管庫から読めないままでも、ほかの項目は届き、読めない項目と理由を示す。直れば届く）
func TestBrokenEntryDoesNotStopOthers(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Tolerant = true
	a.AddItem("z", L2)
	a.Write(L2, "z1")
	w.Settle()
	_ = b.SetLocation("z", L2)
	w.Settle()
	var broken string
	entries, _ := b.Engine.Vault.List("e/")
	for _, k := range entries { // a の記載だけを読めなくする
		b.Trouble.GetErr = func(key string) error {
			if key == k {
				return errors.New("復号できない")
			}
			return nil
		}
		_ = b.Engine.FullReconcile()
		if tr := b.Engine.Troubles(); len(tr) == 1 && strings.HasPrefix(tr[0], "a ") {
			broken = tr[0]
			break
		}
	}
	reads := w.Cloud.Writes
	a.Write(L2, "z2")
	took, ok := w.Until(65*time.Second, func() bool { return b.Has(L2, "z2") })
	a.Write(L2, "z3")
	again, ok2 := w.Until(65*time.Second, func() bool { return b.Has(L2, "z3") })
	b.Trouble.GetErr = nil
	w.Step(75 * time.Second)
	t.Logf("実際: 示した文=%q、ほかの項目が届くまで=%s・%s（%v・%v）、直った後の文=%v、書き込み=%d", broken, took, again, ok, ok2, b.Engine.Troubles(), w.Cloud.Writes-reads)
	check(t, broken != "" && ok && ok2 && len(b.Engine.Troubles()) == 0, "1 つの記載の誤りで、ほかの項目が止まるか、理由を示しません")
}

// 誤りの後の 1 分ごとの拾い直しで、残した版を毎回すべて読み直さない
func TestRetryDoesNotRereadBackups(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Tolerant = true
	for _, s := range []string{"v2", "v3"} { // 上書きされた版を作る
		b.Offline()
		b.Write(L1, "old-"+s)
		w.Settle()
		a.Write(L1, s)
		w.Settle()
		b.Online()
		w.Settle()
	}
	reads := 0
	b.Trouble.GetErr = func(key string) error {
		if strings.HasPrefix(key, "b/") {
			reads++
		}
		if strings.HasPrefix(key, "f/") {
			return errors.New("壊れている")
		}
		return nil
	}
	a.Write(L1, "v4")
	for range 20 {
		w.Step(time.Minute) // 見回りの間隔を保つ
	}
	kept, _ := b.Engine.Vault.List("b/")
	t.Logf("実際: 残した版=%d 個、20 分の間に読んだ回数=%d", len(kept), reads)
	check(t, len(kept) > 0 && reads <= 4, "残した版を、1 分ごとに読み直しています")
}

// INV-0126（何も変わっていないのに、状態のファイルを見回りのたびに書かない）
func TestStateFileWrittenOnlyWhenChanged(t *testing.T) {
	w, _, b := twoPCs(t)
	path := filepath.Join(t.TempDir(), "state.json")
	store := &rinfra.StateFile{Path: path}
	if err := store.Save(b.Engine.State()); err != nil {
		t.Fatal(err)
	}
	b.Engine.Store = store
	w.Settle()
	writes, last := 0, time.Time{}
	for i := 0; i < 120; i++ { // 1 分
		w.Step(500 * time.Millisecond)
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if !fi.ModTime().Equal(last) {
			writes, last = writes+1, fi.ModTime()
		}
	}
	t.Logf("実際: 変化の無い 1 分間に書いた見回り=%d 回（120 回のうち）", writes)
	check(t, writes <= 8, "書き過ぎています")
}

// POL-0106・INV-0122（つながらないままやめた後、保管庫への書き込みは 10 秒に 1 回までやり直す）
func TestPendingLeaveBackoff(t *testing.T) {
	w, _, b := twoPCs(t)
	b.Offline()
	w.Settle()
	first := b.Engine.Leave(false)
	_ = b.Engine.Leave(true)
	tries := 0
	b.Online()
	b.Trouble.PutErr = func(string) error { tries++; return domain.ErrOffline }
	for range 40 {
		w.Step(500 * time.Millisecond)
		b.Engine.QueueLength()
	}
	// 応答の無い回線：1 回に 1 分かかっても、終わってから 10 秒は試さない。
	slow := 0
	b.Trouble.PutErr = func(string) error { slow++; w.Clock.Advance(time.Minute); return domain.ErrOffline }
	w.Step(11 * time.Second)
	for range 10 {
		b.Engine.QueueLength()
	}
	t.Logf("実際: 1 分かかる試み=%d 回（11 秒の見回りと 10 回の問い合わせ）", slow)
	check(t, slow <= 2, "応答の無い回線で、続けて待たせます")
	b.Trouble.PutErr = nil
	w.Step(11 * time.Second)
	t.Logf("実際: 初めの答え=%v、20 秒間の試み=%d 回、つながった後に書けた=%v", first, tries, !b.Engine.State().PendingLeave)
	check(t, errors.Is(first, application.ErrLeaveOffline) && tries >= 1 && tries <= 3 && !b.Engine.State().PendingLeave, "やり直しの間隔が違うか、書けていません")
}

// REQ-0006-02・INV-0105（記載が形の誤りになった項目の、残すと決めた負けた中身も、送り待ちとして数える）
func TestLeaveCountsKeptLoser(t *testing.T) {
	count := func(loser bool) int {
		w := rinfra.NewWorld()
		b := w.AddDevice("laptop", "P1")
		b.Write(L1, "v1")
		b.AddItem("a", L1, L2)
		w.Settle()
		b.Offline()
		if loser {
			b.Write(L1, "lost")
			b.Write(L2, "won")
		}
		w.Settle()
		b.Write(rinfra.EntryPath("a"), "壊れた")
		w.Settle()
		var pq application.ErrPendingQueue
		errors.As(b.Engine.Leave(false), &pq)
		return pq.Count
	}
	with, without := count(true), count(false)
	t.Logf("実際: 負けた中身があるときの件数=%d、無いとき=%d", with, without)
	check(t, with > without, "失われる中身があることを示しません")
}

// POL-0104（端末で合言葉を変えて加え直したら、動き続けている常駐も、新しい鍵で書く）
func TestRejoinWithNewPassphrase(t *testing.T) {
	w := rinfra.NewWorld()
	d := w.NewBlankDevice("laptop")
	d.Engine.DaemonRunning = func() bool { return true }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(d.Vault.Setup(rinfra.TestSettings(), "P1", "P1"))
	must(d.Engine.Join("laptop"))
	w.Settle()
	old := d.Engine.Cipher.ObjectName("x", "y")
	must(d.Engine.Leave(false))
	w.Settle()
	keys, err := d.Keys.Vault.List("")
	must(err)
	for _, k := range keys {
		must(d.Keys.Vault.Delete(k)) // バケットを空にする
	}
	d.Tolerant = true
	term := w.Terminal(d)
	must(term.Vault.Setup(rinfra.TestSettings(), "P2", "P2"))
	key := &lostKey{KeyStore: d.Keys.Store, lost: true} // 気づいた回に鍵を読めなくても、古い鍵で書かずにやり直す
	d.Keys.Store = key
	must(term.Engine.Join("laptop"))
	writes := w.Cloud.Writes
	w.Step(5 * time.Second)
	h, wrote := d.Engine.Health(), w.Cloud.Writes-writes
	key.lost = false
	w.Settle()
	t.Logf("実際: 鍵を読めない間の様子=%q、書き込み=%d", h.OfflineText, wrote)
	check(t, strings.Contains(h.OfflineText, "資格情報マネージャーが答えない") && wrote == 0, "理由を示さないか、古い鍵で書きました")
	t.Logf("実際: 前の鍵のまま=%v、端末と同じ鍵=%v", d.Engine.Cipher.ObjectName("x", "y") == old, d.Engine.Cipher.ObjectName("x", "y") == term.Engine.Cipher.ObjectName("x", "y"))
	check(t, d.Engine.Cipher.ObjectName("x", "y") == term.Engine.Cipher.ObjectName("x", "y"), "古い鍵のまま書きます")
}

// 大きなファイルの違いを画面で見ても、メモリを使い切らない（常駐の中で差分を作るため）
func TestHugeDiff(t *testing.T) {
	var a, b strings.Builder
	for i := range 40000 {
		a.WriteString(strings.Repeat("a", i%7) + "\n")
		b.WriteString(strings.Repeat("b", i%5) + "\n")
	}
	begin := time.Now()
	side := func(s string) application.PendingSide {
		return application.PendingSide{Exists: true, Content: []byte(s)}
	}
	far := application.UnifiedDiff("a", "b", side(a.String()), side(b.String()))
	near := application.UnifiedDiff("a", "b", side(a.String()+"x\n"+a.String()), side(a.String()+"y\n"+a.String()))
	t.Logf("実際: 4 万行どうし=%d 行、1 行だけの違い=%d 行、かかった時間=%s", strings.Count(far, "\n"), strings.Count(near, "\n"), time.Since(begin))
	check(t, strings.Count(far, "\n") > 70000 && strings.Count(near, "\n") == 11 && strings.Contains(near, "-x\n+y\n"), "違いの出し方が違います")
}

// slowVault は、設定ファイルの送りが、打ち切られるまで終わらない保管庫です。
type slowVault struct {
	domain.Vault
	ctx     context.Context
	sending chan struct{}
}

func (v slowVault) WithContext(ctx context.Context) domain.Vault { v.ctx = ctx; return v }

func (v slowVault) Put(key string, b []byte, o domain.PutOptions) (string, error) {
	if !strings.HasPrefix(key, "f/") || v.ctx == nil {
		return v.Vault.Put(key, b, o)
	}
	select {
	case v.sending <- struct{}{}:
	default:
	}
	<-v.ctx.Done()
	return "", v.ctx.Err()
}

// REQ-0010-05（送りが長引いている間に終了を頼んでも、送り終えるのを待たずに終わり、送り待ちは残る）
func TestQuitCutsLongSend(t *testing.T) {
	w, _, b := twoPCs(t)
	b.Engine.HoldForUpdate = true
	b.Engine.Every = nil
	b.Engine.OnMark = func(ev domain.RequiredVersionChanged) { _ = b.Engine.RequestRelease(ev.HoldNumber) }
	w.Settle()
	v := slowVault{Vault: b.Engine.Vault, sending: make(chan struct{}, 1)}
	b.Engine.Vault = v
	b.Write(L1, "v2")
	w.Clock.Advance(5 * time.Second)
	ctx, quit := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	var logged []error
	go func() {
		ended <- (&application.Daemon{Engine: b.Engine, OnError: func(err error) { logged = append(logged, err) }}).Run(ctx)
	}()
	stop := make(chan struct{})
	go func() { // 書き終えたと見なされるまで、時計を進める
		for {
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
				w.Clock.Advance(500 * time.Millisecond)
			}
		}
	}()
	select {
	case <-v.sending:
	case <-time.After(20 * time.Second):
		t.Fatal("送りが始まりません")
	}
	begin := time.Now()
	quit()
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("送りが終わるまで、終われません")
	}
	close(stop)
	took := time.Since(begin)
	b.Engine.Vault = v.Vault
	n := b.Engine.QueueLength()
	t.Logf("実際: 終わるまで=%s、送り待ち=%d 件、ログ=%v", took, n, logged)
	check(t, took < 3*time.Second && n == 1, "すぐに終わらないか、送り待ちが残っていません")
}

// brokenRing は、答えない OS の資格情報の保管です。
type brokenRing struct{ value string }

func (r *brokenRing) Get(string, string) (string, error) {
	if r.value == "" {
		return "", errors.New("資格情報マネージャーが答えない")
	}
	return r.value, nil
}

func (r *brokenRing) Set(_, _, v string) error { r.value = v; return nil }

// REQ-0005-04（OS の保管が答えないときは理由を示し、ファイルに残った古い鍵は、OS の保管に入れ直したら使わない）
func TestKeyringTrouble(t *testing.T) {
	ring := &brokenRing{}
	ks := rinfra.KeyStore{Keyring: ring, FilePath: filepath.Join(t.TempDir(), "key")}
	_, err := (&application.KeyService{Store: ks}).Load()
	if e := (rinfra.KeyStore{FilePath: ks.FilePath}).Save([]byte("old")); e != nil {
		t.Fatal(e)
	}
	fallback, _ := ks.Load()
	if e := ks.Save([]byte("new")); e != nil {
		t.Fatal(e)
	}
	_, left := os.Stat(ks.FilePath)
	t.Logf("実際: 誤り=%v、ファイルの鍵=%q、入れ直した後のファイル=%v", err, fallback, left)
	check(t, errors.Is(err, domain.ErrNotVerified) && strings.Contains(err.Error(), "答えない") && string(fallback) == "old" && errors.Is(left, os.ErrNotExist), "理由を示さないか、古い鍵が残っています")
}

// fullDisk は、書けないことがある状態の置き場所です。
type fullDisk struct {
	application.StateStore
	full bool
}

func (f *fullDisk) Save(s *application.State) error {
	if f.full {
		return errors.New("空きがありません")
	}
	return f.StateStore.Save(s)
}

// AC-0009-38（外したことを状態に残せないうちは、同じ場所を指定し直せない。続けて写していたものと取り違えないため）
func TestUnsetNotSaved(t *testing.T) {
	_, _, b := twoPCs(t)
	disk := &fullDisk{StateStore: b.Engine.Store, full: true}
	b.Engine.Store, b.Stopped = disk, true
	_, unset := b.List.UnsetLocation("a", L1)
	refused := b.SetLocation("a", L1)
	disk.full = false
	again := b.SetLocation("a", L1)
	t.Logf("実際: 外す=%v、残せないうちの指定=%v、残せた後の指定=%v", unset, refused, again)
	check(t, unset == nil && refused != nil && again == nil, "伝わっていないのに、指定できました")
}

// INV-0127（選び待ちの 1 つの共有の中身を読めなくても、ほかの選び待ちは選べる。やめたら、読めない項目の文は残らない）
func TestPendingWithOneBroken(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Tolerant = true
	a.AddItem("z", L2)
	a.Write(L2, "z1")
	w.Settle()
	const p1, p2 = "/home/u/p1", "/home/u/p2"
	b.Write(p1, "mine-a")
	b.Write(p2, "mine-z")
	_ = b.SetLocation("a", p1)
	_ = b.SetLocation("z", p2)
	w.Settle()
	both := b.IsPending("a") && b.IsPending("z")
	bad := "f/" + string(b.Engine.Cipher.ObjectName("config", "a"))
	b.Trouble.GetErr = func(key string) error {
		if key == bad {
			return errors.New("復号できない")
		}
		return nil
	}
	rep, err := b.Engine.PendingChoices()
	chose := b.ChooseShared("z")
	start := w.Clock.Now()
	await, _ := b.Engine.AwaitChoices([]domain.ItemName{"z"}, w.Step)
	_ = b.Engine.FullReconcile()
	shown := len(b.Engine.Troubles())
	b.Trouble.GetErr = nil
	_ = b.Engine.Leave(true)
	t.Logf("実際: 両方が選び待ち=%v、誤り=%v、選べるもの=%d 件、読めないもの=%+v、選んだ結果=%v、z を待った長さ=%s（%d 件）、示した文=%d → やめた後=%d", both, err, len(rep.Items), rep.Waiting, chose, w.Clock.Now().Sub(start), len(await.Waiting), shown, len(b.Engine.Troubles()))
	check(t, both && err == nil && len(rep.Items) == 1 && rep.Items[0].Name == "z" && len(rep.Waiting) == 1 && rep.Waiting[0].Stuck && chose == nil && len(b.Engine.Troubles()) == 0, "1 つの誤りで、ほかも選べません")
}

// INV-0103・POL-0105（記載を読めない間は、ほかの PC が外した項目の中身を、保管庫に戻さない）
func TestRemovedItemNotSentBackWhileEntryBroken(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Tolerant = true
	b.Trouble.GetErr = func(key string) error {
		if strings.HasPrefix(key, "e/") {
			return errors.New("503 Slow Down")
		}
		return nil
	}
	if _, err := a.List.Remove("a"); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	back := 0
	for range 10 {
		w.Step(30 * time.Second)
		if keys, _ := a.Engine.Vault.List("f/"); len(keys) > 0 {
			back++
		}
	}
	b.Trouble.GetErr = nil
	w.Step(75 * time.Second)
	t.Logf("実際: 保管庫に戻っていた回数=%d、直った後の b の状態=%q、b のファイル=%q", back, b.ItemState("a"), mustRead(b, L1))
	check(t, back == 0 && b.ItemState("a") == "removed" && b.Has(L1, "v1"), "外した項目の中身が、保管庫に戻りました")
}
