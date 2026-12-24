package main

import "borrowmic/internal/settings"

// UIService 只暴露前端需要调用的方法（Wails 会绑定它的所有导出方法）。
type UIService struct {
	svc *settings.Service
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

// SaveFeatures 保存功能开关与启动方式；后台运行时立即热应用麦克风/剪贴板开关。
func (u *UIService) SaveFeatures(micEnabled, clipboardSync, startInTray bool) error {
	return u.svc.SaveFeatures(micEnabled, clipboardSync, startInTray)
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
