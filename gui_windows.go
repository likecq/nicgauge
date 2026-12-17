package main

import (
	"crypto/rand"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

const (
	wmDestroy        = 0x0002
	wmSize           = 0x0005
	wmSetText        = 0x000C
	wmClose          = 0x0010
	wmSetFont        = 0x0030
	wmCommand        = 0x0111
	wmCtlColorStatic = 0x0138
	wmApp            = 0x8000 + 1

	wsOverlappedWindow = 0x00CF0000
	wsVisible          = 0x10000000
	wsChild            = 0x40000000
	wsClipChildren     = 0x02000000
	wsVScroll          = 0x00200000
	wsBorder           = 0x00800000
	wsTabStop          = 0x00010000

	wmPaint         = 0x000F
	wmEraseBkgnd    = 0x0014
	wmVScroll       = 0x0115
	wmMouseWheel    = 0x020A
	wmGetMinMaxInfo = 0x0024

	bsDefPushButton = 0x0001
	bsGroupBox      = 0x0007

	swShow         = 5
	colorWindow    = 5
	defaultCharset = 1
	clearType      = 5
	fwNormal       = 400
	fwBold         = 700
	transparent    = 1
	idStart        = 100

	colorText  = 0x00302820
	colorDown  = 0x004F6E0B
	colorUp    = 0x008A4F0B
	colorMuted = 0x00706660
)

var (
	user32 = syscall.NewLazyDLL("user32.dll")
	gdi32  = syscall.NewLazyDLL("gdi32.dll")

	procRegisterClassExW   = user32.NewProc("RegisterClassExW")
	procCreateWindowExW    = user32.NewProc("CreateWindowExW")
	procDefWindowProcW     = user32.NewProc("DefWindowProcW")
	procGetMessageW        = user32.NewProc("GetMessageW")
	procTranslateMessage   = user32.NewProc("TranslateMessage")
	procDispatchMessageW   = user32.NewProc("DispatchMessageW")
	procPostQuitMessage    = user32.NewProc("PostQuitMessage")
	procSendMessageW       = user32.NewProc("SendMessageW")
	procPostMessageW       = user32.NewProc("PostMessageW")
	procShowWindow         = user32.NewProc("ShowWindow")
	procUpdateWindow       = user32.NewProc("UpdateWindow")
	procLoadCursorW        = user32.NewProc("LoadCursorW")
	procLoadIconW          = user32.NewProc("LoadIconW")
	procMessageBoxW        = user32.NewProc("MessageBoxW")
	procMoveWindow         = user32.NewProc("MoveWindow")
	procGetClientRect      = user32.NewProc("GetClientRect")
	procInvalidateRect     = user32.NewProc("InvalidateRect")
	procBeginPaint         = user32.NewProc("BeginPaint")
	procEndPaint           = user32.NewProc("EndPaint")
	procSetScrollInfo      = user32.NewProc("SetScrollInfo")
	procGetScrollInfo      = user32.NewProc("GetScrollInfo")
	procGetSysColor        = user32.NewProc("GetSysColor")
	procSetFocus           = user32.NewProc("SetFocus")
	procEnableWindow       = user32.NewProc("EnableWindow")
	procSetProcessDPIAware = user32.NewProc("SetProcessDPIAware")
	procGetDpiForSystem    = user32.NewProc("GetDpiForSystem")
	procGetSystemMetrics   = user32.NewProc("GetSystemMetrics")

	procCreateFontW            = gdi32.NewProc("CreateFontW")
	procSetTextColor           = gdi32.NewProc("SetTextColor")
	procSetBkColor             = gdi32.NewProc("SetBkColor")
	procSetBkMode              = gdi32.NewProc("SetBkMode")
	procSelectObject           = gdi32.NewProc("SelectObject")
	procGetTextMetricsW        = gdi32.NewProc("GetTextMetricsW")
	procExtTextOutW            = gdi32.NewProc("ExtTextOutW")
	procCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	procBitBlt                 = gdi32.NewProc("BitBlt")
	procDeleteObject           = gdi32.NewProc("DeleteObject")
	procDeleteDC               = gdi32.NewProc("DeleteDC")
	procGetStockObject         = gdi32.NewProc("GetStockObject")
	procGetSysColorBrush       = user32.NewProc("GetSysColorBrush")
	procGetModuleHandleW       = syscall.NewLazyDLL("kernel32.dll").NewProc("GetModuleHandleW")

	wndProcPtr = syscall.NewCallback(wndProc)
	logProc    = syscall.NewCallback(logWndProc)
	className  *uint16
	logClass   *uint16

	mainWnd   uintptr
	titleWnd  uintptr
	nicWnd    uintptr
	statusWnd uintptr
	buttonWnd uintptr
	downCap   uintptr
	upCap     uintptr
	downVal   uintptr
	upVal     uintptr
	downSub   uintptr
	upSub     uintptr
	logWnd    uintptr
	fontBody  uintptr
	fontTitle uintptr
	fontNum   uintptr
	bgBrush   uintptr
	dpi       = 96
	testing   bool

	uiMu    sync.Mutex
	uiQueue []uiItem

	logLines  []string
	logScroll int
	logLineH  int
	uiClosed  atomic.Bool
)

type uiItem struct {
	kind int
	text string
}

const (
	uiLog = iota
	uiStatus
	uiDown
	uiUp
	uiDownSub
	uiUpSub
	uiDone
)

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type point struct {
	X, Y int32
}

type minMaxInfo struct {
	Reserved    point
	MaxSize     point
	MaxPosition point
	MinTrack    point
	MaxTrack    point
}

type winMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
	Private uint32
}

