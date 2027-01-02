package infrastructure_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

type quitScene struct {
	t     *testing.T
	d     *rinfra.Device
	w     *rinfra.World
	file  rinfra.QuitFile
	ended chan error
	stop  context.CancelFunc
}

func newQuitScene(t *testing.T) *quitScene {
	w := rinfra.NewWorld()
	return &quitScene{t: t, w: w, d: w.AddDevice("A", "pass"), file: rinfra.QuitFile{Path: filepath.Join(t.TempDir(), "quit.json")}}
}

func (s *quitScene) start() {
	ctx, cancel := context.WithCancel(context.Background())
	s.stop, s.ended = cancel, make(chan error, 1)
	s.t.Cleanup(cancel)
	go func() { s.ended <- (&application.Daemon{Engine: s.d.Engine, Quit: s.file}).Run(ctx) }()
}

// exited は、limit 以内に常駐が終わったかと、その誤りを返します。
func (s *quitScene) exited(limit time.Duration) (bool, error) {
	select {
	case err := <-s.ended:
		return true, err
	case <-time.After(limit):
		return false, nil
	}
}

func (s *quitScene) left() bool { _, err := os.Stat(s.file.Path); return err == nil }

func (s *quitScene) ask(running bool) error {
	return (&application.Quitter{Store: s.file, Alive: func() bool { return running }, Now: s.d.Clock.Now}).Request()
}

// AC-0XFB3YT0-16-QUIT
func TestAC_0XFB3YT0_16_Quit(t *testing.T) {
	s := newQuitScene(t)
	s.start()
	time.Sleep(300 * time.Millisecond)
	err := s.ask(true)
	start := time.Now()
	ok, runErr := s.exited(5 * time.Second)
	t.Logf("実際: 頼みの答え=%v、終わった=%v（%s）、終わりの誤り=%v、頼みが残っている=%v、自動起動の登録=%v", err, ok, time.Since(start), runErr, s.left(), s.d.Autostart)
	if err != nil || !ok || runErr != nil || s.left() {
		t.Fatal("頼みに従って終わりません")
	}
}

// AC-0XFB3YT0-17-QUIT-STALE
func TestAC_0XFB3YT0_17_QuitStale(t *testing.T) {
	s := newQuitScene(t)
	err := s.ask(false)
	left := s.left()
	s.start()
	ok, _ := s.exited(2 * time.Second)
	t.Logf("実際: 答え=%v、残った=%v、起動した常駐が終わった=%v", err, left, ok)
	if !errors.Is(err, domain.ErrDaemonNotRunning) || left || ok {
		t.Fatal("動いていないときの頼みが残りました")
	}
}

// AC-0XFB3YT0-27-QUIT-OLD
func TestAC_0XFB3YT0_27_QuitOld(t *testing.T) {
	s := newQuitScene(t)
	if err := s.ask(true); err != nil {
		t.Fatal(err)
	}
	s.w.Clock.Advance(31 * time.Second)
	s.start()
	ok, _ := s.exited(2 * time.Second)
	t.Logf("実際: 31 秒前の頼みで終わった=%v、頼みが残っている=%v", ok, s.left())
	if ok || s.left() {
		t.Fatal("古い頼みに従ったか、捨てていません")
	}
}

// AC-0XFB3YT0-28-QUIT-FRESH
func TestAC_0XFB3YT0_28_QuitFresh(t *testing.T) {
	s := newQuitScene(t)
	if err := s.ask(true); err != nil {
		t.Fatal(err)
	}
	s.w.Clock.Advance(5 * time.Second)
	s.start()
	ok, err := s.exited(2 * time.Second)
	t.Logf("実際: 起動した直後に終わった=%v、誤り=%v、頼みが残っている=%v", ok, err, s.left())
	if !ok || err != nil || s.left() {
		t.Fatal("起動した直後に頼みに従いません")
	}
}

// INV-0XFAMDYP（起動し直しを頼み終えた後の頼みは取らず、起動した常駐に引き継ぐ）
func TestQuitLeftForRestartedDaemon(t *testing.T) {
	s := newQuitScene(t)
	if err := s.ask(true); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	var asked atomic.Int32 // Run が戻った後も、終了の頼みを見る goroutine が呼ぶことがある
	_ = (&application.Daemon{Engine: s.d.Engine, Quit: s.file, OnQuit: func() bool { asked.Add(1); return false }}).Run(ctx)
	t.Logf("実際: 入口に聞いた回数=%d、頼みが残っている=%v", asked.Load(), s.left())
	if asked.Load() == 0 || !s.left() {
		t.Fatal("起動し直しの間の頼みを失いました")
	}
}
