//go:build windows

package main

import (
	"os/exec"
	"syscall"
	"unsafe"
)

// openBrowser 用系统默认浏览器打开指定 URL。
// 采用 rundll32 url.dll,FileProtocolHandler，在 -H windowsgui 无控制台模式下同样可靠。
func openBrowser(url string) {
	if url == "" {
		return
	}
	_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
}

// showError 弹出 Windows 消息框，用于无窗口模式下把启动失败等错误可见地反馈给用户。
// uType 0x10 = MB_ICONERROR | MB_OK。
func showError(title, msg string) {
	user32 := syscall.NewLazyDLL("user32.dll")
	msgBox := user32.NewProc("MessageBoxW")
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(msg)
	_, _, _ = msgBox.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x10)
}
