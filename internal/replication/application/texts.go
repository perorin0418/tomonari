package application

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// ここは、端末と画面の両方に同じ文を出すための、言い表し方です（E2E-0017）。

// Of は、1 つの項目だけに絞ります。
func (r PendingReport) Of(name domain.ItemName) PendingReport { return r.of([]domain.ItemName{name}) }

// IsStale は、見せた後に中身が変わったので、見せ直すことを表す誤りかを返します。
func IsStale(err error) bool { return errors.Is(err, ErrPendingStale) }

// IsNeedsConfirm は、続ける前に、戻せなくなることの確かめが要る誤りかを返します。
func IsNeedsConfirm(err error) bool { return errors.Is(err, ErrNeedsConfirm) }

// Why は、選び待ちの理由の文です。
func (it PendingItem) Why() string {
	switch it.Reason {
	case domain.PendingExpired:
		return "すべての PC で消してから 30 日を過ぎた項目のファイルが、この PC に残っています。もう一度配るか、この PC からも消すかを選んでください"
	case domain.PendingNotArrived:
		return "共有の中身がまだ届いていません。中身を持っている PC がつながるのを待つか、この PC の中身を選んでください"
	}
	return "この PC のファイルが、共有の中身と違います。どちらを使うかを選んでください"
}

func at(t time.Time) string {
	if t.IsZero() {
		return "時刻は分からない"
	}
	return t.Local().Format("2006-01-02 15:04:05")
}

// State は、置き場所の様子です。
func (s PendingSide) State() string {
	if !s.Exists {
		return "ファイルが無い"
	}
	return "更新 " + at(s.At)
}

// SharedState は、共有の中身の様子です。
func (it PendingItem) SharedState() string {
	switch {
	case !it.SharedOK:
		return "保管庫につながっていないので、まだ見られない"
	case it.Shared.Exists:
		by := ""
		if it.Shared.Maker != "" {
			by = fmt.Sprintf("、%s で作った中身", it.Shared.Maker)
		}
		return "更新 " + at(it.Shared.At) + by
	case it.Reason == domain.PendingNotArrived:
		return "まだ届いていない"
	}
	return "消してある。選ぶと、この PC のファイルも消えます"
}

// KindText は、戻せる版の種類の文です。
func (b BackupView) KindText() string {
	if b.Kind == domain.BeforeDelete {
		return "消す前の版"
	}
	return "上書きされた版"
}

