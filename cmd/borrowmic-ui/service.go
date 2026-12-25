package main

import (
	"errors"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"

	"borrowmic/internal/settings"
	"borrowmic/internal/uibridge"
)

// UIService 只暴露前端需要调用的方法（Wails 会绑定它的所有导出方法）。
type UIService struct {
	svc *settings.Service
	// onWindowReady 在隐藏创建的最大化窗口等待前端首屏渲染完成时由 main 注入；普通启动为 nil。
	onWindowReady func()
	dialogApp     *application.App
	dialogWindow  *application.WebviewWindow
}

// NotifyWindowReady 由前端在首屏数据渲染完成后调用，通知隐藏创建的窗口可以显示；普通启动时为无操作。
func (u *UIService) NotifyWindowReady() {
	if u.onWindowReady != nil {
		u.onWindowReady()
	}
}

func (u *UIService) GetSavedState() (*settings.State, error) {
	return u.svc.GetSavedState()
}

func (u *UIService) GetState() (*settings.State, error) {
	return u.svc.GetState()
}

func (u *UIService) SetFeatures(micEnabled, clipboardSync bool) error {
	return u.svc.SetFeatures(micEnabled, clipboardSync)
}

// SaveFeatures 保存功能开关与启动方式；后台运行时立即热应用麦克风/剪贴板/文件互传开关。
func (u *UIService) SaveFeatures(micEnabled, clipboardSync, fileTransfer, startInTray bool) error {
	return u.svc.SaveFeatures(micEnabled, clipboardSync, fileTransfer, startInTray)
}

func (u *UIService) SetStartInTray(enabled bool) error {
	return u.svc.SetStartInTray(enabled)
}

func (u *UIService) GetLogs(since int64) (*settings.LogsResult, error) {
	return u.svc.GetLogs(since)
}

func (u *UIService) DeleteDevice(id string) error {
	return u.svc.DeleteDevice(id)
}

func (u *UIService) SetDefaultDevice(id string) error {
	return u.svc.SetDefaultDevice(id)
}

func (u *UIService) ConnectSavedDevice(id, name, connection, serial, address string) error {
	return u.svc.ConnectSavedDevice(id, name, connection, serial, address)
}

func (u *UIService) DisconnectAllDevices() error {
	return u.svc.DisconnectAllDevices()
}

func (u *UIService) StartPair(pairAddress, code string) error {
	return u.svc.StartPair(pairAddress, code)
}

func (u *UIService) ConnectDevice(address string) error {
	return u.svc.ConnectDevice(address)
}

func (u *UIService) CancelPair() error {
	return u.svc.CancelPair()
}

// GetTransferState 返回后台当前/最近一次文件传输任务状态。
func (u *UIService) GetTransferState() uibridge.TransferState {
	return u.svc.GetTransferState()
}

// StartPush 请求后台把电脑文件/目录推送到手机目录（严格单任务、同名直接覆盖）。
func (u *UIService) StartPush(localPaths []string, remoteDir string) error {
	return u.svc.StartTransfer("push", localPaths, nil, remoteDir, "")
}

// StartPull 请求后台把手机文件/目录拉取到电脑目录（严格单任务、本地同名自动重命名不覆盖）。
func (u *UIService) StartPull(remotePaths []string, localDir string) error {
	return u.svc.StartTransfer("pull", nil, remotePaths, "", localDir)
}

// CancelTransfer 取消后台正在进行的文件传输。
func (u *UIService) CancelTransfer() error {
	return u.svc.CancelTransfer()
}

// GetDefaultDownloadDir 返回电脑默认下载目录。
func (u *UIService) GetDefaultDownloadDir() string {
	return u.svc.GetDefaultDownloadDir()
}

// SavePushRemoteDir 记忆上次使用的手机接收目录。
func (u *UIService) SavePushRemoteDir(remoteDir string) error {
	return u.svc.SavePushRemoteDir(remoteDir)
}

// SavePullLocalDir 记忆上次选择的电脑存放目录。
func (u *UIService) SavePullLocalDir(localDir string) error {
	return u.svc.SavePullLocalDir(localDir)
}

// ListPhoneDir 列出手机共享存储中的目录与文件（只读）。
func (u *UIService) ListPhoneDir(path string) (*settings.PhoneDirListing, error) {
	return u.svc.ListPhoneDir(path)
}

// ListLocalDir 列出电脑本地目录的单层内容（只读，供推送列表展开查看全部文件）。
func (u *UIService) ListLocalDir(path string) (*settings.LocalDirListing, error) {
	return u.svc.ListLocalDir(path)
}

// PickLocalFiles 打开系统文件选择框（可多选），选择要推送到手机的文件。
func (u *UIService) PickLocalFiles() ([]string, error) {
	if u.dialogApp == nil {
		return nil, errors.New("文件选择对话框不可用")
	}
	d := u.dialogApp.Dialog.OpenFile().
		CanChooseFiles(true).
		CanChooseDirectories(false).
		SetTitle("选择要推送到手机的文件")
	if u.dialogWindow != nil {
		d.AttachToWindow(u.dialogWindow)
	}
	return d.PromptForMultipleSelection()
}

// PickLocalFolder 打开系统文件夹选择框，选择要推送到手机的目录或拉取的电脑存放目录。
func (u *UIService) PickLocalFolder(title string) (string, error) {
	if u.dialogApp == nil {
		return "", errors.New("文件夹选择对话框不可用")
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = "选择电脑文件夹"
	}
	d := u.dialogApp.Dialog.OpenFile().
		CanChooseFiles(false).
		CanChooseDirectories(true).
		SetTitle(title)
	if u.dialogWindow != nil {
		d.AttachToWindow(u.dialogWindow)
	}
	return d.PromptForSingleSelection()
}
