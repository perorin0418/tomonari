package infrastructure

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/perorin0418/tomonari/internal/desktop/application"
	"github.com/perorin0418/tomonari/internal/desktop/domain"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	shlwapi  = windows.NewLazySystemDLL("shlwapi.dll")

	procRegisterClassEx          = user32.NewProc("RegisterClassExW")
	procCreateWindowEx           = user32.NewProc("CreateWindowExW")
	procDefWindowProc            = user32.NewProc("DefWindowProcW")
	procDestroyWindow            = user32.NewProc("DestroyWindow")
	procShowWindow               = user32.NewProc("ShowWindow")
	procIsIconic                 = user32.NewProc("IsIconic")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procSetWindowPos             = user32.NewProc("SetWindowPos")
	procGetClientRect            = user32.NewProc("GetClientRect")
	procGetMessage               = user32.NewProc("GetMessageW")
	procTranslateMessage         = user32.NewProc("TranslateMessage")
	procDispatchMessage          = user32.NewProc("DispatchMessageW")
	procPostMessage              = user32.NewProc("PostMessageW")
	procPostQuitMessage          = user32.NewProc("PostQuitMessage")
	procSendMessage              = user32.NewProc("SendMessageW")
	procLoadCursor               = user32.NewProc("LoadCursorW")
	procCreateIconFromResourceEx = user32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon              = user32.NewProc("DestroyIcon")
	procGetDpiForWindow          = user32.NewProc("GetDpiForWindow")
	procSetDpiAwareness          = user32.NewProc("SetProcessDpiAwarenessContext")
	procGetModuleHandle          = kernel32.NewProc("GetModuleHandleW")
	procSHCreateMemStream        = shlwapi.NewProc("SHCreateMemStream")
)

const (
	wmDestroy       = 0x0002
	wmMove          = 0x0003
	wmSize          = 0x0005
	wmSetFocus      = 0x0007
	wmClose         = 0x0010
	wmGetMinMaxInfo = 0x0024
	wmSetIcon       = 0x0080
	wmDpiChanged    = 0x02E0
	wmJobs          = 0x8001 // WM_APP+1：ほかのスレッドから頼まれた仕事をする

	windowWidth, windowHeight       = 1040, 720
	windowMinWidth, windowMinHeight = 420, 480
	openLimit                       = 30 * time.Second
)

var dpiOnce sync.Once

// sharp は、画面の拡大率に合わせて、文字をにじませずに描くよう頼みます。
func sharp() {
	dpiOnce.Do(func() {
		if procSetDpiAwareness.Find() == nil {
			procSetDpiAwareness.Call(^uintptr(3)) // -4：モニターごとの拡大率に合わせる（V2）
		}
	})
}

// Window は、画面の窓です。窓は 1 つだけで、専用のスレッドの上で動きます。
type Window struct {
	dataDir string
	serve   func(uri string) ([]byte, int, string)
	handle  func(source, message string) string
	onErr   func(error)

	mu   sync.Mutex
	pane *pane // 開いている窓
}

// NewWindow は、画面の窓を作ります。serve は画面の中身を返し、handle は画面からの操作に答えます。
func NewWindow(dataDir string, serve func(uri string) ([]byte, int, string), handle func(source, message string) string, onErr func(error)) *Window {
	sharp()
	return &Window{dataDir: dataDir, serve: serve, handle: handle, onErr: onErr}
}

// Open は、画面を開きます。もう開いていれば、前に出して、そのページにします。
func (w *Window) Open(page application.Page) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if p := w.pane; p != nil && p.do(func() { p.show(page) }) {
		return nil
	}
	if _, err := runtimeVersion(); err != nil {
		return err
	}
	if err := os.MkdirAll(w.dataDir, 0o700); err != nil {
		return err
	}
	p := &pane{owner: w, opened: make(chan error, 1), closed: make(chan struct{})}
	go p.run(page)
	select {
	case err := <-p.opened:
		if err != nil {
			<-p.closed
			return err
		}
	case <-time.After(openLimit):
		p.do(func() { procDestroyWindow.Call(uintptr(p.hwnd)) })
		return fmt.Errorf("%s たっても画面を開けませんでした", openLimit)
	}
	w.pane = p
	return nil
}

