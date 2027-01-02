package application

import (
	"encoding/json"
	"errors"
	"net/url"

	rapp "github.com/perorin0418/tomonari/internal/replication/application"
)

// Origin は、画面の中身だけに割り当てた出どころです。ネットには出ず、実行ファイルに埋め込んだ中身を返します。
const Origin = "http://tomonari.localhost"

// ScreenSettings は、画面の部品（WebView2）の設定です。合言葉が画面の側に残らないよう、保存と自動入力を切ります（INV-0302）。
type ScreenSettings struct {
	PasswordAutosave bool
	Autofill         bool
	DevTools         bool
	ContextMenus     bool
}

// Settings は、画面を開くときに必ず当てる設定です。
func Settings() ScreenSettings { return ScreenSettings{} }

// ownPage は、画面の中身の出どころかを返します。
func ownPage(uri string) bool {
	u, err := url.Parse(uri)
	return err == nil && u.User == nil && u.Scheme+"://"+u.Host == Origin
}

// AllowNavigation は、画面を uri へ移してよいかを返します。画面の中身のほかへは移しません（AC-0010-21）。
func AllowNavigation(uri string) bool { return ownPage(uri) }

type request struct {
	ID   int             `json:"id"`
	Op   string          `json:"op"`
	Args json.RawMessage `json:"args"`
}

// Reply は、画面への答えです。
type Reply struct {
	Reply bool   `json:"reply"`
	ID    int    `json:"id"`
	OK    bool   `json:"ok"`
	Data  any    `json:"data,omitempty"`
	Error string `json:"error,omitempty"` // 断られた理由（上流の文のまま）
	// Ask は、続けるために画面が利用者へ尋ねることです：queue（送り待ちを捨てる）・overwrite（届いていない中身を置き換える）・
	// again（合言葉をもう一度）・version（版を選ぶ）・stale（見せ直す）・confirm（Error の文を見せて了承を得て、yes を付けて呼び直す）。
	Ask   string `json:"ask,omitempty"`
	Count int    `json:"count,omitempty"`
}

// Handle は、画面からの呼び出しを受けて、答えの JSON を返します。画面の中身以外からの呼び出しには答えません（空を返す）。
func (d *Desk) Handle(source, message string) string {
	if !ownPage(source) {
		return ""
	}
	var r request
	if err := json.Unmarshal([]byte(message), &r); err != nil || r.Op == "" {
		return ""
	}
	return encode(d.answer(r))
}

// answer は、頼みを行って、答えを作ります。
func (d *Desk) answer(r request) Reply {
	out := Reply{Reply: true, ID: r.ID}
	data, err := d.Do(r.Op, r.Args)
	if err == nil {
		out.OK, out.Data = true, data
	} else {
		out.Error = d.text(err.Error())
		out.Ask, out.Count, out.Data = ask(err)
	}
	return out
}

func encode(r Reply) string {
	b, err := json.Marshal(r)
	if err != nil {
		return ""
	}
	return string(b)
}

func ask(err error) (kind string, count int, data any) {
	var queue rapp.ErrPendingQueue
	var version rapp.ErrChooseVersion
	var sure errConfirm
	switch {
	case errors.As(err, &sure):
		return "confirm", sure.count, nil
	case errors.As(err, &queue):
		return "queue", queue.Count, nil
	case errors.Is(err, rapp.ErrLeaveOffline):
		return "leave-offline", 0, nil
	case errors.As(err, &version):
		return "version", 0, versionsOf(version.Versions)
	case rapp.IsNeedsConfirm(err):
		return "overwrite", 0, nil
	case rapp.IsStale(err):
		return "stale", 0, nil
	case errors.Is(err, rapp.ErrConfirmPassphrase):
		return "again", 0, nil
	}
	return "", 0, nil
}
