package application

import (
	"slices"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// AwaitLimit は、参加か置き場所の指定の後に、保管庫と比べ終わるのを待つ長さです（REQ-0009-11・REQ-0010-07）。
const AwaitLimit = 30 * time.Second

// daemonStart は、参加の直後に起動を頼んだ常駐が、動き出すまでを待つ長さです。
const daemonStart = 5 * time.Second

// AwaitChoices は、いまの操作に関わる項目（names。空なら、この PC に置き場所のあるすべて）を常駐が保管庫と比べ終えるまで、
// 長くても AwaitLimit だけ待って、選び待ちと、まだ比べていない項目の理由を返します。読めない項目と形の誤った項目は待ちません。
// sleep は、次に見るまで待つ部品です（無ければ本物の時計で待つ）。
func (e *Engine) AwaitChoices(names []domain.ItemName, sleep func(time.Duration)) (PendingReport, error) {
	return e.await(names, sleep, nil)
}

// AwaitChoicesAlone は、AwaitChoices と同じに待ちますが、常駐が動いていなければ、このプロセスで保管庫と比べます
// （ブラウザーの画面。比べる常駐が無くても、違うファイルを選べるように。compare_stopped.go）。
func (e *Engine) AwaitChoicesAlone(names []domain.ItemName, sleep func(time.Duration)) (PendingReport, error) {
	return e.await(names, sleep, e.compareStopped)
}

// await の alone は、常駐の代わりに比べる部品です（無ければ、常駐が動いていなければ待つのをやめる）。
func (e *Engine) await(names []domain.ItemName, sleep func(time.Duration), alone func([]domain.ItemName) (bool, error)) (PendingReport, error) {
	if sleep == nil {
		sleep = time.Sleep
	}
	type answer struct {
		rep PendingReport
		err error
	}
	got := make(chan answer, 1)
	end := time.NewTimer(AwaitLimit)
	defer end.Stop()
	go func() {
		const step = 500 * time.Millisecond
		for waited := time.Duration(0); waited < AwaitLimit; waited += step {
			busy, err := e.comparing(names)
			if err != nil {
				got <- answer{err: err}
				return
			}
			if !busy {
				break
			}
			if waited >= daemonStart && e.DaemonRunning != nil && !e.DaemonRunning() {
				if alone == nil {
					break // 比べる常駐が動いていない（待っても終わらない）
				}
				retry, err := alone(names)
				if err != nil {
					got <- answer{err: err}
					return
				}
				if !retry {
					break
				}
			}
			sleep(step)
		}
		rep, err := e.PendingChoices()
		got <- answer{rep.of(names), err}
	}()
	select {
	case a := <-got:
		return a.rep, a.err
	case <-end.C:
	}
	// 常駐が保管庫とのやり取りでロックを取り続けている：いまの操作の項目は、まだ比べられていない。
	select {
	case a := <-got:
		return a.rep, a.err
	case <-time.After(time.Second):
	}
	var rep PendingReport
	for _, n := range names {
		rep.Waiting = append(rep.Waiting, WaitingItem{Name: n, Reason: "保管庫とのやり取りがまだ終わっていない"})
	}
	if len(names) == 0 {
		rep.Waiting = []WaitingItem{{Reason: "保管庫とのやり取りがまだ終わっていない"}}
	}
	return rep, nil
}

// comparing は、待てば比べられる項目が残っているかを、保管庫に触れずに見ます。
func (e *Engine) comparing(names []domain.ItemName) (bool, error) {
	done, err := e.begin()
	if err != nil {
		return false, err
	}
	defer done()
	if e.st.Membership.State != domain.Joined {
		return false, nil
	}
	if len(names) == 0 && e.st.LastFull.IsZero() {
		return true, nil // 加わった直後：同期の一覧もまだ届いていない
	}
	items, err := e.items()
	if err != nil {
		return false, err
	}
	for _, it := range items {
		t := configTarget(it)
		if string(it.State) != "listed" || len(t.locs) == 0 || len(names) > 0 && !slices.Contains(names, t.name) {
			continue
		}
		_, unread := e.st.Unreadable[string(t.name)]
		_, broken := e.st.Broken[string(t.name)]
		if !unread && !broken && e.uncompared(e.st.Replicas[replicaKey(t.kind, t.name)], t) {
			return true, nil
		}
	}
	for _, it := range e.folders {
		name := domain.ItemName(it.Name)
		if string(it.State) != "listed" || len(configTarget(it).locs) == 0 || len(names) > 0 && !slices.Contains(names, name) {
			continue
		}
		if why, stuck := e.folderWaiting(it); why != "" && !stuck {
			return true, nil
		}
	}
	return false, nil
}

// of は、names の項目だけに絞ります（空なら絞らない）。
func (r PendingReport) of(names []domain.ItemName) PendingReport {
	if len(names) == 0 {
		return r
	}
	var out PendingReport
	for _, it := range r.Items {
		if slices.Contains(names, it.Name) {
			out.Items = append(out.Items, it)
		}
	}
	for _, it := range r.Waiting {
		if slices.Contains(names, it.Name) {
			out.Waiting = append(out.Waiting, it)
		}
	}
	return out
}