type winRect struct {
	Left, Top, Right, Bottom int32
}

type paintStruct struct {
	Hdc       uintptr
	Erase     int32
	Rc        winRect
	Restore   int32
	IncUpdate int32
	Reserved  [32]byte
}

type scrollInfo struct {
	Size     uint32
	Mask     uint32
	Min      int32
	Max      int32
	Page     uint32
	Pos      int32
	TrackPos int32
}

type textMetric struct {
	Height, Ascent, Descent          int32
	InternalLeading, ExternalLeading int32
	AveCharWidth, MaxCharWidth       int32
	Weight, Overhang                 int32
	DigitizedAspectX                 int32
	DigitizedAspectY                 int32
	FirstChar, LastChar              uint16
	DefaultChar, BreakChar           uint16
	Italic, Underlined, StruckOut    byte
	PitchAndFamily, CharSet          byte
	_                                [3]byte
}

func runGUI() {
	cfg, err := loadConfig()
	if err != nil {
		messageBox("上下行测速", err.Error())
		return
	}
	downloads := enabled(cfg.Download)
	uploads := enabled(cfg.Upload)
	rows, err := readNICTable()
	if err != nil {
		messageBox("上下行测速", err.Error())
		return
	}
	nic, err := findActiveNIC(rows)
	if err != nil {
		messageBox("上下行测速", err.Error())
		return
	}
	ip := ipv4ForNIC(nic)
	nicIndex = nic.Index
	downSeconds := cfg.DownloadSeconds
	upSeconds := cfg.UploadSeconds
	if downSeconds <= 0 {
		downSeconds = 10
	}
	if upSeconds <= 0 {
		upSeconds = 10
	}
	payload := make([]byte, 128*1024)
	if _, err := rand.Read(payload); err != nil {
		messageBox("上下行测速", err.Error())
		return
	}
	warmup := 2

	logf = func(format string, args ...any) {
		text := strings.ReplaceAll(fmt.Sprintf(format, args...), "\r\n", "\n")
		for _, line := range strings.Split(text, "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			postUI(uiLog, line)
		}
	}
	goMessage := func() {
		defer func() {
			if rec := recover(); rec != nil {
				postUI(uiLog, fmt.Sprint(rec))
				postUI(uiStatus, "测试失败")
				postUI(uiDone, "")
			}
		}()
		postUI(uiStatus, "正在测下行，请稍等。")
		postUI(uiDown, "...")
		postUI(uiDownSub, "正在测试")
		postUI(uiUp, "--")
		postUI(uiUpSub, "等待下行结束")
		down := measure("下行", downloads, false, ip, downSeconds, warmup, nil)
		postUI(uiDown, fmt.Sprintf("%.0f Mbps", down.NICMbps))
		postUI(uiDownSub, fmt.Sprintf("网卡 %.0f    程序 %.0f", down.NICMbps, down.AppMbps))
		postUI(uiStatus, "正在测上行，请稍等。")
		postUI(uiUp, "...")
		postUI(uiUpSub, "正在测试")
		up := measure("上行", uploads, true, ip, upSeconds, warmup, payload)
		postUI(uiUp, fmt.Sprintf("%.0f Mbps", up.NICMbps))
		postUI(uiUpSub, fmt.Sprintf("网卡 %.0f    程序 %.0f", up.NICMbps, up.AppMbps))
		if path := saveReport(nic, ip, down, up); path != "" {
			postUI(uiStatus, "测试完成。明细在下方。")
		} else {
			postUI(uiStatus, "测试完成。")
		}
		postUI(uiDone, "")
	}
	startTest = goMessage
	if err := openWindow(nic, ipText(ip), downSeconds, upSeconds, warmup); err != nil {
		messageBox("上下行测速", err.Error())
		return
	}
	var initial strings.Builder
	for _, line := range usedEndpointLines(downloads, uploads) {
		initial.WriteString(line)
		initial.WriteString("\r\n")
	}
	setLogText(initial.String())
	showLogStart()

	var m winMsg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

var startTest func()

func openWindow(nic nicSnapshot, ip string, downSeconds, upSeconds, warmup int) error {
	procSetProcessDPIAware.Call()
	if procGetDpiForSystem.Find() == nil {
		if v, _, _ := procGetDpiForSystem.Call(); v > 0 {
			dpi = int(v)
		}
	}
	bgBrush, _, _ = procGetSysColorBrush.Call(colorWindow)
	inst, _, _ := procGetModuleHandleW.Call(0)
	className = utf16Ptr("I219SpeedWnd")
	cursor, _, _ := procLoadCursorW.Call(0, 32512)
	icon, _, _ := procLoadIconW.Call(0, 32512)
	wc := wndClassEx{
		Size:       uint32(unsafe.Sizeof(wndClassEx{})),
		Style:      3,
		WndProc:    wndProcPtr,
		Instance:   inst,
		Icon:       icon,
		Cursor:     cursor,
		Background: colorWindow + 1,
		ClassName:  className,
		IconSm:     icon,
	}
	atom, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	runtime.KeepAlive(&wc)
	if atom == 0 {
		return fmt.Errorf("注册窗口失败：%v", err)
	}

	fontBody = makeFont(px(15), fwNormal)
	fontTitle = makeFont(px(22), fwBold)
	fontNum = makeFont(px(28), fwBold)

	width, height := px(860), px(700)
	screenW, _, _ := procGetSystemMetrics.Call(0)
	screenH, _, _ := procGetSystemMetrics.Call(1)
	x := (int(screenW) - width) / 2
	y := (int(screenH) - height) / 2
	if x < 0 {
		x = 40
	}
	if y < 0 {
		y = 40
	}

	mainWnd, _, err = procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(utf16Ptr("上下行测速"))),
		wsOverlappedWindow|wsVisible|wsClipChildren,
		uintptr(x), uintptr(y), uintptr(width), uintptr(height),
		0, 0, inst, 0,
	)
	if mainWnd == 0 {
		return fmt.Errorf("创建窗口失败：%v", err)
	}

	titleWnd = child("STATIC", "上下行测速", 0, fontTitle)
	nicWnd = child("STATIC", fmt.Sprintf("%s    %s    %s", nic.Description, formatLink(nic.LinkBits), ip), 0, fontBody)
	status := fmt.Sprintf("下行、上行各测 %d 秒，预热 %d 秒不计入。结果以网卡为准。", downSeconds, warmup)
	if upSeconds != downSeconds {
		status = fmt.Sprintf("下行 %d 秒，上行 %d 秒，预热 %d 秒不计入。结果以网卡为准。", downSeconds, upSeconds, warmup)
	}
	statusWnd = child("STATIC", status, 0, fontBody)
	buttonWnd = child("BUTTON", "开始测试", wsTabStop|bsDefPushButton, fontBody)
	downCap = child("STATIC", "下行", 0, fontBody)
	upCap = child("STATIC", "上行", 0, fontBody)
	downVal = child("STATIC", "--", 0, fontNum)
	upVal = child("STATIC", "--", 0, fontNum)
	downSub = child("STATIC", "等待测试", 0, fontBody)
	upSub = child("STATIC", "等待测试", 0, fontBody)
	logWnd = createLogWindow(inst)

	procShowWindow.Call(mainWnd, swShow)
	procUpdateWindow.Call(mainWnd)
	layout()
	return nil
}

