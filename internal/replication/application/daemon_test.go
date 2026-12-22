package application

import (
	"testing"
	"time"
)

// スリープの間は経過時間が進まず、時計だけが進む。その差で見分ける（POL-0142）。
func TestSlept(t *testing.T) {
	last := time.Now()
	awake := slept(last, last.Add(time.Hour))           // 見回りが長引いただけ
	asleep := slept(last, last.Add(time.Hour).Round(0)) // 経過時間が分からないときは、時計の差だけになる
	t.Logf("実際: 長引いた見回り=%v、経過時間の無い時刻=%v", awake, asleep)
	if awake || asleep {
		t.Fatal("スリープしていないのに、スリープしたとしました")
	}
	night, adjusted := sleptFor(8*time.Hour, 500*time.Millisecond), sleptFor(3*time.Second, 500*time.Millisecond)
	t.Logf("実際: 8 時間のスリープ=%v、時計の 3 秒の直し=%v", night, adjusted)
	if !night || adjusted {
		t.Fatal("スリープを見分けられません")
	}
}
