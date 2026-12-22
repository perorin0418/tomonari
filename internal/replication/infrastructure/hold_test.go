package infrastructure_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// hookVault は、保管庫とのやり取りの途中に割り込みます。
type hookVault struct {
	domain.Vault
	onPut  func(key string)
	getErr func(key string) error
	lists  int
}

func (v *hookVault) Put(key string, b []byte, o domain.PutOptions) (string, error) {
	if v.onPut != nil {
		v.onPut(key)
	}
	return v.Vault.Put(key, b, o)
}

func (v *hookVault) Get(key string) (domain.VaultObject, error) {
	if v.getErr != nil {
		if err := v.getErr(key); err != nil {
			return domain.VaultObject{}, err
		}
	}
	return v.Vault.Get(key)
}

func (v *hookVault) List(prefix string) ([]string, error) {
	v.lists++
	return v.Vault.List(prefix)
}

// holding は、停止して始める PC を、すぐに停止を解く受け手とつなぎます。
func holding(t *testing.T, w *rinfra.World, d *rinfra.Device) *hookVault {
	t.Helper()
	v := &hookVault{Vault: d.Engine.Vault}
	d.Engine.Vault, d.Engine.HoldForUpdate = v, true
	d.Engine.OnMark = func(ev domain.RequiredVersionChanged) {
		if err := d.Engine.RequestRelease(ev.HoldNumber); err != nil {
			t.Error(err)
		}
	}
	w.Settle()
	if d.Engine.Gate().Held {
		t.Fatal("前提：停止が解けません")
	}
	return v
}

// AC-0007-13-HOLD-OLDER（停止の頼みは、見回りの途中の送りが終わるまで戻らない。戻った後は、何も送らない）
func TestHoldWaitsForTick(t *testing.T) {
	w := rinfra.NewWorld()
	d := w.AddDevice("desk", "P1")
	d.AddItem("a", L1)
	v := holding(t, w, d)
	putting, goOn := make(chan bool), make(chan bool)
	v.onPut = func(key string) {
		if strings.HasPrefix(key, "f/") {
			putting <- true
			<-goOn
		}
	}
	d.Write(L1, "x")
	ticked := make(chan bool)
	go func() {
		defer close(ticked)
		for i := 0; i < 10; i++ {
			w.Clock.Advance(time.Second)
			_ = d.Engine.Tick(true)
		}
	}()
	<-putting
	held := make(chan error, 1)
	go func() { held <- d.Engine.RequestHold("止める") }()
	early := false
	select {
	case <-held:
		early = true
	case <-time.After(100 * time.Millisecond):
	}
	close(goOn)
	if !early {
		if err := <-held; err != nil {
			t.Fatal(err)
		}
	}
	<-ticked
	t.Logf("実際: 送りの途中で「止めた」と返った=%v、見回りの後の停止=%v", early, d.Engine.Gate().Held)
	if early || !d.Engine.Gate().Held {
		t.Fatal("同期を止める前に「止めた」と返ったか、停止が失われました")
	}
}

// AC-0007-20-CONFIRM-RECONNECT（常駐がつながり直しに気づく前に打ったコマンドも、変わった印を見て断る）
func TestCommandSeesChangedMark(t *testing.T) {
	w := rinfra.NewWorld()
	d := w.AddDevice("desk", "P1")
	d.AddItem("a", L1)
	holding(t, w, d)
	key := "u/" + string(d.Engine.Cipher.ObjectName("update", "required-version"))
	before := d.Engine.Restore("a", "")
	if err := w.PutSealed(d, key, []byte("newer")); err != nil {
		t.Fatal(err)
	}
	restore, leave := d.Engine.Restore("a", ""), d.Engine.Leave(true)
	t.Logf("実際: 印が変わる前=%v、変わった後の戻す=%q、やめる=%q", before, restore, leave)
	if errors.Is(before, domain.ErrHeld) || !errors.Is(restore, domain.ErrHeld) || !errors.Is(leave, domain.ErrHeld) {
		t.Fatal("変わった印を見ずに書くか、変わっていないのに断りました")
	}
}

