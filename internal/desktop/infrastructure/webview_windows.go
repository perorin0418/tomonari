package infrastructure

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/webview2"
	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"

	"github.com/perorin0418/tomonari/internal/desktop/application"
)

// ここは、画面の部品（WebView2）の呼び出しです。go-webview2 からは、部品を読み込む口と、関数の並び・イベントの受け口の型だけを使い、
// 呼び出しは自分で書きます。go-webview2 の edge は誤りが起きると実行ファイルごと終わり（同期も止まる）、webview2 の生成された
// 呼び出しは文字列を受け取れないためです（v1.0.23 のソースで確かめた）。どの呼び出しも、部品を作ったスレッドの上で行います。

// comError は、部品の呼び出しの結果（HRESULT）を誤りに置き換えます。
func comError(what string, hr uintptr) error {
	if int32(hr) >= 0 {
		return nil
	}
	return fmt.Errorf("画面の部品の %s に失敗：0x%08x", what, uint32(hr))
}

// comSink は、イベントの受け口が持つ参照の数え方です。受け口は webView が持ち続けるので、数えません。
type comSink struct{}

func (comSink) QueryInterface(_, _ uintptr) uintptr { return 0x80004002 } // E_NOINTERFACE
func (comSink) AddRef() uintptr                     { return 1 }
func (comSink) Release() uintptr                    { return 1 }

// webView は、窓 1 つの中の画面の部品です。
type webView struct {
	comSink
	hwnd    windows.HWND
	serve   func(uri string) (body []byte, status int, headers string)
	message func(source, text string)
	ready   func(error) // 画面を開けたか、開けなかったかを 1 回だけ返す
	failed  func()      // 画面の部品のプロセスが終わった

	env        *webview2.ICoreWebView2Environment
	controller *webview2.ICoreWebView2Controller
	view       *webview2.ICoreWebView2
	url        string
	keep       []any // 部品へ渡した受け口（渡している間、片付けられないように持つ）
}

// runtimeVersion は、WebView2 の実行環境の版です。無ければ ErrNoWebView です。
func runtimeVersion() (string, error) {
	v, err := webviewloader.GetAvailableCoreWebView2BrowserVersionString("")
	if err != nil {
		return "", fmt.Errorf("%w（%v）", application.ErrNoWebView, err)
	}
	if v == "" {
		return "", application.ErrNoWebView
	}
	return v, nil
}

// start は、部品を作り始めます。結果は、窓のスレッドの見回りの中で ready に届きます。
func (w *webView) start(dataDir, url string) error {
	w.url = url
	return webviewloader.CreateCoreWebView2EnvironmentWithOptions(w, webviewloader.WithUserDataFolder(dataDir), webviewloader.WithLanguage("ja"))
}

// EnvironmentCompleted は、実行環境を作り終えたときに呼ばれます。
func (w *webView) EnvironmentCompleted(code webviewloader.HRESULT, env *webviewloader.ICoreWebView2Environment) webviewloader.HRESULT {
	if env == nil {
		w.ready(comError("用意", uintptr(uint32(code))))
		return 0
	}
	w.env = (*webview2.ICoreWebView2Environment)(unsafe.Pointer(env))
	w.env.Vtbl.AddRef.Call(uintptr(unsafe.Pointer(w.env)))
	h := webview2.NewICoreWebView2CreateCoreWebView2ControllerCompletedHandler(w)
	w.keep = append(w.keep, h)
	hr, _, _ := w.env.Vtbl.CreateCoreWebView2Controller.Call(uintptr(unsafe.Pointer(w.env)), uintptr(w.hwnd), uintptr(unsafe.Pointer(h)))
	if err := comError("作成", hr); err != nil {
		w.ready(err)
	}
	return 0
}

// CreateCoreWebView2ControllerCompleted は、窓の中に部品を作り終えたときに呼ばれます。
func (w *webView) CreateCoreWebView2ControllerCompleted(code uintptr, c *webview2.ICoreWebView2Controller) uintptr {
	if c == nil {
		w.ready(errors.Join(comError("作成", code), errors.New("画面の部品を作れませんでした")))
		return 0
	}
	c.Vtbl.AddRef.Call(uintptr(unsafe.Pointer(c)))
	w.controller = c
	w.ready(w.setUp())
	return 0
}

