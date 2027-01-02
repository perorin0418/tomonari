package infrastructure_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

const (
	dirA  = "/home/a/skills"
	dirB  = "/home/u/skills"
	dirB2 = "/home/u/skills2"
)

// webPair は、加わった A と、常駐を止める B を作ります。
func webPair(t *testing.T) (*rinfra.World, *rinfra.Device, *rinfra.Device) {
	t.Helper()
	w := rinfra.NewWorld()
	a := w.AddDevice("A", "pass")
	b := w.AddDevice("B", "pass")
	w.Settle()
	return w, a, b
}

// alone は、常駐の止まった d で、gui-serve が選び待ちを開いたときに比べた結果です。
func alone(t *testing.T, w *rinfra.World, d *rinfra.Device, sleep func(time.Duration)) (*rinfra.Device, application.PendingReport) {
	t.Helper()
	term := w.Terminal(d)
	term.Engine.DaemonRunning = func() bool { return false }
	if sleep == nil {
		sleep = w.Step
	}
	rep, err := term.Engine.CompareAlone(sleep)
	t.Logf("実際: 違うファイル=%s、比べ待ち=%+v、err=%v", pendingNamesOf(rep), rep.Waiting, err)
	if err != nil {
		t.Fatal(err)
	}
	return term, rep
}

func pendingNamesOf(rep application.PendingReport) string {
	var out []string
	for _, it := range rep.Items {
		s := string(it.Name)
		if it.Folder != nil {
			for _, d := range it.Folder.Differs {
				s += ":" + d.Path
			}
		}
		out = append(out, s)
	}
	return fmt.Sprint(out)
}

// AC-0XFB3YT0-25-COMPARE（ほかの PC が最初の分を送っている途中は、選ばせない）
func TestAC_0XFB3YT0_25_FolderStillSending(t *testing.T) {
	w, a, b := webPair(t)
	a.Write(dirA+"/x.md", "shared-x")
	a.Write(dirA+"/y.md", "shared-y")
	members := 0
	a.Trouble.PutErr = func(key string) error {
		if strings.HasPrefix(key, "m/") {
			if members++; members > 1 {
				return domain.ErrOffline
			}
		}
		return nil
	}
	a.AddFolder("skills", dirA)
	w.Settle()
	a.Stopped, b.Stopped = true, true
	b.Write(dirB+"/x.md", "local-x")
	if err := b.SetLocation("skills", dirB); err != nil {
		t.Fatal(err)
	}
	_, rep := alone(t, w, b, nil)
	t.Logf("実際: 送ろうとした中のファイル=%d", members)
	if len(rep.Items) != 0 || len(rep.Waiting) != 1 || !strings.Contains(rep.Waiting[0].Reason, "A が最初の分を送り終えるのを待っています") {
		t.Fatal("送っている途中に、比べて選ばせています")
	}
}

// AC-0XFB3YT0-25-COMPARE（書きかけの間は選ばせない）
func TestAC_0XFB3YT0_25_FolderUnsettled(t *testing.T) {
	w, a, b := webPair(t)
	a.Write(dirA+"/x.md", "shared")
	a.AddFolder("skills", dirA)
	w.Settle()
	b.Stopped = true
	b.Write(dirB+"/x.md", "local")
	if err := b.SetLocation("skills", dirB); err != nil {
		t.Fatal(err)
	}
	n := 0
	_, rep := alone(t, w, b, func(d time.Duration) {
		n++
		b.Write(dirB+"/x.md", fmt.Sprint("local-", n))
		w.Step(d)
	})
	if len(rep.Items) != 0 || len(rep.Waiting) == 0 {
		t.Fatal("書きかけのファイルを比べて選ばせています")
	}
}

// AC-0XFB3YT0-25-COMPARE（同じ PC の置き場所どうしの違いも選ばせる）
func TestAC_0XFB3YT0_25_FolderLocationsDiffer(t *testing.T) {
	w, a, b := webPair(t)
	a.Write(dirA+"/x.md", "shared")
	a.AddFolder("skills", dirA)
	w.Settle()
	b.Stopped = true
	b.Write(dirB+"/z.md", "one")
	b.Write(dirB2+"/z.md", "two")
	for _, dir := range []string{dirB, dirB2} {
		if err := b.SetLocation("skills", dir); err != nil {
			t.Fatal(err)
		}
	}
	_, rep := alone(t, w, b, nil)
	if pendingNamesOf(rep) != "[skills:z.md]" {
		t.Fatal("置き場所どうしの違いを選ばせていません")
	}
}

