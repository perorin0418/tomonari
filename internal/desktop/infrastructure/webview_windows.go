package infrastructure

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"

	"github.com/perorin0418/tomonari/internal/desktop/application"
)

// 使う関数の番号（WebView2.idl の並び）。
const (
	envCreateController = 3
	envCreateResponse   = 4

	controllerPutVisible = 4
	controllerPutBounds  = 6
	controllerMoveFocus  = 12
	controllerMoved      = 23
	controllerClose      = 24
	controllerGetView    = 25

	viewGetSettings  = 3
	viewNavigate     = 5
	viewOnNavigating = 7
	viewOnPermission = 23
	viewOnFailed     = 25
	viewPost         = 33
	viewOnMessage    = 34
	viewOnNewWindow  = 44
	viewOnResource   = 55
	viewAddFilter    = 57

	navigationURI = 3
	navigationPut = 8 // 移るのをやめるか
	newWindowPut  = 6 // 扱い済みにするか
	permissionPut = 7
	messageSource = 3
	messageText   = 5
	resourceGet   = 3
	resourcePut   = 5
	requestURI    = 3
	failedKind    = 3

	settingsPutDialogs     = 8
	settingsPutStatusBar   = 10
	settingsPutDevTools    = 12
	settingsPutMenus       = 14
	settingsPutHostObjects = 16
	settingsPutKeys        = 24 // ここから下は ICoreWebView2Settings4（前の版の並びの後ろに続く）
	settingsGetPassword    = 25
	settingsPutPassword    = 26
	settingsGetAutofill    = 27
	settingsPutAutofill    = 28
)

// settings4 は、ICoreWebView2Settings4 の識別です。
var settings4 = windows.GUID{Data1: 0xcb56846c, Data2: 0x4168, Data3: 0x4d53, Data4: [8]byte{0xb0, 0x4f, 0x03, 0xb6, 0xd6, 0x79, 0x6f, 0xf2}}

