package application

import (
	"fmt"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// NoticeSender は、写しのイベントを受けて、デスクトップ通知を 1 回ずつ頼みます（POL-0110）。
type NoticeSender struct {
	// Notify は、通知を頼む部品です。写しのロックを取ったまま呼ぶので、待たずに返します。
	Notify  func(title, body string) error
	OnError func(error)
	// Tray は、選ぶ場所をトレイで案内するかです（Windows）。
	Tray bool
}

func (n NoticeSender) send(title, body string) {
	if err := n.Notify(title, body); err != nil && n.OnError != nil {
		n.OnError(err)
	}
}

// OverwriteNoticeRequested は、上書きされたことを知らせます。
func (n NoticeSender) OverwriteNoticeRequested(e domain.OverwriteNoticeRequested) {
	back := fmt.Sprintf("元の中身は 30 日間、tomonari versions %s と tomonari restore %s で戻せます", e.Item, e.Item)
	if n.Tray {
		back = "元の中身は 30 日間、タスクトレイの tomonari の画面の「前の版に戻す」から戻せます"
	}
	switch e.Kind {
	case domain.NoticeDeletionReverted:
		n.send("tomonari：消したことが戻りました", fmt.Sprintf("%s は、消した後にほかの PC で新しく書き換えられていたので、ファイルが戻りました", e.Item))
	case domain.NoticeRestoredOver:
		n.send("tomonari：前の版に戻されました", fmt.Sprintf("%s が、ほかの PC で前の版に戻されたので、この PC の中身が置き換わりました。%s", e.Item, back))
	case domain.NoticeSyncEnded:
		n.send("tomonari：同期をやめました", fmt.Sprintf("%s は、ほかの PC で同期の一覧から外されました。この PC の新しい変更は、ほかの PC に届いていません（ファイルはそのまま残っています）", e.Item))
	default:
		n.send("tomonari：新しい方で上書きしました", fmt.Sprintf("%s は、この PC の中身よりほかの変更の方が新しかったので、新しい方にそろえました。%s", e.Item, back))
	}
}

// PendingChoiceNoticeRequested は、選び待ちがあることを知らせます。
func (n NoticeSender) PendingChoiceNoticeRequested(e domain.PendingChoiceNoticeRequested) {
	how := "tomonari pending で違いを見て、tomonari choose で選んでください"
	if n.Tray {
		how = "タスクトレイの tomonari から選んでください"
	}
	n.send("tomonari：どちらの中身を使うか選んでください", fmt.Sprintf("%s は、この PC の中身と共有の中身のどちらを使うか決まっていないので、同期を待っています。%s", e.Item, how))
}