// AC-0XFB3YT0-25-COMPARE（違いの無い項目は、比べ待ちに残さない）
func TestAC_0XFB3YT0_25_Identical(t *testing.T) {
	w, a, b := webPair(t)
	a.Write("/h/a", "same")
	a.Write(dirA+"/x.md", "same")
	a.AddItem("c", "/h/a")
	a.AddFolder("skills", dirA)
	w.Settle()
	b.Stopped = true
	b.Write("/h/b", "same")
	b.Write(dirB+"/x.md", "same")
	if err := b.SetLocation("c", "/h/b"); err != nil {
		t.Fatal(err)
	}
	if err := b.SetLocation("skills", dirB); err != nil {
		t.Fatal(err)
	}
	_, rep := alone(t, w, b, nil)
	if len(rep.Items) != 0 || len(rep.Waiting) != 0 {
		t.Fatal("違いの無い項目が、比べ待ちに残っています")
	}
}

// AC-0XFB3YT0-26-CHOOSE-LATER（常駐が残した「切れている」の様子を信じず、保管庫を呼んで確かめる）
func TestAC_0XFB3YT0_26_StaleOffline(t *testing.T) {
	w, a, b := webPair(t)
	a.Write("/h/a", "shared")
	a.AddItem("c", "/h/a")
	w.Settle()
	b.Offline()
	w.Step(2 * time.Minute)
	b.Stopped = true
	b.Online()
	b.Write("/h/b", "local")
	if err := b.SetLocation("c", "/h/b"); err != nil {
		t.Fatal(err)
	}
	st, err := b.Engine.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("実際: 残ったつながり=%+v", st.Link)
	term, rep := alone(t, w, b, nil)
	if len(rep.Items) != 1 || !rep.Items[0].SharedOK || rep.Items[0].Token == "" {
		t.Fatal("残った様子のせいで、共有の中身を見られません")
	}
	err = term.Engine.Choose("c", application.Choice{Location: "/h/b", Token: rep.Items[0].Token})
	t.Logf("実際: 選んだ結果=%v", err)
	if err != nil {
		t.Fatal(err)
	}
}

// AC-0XFB3YT0-25-COMPARE（1 つの項目を比べられなくても、ほかの項目は比べる）
func TestAC_0XFB3YT0_25_OneBroken(t *testing.T) {
	w, a, b := webPair(t)
	a.Write("/h/a1", "shared1")
	a.Write("/h/a2", "shared2")
	a.AddItem("c1", "/h/a1")
	a.AddItem("c2", "/h/a2")
	w.Settle()
	b.Stopped = true
	b.Write("/h/b1", "local1")
	b.Write("/h/b2", "local2")
	for name, loc := range map[string]string{"c1": "/h/b1", "c2": "/h/b2"} {
		if err := b.SetLocation(name, loc); err != nil {
			t.Fatal(err)
		}
	}
	bad := ""
	b.Trouble.GetErr = func(key string) error {
		if bad == "" && strings.HasPrefix(key, "f/") {
			bad = key
		}
		if key == bad {
			return errors.New("読めない中身")
		}
		return nil
	}
	_, rep := alone(t, w, b, nil)
	if bad == "" || len(rep.Items) != 1 || len(rep.Waiting) != 1 || !rep.Waiting[0].Stuck {
		t.Fatal("1 つの項目のせいで、ほかが比べられません")
	}
}

// AC-0XFB3YT0-25-COMPARE（除外の指定を読めないフォルダーは比べない）
func TestAC_0XFB3YT0_25_FolderExcludesSealed(t *testing.T) {
	w, a, b := webPair(t)
	a.Write(dirA+"/x.md", "shared")
	a.AddFolderWith("skills", []string{"*.log"}, dirA)
	w.Settle()
	b.Stopped = true
	key, err := w.BreakExclude(a)
	t.Logf("実際: 壊した除外=%s、err=%v", key, err)
	b.Write(dirB+"/x.md", "local")
	if err := b.SetLocation("skills", dirB); err != nil {
		t.Fatal(err)
	}
	_, rep := alone(t, w, b, nil)
	if len(rep.Items) != 0 || len(rep.Waiting) != 1 {
		t.Fatal("除外を読めないフォルダーを比べています")
	}
}
