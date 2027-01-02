package application

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"time"

	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	uapp "github.com/perorin0418/tomonari/internal/update/application"

	"github.com/perorin0418/tomonari/internal/desktop/domain"
)

// 断るときの文です。
const (
	// ReplacedText は、実行ファイルが入れ替わった後の呼び出しに返す文です（INV-0XFAMDS0）。
	ReplacedText = "tomonari の実行ファイルが置き換わりました。gui-serve の端末で、もう一度 tomonari gui-serve を実行してください"
	// ClosingText は、終わるところで受けた呼び出しに返す文です。
	ClosingText = "gui-serve は終了するところなので、この操作は受け付けません"
	// replacedAsk は、画面が読み直しをやめる印です。
	replacedAsk = "replaced"
)

// readOps は、画面が読み直しに使う、何も書かない操作です。
var readOps = map[string]bool{"status": true, "item list": true, "screen": true, "log": true}

// Console は、ブラウザーの画面の操作を受ける口です（集約 WebConsole）。
type Console struct {
	Desk *Desk // Browser を持つ
	// Exe は、実行ファイルが起動したときと同じかを返します。
	Exe uapp.RunningExecutable
	// Out は、端末への出力です。
	Out io.Writer
	// Every は、実行ファイルを見る間隔です。
	Every time.Duration
	// Linger は、入れ替わりに気づいてから、開いている画面に断りを返し続ける長さです。
	Linger time.Duration

	mu       sync.Mutex
	web      *domain.WebConsole
	closing  bool
	replaced chan struct{} // 入れ替わりに気づいたら閉じる
	old      bool
	running  int
	writing  int // そのうち、読むだけでない操作
	inflight sync.WaitGroup

	prep    sync.Mutex // 部品の用意
	ready   bool
	set     rapp.Settings
	trouble struct {
		sync.Mutex
		text string
	}
}

// NewConsole は、desk の操作をブラウザーに出す口を作ります。desk.Browser は必ず要ります。
func NewConsole(desk *Desk, exe uapp.RunningExecutable, out io.Writer) *Console {
	c := &Console{Desk: desk, Exe: exe, Out: out, Every: 2 * time.Second, Linger: 10 * time.Second, web: domain.NewWebConsole(), replaced: make(chan struct{})}
	desk.Browser.Trouble = func() string {
		c.trouble.Lock()
		defer c.trouble.Unlock()
		return c.trouble.text
	}
	return c
}

// State は今の状態です。
func (c *Console) State() domain.WebState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.web.State()
}

// Serve は、待ち受けられたので、保管庫の部品を用意して応答を始めます。用意できなくても始めます（INV-0XFAMCVM）。
func (c *Console) Serve() error {
	c.prepare(false)
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.web.Serve()
}

// RefuseStart は、待ち受けられないので終わります。
func (c *Console) RefuseStart() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.web.RefuseStart()
}

// prepare は、保管庫の部品が用意できていないか、設定が変わったときに用意し直します（INV-0XFAMCVM）。
// again なら、設定が同じでも用意し直します。端末で AWS の認証情報や合言葉が直されていることがあるためです。
func (c *Console) prepare(again bool) {
	c.prep.Lock()
	defer c.prep.Unlock()
	note := func(text string) {
		c.trouble.Lock()
		defer c.trouble.Unlock()
		c.trouble.text = text
	}
	set, ok, err := c.Desk.Vault.Current()
	if err != nil || !ok { // 読めない理由は、状態の答えが出す
		c.ready = false
		note("")
		return
	}
	if !again && c.ready && set == c.set {
		return
	}
	err = c.Desk.Vault.Attach()
	c.set, c.ready = set, err == nil && c.Desk.Engine.KeyReady()
	if err != nil {
		note(c.Desk.text(err.Error()))
		return
	}
	note("")
}

// enter は、操作を 1 つ受け付けます。断るなら、その答えを返します。alone は、同じ種類（読むだけか、そうでないか）で、
// ほかに進行中の操作が無いことです。読むだけの操作では、どの操作も無いことです。
func (c *Console) enter(read bool) (alone bool, refused *Reply) {
	same := c.Exe.Same()
	c.mu.Lock()
	defer c.mu.Unlock()
	if !same {
		c.replace()
	}
	switch {
	case c.old:
		return false, &Reply{Reply: true, Error: ReplacedText, Ask: replacedAsk}
	case c.closing || c.web.State() != domain.WebServing:
		return false, &Reply{Reply: true, Error: ClosingText}
	}
	c.inflight.Add(1)
	c.running++
	if read {
		return c.running == 1, nil
	}
	c.writing++
	return c.writing == 1, nil
}

func (c *Console) leave(read bool) {
	c.mu.Lock()
	c.running--
	if !read {
		c.writing--
	}
	c.mu.Unlock()
	c.inflight.Done()
}

// replace は、入れ替わりに気づいたことを 1 回だけ端末に出します。c.mu を取って呼びます。
func (c *Console) replace() {
	if c.old {
		return
	}
	c.old = true
	close(c.replaced)
	fmt.Fprintln(c.Out, "tomonari: 実行ファイルが置き換わったので終了します。もう一度 tomonari gui-serve を実行してください")
}

// reads は、何も書かない操作かを返します。選び待ちは、開いた画面の見直し（watch）だけが読むだけです。
func (r request) reads() bool {
	if r.Op == "pending" {
		var p params
		return json.Unmarshal(r.Args, &p) == nil && p.Watch
	}
	return readOps[r.Op]
}

// Handle は、画面からの頼みの JSON を行って、答えの JSON を返します。読めない頼みには答えません（空を返す）。
// 頼みの中身には合言葉が入りうるので、どこにも出しません（INV-0XFAMD7R）。
func (c *Console) Handle(message []byte) string {
	var r request
	if err := json.Unmarshal(message, &r); err != nil || r.Op == "" {
		return ""
	}
	read := r.reads()
	alone, refused := c.enter(read)
	if refused != nil {
		refused.ID = r.ID
		return encode(*refused)
	}
	defer c.leave(read)
	// 読み直しは、ほかの操作が無いときだけ用意し直す（操作の途中では、待たされる）。読むだけでない操作は、ほかに
	// 進行中の書く操作が無ければ、設定が同じでも作り直す。
	if !read || alone {
		c.prepare(!read && alone)
	}
	return encode(c.Desk.answer(r))
}

// Run は、ctx が終わるか実行ファイルが入れ替わるまで待ち、新しい操作を断って、進行中の操作が済んでから戻ります
// （INV-0XFAMCVM・INV-0XFAMDS0）。
func (c *Console) Run(ctx context.Context) error {
	tick := time.NewTicker(c.Every)
	defer tick.Stop()
wait:
	for {
		select {
		case <-ctx.Done():
			break wait
		case <-c.replaced:
			select { // 開いている画面が、起動し直す案内を受け取れるようにする
			case <-ctx.Done():
			case <-time.After(c.Linger):
			}
			break wait
		case <-tick.C:
			if !c.Exe.Same() {
				c.mu.Lock()
				c.replace()
				c.mu.Unlock()
			}
		}
	}
	c.mu.Lock()
	c.closing = true
	busy, old := c.running > 0, c.old
	c.mu.Unlock()
	if busy {
		fmt.Fprintln(c.Out, "tomonari: 進行中の操作が終わるのを待っています")
	}
	c.inflight.Wait()
	c.mu.Lock()
	defer c.mu.Unlock()
	if old {
		return c.web.ExitForReplaced()
	}
	return c.web.Stop()
}
