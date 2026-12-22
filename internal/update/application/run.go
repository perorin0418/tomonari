package application

import (
	"context"
	"time"
)

// NotJoinedProgress は、同期に加わっていない間の進み具合の文です。
const NotJoinedProgress = "同期に加わっていないので止めている"

const (
	stepEvery = 500 * time.Millisecond
	closeWait = 30 * time.Second
)

// Run は、写しの常駐（daemon）を動かしている間、自動アップデートを一緒に進めます。
// daemon が終わったら、実行ファイルの置き換えと起動し直しの頼みの途中なら、済むか元に戻し終えるまで待ってから戻ります
// （実行ファイルが無いまま終わらないため。REQ-0010-05）。
func (u *Updater) Run(ctx context.Context, daemon func(context.Context) error) error {
	stepped := make(chan struct{})
	stop := make(chan struct{})
	go func() {
		defer close(stepped)
		t := time.NewTicker(stepEvery)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-u.Done():
				return
			case <-t.C:
				u.Step()
			}
		}
	}()
	// 終了を頼まれたら、見回りが終わるのを待たずに、新しい入れ替えを始めないようにする。
	defer context.AfterFunc(ctx, func() { u.closing.Store(true) })()
	err := daemon(ctx)
	close(stop)
	if u.Close() {
		select {
		case <-stepped:
		case <-time.After(closeWait):
		}
	}
	return err
}