// uncopyableText は、同期できない置き場所 1 つの、メニュー用の短い文と表用の欄です（POL-0145）。
// 利用者に見せる文では「同期できない場所」と書きます。
func uncopyableText(item domain.ItemName, loc string, why uncopyable) domain.UncopyablePlace {
	reason, fix, short := "読めない", "権限を確かめる。ネットワークや FUSE のマウントなら、マウントし直す", "権限を確かめてください"
	switch why {
	case mountGone:
		reason, fix, short = "マウントが外れている", "マウントし直す。マウントを移したなら、置き場所の指定をし直す", "マウントし直すか、置き場所を指定し直してください"
	case unwritable:
		reason, fix, short = "書けない", "書き込みの権限と空きを確かめる", "空きと権限を確かめてください"
	}
	slash := strings.ReplaceAll(loc, `\`, "/") // Windows の置き場所も、末尾のフォルダー名とファイル名に縮める
	tail := path.Base(slash)
	if dir := path.Base(path.Dir(slash)); dir != "/" && dir != "." && !strings.HasSuffix(dir, ":") {
		tail = dir + "/" + tail
	}
	return domain.UncopyablePlace{
		Item: item, Path: loc, Reason: reason, Fix: fix,
		Menu: fmt.Sprintf("同期できない場所：%s（%s、%s。%s）", item, tail, reason, short),
	}
}

// 消す操作（INV-0149）の文。replication が作り、画面と端末はそのまま出します。利用者に見せる文では「写す」を使いません。

// unreachableText は、保管庫の返事が無いまま待つ長さを超えたときの、断る理由です。
const unreachableText = "保管庫に届かないので、消せませんでした（保管庫の応答がありません。何も変えていません）。少し待ってから、もう一度試してください。"

// unsureText は、消した印の返事が切れて、置けたかを読み直しても確かめられなかったときの、断る理由です（両方の結果がありうる）。
var unsureText = fmt.Sprintf("消せたか確かめられませんでした。全 PC から消えている場合があります（消す前の中身は %d 日戻せます）。少し待ってから tomonari status か項目の一覧で確かめてください。", domain.RetentionDays)

// offlineDeleteText は、ネットが切れているときの、断る理由です。
const offlineDeleteText = "ネットにつながっていないので消せません。つながってからもう一度試してください。"

// deleteRefusal は、消す操作を断る理由の文です。
func deleteRefusal(err error) string {
	switch {
	case errors.Is(err, domain.ErrNoAnswer):
		return unreachableText
	case errors.Is(err, errInterrupted):
		return cutShort().Error()
	case errors.Is(err, domain.ErrAuth):
		return "AWS の認証に失敗したので消せません。AWS の認証情報を確かめてから、もう一度試してください。"
	case errors.Is(err, domain.ErrOffline):
		return offlineDeleteText
	case errors.Is(err, domain.ErrRemoved):
		return domain.ErrRemoved.Error()
	case isLocalRead(err):
		return "この PC のファイルを読めないので、消せません（何も変えていません）：" + err.Error()
	}
	return "消せませんでした（何も変えていません）：" + err.Error()
}

func keptNote() string {
	return fmt.Sprintf("消す前の中身は %d 日のあいだ戻せます。", domain.RetentionDays)
}

// confirmText は、確かめの文です（REQ-0011-03）。
func confirmText(name domain.ItemName, kind DeleteKind, shared bool) string {
	head := fmt.Sprintf("%s の設定ファイルを全 PC から消します。", name)
	if kind == DeleteThisPC {
		head = fmt.Sprintf("%s の設定ファイルを、この PC から消します（ほかの PC ではすでに消えています）。", name)
		if !shared {
			head = fmt.Sprintf("%s の設定ファイルは、まだ共有されていないので、この PC からだけ消します。", name)
		}
	}
	return head + keptNote() + "項目は一覧に残り、あとでファイルを作り直せばまた同期します。"
}

// nothingText は、消すファイルが無いときの答えの文です。unshared は、保管庫に版が無く、この PC の置き場所にファイルがあることです。
func nothingText(name domain.ItemName, unshared bool) string {
	s := fmt.Sprintf("%s の設定ファイルは、すでに消えているか、まだどの PC からも共有されていません。", name)
	if unshared {
		s += "この PC のファイルは残っています。消すときは、ファイルを直接消してください（いまは共有されていないので、消しても tomonari が作り直すことはありません。ほかの PC から中身が届いたときは、その中身が置かれます）。"
	}
	return s
}

// deletedText は、消したときの答えの文です。blocked は同期できない場所、kept は消す間に書き換えられて残した置き場所です。
func deletedText(name domain.ItemName, blocked, kept []string) string {
	s := fmt.Sprintf("%s の設定ファイルを消しました（ほかの PC には 1 分以内に届きます）。", name) + keptNote()
	if len(blocked) > 0 {
		s += fmt.Sprintf("同期できない場所（%s）のファイルは、同期できるようになったときに消えます。", strings.Join(blocked, "、"))
	}
	for _, l := range kept {
		s += fmt.Sprintf("%s は消す間に書き換えられたので残し、その中身を全 PC に届けます。", l)
	}
	return s
}

// thisPCText は、この PC だけ消したときの答えの文です。shared は、保管庫の今の版が消した印であることです。
func thisPCText(name domain.ItemName, shared bool) string {
	if shared {
		return fmt.Sprintf("%s の設定ファイルを、この PC から消しました（ほかの PC ではすでに消えています）。", name) + keptNote()
	}
	return fmt.Sprintf("%s の設定ファイルは、まだ共有されていないので、この PC からだけ消しました。", name) + keptNote()
}

// localNewerText は、手元の書き換えの方が新しいので消さなかったときの答えの文です。
func localNewerText(name domain.ItemName) string {
	return fmt.Sprintf("この PC で %s が新しく書き換えられていたので、消さずに、書き換えた中身を全 PC に届けました。消すときは、もう一度消す操作をしてください。", name)
}
