package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"golang.org/x/sys/windows"

	"borrowmic/internal/console"
)

// PairedDevice 是已保存的无线配对手机记录。
type PairedDevice struct {
	ID              string `json:"ID"`
	Name            string `json:"Name"`
	Model           string `json:"Model"`
	Release         string `json:"Release"`
	SDK             int    `json:"SDK"`
	Address         string `json:"Address"`
	PairedAt        string `json:"PairedAt"`
	LastConnectedAt string `json:"LastConnectedAt"`
}

// WindowPlacement 是设置页窗口上次关闭时的正常尺寸、位置与最大化状态（DIP 坐标）。
type WindowPlacement struct {
	X         int  `json:"X"`
	Y         int  `json:"Y"`
	Width     int  `json:"Width"`
	Height    int  `json:"Height"`
	Maximised bool `json:"Maximised,omitempty"`
}

type Config struct {
	LastWirelessAddress string           `json:"LastWirelessAddress"`
	VirtualPair         string           `json:"VirtualPair"`
	ProbePassed         bool             `json:"ProbePassed"`
	ProbeAt             string           `json:"ProbeAt"`
	LastSerial          string           `json:"LastSerial"`
	LastMode            string           `json:"LastMode"`
	ClipboardSync       bool             `json:"ClipboardSync"`
	MicEnabled          bool             `json:"MicEnabled"`
	FileTransfer        bool             `json:"FileTransfer"`
	StartInTray         bool             `json:"StartInTray"`
	LastPushRemoteDir   string           `json:"LastPushRemoteDir,omitempty"`
	LastPullLocalDir    string           `json:"LastPullLocalDir,omitempty"`
	PairedDevices       []PairedDevice   `json:"PairedDevices"`
	WindowPlacement     *WindowPlacement `json:"WindowPlacement,omitempty"`
}

func Default() *Config {
	return &Config{VirtualPair: "Steam", ClipboardSync: true, MicEnabled: true, FileTransfer: false}
}

func Load(path string, con *console.Console) *Config {
	cfg := Default()
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg
		}
		if con != nil {
			con.Warn(fmt.Sprintf("读取配置文件失败（%v），本次使用默认配置。", err))
		}
		return cfg
	}
	if info.IsDir() {
		return cfg
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if con != nil {
			con.Warn(fmt.Sprintf("读取配置文件失败（%v），本次使用默认配置。", err))
		}
		return cfg
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil || raw == nil {
		reason := "配置顶层不是 JSON 对象"
		if err != nil {
			reason = err.Error()
		}
		backupCorrupt(path, reason, con)
		return cfg
	}
	loaded := Default()
	if err := json.Unmarshal(data, loaded); err != nil {
		backupCorrupt(path, err.Error(), con)
		return cfg
	}
	return loaded
}

// LoadReadOnly 读取配置但不写任何文件：配置文件损坏时只警告并返回默认配置与错误，不生成 .corrupt-* 备份。
func LoadReadOnly(path string, con *console.Console) (*Config, error) {
	cfg := Default()
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		if con != nil {
			con.Warn(fmt.Sprintf("读取配置文件失败（%v），本次使用默认配置。", err))
		}
		return cfg, err
	}
	if info.IsDir() {
		return cfg, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if con != nil {
			con.Warn(fmt.Sprintf("读取配置文件失败（%v），本次使用默认配置。", err))
		}
		return cfg, err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil || raw == nil {
		reason := "配置顶层不是 JSON 对象"
		if err != nil {
			reason = err.Error()
		}
		if con != nil {
			con.Warn(fmt.Sprintf("配置文件损坏（%s）；本次只读查看，未备份或修改配置，使用默认配置。", reason))
		}
		return cfg, errors.New(reason)
	}
	loaded := Default()
	if err := json.Unmarshal(data, loaded); err != nil {
		if con != nil {
			con.Warn(fmt.Sprintf("配置文件损坏（%s）；本次只读查看，未备份或修改配置，使用默认配置。", err.Error()))
		}
		return cfg, err
	}
	return loaded, nil
}

func backupCorrupt(path, reason string, con *console.Console) {
	stamp := time.Now().Format("20060102-150405.000")
	backup := path + ".corrupt-" + stamp
	if data, err := os.ReadFile(path); err == nil {
		if err := os.WriteFile(backup, data, 0o644); err == nil {
			if con != nil {
				con.Warn(fmt.Sprintf("配置文件损坏（%s），已备份为 %s，本次使用默认配置。", reason, filepath.Base(backup)))
			}
			return
		} else {
			if con != nil {
				con.Warn(fmt.Sprintf("配置文件损坏（%s），且备份失败（%v），本次使用默认配置。", reason, err))
			}
			return
		}
	}
	if con != nil {
		con.Warn(fmt.Sprintf("配置文件损坏（%s），且备份失败，本次使用默认配置。", reason))
	}
}

const configMutexName = `Local\BorrowMicConfig`

// Update 在跨进程互斥保护下读取磁盘上的最新配置，仅修改 mutate 指定的字段后原子保存。
// 主程序（LastSerial/LastMode/LastWirelessAddress）与设置页（功能开关/已保存手机）都通过它写入，避免整份覆盖丢字段。
func Update(path string, mutate func(*Config) error) error {
	if mutate == nil {
		return errors.New("config.Update: mutate 不能为空")
	}
	// Windows 命名互斥量属于线程：等待与释放必须发生在同一个 OS 线程上，
	// 否则 goroutine 迁移后 ReleaseMutex 会失败，其他进程要一直等到 10 秒超时。
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	name, err := windows.UTF16PtrFromString(configMutexName)
	if err != nil {
		return err
	}
	mu, err := windows.CreateMutex(nil, false, name)
	if err != nil {
		return fmt.Errorf("创建配置互斥量失败：%w", err)
	}
	defer windows.CloseHandle(mu)
	wait, err := windows.WaitForSingleObject(mu, 10000)
	if err != nil {
		return fmt.Errorf("等待配置互斥量失败：%w", err)
	}
	switch wait {
	case 0x00000000: // WAIT_OBJECT_0
	case 0x00000080: // WAIT_ABANDONED
	case 0x00000102: // WAIT_TIMEOUT
		return errors.New("等待配置文件锁超时，请稍后重试")
	default:
		return fmt.Errorf("等待配置互斥量返回未知结果：0x%X", wait)
	}
	defer windows.ReleaseMutex(mu)

	cfg := Load(path, nil)
	if err := mutate(cfg); err != nil {
		return err
	}
	return Save(path, cfg)
}

func Save(path string, cfg *Config) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var suffix [6]byte
	_, _ = rand.Read(suffix[:])
	tmp := filepath.Join(dir, fmt.Sprintf(".config.json.%d.%s.tmp", os.Getpid(), hex.EncodeToString(suffix[:])))
	defer os.Remove(tmp)
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	from, err := windows.UTF16PtrFromString(tmp)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