// webView は、窓 1 つの中の画面の部品です。どの呼び出しも、窓のスレッドの上で行います。
type webView struct {
	hwnd    windows.HWND
	serve   func(uri string) (body []byte, status int, headers string)
	message func(source, text string)
	ready   func(error)      // 画面を開けたか、開けなかったかを返す
	failed  func(kind int32) // 画面の部品のプロセスが 1 つ終わった

	env, controller, view *com
	url                   string
	keep                  []*sink // 部品へ渡した受け口（渡している間、片付けられないように持つ）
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

func (w *webView) sink(f func(a, b uintptr)) uintptr {
	s := newSink(f)
	w.keep = append(w.keep, s)
	return uintptr(unsafe.Pointer(s))
}

// EnvironmentCompleted は、実行環境を作り終えたときに呼ばれます。
func (w *webView) EnvironmentCompleted(code webviewloader.HRESULT, env *webviewloader.ICoreWebView2Environment) webviewloader.HRESULT {
	if env == nil {
		w.ready(errors.Join(comError("用意", uintptr(uint32(code))), errors.New("画面の部品を用意できませんでした")))
		return 0
	}
	w.env = (*com)(unsafe.Pointer(env))
	w.env.call(comAddRef)
	hr := w.env.call(envCreateController, uintptr(w.hwnd), w.sink(func(code, controller uintptr) {
		if controller == 0 {
			w.ready(errors.Join(comError("作成", code), errors.New("画面の部品を作れませんでした")))
			return
		}
		w.controller = asCom(controller)
		w.controller.call(comAddRef)
		w.ready(w.setUp())
	}))
	if err := comError("作成", hr); err != nil {
		w.ready(err)
	}
	return 0
}

// setUp は、設定を当て、イベントを受け取り、画面の中身を開きます。設定を 1 つでも当てられなければ、開きません（INV-0302）。
func (w *webView) setUp() error {
	if err := comError("取り出し", w.controller.call(controllerGetView, uintptr(unsafe.Pointer(&w.view)))); err != nil {
		return err
	}
	if err := w.settings(application.Settings()); err != nil {
		return err
	}
	for _, s := range []struct {
		what string
		add  int
		f    func(sender, args uintptr)
	}{
		{"移る先の見張り", viewOnNavigating, w.navigating},
		{"新しい窓の見張り", viewOnNewWindow, func(_, a uintptr) { asCom(a).call(newWindowPut, 1) }}, // 開かせない
		{"許可の見張り", viewOnPermission, func(_, a uintptr) { asCom(a).call(permissionPut, 2) }}, // 2 は断る（カメラや位置など）
		{"操作の受け取り", viewOnMessage, func(_, a uintptr) { w.message(asCom(a).text(messageSource), asCom(a).text(messageText)) }},
		{"中身の受け渡し", viewOnResource, w.resource},
		{"終わりの見張り", viewOnFailed, func(_, a uintptr) {
			kind := int32(-1)
			asCom(a).call(failedKind, uintptr(unsafe.Pointer(&kind)))
			w.failed(kind)
		}},
	} {
		var token int64
		if err := comError(s.what, w.view.call(s.add, w.sink(s.f), uintptr(unsafe.Pointer(&token)))); err != nil {
			return err
		}
	}
	filter, err := windows.UTF16PtrFromString(application.Origin + "/*")
	if err != nil {
		return err
	}
	if err := comError("中身の受け渡し", w.view.call(viewAddFilter, uintptr(unsafe.Pointer(filter)), 0)); err != nil { // 0 はすべての種類
		return err
	}
	w.resize()
	w.controller.call(controllerPutVisible, 1)
	return w.navigate(w.url)
}

func boolArg(b bool) uintptr {
	if b {
		return 1
	}
	return 0
}

// settings は、画面の部品の設定を当て、合言葉に関わるものは当たったかを読み返します。
func (w *webView) settings(want application.ScreenSettings) error {
	var base, s *com
	if err := comError("設定の取り出し", w.view.call(viewGetSettings, uintptr(unsafe.Pointer(&base)))); err != nil {
		return err
	}
	defer base.release()
	hr := base.call(comQuery, uintptr(unsafe.Pointer(&settings4)), uintptr(unsafe.Pointer(&s)))
	if err := comError("設定（合言葉の保存と自動入力を切る）", hr); err != nil {
		return err
	}
	defer s.release()
	for _, p := range []struct {
		put int
		on  bool
	}{
		{settingsPutDevTools, want.DevTools}, {settingsPutMenus, want.ContextMenus}, {settingsPutDialogs, false}, {settingsPutHostObjects, false},
		{settingsPutStatusBar, false}, {settingsPutKeys, false}, {settingsPutPassword, want.PasswordAutosave}, {settingsPutAutofill, want.Autofill},
	} {
		if err := comError("設定", s.call(p.put, boolArg(p.on))); err != nil {
			return err
		}
	}
	for _, p := range []struct {
		get  int
		want bool
	}{{settingsGetPassword, want.PasswordAutosave}, {settingsGetAutofill, want.Autofill}} {
		got := int32(-1)
		if err := comError("設定の読み返し", s.call(p.get, uintptr(unsafe.Pointer(&got)))); err != nil {
			return err
		}
		if (got != 0) != p.want {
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
	return comError("画面の読み込み", w.view.call(viewNavigate, uintptr(unsafe.Pointer(p))))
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
	return comError("画面への答え", w.view.call(viewPost, uintptr(unsafe.Pointer(p))))
}

type rect struct{ Left, Top, Right, Bottom int32 }

// resize は、部品を窓の大きさに合わせます。
func (w *webView) resize() {
	if w.controller == nil {
		return
	}
	var r rect
	procGetClientRect.Call(uintptr(w.hwnd), uintptr(unsafe.Pointer(&r)))
	if runtime.GOARCH == "arm64" { // 16 バイトの値は、arm64 ではレジスター 2 つ、amd64 ではアドレスで渡す決まり
		words := (*[2]uintptr)(unsafe.Pointer(&r))
		w.controller.call(controllerPutBounds, words[0], words[1])
		return
	}
	w.controller.call(controllerPutBounds, uintptr(unsafe.Pointer(&r)))
}

func (w *webView) moved() {
	if w.controller != nil {
		w.controller.call(controllerMoved)
	}
}

func (w *webView) focus() {
	if w.controller != nil {
		w.controller.call(controllerMoveFocus, 0)
	}
}

// close は、部品を片付けます。合言葉を入れた画面も、ここで無くなります。
func (w *webView) close() {
	w.view.release()
	if w.controller != nil {
		w.controller.call(controllerClose)
		w.controller.release()
	}
	w.env.release()
	w.view, w.controller, w.env = nil, nil, nil
}

// navigating は、画面の中身のほかへ移るのを止めます（AC-0010-21）。
func (w *webView) navigating(_, a uintptr) {
	if !application.AllowNavigation(asCom(a).text(navigationURI)) {
		asCom(a).call(navigationPut, 1)
	}
}

// resource は、画面の中身（実行ファイルに埋め込んだファイル）を返します。ネットには出ません。
func (w *webView) resource(_, a uintptr) {
	var req, res *com
	if hr := asCom(a).call(resourceGet, uintptr(unsafe.Pointer(&req))); int32(hr) < 0 || req == nil {
		return
	}
	defer req.release()
	body, status, headers := w.serve(req.text(requestURI))
	stream := uintptr(0)
	if len(body) > 0 {
		stream, _, _ = procSHCreateMemStream.Call(uintptr(unsafe.Pointer(&body[0])), uintptr(len(body)))
	}
	if stream != 0 {
		defer asCom(stream).release()
	}
	reason, _ := windows.UTF16PtrFromString("OK")
	head, err := windows.UTF16PtrFromString(headers)
	if err != nil {
		return
	}
	w.env.call(envCreateResponse, stream, uintptr(status), uintptr(unsafe.Pointer(reason)), uintptr(unsafe.Pointer(head)), uintptr(unsafe.Pointer(&res)))
	if res != nil {
		asCom(a).call(resourcePut, uintptr(unsafe.Pointer(res)))
		res.release()
	}
}
