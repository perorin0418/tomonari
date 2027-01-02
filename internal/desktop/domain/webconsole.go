package domain

import "fmt"

// WebState は、ブラウザーの画面（gui-serve）の状態です。
type WebState string

// ブラウザーの画面の状態の種類。
const (
	WebStarting WebState = "starting" // 待ち受ける前
	WebServing  WebState = "serving"  // 応答している
	WebExited   WebState = "exited"   // 終わった
)

// WebConsole は、ブラウザーの画面を配る 1 つの gui-serve です（INV-0XFAMCVM）。
type WebConsole struct{ state WebState }

// NewWebConsole は、これから待ち受ける gui-serve を作ります。
func NewWebConsole() *WebConsole { return &WebConsole{state: WebStarting} }

// State は今の状態です。
func (w *WebConsole) State() WebState { return w.state }

func (w *WebConsole) move(command string, from, to WebState) error {
	if w.state != from {
		return fmt.Errorf("gui-serve の状態 %s では %s できません", w.state, command)
	}
	w.state = to
	return nil
}

// Serve は、待ち受けられたので、応答を始めます。
func (w *WebConsole) Serve() error { return w.move("serve", WebStarting, WebServing) }

// RefuseStart は、待ち受けられないので、応答せずに終わります。
func (w *WebConsole) RefuseStart() error { return w.move("refuse_start", WebStarting, WebExited) }

// Stop は、Ctrl+C などの合図で終わります。
func (w *WebConsole) Stop() error { return w.move("stop", WebServing, WebExited) }

// ExitForReplaced は、実行ファイルが入れ替わったので終わります（INV-0XFAMDS0）。
func (w *WebConsole) ExitForReplaced() error {
	return w.move("exit_for_replaced", WebServing, WebExited)
}
