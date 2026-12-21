package infrastructure_test

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/perorin0418/tomonari/internal/replication/application"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// AC-0005-01-NO-PLAINTEXT
func TestAC_0005_01_NoPlaintext(t *testing.T) {
	w, a, b := pair()
	loc := "/home/u/.claude/api-config.json"
	a.Write(loc, `{"env":"SECRET_TOKEN=abc123"}`)
	a.AddItem("api-config", loc)
	w.Settle()
	_ = b.SetLocation("api-config", loc)
	w.Settle()
	found := map[string]bool{}
	for _, s := range []string{"SECRET_TOKEN", "abc123", "api-config", loc} {
		found[s] = w.VaultHasPlain(s)
	}
	t.Logf("実際: 保管庫の中身 %d 件を平文で調べて見つかったもの=%v、PC B に届いた=%v", len(w.Cloud.Objects()), found, b.Has(loc, `{"env":"SECRET_TOKEN=abc123"}`))
	for s, f := range found {
		if f {
			t.Fatalf("%q が平文で見つかりました", s)
		}
	}
}

// AC-0005-02-WRONG-KEY
func TestAC_0005_02_WrongKey(t *testing.T) {
	w, a, _ := pair()
	a.Write(L1, "secret")
	a.AddItem("a", L1)
	w.Settle()
	salt := w.Cloud.Objects()[application.SaltKey].Data
	c2, _, err := w.Factory.Derive("P2", salt)
	if err != nil {
		t.Fatal(err)
	}
	opened := 0
	total := 0
	for k, o := range w.Cloud.Objects() {
		if k == application.SaltKey {
			continue
		}
		total++
		if _, err := c2.Open(o.Data); err == nil {
			opened++
		}
	}
	t.Logf("実際: P2 の鍵で復号できた中身=%d / %d", opened, total)
	if opened != 0 {
		t.Fatal("違う合言葉の鍵で復号できました")
	}
}

// AC-0005-03-FIRST-PC
func TestAC_0005_03_FirstPC(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.NewDevice("desk")
	err := a.Setup("P1")
	_, salt := w.Cloud.Objects()[application.SaltKey]
	_, check := w.Cloud.Objects()[application.CheckKey]
	jerr := a.Join()
	a.Write(L1, "x")
	a.AddItem("a", L1)
	w.Settle()
	t.Logf("実際: 誤り=%v、塩=%v、確かめ用の中身=%v、加わった誤り=%v、同期を始めた（保管庫の版）=%d", err, salt, check, jerr, countPrefix(w, "f/"))
	if err != nil || !salt || !check || jerr != nil || countPrefix(w, "f/") != 1 {
		t.Fatal("最初の PC で初期化できません")
	}
}

// AC-0005-04-VERIFY-OK
func TestAC_0005_04_VerifyOK(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	a.Write(L1, "x")
	a.AddItem("a", L1)
	w.Settle()
	b := w.NewDevice("laptop")
	err := b.Setup("P1")
	jerr := b.Join()
	w.Settle()
	t.Logf("実際: 合言葉の誤り=%v、加わった誤り=%v、PC B の一覧=%s", err, jerr, b.ItemState("a"))
	if err != nil || jerr != nil || b.ItemState("a") != "listed" {
		t.Fatal("同じ合言葉で加われません")
	}
}

// AC-0005-05-VERIFY-NG
func TestAC_0005_05_VerifyNG(t *testing.T) {
	w := rinfra.NewWorld()
	w.AddDevice("desk", "P1")
	before := w.Cloud.Objects()
	writes := w.Cloud.Writes
	b := w.NewDevice("laptop")
	err := b.Setup("P2")
	jerr := b.Join()
	t.Logf("実際: 誤り=%v、保管庫の中身 %d→%d 件、書き込み %d→%d 回、加わる誤り=%v", err, len(before), len(w.Cloud.Objects()), writes, w.Cloud.Writes, jerr)
	if !errors.Is(err, application.ErrWrongPassphrase) || len(before) != len(w.Cloud.Objects()) || writes != w.Cloud.Writes || jerr == nil {
		t.Fatal("違う合言葉が受け付けられたか、保管庫が変わりました")
	}
}

// AC-0005-06-ONCE
func TestAC_0005_06_Once(t *testing.T) {
	const pass = "correct-horse-battery-staple-tomonari"
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", pass)
	b := w.AddDevice("laptop", pass)
	a.Write(L1, "v1")
	a.AddItem("a", L1)
	w.Settle()
	_ = b.SetLocation("a", L1)
	w.Settle()
	// 常駐を止めて動かし直す：PC の中に保管した鍵だけで続ける（合言葉は聞かない）。
	c, err := b.Keys.Load()
	if err != nil {
		t.Fatal(err)
	}
	b.Engine = restart(b)
	b.Engine.Cipher = c
	a.Write(L1, "after-restart")
	_, ok := w.Until(60e9, func() bool { return b.Has(L1, "after-restart") })
	key := b.KeyStore.Key
	keyInVault := w.VaultHasPlain(string(key)) || w.VaultHasPlain(base64.StdEncoding.EncodeToString(key)) || w.VaultHasPlain(pass)
	t.Logf("実際: 鍵を読めた=%v、同期を続けた=%v、保管庫に合言葉か鍵がある=%v", err == nil, ok, keyInVault)
	if !ok || keyInVault {
		t.Fatal("動かし直した後に続けられないか、保管庫に合言葉か鍵があります")
	}
}

// AC-0005-07-KEY-PRIVATE
func TestAC_0005_07_KeyPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Linux の受入基準")
	}
	dir := t.TempDir()
	ks := rinfra.KeyStore{Keyring: nil, FilePath: filepath.Join(dir, "tomonari", "key")}
	if err := ks.Save([]byte("0123456789abcdef0123456789abcdef")); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(ks.FilePath)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := ks.Load()
	t.Logf("実際: 鍵のファイルの権限=%o、読み戻せた=%v", fi.Mode().Perm(), len(got) == 32)
	if fi.Mode().Perm() != 0o600 {
		t.Fatal("鍵のファイルの権限が 0600 ではありません")
	}
}