// Close は、開いている窓を閉じ、片付くまで（長くて 5 秒）待ちます。
func (w *Window) Close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	p := w.pane
	w.pane = nil
	if p == nil || !p.do(func() { procDestroyWindow.Call(uintptr(p.hwnd)) }) {
		return
	}
	select {
	case <-p.closed:
	case <-time.After(5 * time.Second):
	}
}

// pane は、開いている窓 1 つです。hwnd と web は、窓のスレッドだけが触ります。
type pane struct {
	owner  *Window
	hwnd   windows.HWND
	web    *webView
	icon   uintptr
	opened chan error
	told   bool
	closed chan struct{}

	mu    sync.Mutex
	jobs  []func()
	alive bool
}

// do は、窓のスレッドで f を動かすよう頼みます。窓がもう無ければ false です。
func (p *pane) do(f func()) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.alive {
		return false
	}
	p.jobs = append(p.jobs, f)
	r, _, _ := procPostMessage.Call(uintptr(p.hwnd), wmJobs, 0, 0)
	return r != 0
}

func (p *pane) work() {
	p.mu.Lock()
	jobs := p.jobs
	p.jobs = nil
	p.mu.Unlock()
	for _, f := range jobs {
		f()
	}
}

func (p *pane) tell(err error) {
	if !p.told {
		p.told = true
		p.opened <- err
	}
	if err != nil && p.hwnd != 0 {
		p.do(func() { procDestroyWindow.Call(uintptr(p.hwnd)) })
	}
}

var (
	panes     sync.Map // hwnd → *pane
	classOnce sync.Once
	className = windows.StringToUTF16Ptr("tomonari-window")
	windowsMu sync.Mutex
	creating  *pane // CreateWindowEx の途中に届く知らせの宛先
)

type wndClassEx struct {
	Size, Style                        uint32
	WndProc                            uintptr
	ClsExtra, WndExtra                 int32
	Instance, Icon, Cursor, Background uintptr
	MenuName, ClassName                *uint16
	IconSm                             uintptr
}

type point struct{ X, Y int32 }

type message struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
	Private uint32
}

type minMaxInfo struct{ Reserved, MaxSize, MaxPosition, MinTrackSize, MaxTrackSize point }

func instance() uintptr { h, _, _ := procGetModuleHandle.Call(0); return h }

// run は、窓を作り、閉じるまで窓の知らせを処理します。
func (p *pane) run(page application.Page) {
	runtime.LockOSThread() // 放さないので、終わるとスレッドも終わる
	defer close(p.closed)
	defer func() { p.tell(errors.New("画面を開く前に窓が閉じました")) }()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err == nil {
		defer windows.CoUninitialize()
	}
	classOnce.Do(func() {
		cursor, _, _ := procLoadCursor.Call(0, 32512) // 矢印
		c := wndClassEx{WndProc: windows.NewCallback(windowProc), Instance: instance(), Cursor: cursor, Background: 6, ClassName: className}
		c.Size = uint32(unsafe.Sizeof(c))
		procRegisterClassEx.Call(uintptr(unsafe.Pointer(&c)))
	})
	const overlapped, useDefault = 0x00CF0000, 0x80000000
	title := windows.StringToUTF16Ptr("tomonari")
	windowsMu.Lock()
	creating = p
	h, _, err := procCreateWindowEx.Call(0, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(title)), overlapped,
		useDefault, useDefault, windowWidth, windowHeight, 0, 0, instance(), 0)
	creating = nil
	windowsMu.Unlock()
	if h == 0 {
		p.tell(fmt.Errorf("窓を作れません：%w", err))
		return
	}
	defer panes.Delete(h)
	p.mu.Lock()
	p.alive = true
	p.mu.Unlock()
	s := p.scale()
	procSetWindowPos.Call(h, 0, 0, 0, uintptr(windowWidth*s/96), uintptr(windowHeight*s/96), 0x0002|0x0004) // 位置と重なりは変えない
	p.setIcon()

	p.web = &webView{hwnd: p.hwnd, serve: p.owner.serve, message: p.receive, ready: func(err error) {
		if err == nil {
			procShowWindow.Call(h, 5)
			procSetForegroundWindow.Call(h)
			p.web.focus()
		}
		p.tell(err)
	}, failed: func(kind int32) {
		if kind != 0 && kind != 1 { // 0 は部品の本体、1 は画面を描くプロセス。ほか（GPU など）は、部品が自分で立て直す
			p.owner.onErr(fmt.Errorf("画面の部品の一部が終わりました（種類 %d）。画面はそのまま使えます", kind))
			return
		}
		p.owner.onErr(errors.New("画面の部品が終わったので、画面を閉じました（同期は続けています）"))
		p.do(func() { procDestroyWindow.Call(h) })
	}}
	if err := p.web.start(p.owner.dataDir, application.Origin+"/#"+string(page)); err != nil {
		p.tell(err)
	}
	var m message
	for {
		r, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
	if p.icon != 0 {
		procDestroyIcon.Call(p.icon)
	}
}

