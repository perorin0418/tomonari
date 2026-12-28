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
