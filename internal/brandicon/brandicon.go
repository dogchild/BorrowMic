// Package brandicon 提供借麦内置图标资源（设置窗口、托盘、可执行文件图标共用）。
package brandicon

import _ "embed"

// PNG 是 512x512 的应用图标 PNG。
//
//go:embed icon.png
var PNG []byte

// TrayPNG 是 32x32 的托盘图标 PNG。
//
//go:embed tray.png
var TrayPNG []byte

// ICO 是多尺寸 Windows 图标文件内容（用于窗口图标与可执行文件资源）。
//
//go:embed icon.ico
var ICO []byte
