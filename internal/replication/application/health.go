package application

import (
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// healthOf は、覚えている状態から、同期の様子の印の組を作ります（POL-0106）。
func (e *Engine) healthOf(bad bool) domain.SyncHealth {
	m := e.st.Membership
	h := domain.SyncHealth{
		NotJoined:    m.State != domain.Joined,
		Removed:      m.State == domain.Left && m.RemovedBy,
		LeavePending: e.st.PendingLeave,
	}
	if h.Removed {
		h.NotJoined = false
	}
	if m.State != domain.Joined {
		if e.st.PendingLeave && e.st.Link.Offline {
			h.OfflineText = e.st.Link.Text // 印は立てず、書き残しの文に理由を添える
		}
		return h
	}
	h.Offline, h.Auth, h.OfflineText, h.NoticesOnly = e.st.Link.Offline, e.st.Link.Auth, e.st.Link.Text, e.st.Link.NoticesOnly
	h.Held = e.st.Gate.Held
	if h.Held {
		h.HeldReason = e.st.Gate.Why()
	}
	h.BadEntry = bad
	for _, rf := range e.st.Replicas {
		h.PendingChoice = h.PendingChoice || rf.Pending != nil
	}
	var lines []string
	for _, f := range e.folderList() {
		h.PendingChoice = h.PendingChoice || f.Choice != nil && f.State == domain.AwaitingChoice
		h.BadEntry = h.BadEntry || len(f.Sealed) > 0 && f.State != domain.Untracked // 置き場所の無い項目では、止めるものが無い
		lines = append(lines, trayLines(f)...)
	}
	h.Folders = strings.Join(lines, "\n")
	if len(e.st.Uncopyable) > 0 {
		h.Uncopyable, h.UncopyablePlaces = true, append([]domain.UncopyablePlace(nil), e.st.Uncopyable...)
	}
	return h
}

func (e *Engine) badEntries() bool {
	if e.st.Membership.State != domain.Joined {
		return false
	}
	if e.BadEntries != nil {
		return e.BadEntries()
	}
	items, err := e.Items()
	if err != nil {
		return false
	}
	for _, it := range items {
		if string(it.State) == "invalid" {
			return true
		}
	}
	return false
}

// Health は、今の同期の様子です（REL-0005 の公開の口）。
func (e *Engine) Health() domain.SyncHealth {
	done, err := e.begin()
	if err != nil {
		if e.st == nil {
			return domain.SyncHealth{NotJoined: true}
		}
	} else {
		defer done()
	}
	h := e.healthOf(e.badEntries())
	h.Running = e.lastHealth != nil
	return h
}

// noticeErrAfter は、知らせだけを受け取れない誤りを示すまでの長さです（すぐに直る誤りでは示さない）。
const noticeErrAfter = 30 * time.Second

// publishHealth は、つながりの様子を覚え、同期の様子の印のどれかが変わっていれば知らせます。
func (e *Engine) publishHealth() {
	done, err := e.begin()
	if err != nil {
		return
	}
	switch {
	case e.online && e.noticeErr != nil && e.Clock.Now().Sub(e.noticeSince) >= noticeErrAfter:
		e.st.Link, e.linkErr = Link{Offline: true, NoticesOnly: true, Text: "ほかの PC の変更の知らせを受け取れない（1 分ごとに確かめて同期しています。AWS の権限を確かめてください）"}, nil
	case e.online:
		e.st.Link, e.linkErr = Link{}, nil
	case e.linkErr != nil:
		auth := errors.Is(e.linkErr, domain.ErrAuth)
		text := "保管庫につながっていない"
		if auth {
			text = "AWS の認証に失敗している（認証情報の期限や設定を確かめてください）"
		}
		var why notReady
		if errors.As(e.linkErr, &why) {
			text = "保管庫を使う準備ができない（" + why.Error() + "）"
		}
		e.st.Link = Link{Offline: true, Auth: auth, Text: text}
	}
	if e.st.Membership.State == domain.Joined {
		e.st.Uncopyable = e.uncopyableRows() // 1 分より長く同期できない置き場所（POL-0161）
	} else {
		e.st.Uncopyable = nil
	}
	h := e.healthOf(e.badEntries())
	h.Running = true
	same := e.lastHealth != nil && reflect.DeepEqual(*e.lastHealth, h)
	e.lastHealth = &h
	done()
	if !same && e.OnHealth != nil {
		e.OnHealth(domain.SyncHealthChanged{Health: h})
	}
}
