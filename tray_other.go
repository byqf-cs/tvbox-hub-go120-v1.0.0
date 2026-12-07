//go:build !windows

package main

import (
	"os"
	"os/signal"
	"syscall"
)

// runTray 非 Windows 平台（服务器部署）没有系统托盘，
// 改为等待 SIGINT / SIGTERM 信号后退出，便于 systemd 等优雅停机。
func runTray(homeURL, adminURL string) <-chan struct{} {
	quit := make(chan struct{})
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sig
		close(quit)
	}()
	return quit
}