// setUp は、設定を当て、イベントを受け取り、画面の中身を開きます。設定を 1 つでも当てられなければ、開きません（INV-0302）。
func (w *webView) setUp() error {
	this := uintptr(unsafe.Pointer(w.controller))
	hr, _, _ := w.controller.Vtbl.GetCoreWebView2.Call(this, uintptr(unsafe.Pointer(&w.view)))
	if err := comError("取り出し", hr); err != nil {
		return err
	}
	if err := w.settings(application.Settings()); err != nil {
		return err
	}
	view, v := uintptr(unsafe.Pointer(w.view)), w.view.Vtbl
	navigating := webview2.NewICoreWebView2NavigationStartingEventHandler(w)
	opening := webview2.NewICoreWebView2NewWindowRequestedEventHandler(w)
	permission := webview2.NewICoreWebView2PermissionRequestedEventHandler(w)
	received := webview2.NewICoreWebView2WebMessageReceivedEventHandler(w)
	resource := webview2.NewICoreWebView2WebResourceRequestedEventHandler(w)
	failing := webview2.NewICoreWebView2ProcessFailedEventHandler(w)
	w.keep = append(w.keep, navigating, opening, permission, received, resource, failing)
	var token webview2.EventRegistrationToken
	t := uintptr(unsafe.Pointer(&token))
	for _, s := range []struct {
		what string
		add  webview2.ComProc
		h    unsafe.Pointer
	}{
		{"移る先の見張り", v.AddNavigationStarting, unsafe.Pointer(navigating)},
		{"新しい窓の見張り", v.AddNewWindowRequested, unsafe.Pointer(opening)},
		{"許可の見張り", v.AddPermissionRequested, unsafe.Pointer(permission)},
		{"操作の受け取り", v.AddWebMessageReceived, unsafe.Pointer(received)},
		{"中身の受け渡し", v.AddWebResourceRequested, unsafe.Pointer(resource)},
		{"終わりの見張り", v.AddProcessFailed, unsafe.Pointer(failing)},
	} {
		hr, _, _ := s.add.Call(view, uintptr(s.h), t)
		if err := comError(s.what, hr); err != nil {
			return err
		}
	}
	filter, err := windows.UTF16PtrFromString(application.Origin + "/*")
	if err != nil {
		return err
	}
	hr, _, _ = v.AddWebResourceRequestedFilter.Call(view, uintptr(unsafe.Pointer(filter)), 0) // 0 はすべての種類
	if err := comError("中身の受け渡し", hr); err != nil {
		return err
	}
	w.resize()
	w.controller.Vtbl.PutIsVisible.Call(this, 1)
	return w.navigate(w.url)
}

func boolArg(b bool) uintptr {
	if b {
		return 1
	}
	return 0
}

// 設定の型は、後の版が前の版の関数の並びの後ろに足す形です。go-webview2 の型は後の版の分しか持たないので、番号で呼びます。
const (
	putAcceleratorKeys  = 24 // ICoreWebView2Settings3
	getPasswordAutosave = 25 // ICoreWebView2Settings4
	putPasswordAutosave = 26
	getAutofill         = 27
	putAutofill         = 28
)

