//go:build !windows

package main

import "time"

// trayAvailable は、トレイを出せる OS かです。
const trayAvailable = false

func ownConsole() bool { return false }

func (a *app) daemon(noUpdate bool, wait time.Duration) error { return a.headless(noUpdate, wait) }
