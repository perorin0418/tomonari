//go:build windows

package main

import dpres "github.com/perorin0418/tomonari/internal/desktop/presentation"

// guiServe は、Windows では待ち受けず、タスクトレイの画面を案内します（REQ-0XFB3YT0-02）。
func guiServe([]string) error { return dpres.Unsupported() }
