package application_test

import (
	"errors"
	"path"
	"slices"
	"testing"

	"github.com/perorin0418/tomonari/internal/syncset/application"
	"github.com/perorin0418/tomonari/internal/syncset/domain"
)

type countKinds struct{ writes int }

func (k *countKinds) Kinds() (map[string]string, error) { return map[string]string{}, nil }
func (k *countKinds) SetKinds(map[string]string) error  { k.writes++; return nil }

// AC-0XFB3YT0-12-NO-WAIT（常駐が書き直せなくて止めている記載は、書かずに読んでも誤りとして見える。読むだけでは何も書かず、ロックも取らない）
func TestAC_0XFB3YT0_12_PeekNotRewritten(t *testing.T) {
	s, fs, nt := newFolderService()
	addFolder(t, s, "skills", "*.log")
	_, err := s.SetLocation("skills", "/home/u/skills")
	must(t, err)
	_, err = s.Add("b")
	must(t, err)
	_, err = s.SetLocation("b", "/home/u/b")
	must(t, err)
	exclude := path.Join(exDir, "skills", domain.ExcludePattern("*.log").FileName())
	for _, f := range []string{exclude, path.Join(dir, "b")} {
		fs.files[f] = append(fs.files[f], '\n', '\n')
	}
	fs.full = true
	_, problems, err := s.Reload()
	must(t, err)
	kinds, locks := &countKinds{}, 0
	s.Kinds = kinds
	s.Lock = func() (func(), error) { locks++; return func() {}, nil }
	before, told := slices.Clone(fs.files[exclude]), len(nt.n)
	items, peeked, err := s.Peek()
	must(t, err)
	bad := s.PeekHasBadEntry()
	t.Logf("実際: 常駐の誤り=%d、読んだ誤り=%+v、印=%v、種類の書き込み=%d、ロック=%d、通知=%d", len(problems), peeked, bad, kinds.writes, locks, len(nt.n)-told)
	if len(peeked) != 2 || peeked[0].Kind != application.NotRewritten || peeked[1].Kind != application.NotRewritten || !bad {
		t.Fatal("常駐が止めている項目が、正常に見えます")
	}
	for _, it := range items {
		if it.Name == "b" && it.State != domain.Invalid {
			t.Fatal("書き直せない項目が、一覧にあるように見えます")
		}
	}
	if kinds.writes != 0 || locks != 0 || len(nt.n) != told || !slices.Equal(before, fs.files[exclude]) {
		t.Fatal("読むだけで書いたか、ロックを取っています")
	}
}

// AC-0XFB3YT0-12-NO-WAIT（読めないときは直前の値を返し、続けて読めないときに理由を返す。POL-0XFATGNJ）
func TestAC_0XFB3YT0_12_PeekKeepsLast(t *testing.T) {
	s, fs, _ := newService()
	_, err := s.Add("b")
	must(t, err)
	_, _, err = s.Peek()
	must(t, err)
	fs.noList = dir
	first, _, err1 := s.Peek()
	once := s.PeekTrouble()
	second, _, err2 := s.Peek()
	twice := s.PeekTrouble()
	t.Logf("実際: 1 回目=%d 件（理由=%q、err=%v）、2 回目=%d 件（理由=%q、err=%v）", len(first), once, err1, len(second), twice, err2)
	if err1 != nil || err2 != nil || len(first) != 1 || len(second) != 1 || once != "" || twice == "" {
		t.Fatal("直前の値を返さないか、理由の出し方が違います")
	}
}

// fullNotified は、空き容量が無くて書けない通知の覚えです。
type fullNotified struct{}

func (fullNotified) Notified() (map[string]string, error) { return map[string]string{}, nil }
func (fullNotified) SetNotified(map[string]string) error {
	return errors.New("no space left on device")
}

// AC-0XFB3YT0-12-NO-WAIT（空き容量が無くて常駐が覚えも残せないときも、書き直せない記載は誤りとして見える）
func TestAC_0XFB3YT0_12_PeekNotRewrittenNoMemory(t *testing.T) {
	s, fs, _ := newFolderService()
	s.Memory = fullNotified{}
	addFolder(t, s, "skills", "*.log")
	_, err := s.Add("b")
	must(t, err)
	exclude := path.Join(exDir, "skills", domain.ExcludePattern("*.log").FileName())
	for _, f := range []string{exclude, path.Join(dir, "b")} {
		fs.files[f] = append(fs.files[f], '\n', '\n')
	}
	fs.full = true
	before := slices.Clone(fs.files[exclude])
	_, peeked, err := s.Peek()
	must(t, err)
	t.Logf("実際: 読んだ誤り=%+v", peeked)
	if len(peeked) != 2 || peeked[0].Kind != application.NotRewritten || peeked[1].Kind != application.NotRewritten || !slices.Equal(before, fs.files[exclude]) {
		t.Fatal("書き直せない記載が、正常に見えるか、書いています")
	}
}

// AC-0XFB3YT0-12-NO-WAIT（1 回だけ読めないときは、形の誤りの印も直前の値で答える。続けて読めなければ印を出す）
func TestAC_0XFB3YT0_12_PeekBadEntryKeepsLast(t *testing.T) {
	s, fs, _ := newService()
	_, err := s.Add("b")
	must(t, err)
	first := s.PeekHasBadEntry()
	fs.noList = dir
	once := s.PeekHasBadEntry()
	twice := s.PeekHasBadEntry()
	t.Logf("実際: 読めた=%v、1 回目の失敗=%v、2 回目=%v", first, once, twice)
	if first || once || !twice {
		t.Fatal("直前の値で答えていないか、続けて読めないのに印がありません")
	}
}
