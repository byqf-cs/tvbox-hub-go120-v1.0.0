//go:build windows

package main

import (
	"log"
	"syscall"
	"unsafe"
)

// 系统托盘：纯 Win32 API 实现（Shell_NotifyIconW + 隐藏窗口 + 消息循环），
// 无第三方依赖。右键弹出菜单：打开后台 / 打开首页 / 退出。

var (
	user32    = syscall.NewLazyDLL("user32.dll")
	shell32   = syscall.NewLazyDLL("shell32.dll")
	kernel32  = syscall.NewLazyDLL("kernel32.dll")

	pRegisterClassExW    = user32.NewProc("RegisterClassExW")
	pCreateWindowExW     = user32.NewProc("CreateWindowExW")
	pDefWindowProcW      = user32.NewProc("DefWindowProcW")
	pDestroyWindow       = user32.NewProc("DestroyWindow")
	pPostQuitMessage     = user32.NewProc("PostQuitMessage")
	pGetMessageW         = user32.NewProc("GetMessageW")
	pTranslateMessage    = user32.NewProc("TranslateMessage")
	pDispatchMessageW    = user32.NewProc("DispatchMessageW")
	pLoadIconW           = user32.NewProc("LoadIconW")
	pGetCursorPos        = user32.NewProc("GetCursorPos")
	pCreatePopupMenu     = user32.NewProc("CreatePopupMenu")
	pAppendMenuW         = user32.NewProc("AppendMenuW")
	pTrackPopupMenu      = user32.NewProc("TrackPopupMenu")
	pDestroyMenu         = user32.NewProc("DestroyMenu")
	pSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	pGetModuleHandleW    = kernel32.NewProc("GetModuleHandleW")
	pShellNotifyIconW    = shell32.NewProc("Shell_NotifyIconW")
)

const (
	wmUser          = 0x0400
	wmTrayIcon      = wmUser + 1
	wmDestroy       = 0x0002
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	wmCommand       = 0x0111

	nimAdd     = 0x00000000
	nimDelete  = 0x00000002
	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	idiApplication = 32512

	mfString    = 0x00000000
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmReturnCmd   = 0x0100

	// 菜单项 ID
	cmdOpenAdmin = 1
	cmdOpenHome  = 2
	cmdQuit      = 3
)

type wndClassEx struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type msg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

type point struct {
	x int32
	y int32
}

type notifyIconData struct {
	cbSize            uint32
	hWnd              uintptr
	uID               uint32
	uFlags            uint32
	uCallbackMessage  uint32
	hIcon             uintptr
	szTip             [128]uint16
	dwState           uint32
	dwStateMask       uint32
	szInfo            [256]uint16
	uTimeoutOrVersion uint32
	szInfoTitle       [64]uint16
	dwInfoFlags       uint32
	guidItem          [16]byte
	hBalloonIcon      uintptr
}

var (
	trayQuit  chan struct{}
	trayHome  string
	trayAdmin string
	trayNid   notifyIconData
	trayHwnd  uintptr
)

// runTray 创建系统托盘并进入消息循环，返回退出信号 channel。
// 用户在托盘右键菜单点「退出」时关闭该 channel。
func runTray(homeURL, adminURL string) <-chan struct{} {
	trayQuit = make(chan struct{})
	trayHome = homeURL
	trayAdmin = adminURL
	go trayLoop()
	return trayQuit
}

func trayWndProc(hwnd, m, wp, lp uintptr) uintptr {
	switch m {
	case wmTrayIcon:
		switch lp {
		case wmLButtonUp, wmLButtonDblClk:
			openBrowser(trayAdmin)
		case wmRButtonUp:
			showTrayMenu()
		}
	case wmCommand:
		trayMenuAction(uint32(wp & 0xFFFF))
	case wmDestroy:
		pPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := pDefWindowProcW.Call(hwnd, m, wp, lp)
	return ret
}

func trayLoop() {
	className, _ := syscall.UTF16PtrFromString("TvBoxHubTrayWnd")
	windowName, _ := syscall.UTF16PtrFromString("配置源站")
	hInstance, _, _ := pGetModuleHandleW.Call(0)

	var wc wndClassEx
	wc.cbSize = uint32(unsafe.Sizeof(wc))
	wc.lpfnWndProc = syscall.NewCallback(trayWndProc)
	wc.hInstance = hInstance
	wc.lpszClassName = className
	if ret, _, _ := pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); ret == 0 {
		// 注册失败：放弃托盘但保持服务运行
		select {}
	}

	hwnd, _, _ := pCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(windowName)),
		0, 0, 0, 0, 0, 0, 0, hInstance, 0,
	)
	if hwnd == 0 {
		select {}
	}
	trayHwnd = hwnd

	icon, _, _ := pLoadIconW.Call(0, uintptr(idiApplication))

	trayNid = notifyIconData{}
	trayNid.cbSize = uint32(unsafe.Sizeof(trayNid))
	trayNid.hWnd = hwnd
	trayNid.uID = 1
	trayNid.uFlags = nifMessage | nifIcon | nifTip
	trayNid.uCallbackMessage = wmTrayIcon
	trayNid.hIcon = icon
	copy(trayNid.szTip[:], syscall.StringToUTF16("配置源站 - 正在运行"))
	if ret, _, _ := pShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&trayNid))); ret != 0 {
		log.Printf("系统托盘已就绪（右键图标可退出）")
	} else {
		log.Printf("系统托盘添加失败，程序仍在后台运行")
	}

	var m msg
	for {
		ret, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}

	pShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&trayNid)))
	pDestroyWindow.Call(trayHwnd)
	close(trayQuit)
}

func showTrayMenu() {
	menu, _, _ := pCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	appendMenu(menu, mfString, cmdOpenAdmin, "打开后台")
	appendMenu(menu, mfString, cmdOpenHome, "打开首页")
	appendMenu(menu, mfSeparator, 0, "")
	appendMenu(menu, mfString, cmdQuit, "退出")

	var pt point
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	// 通知区菜单在失去焦点时能正确关闭，需要先置前窗口
	pSetForegroundWindow.Call(trayHwnd)

	cmd, _, _ := pTrackPopupMenu.Call(
		menu, tpmRightButton|tpmReturnCmd,
		uintptr(pt.x), uintptr(pt.y), 0, trayHwnd, 0,
	)
	pDestroyMenu.Call(menu)

	if cmd != 0 {
		trayMenuAction(uint32(cmd))
	}
}

func appendMenu(menu, flags, id uintptr, text string) {
	if text == "" {
		pAppendMenuW.Call(menu, flags, id, 0)
		return
	}
	p, _ := syscall.UTF16PtrFromString(text)
	pAppendMenuW.Call(menu, flags, id, uintptr(unsafe.Pointer(p)))
}

func trayMenuAction(id uint32) {
	switch id {
	case cmdOpenAdmin:
		openBrowser(trayAdmin)
	case cmdOpenHome:
		openBrowser(trayHome)
	case cmdQuit:
		// 销毁窗口会触发 WM_DESTROY → PostQuitMessage → 消息循环结束 → close(trayQuit)
		pDestroyWindow.Call(trayHwnd)
	}
}
