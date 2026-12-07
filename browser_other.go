//go:build !windows

package main

// openBrowser 非 Windows 平台（服务器部署）默认不自动打开浏览器。
func openBrowser(url string) {}

// showError 非 Windows 平台无消息框，仅记录日志。
func showError(title, msg string) {}