// AC-0006-08-REMOVED-RETURNS（停止のあいだに外されたことにも気づき、加え直せる）
func TestRemovedWhileHeld(t *testing.T) {
	w, a, b := twoPCs(t)
	holding(t, w, b)
	if err := b.Engine.RequestHold("新しい版への入れ替えを待っている"); err != nil {
		t.Fatal(err)
	}
	if err := a.Engine.RemoveOther("laptop"); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	m := b.Engine.Membership()
	err := b.Join()
	t.Logf("実際: 状態=%s（外された=%v）、加え直しの誤り=%v", m.State, m.RemovedBy, err)
	if m.State != domain.Left || !m.RemovedBy || err != nil {
		t.Fatal("停止のあいだに外されたことに気づかないか、加え直せません")
	}
}

// AC-0002-08-OFFLINE（印を読めない誤りが出ても、同じ回に受け取った知らせのファイルは取り込む）
func TestMarkErrorKeepsNotices(t *testing.T) {
	w, a, b := twoPCs(t)
	v := holding(t, w, b)
	v.getErr = func(key string) error {
		if strings.HasPrefix(key, "u/") {
			return errors.New("503 Slow Down")
		}
		return nil
	}
	a.Write(L1, "from-a")
	for i := 0; i < 80; i++ { // 知らせが届くのと、印の読み直しの時刻（30 秒ごと）を、PC B の同じ回に重ねる
		w.Clock.Advance(500 * time.Millisecond)
		_ = a.Engine.Tick(true)
	}
	last := b.Engine.Tick(true)
	ok := b.Has(L1, "from-a")
	t.Logf("実際: 印の誤り=%v、同じ回に PC B に届いた=%v", last, ok)
	if last == nil || !ok {
		t.Fatal("印を読めないだけで、ほかの PC の変更が届きません")
	}
}

// AC-0002-08-OFFLINE（全体の突き合わせが失敗し続けても、1 分に 1 回までにする）
func TestFullReconcileBackoff(t *testing.T) {
	w := rinfra.NewWorld()
	d := w.AddDevice("desk", "P1")
	d.AddItem("a", L1)
	d.Write(L1, "x")
	v := holding(t, w, d)
	v.getErr = func(key string) error {
		if strings.HasPrefix(key, "f/") {
			return errors.New("読めない")
		}
		return nil
	}
	_ = d.Engine.RequestHold("止める")
	_ = d.Engine.RequestRelease(d.Engine.Gate().Number)
	v.lists = 0
	for i := 0; i < 240; i++ {
		w.Clock.Advance(500 * time.Millisecond)
		_ = d.Engine.Tick(true)
	}
	t.Logf("実際: 失敗し続ける 2 分間に、保管庫の一覧を読んだ回数=%d", v.lists)
	if v.lists == 0 || v.lists > 30 {
		t.Fatal("失敗した突き合わせを、間を空けずに繰り返しました")
	}
}

// 読んでいない印には書けず、読んだときから変わっていなければだけ書く（INV-0145）。
func TestMarkWriteCondition(t *testing.T) {
	_, unread := domain.VersionMark{}.WriteCondition()
	none, _ := domain.VersionMark{Known: true}.WriteCondition()
	some, _ := domain.VersionMark{Known: true, Present: true, Version: "v7"}.WriteCondition()
	t.Logf("実際: 読んでいない=%v、無いとき=%+v、あるとき=%+v", unread, none, some)
	if unread == nil || !none.IfNoneMatch || some.IfMatch != "v7" {
		t.Fatal("書き込みの条件が違います")
	}
}

// 前の版の状態のファイル（停止と印の項目が無い）でも、停止して動き出し、印を確かめる。
func TestOldStateFile(t *testing.T) {
	w := rinfra.NewWorld()
	d := w.AddDevice("desk", "P1")
	w.Settle()
	d.Engine.State().Gate, d.Engine.State().Mark = domain.SyncGate{}, domain.VersionMark{}
	e := restart(d)
	e.HoldForUpdate = true
	var got []domain.RequiredVersionChanged
	e.OnMark = func(ev domain.RequiredVersionChanged) { got = append(got, ev) }
	if err := e.Tick(true); err != nil {
		t.Fatal(err)
	}
	t.Logf("実際: 停止=%v、イベント=%+v", e.Gate().Held, got)
	if !e.Gate().Held || len(got) != 1 || got[0].Reason != domain.MarkStarted || !got[0].Mark.Known {
		t.Fatal("停止して動き出していません")
	}
}