// receive は、画面からの操作を、窓を固めないように別に行い、答えを窓のスレッドから返します。
func (p *pane) receive(source, text string) {
	go func() {
		reply := p.owner.handle(source, text)
		if reply == "" {
			return
		}
		p.do(func() {
			if err := p.web.post(reply); err != nil {
				p.owner.onErr(err)
			}
		})
	}()
}

func (p *pane) show(page application.Page) {
	if r, _, _ := procIsIconic.Call(uintptr(p.hwnd)); r != 0 {
		procShowWindow.Call(uintptr(p.hwnd), 9) // 元の大きさに戻す
	}
	procSetForegroundWindow.Call(uintptr(p.hwnd))
	if err := p.web.post(`{"goto":"` + string(page) + `"}`); err != nil {
		p.owner.onErr(err)
	}
}

func (p *pane) scale() int {
	if procGetDpiForWindow.Find() == nil {
		if d, _, _ := procGetDpiForWindow.Call(uintptr(p.hwnd)); d != 0 {
			return int(d)
		}
	}
	return 96
}

func (p *pane) setIcon() {
	img := IconImage(domain.IconOK, 32)
	p.icon, _, _ = procCreateIconFromResourceEx.Call(uintptr(unsafe.Pointer(&img[0])), uintptr(len(img)), 1, 0x00030000, 32, 32, 0)
	if p.icon != 0 {
		procSendMessage.Call(uintptr(p.hwnd), wmSetIcon, 0, p.icon)
		procSendMessage.Call(uintptr(p.hwnd), wmSetIcon, 1, p.icon)
	}
}

// windowProc は、窓への知らせを受けます。
func windowProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	var p *pane
	if v, ok := panes.Load(hwnd); ok {
		p = v.(*pane)
	} else if creating != nil && creating.hwnd == 0 {
		p = creating
		p.hwnd = windows.HWND(hwnd)
		panes.Store(hwnd, p)
	}
	if p != nil {
		switch msg {
		case wmJobs:
			p.work()
			return 0
		case wmSize:
			if p.web != nil {
				p.web.resize()
			}
			return 0
		case wmMove:
			if p.web != nil {
				p.web.moved()
			}
		case wmSetFocus:
			if p.web != nil {
				p.web.focus()
			}
			return 0
		case wmGetMinMaxInfo:
			i := *(**minMaxInfo)(unsafe.Pointer(&lParam))
			s := p.scale()
			i.MinTrackSize = point{int32(windowMinWidth * s / 96), int32(windowMinHeight * s / 96)}
			return 0
		case wmDpiChanged:
			r := *(**[4]int32)(unsafe.Pointer(&lParam))
			procSetWindowPos.Call(hwnd, 0, uintptr(r[0]), uintptr(r[1]), uintptr(r[2]-r[0]), uintptr(r[3]-r[1]), 0x0004|0x0010)
			return 0
		case wmClose:
			procDestroyWindow.Call(hwnd)
			return 0
		case wmDestroy:
			p.mu.Lock()
			p.alive, p.jobs = false, nil
			p.mu.Unlock()
			if p.web != nil {
				p.web.close()
			}
			procPostQuitMessage.Call(0)
			return 0
		}
	}
	r, _, _ := procDefWindowProc.Call(hwnd, msg, wParam, lParam)
	return r
}