func child(cls, text string, style uintptr, font uintptr) uintptr {
	clsP := utf16Ptr(cls)
	textP := utf16Ptr(text)
	hwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(clsP)),
		uintptr(unsafe.Pointer(textP)),
		wsChild|wsVisible|0x04000000|style,
		0, 0, 10, 10,
		mainWnd, 0, 0, 0,
	)
	runtime.KeepAlive(clsP)
	runtime.KeepAlive(textP)
	if font != 0 && hwnd != 0 {
		sendMsg(hwnd, wmSetFont, font, 1)
	}
	return hwnd
}

func makeFont(height, weight int) uintptr {
	font, _, _ := procCreateFontW.Call(
		uintptr(int32(-height)),
		0, 0, 0,
		uintptr(weight),
		0, 0, 0,
		defaultCharset,
		0, 0, clearType, 0,
		uintptr(unsafe.Pointer(utf16Ptr("Microsoft YaHei UI"))),
	)
	return font
}

func px(n int) int {
	return n * dpi / 96
}

func layout() {
	var r winRect
	procGetClientRect.Call(mainWnd, uintptr(unsafe.Pointer(&r)))
	width := int(r.Right - r.Left)
	height := int(r.Bottom - r.Top)
	if width < px(200) || height < px(200) {
		return
	}
	m := px(18)
	y := m
	place(titleWnd, m, y, width-2*m, px(34))
	y += px(38)
	place(nicWnd, m, y, width-2*m, px(24))
	y += px(28)
	place(statusWnd, m, y, width-2*m, px(24))
	y += px(32)
	place(buttonWnd, m, y, px(148), px(36))
	y += px(50)
	gap := px(16)
	colW := (width - 2*m - gap) / 2
	place(downCap, m, y, colW, px(22))
	place(upCap, m+colW+gap, y, colW, px(22))
	y += px(24)
	place(downVal, m, y, colW, px(40))
	place(upVal, m+colW+gap, y, colW, px(40))
	y += px(42)
	place(downSub, m, y, colW, px(22))
	place(upSub, m+colW+gap, y, colW, px(22))
	y += px(32)
	place(logWnd, m, y, width-2*m, height-y-m)
}

