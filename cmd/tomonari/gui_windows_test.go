//go:build windows

package main

import (
	"strings"
	"testing"
)

func TestAC_0XFB3YT0_03_Windows(t *testing.T) {
	err := run([]string{"gui-serve"})
	t.Logf("実際: 誤り=%v", err) // main は、誤りを示して終了コード 1 で終わる
	if err == nil || !strings.Contains(err.Error(), "タスクトレイ") {
		t.Fatal("タスクトレイの画面を案内していません")
	}
}