// settings は、画面の部品の設定を当て、当たったかを読み返します。
func (w *webView) settings(want application.ScreenSettings) error {
	var s *webview2.ICoreWebView2Settings
	hr, _, _ := w.view.Vtbl.GetSettings.Call(uintptr(unsafe.Pointer(w.view)), uintptr(unsafe.Pointer(&s)))
	if err := comError("設定の取り出し", hr); err != nil {
		return err
	}
	this := uintptr(unsafe.Pointer(s))
	defer s.Vtbl.Release.Call(this)
	for _, p := range []struct {
		put webview2.ComProc
		on  bool
	}{
		{s.Vtbl.PutAreDevToolsEnabled, want.DevTools},
		{s.Vtbl.PutAreDefaultContextMenusEnabled, want.ContextMenus},
		{s.Vtbl.PutAreDefaultScriptDialogsEnabled, false},
		{s.Vtbl.PutAreHostObjectsAllowed, false},
		{s.Vtbl.PutIsStatusBarEnabled, false},
	} {
		hr, _, _ := p.put.Call(this, boolArg(p.on))
		if err := comError("設定", hr); err != nil {
			return err
		}
	}
	var s4 unsafe.Pointer
	iid := webview2.NewGUID("{cb56846c-4168-4d53-b04f-03b6d6796ff2}") // ICoreWebView2Settings4
	hr, _, _ = s.Vtbl.QueryInterface.Call(this, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&s4)))
	if err := comError("設定（合言葉の保存と自動入力を切る）", hr); err != nil {
		return err
	}
	table := *(**[putAutofill + 1]webview2.ComProc)(s4)
	defer table[2].Call(uintptr(s4))
	table[putAcceleratorKeys].Call(uintptr(s4), 0)
	for _, p := range []struct {
		put, get int
		on       bool
	}{{putPasswordAutosave, getPasswordAutosave, want.PasswordAutosave}, {putAutofill, getAutofill, want.Autofill}} {
		hr, _, _ := table[p.put].Call(uintptr(s4), boolArg(p.on))
		got := int32(-1)
		hr2, _, _ := table[p.get].Call(uintptr(s4), uintptr(unsafe.Pointer(&got)))
		if err := errors.Join(comError("設定", hr), comError("設定の読み返し", hr2)); err != nil {
			return err
		}
		if (got != 0) != p.on {
			return errors.New("合言葉の保存と自動入力を切れないので、画面を開きません")
		}
	}
	return nil
}

func (w *webView) navigate(url string) error {
	p, err := windows.UTF16PtrFromString(url)
	if err != nil {
		return err
	}
	hr, _, _ := w.view.Vtbl.Navigate.Call(uintptr(unsafe.Pointer(w.view)), uintptr(unsafe.Pointer(p)))
	return comError("画面の読み込み", hr)
}

// post は、画面へ文を送ります。
func (w *webView) post(text string) error {
	if w.view == nil {
		return nil
	}
	p, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return err
	}
	hr, _, _ := w.view.Vtbl.PostWebMessageAsString.Call(uintptr(unsafe.Pointer(w.view)), uintptr(unsafe.Pointer(p)))
	return comError("画面への答え", hr)
}

// resize は、部品を窓の大きさに合わせます。
func (w *webView) resize() {
	if w.controller == nil {
		return
	}
	var r webview2.RECT
	procGetClientRect.Call(uintptr(w.hwnd), uintptr(unsafe.Pointer(&r)))
	this := uintptr(unsafe.Pointer(w.controller))
	if runtime.GOARCH == "arm64" { // 16 バイトの値は、arm64 ではレジスター 2 つ、amd64 ではアドレスで渡す決まり
		words := (*[2]uintptr)(unsafe.Pointer(&r))
		w.controller.Vtbl.PutBounds.Call(this, words[0], words[1])
		return
	}
	w.controller.Vtbl.PutBounds.Call(this, uintptr(unsafe.Pointer(&r)))
}

func (w *webView) moved() {
	if w.controller != nil {
		w.controller.Vtbl.NotifyParentWindowPositionChanged.Call(uintptr(unsafe.Pointer(w.controller)))
	}
}

func (w *webView) focus() {
	if w.controller != nil {
		w.controller.Vtbl.MoveFocus.Call(uintptr(unsafe.Pointer(w.controller)), 0)
	}
}

// close は、部品を片付けます。合言葉を入れた画面も、ここで無くなります。
func (w *webView) close() {
	if w.view != nil {
		w.view.Vtbl.Release.Call(uintptr(unsafe.Pointer(w.view)))
	}
	if w.controller != nil {
		w.controller.Vtbl.Close.Call(uintptr(unsafe.Pointer(w.controller)))
		w.controller.Vtbl.Release.Call(uintptr(unsafe.Pointer(w.controller)))
	}
	if w.env != nil {
		w.env.Vtbl.Release.Call(uintptr(unsafe.Pointer(w.env)))
	}
	w.view, w.controller, w.env = nil, nil, nil
}

// comString は、文字列を返す呼び出し（this, LPWSTR*）の結果を読みます。
func comString(proc webview2.ComProc, this unsafe.Pointer) string {
	var p *uint16
	if hr, _, _ := proc.Call(uintptr(this), uintptr(unsafe.Pointer(&p))); int32(hr) < 0 || p == nil {
		return ""
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(p))
	return windows.UTF16PtrToString(p)
}