func place(hwnd uintptr, x, y, w, h int) {
	procMoveWindow.Call(hwnd, uintptr(x), uintptr(y), uintptr(w), uintptr(h), 1)
}

func wndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmDestroy:
		uiClosed.Store(true)
		procPostQuitMessage.Call(0)
		return 0
	case wmGetMinMaxInfo:
		if lParam != 0 {
			info := (*minMaxInfo)(unsafe.Pointer(lParam))
			info.MinTrack.X = int32(px(680))
			info.MinTrack.Y = int32(px(560))
		}
		return 0
	case wmSize:
		if hwnd == mainWnd {
			layout()
		}
		return 0
	case wmCommand:
		if lParam == buttonWnd && !testing {
			testing = true
			clearLog()
			procEnableWindow.Call(buttonWnd, 0)
			setText(buttonWnd, "测试中")
			if startTest != nil {
				go startTest()
			}
		}
		return 0
	case wmApp:
		drainUI()
		return 0
	case wmCtlColorStatic:
		return colorStatic(wParam, lParam)
	case wmMouseWheel:
		scrollLog(-wheelLines(wParam) * 3)
		return 0
	case wmClose:
		procDestroyWindow.Call(hwnd)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return r
}

func colorStatic(hdc, hwnd uintptr) uintptr {
	color := uintptr(colorText)
	switch hwnd {
	case downVal:
		color = colorDown
	case upVal:
		color = colorUp
	case nicWnd, statusWnd, downSub, upSub:
		color = colorMuted
	}
	procSetTextColor.Call(hdc, color)
	procSetBkMode.Call(hdc, transparent)
	return bgBrush
}

func drainUI() {
	uiMu.Lock()
	items := uiQueue
	uiQueue = nil
	uiMu.Unlock()
	for _, item := range items {
		switch item.kind {
		case uiLog:
			appendLog(item.text)
		case uiStatus:
			setText(statusWnd, item.text)
		case uiDown:
			setText(downVal, item.text)
		case uiUp:
			setText(upVal, item.text)
		case uiDownSub:
			setText(downSub, item.text)
		case uiUpSub:
			setText(upSub, item.text)
		case uiDone:
			testing = false
			procEnableWindow.Call(buttonWnd, 1)
			setText(buttonWnd, "开始测试")
		}
	}
}

func postUI(kind int, text string) {
	if uiClosed.Load() {
		return
	}
	uiMu.Lock()
	uiQueue = append(uiQueue, uiItem{kind, text})
	uiMu.Unlock()
	if mainWnd != 0 && !uiClosed.Load() {
		procPostMessageW.Call(mainWnd, wmApp, 0, 0)
	}
}

