//go:build !windows

package main

// trayAvailable は、トレイを出せる OS かです。
const trayAvailable = false

func ownConsole() bool { return false }

func (a *app) daemon(noUpdate bool) error { return a.headless(noUpdate) }