// NavigationStarting は、画面の中身のほかへ移るのを止めます（AC-0010-21）。
func (w *webView) NavigationStarting(_ *webview2.ICoreWebView2, a *webview2.ICoreWebView2NavigationStartingEventArgs) uintptr {
	if !application.AllowNavigation(comString(a.Vtbl.GetUri, unsafe.Pointer(a))) {
		a.Vtbl.PutCancel.Call(uintptr(unsafe.Pointer(a)), 1)
	}
	return 0
}

// NewWindowRequested は、新しい窓を開かせません。
func (w *webView) NewWindowRequested(_ *webview2.ICoreWebView2, a *webview2.ICoreWebView2NewWindowRequestedEventArgs) uintptr {
	a.Vtbl.PutHandled.Call(uintptr(unsafe.Pointer(a)), 1)
	return 0
}

// PermissionRequested は、カメラや位置などの許可をすべて断ります。
func (w *webView) PermissionRequested(_ *webview2.ICoreWebView2, a *webview2.ICoreWebView2PermissionRequestedEventArgs) uintptr {
	a.Vtbl.PutState.Call(uintptr(unsafe.Pointer(a)), 2) // 2 は断る
	return 0
}

// WebMessageReceived は、画面からの操作を受け取ります。
func (w *webView) WebMessageReceived(_ *webview2.ICoreWebView2, a *webview2.ICoreWebView2WebMessageReceivedEventArgs) uintptr {
	source, text := comString(a.Vtbl.GetSource, unsafe.Pointer(a)), comString(a.Vtbl.TryGetWebMessageAsString, unsafe.Pointer(a))
	w.message(source, text)
	return 0
}

// WebResourceRequested は、画面の中身（実行ファイルに埋め込んだファイル）を返します。ネットには出ません。
func (w *webView) WebResourceRequested(_ *webview2.ICoreWebView2, a *webview2.ICoreWebView2WebResourceRequestedEventArgs) uintptr {
	var req *webview2.ICoreWebView2WebResourceRequest
	if hr, _, _ := a.Vtbl.GetRequest.Call(uintptr(unsafe.Pointer(a)), uintptr(unsafe.Pointer(&req))); int32(hr) < 0 || req == nil {
		return 0
	}
	defer req.Vtbl.Release.Call(uintptr(unsafe.Pointer(req)))
	body, status, headers := w.serve(comString(req.Vtbl.GetUri, unsafe.Pointer(req)))
	stream := uintptr(0)
	if len(body) > 0 {
		stream, _, _ = procSHCreateMemStream.Call(uintptr(unsafe.Pointer(&body[0])), uintptr(len(body)))
	}
	reason, _ := windows.UTF16PtrFromString("OK")
	head, err := windows.UTF16PtrFromString(headers)
	if err != nil {
		return 0
	}
	var res *webview2.ICoreWebView2WebResourceResponse
	w.env.Vtbl.CreateWebResourceResponse.Call(uintptr(unsafe.Pointer(w.env)), stream, uintptr(status),
		uintptr(unsafe.Pointer(reason)), uintptr(unsafe.Pointer(head)), uintptr(unsafe.Pointer(&res)))
	if stream != 0 {
		releaseUnknown(stream)
	}
	if res != nil {
		a.Vtbl.PutResponse.Call(uintptr(unsafe.Pointer(a)), uintptr(unsafe.Pointer(res)))
		res.Vtbl.Release.Call(uintptr(unsafe.Pointer(res)))
	}
	return 0
}

// releaseUnknown は、部品（IUnknown）を手放します。
func releaseUnknown(p uintptr) {
	table := **(**[3]uintptr)(unsafe.Pointer(&p))
	_, _, _ = syscall.SyscallN(table[2], p)
}

// ProcessFailed は、画面の部品のプロセスが終わったことを受けて、窓を閉じます（開き直せば使える）。
func (w *webView) ProcessFailed(_ *webview2.ICoreWebView2, _ *webview2.ICoreWebView2ProcessFailedEventArgs) uintptr {
	w.failed()
	return 0
}