func createLogWindow(inst uintptr) uintptr {
	if logClass == nil {
		logClass = utf16Ptr("I219LogView")
		cursor, _, _ := procLoadCursorW.Call(0, 32512)
		wc := wndClassEx{
			Size:       uint32(unsafe.Sizeof(wndClassEx{})),
			Style:      3,
			WndProc:    logProc,
			Instance:   inst,
			Cursor:     cursor,
			Background: colorWindow + 1,
			ClassName:  logClass,
		}
		procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		runtime.KeepAlive(&wc)
	}
	hwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(logClass)),
		0,
		wsChild|wsVisible|0x04000000|wsVScroll|wsBorder,
		0, 0, 10, 10,
		mainWnd, 0, inst, 0,
	)
	return hwnd
}

func logWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmPaint:
		paintLog(hwnd)
		return 0
	case wmEraseBkgnd:
		return 1
	case wmSize:
		syncLogBar(false)
		invalidateLog()
		return 0
	case wmVScroll:
		onLogScroll(wParam)
		return 0
	case wmMouseWheel:
		scrollLog(-wheelLines(wParam) * 3)
		return 0
	case 0x0201: // WM_LBUTTONDOWN
		procSetFocus.Call(hwnd)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return r
}

func wheelLines(wParam uintptr) int {
	delta := int(int16(wParam >> 16))
	step := delta / 120
	if step == 0 && delta != 0 {
		if delta > 0 {
			step = 1
		} else {
			step = -1
		}
	}
	return step
}

func setLogText(text string) {
	text = strings.TrimRight(text, "\r\n")
	if text == "" {
		logLines = nil
	} else {
		logLines = strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	}
	logScroll = 0
	syncLogBar(true)
	invalidateLog()
}

func clearLog() {
	logLines = nil
	logScroll = 0
	syncLogBar(true)
	invalidateLog()
}

func logAtBottom() bool {
	page := pageLines()
	maxScroll := len(logLines) - page
	if maxScroll < 0 {
		return true
	}
	return logScroll >= maxScroll
}

func appendLog(line string) {
	follow := logAtBottom()
	logLines = append(logLines, line)
	if follow {
		logScroll = len(logLines)
	}
	syncLogBar(true)
	invalidateLog()
}

func showLogStart() {
	logScroll = 0
	syncLogBar(true)
	invalidateLog()
}

func pageLines() int {
	if logWnd == 0 {
		return 1
	}
	var r winRect
	procGetClientRect.Call(logWnd, uintptr(unsafe.Pointer(&r)))
	h := logLineH
	if h < 1 {
		h = px(22)
	}
	n := int(r.Bottom) / h
	if n < 1 {
		return 1
	}
	return n
}

func syncLogBar(redraw bool) {
	if logWnd == 0 {
		return
	}
	page := pageLines()
	maxScroll := len(logLines) - page
	if maxScroll < 0 {
		maxScroll = 0
	}
	if logScroll > maxScroll {
		logScroll = maxScroll
	}
	if logScroll < 0 {
		logScroll = 0
	}
	si := scrollInfo{
		Size: uint32(unsafe.Sizeof(scrollInfo{})),
		Mask: 0x0F,
		Min:  0,
		Pos:  int32(logScroll),
	}
	if len(logLines) <= page {
		si.Max = 0
		si.Page = 1
		si.Pos = 0
		logScroll = 0
	} else {
		si.Max = int32(len(logLines) - 1)
		si.Page = uint32(page)
	}
	var redrawFlag uintptr
	if redraw {
		redrawFlag = 1
	}
	procSetScrollInfo.Call(logWnd, 1, uintptr(unsafe.Pointer(&si)), redrawFlag)
	runtime.KeepAlive(&si)
}

func scrollLog(delta int) {
	old := logScroll
	logScroll += delta
	syncLogBar(true)
	if logScroll != old {
		invalidateLog()
	}
}

func scrollLogTo(pos int) {
	old := logScroll
	logScroll = pos
	syncLogBar(true)
	if logScroll != old {
		invalidateLog()
	}
}

func onLogScroll(wParam uintptr) {
	code := int(wParam & 0xFFFF)
	switch code {
	case 0:
		scrollLog(-1)
	case 1:
		scrollLog(1)
	case 2:
		scrollLog(-pageLines())
	case 3:
		scrollLog(pageLines())
	case 4, 5:
		var si scrollInfo
		si.Size = uint32(unsafe.Sizeof(si))
		si.Mask = 0x10
		procGetScrollInfo.Call(logWnd, 1, uintptr(unsafe.Pointer(&si)))
		runtime.KeepAlive(&si)
		scrollLogTo(int(si.TrackPos))
	case 6:
		scrollLogTo(0)
	case 7:
		scrollLogTo(len(logLines))
	}
}

