// Package application は、自動アップデート（update）のアプリケーション層です。
// 写しの公開の口（REL-0006）で求める版の印を受け取り、GitHub のリリースを見に行き、実行ファイルを入れ替えます。
package application

import (
	"time"

	"github.com/perorin0418/tomonari/internal/update/domain"
)

// Mark は、写しから渡された求める版の印です。Ref は写しだけが読む、読んだときの版です。
type Mark struct {
	Known      bool // 一度でも読めた
	Present    bool
	Data       []byte
	Ref        any
	ReadFailed bool // 保管庫にはつながるのに、読み出せなかった（Known は false）
}

// MarkEvent は、写しの RequiredVersionChanged です。
type MarkEvent struct {
	Mark       Mark
	Recheck    bool // 動き出した・つながり直した・加わった・読み出せない誤りが続いた（写しは自分で停止している）
	HoldNumber uint64
}

// Host は、写しの公開の口です（REL-0006）。
type Host interface {
	// Joined は、この PC が同期に加わっているかです。加わっていない間は、自動アップデートを進めません（POL-0108）。
	Joined() bool
	RequestHold(reason string) error
	RequestRelease(number uint64) error
	// WriteMark は、印が base のままなら書きます。変わっていたら written=false で、読み直した印を返します。
	// 保管庫につながらなければ domain.ErrNoVault です。
	WriteMark(data []byte, base Mark) (now Mark, written bool, err error)
}

// Releases は、取ってくるリポジトリのリリースです。
type Releases interface {
	// List は一覧を返します。つながらなければ domain.ErrNoGitHub、上限で断られたら domain.ErrRateLimit です。
	List() ([]domain.Release, error)
	Download(a domain.Asset) ([]byte, error)
}

// Installer は、この PC の実行ファイルを置き換えて起動し直します。
type Installer interface {
	Running() (domain.ReleaseDigest, error) // 今動いている実行ファイルの SHA-256
	Stage(bin []byte) error                 // 同じフォルダーに別名で書く
	Trial() (version string, err error)     // 別名の実行ファイルを試しに動かす
	Discard()                               // 別名の実行ファイルを消す
	Swap() error                            // 今の実行ファイルを .old にして置き換える。失敗したら元のまま
	Rollback() error                        // 新しい実行ファイルを消して .old を戻す
	Restart() error                         // 常駐の起動し直しを頼む
}

// Notifier はデスクトップ通知を頼みます。
type Notifier interface {
	Notify(title, body string) error
}

// Failure は、入れ替えに失敗した版の覚えです（INV-0508）。
type Failure struct {
	Version   string
	Reason    string
	Withdrawn bool
}

// Checked は、版と実行ファイルの SHA-256 の組についての覚えです（INV-0501）。
type Checked struct {
	Version string
	Digest  string
	Result  domain.Qualification
}

// Status は、状態を見るコマンドに示す中身です（REQ-0007-13）。
type Status struct {
	Version  string    // 今の版
	Mark     string    // 求める版の印
	Progress string    // 進み具合
	Reason   string    // 止めている理由
	Failed   string    // 入れ替えに失敗して止めているなら、失敗した版
	Note     string    // 資格の無い版で動いていること・自動アップデートを止めていること
	At       time.Time // この様子になった時刻
}

// Memory は、PC の中に覚えておくものです。起動し直しても失いません。
type Memory struct {
	Qualified     Checked  // 今の実行ファイルの資格の確かめの結果
	Replaced      Checked  // 入れ替える前に確かめた結果（起動し直した後に引き継ぐ）
	Failed        *Failure // 入れ替えに失敗した版
	Notified      []string // 通知した版
	UnknownFormat string   // 知らない新しい形の印を読んで止まった版（それより新しい版に入れ替わるまで再開しない）
	LastReadable  string   // 最後に読めた印の版（壊れた印を置き直せるかを決める）
	Status        Status
}

func (m Memory) clone() Memory {
	m.Notified = append([]string(nil), m.Notified...)
	if m.Failed != nil {
		f := *m.Failed
		m.Failed = &f
	}
	return m
}

// MemoryStore は、Memory を PC の中に読み書きします。
type MemoryStore interface {
	Load() (Memory, error) // 無ければ空
	Save(Memory) error
}
