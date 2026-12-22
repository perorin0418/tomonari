package infrastructure

import (
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ここは、COM の部品（WebView2）を呼ぶ最小の口です。go-webview2 v1.0.23 からは、実行環境を読み込む webviewloader だけを使います。
// pkg/webview2 は読み込んだだけで異常終了し（CI の Windows で確かめた）、pkg/edge は誤りが起きると実行ファイルごと終わる
// （同期も止まる）ので使いません。関数の番号は、WebView2 の公開の定義（WebView2.idl）の並びのとおりです。

// com は、COM の部品です。先頭に、関数の表へのポインターがあります。
type com struct {
	table *[64]uintptr
}

// call は、表の n 番目の関数を呼びます。
//
//go:uintptrescapes
func (c *com) call(n int, args ...uintptr) uintptr {
	r, _, _ := syscall.SyscallN(c.table[n], append([]uintptr{uintptr(unsafe.Pointer(c))}, args...)...)
	return r
}

// すべての部品に共通の関数。
const (
	comQuery   = 0
	comAddRef  = 1
	comRelease = 2
)

func (c *com) release() {
	if c != nil {
		c.call(comRelease)
	}
}

// text は、文字列を返す関数（引数は受け取り場所だけ）の結果を読みます。
func (c *com) text(n int) string {
	var p *uint16
	if hr := c.call(n, uintptr(unsafe.Pointer(&p))); int32(hr) < 0 || p == nil {
		return ""
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(p))
	return windows.UTF16PtrToString(p)
}

// comError は、部品の呼び出しの結果（HRESULT）を誤りに置き換えます。
func comError(what string, hr uintptr) error {
	if int32(hr) >= 0 {
		return nil
	}
	return fmt.Errorf("画面の部品の %s に失敗：0x%08x", what, uint32(hr))
}

// sink は、部品からの知らせ（イベントと、終わった知らせ）の受け口です。どの知らせも、値を 2 つまで受け取ります。
// 受け口は、部品がある間は webView が持ち続けるので、参照は数えません。
type sink struct {
	table *[4]uintptr
	f     func(a, b uintptr)
}

var sinkTable = [4]uintptr{
	windows.NewCallback(func(_, _, _ uintptr) uintptr { return 0x80004002 }), // E_NOINTERFACE：ほかの形では使えない
	windows.NewCallback(func(_ uintptr) uintptr { return 1 }),
	windows.NewCallback(func(_ uintptr) uintptr { return 1 }),
	windows.NewCallback(func(s *sink, a, b uintptr) uintptr { s.f(a, b); return 0 }),
}

func newSink(f func(a, b uintptr)) *sink { return &sink{&sinkTable, f} }

// asCom は、部品から受け取ったアドレスを部品として扱います。
func asCom(p uintptr) *com { return *(**com)(unsafe.Pointer(&p)) }