func invalidateLog() {
	if logWnd != 0 {
		procInvalidateRect.Call(logWnd, 0, 0)
	}
}

func paintLog(hwnd uintptr) {
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	var cr winRect
	procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&cr)))
	w := int(cr.Right)
	h := int(cr.Bottom)
	if w > 0 && h > 0 && fontBody != 0 {
		mem, _, _ := procCreateCompatibleDC.Call(hdc)
		bmp, _, _ := procCreateCompatibleBitmap.Call(hdc, uintptr(w), uintptr(h))
		oldBmp, _, _ := procSelectObject.Call(mem, bmp)
		oldFont, _, _ := procSelectObject.Call(mem, fontBody)
		var tm textMetric
		procGetTextMetricsW.Call(mem, uintptr(unsafe.Pointer(&tm)))
		lineH := int(tm.Height + tm.ExternalLeading)
		if lineH < 1 {
			lineH = px(22)
		}
		lineH += px(4)
		if lineH != logLineH {
			logLineH = lineH
			syncLogBar(false)
		}
		bg, _, _ := procGetSysColor.Call(uintptr(colorWindow))
		procSetBkColor.Call(mem, bg)
		procSetTextColor.Call(mem, uintptr(colorText))
		pad := px(8)
		for y := 0; y < h; {
			bottom := y + lineH
			if bottom > h {
				bottom = h
			}
			row := winRect{Top: int32(y), Right: int32(w), Bottom: int32(bottom)}
			var chars []uint16
			idx := logScroll + y/lineH
			if idx >= 0 && idx < len(logLines) {
				chars, _ = syscall.UTF16FromString(logLines[idx])
				if len(chars) > 0 {
					chars = chars[:len(chars)-1]
				}
			}
			var ptr uintptr
			if len(chars) > 0 {
				ptr = uintptr(unsafe.Pointer(&chars[0]))
			}
			procExtTextOutW.Call(mem, uintptr(pad), uintptr(y+px(1)), 6, uintptr(unsafe.Pointer(&row)), ptr, uintptr(len(chars)), 0)
			runtime.KeepAlive(&row)
			runtime.KeepAlive(chars)
			if bottom == y {
				break
			}
			y = bottom
		}
		procBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), mem, 0, 0, 0x00CC0020)
		procSelectObject.Call(mem, oldFont)
		procSelectObject.Call(mem, oldBmp)
		procDeleteObject.Call(bmp)
		procDeleteDC.Call(mem)
		runtime.KeepAlive(&tm)
	}
	procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	runtime.KeepAlive(&ps)
}

func setText(hwnd uintptr, text string) {
	p := utf16Ptr(text)
	sendMsg(hwnd, wmSetText, 0, uintptr(unsafe.Pointer(p)))
	runtime.KeepAlive(p)
}

func sendMsg(hwnd, msg, wParam, lParam uintptr) uintptr {
	r, _, _ := procSendMessageW.Call(hwnd, msg, wParam, lParam)
	return r
}

func utf16Ptr(s string) *uint16 {
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		p, _ = syscall.UTF16PtrFromString("")
	}
	return p
}

func messageBox(title, text string) {
	t := utf16Ptr(title)
	b := utf16Ptr(text)
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(b)), uintptr(unsafe.Pointer(t)), 0x10)
	runtime.KeepAlive(t)
	runtime.KeepAlive(b)
}

func attachConsole() {
	k := syscall.NewLazyDLL("kernel32.dll")
	get := k.NewProc("GetStdHandle")
	stdout, _, _ := get.Call(uintptr(0xFFFFFFF5))
	stderr, _, _ := get.Call(uintptr(0xFFFFFFF4))
	invalid := ^uintptr(0)
	if stdout == 0 || stdout == invalid {
		k.NewProc("AllocConsole").Call()
		stdout, _, _ = get.Call(uintptr(0xFFFFFFF5))
		stderr, _, _ = get.Call(uintptr(0xFFFFFFF4))
	}
	if stdout != 0 && stdout != invalid {
		os.Stdout = os.NewFile(stdout, "stdout")
	}
	if stderr != 0 && stderr != invalid {
		os.Stderr = os.NewFile(stderr, "stderr")
	}
}

var procDestroyWindow = user32.NewProc("DestroyWindow")
