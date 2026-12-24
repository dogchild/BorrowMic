package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func stateDir() string { return os.Getenv("MOCK_STATE_DIR") }

func statePath(name string) string { return filepath.Join(stateDir(), name) }

func readState(name string) string {
	b, _ := os.ReadFile(statePath(name))
	return strings.TrimRight(string(b), "\r\n")
}

func writeState(name, content string) {
	_ = os.MkdirAll(stateDir(), 0o755)
	_ = os.WriteFile(statePath(name), []byte(content), 0o644)
}

func appendLog(name, line string) {
	_ = os.MkdirAll(stateDir(), 0o755)
	f, err := os.OpenFile(statePath(name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err == nil {
		_, _ = f.WriteString(line + "\n")
		_ = f.Close()
	}
}

func writeTimeState(name string) {
	writeState(name, strconv.FormatInt(time.Now().UnixMilli(), 10))
}

func readUnixMilli(name string) int64 {
	raw := strings.TrimSpace(readState(name))
	if raw == "" {
		return 0
	}
	n, _ := strconv.ParseInt(raw, 10, 64)
	return n
}

func maybeReplugUSB() {
	serial := strings.TrimSpace(readState("usb-replug-serial.txt"))
	if serial == "" {
		return
	}
	disc := readUnixMilli("disconnect-time.txt")
	if disc == 0 {
		return
	}
	delay := int64(1000)
	if raw := strings.TrimSpace(readState("usb-replug-delay-ms.txt")); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n >= 0 {
			delay = n
		}
	}
	if time.Now().UnixMilli()-disc >= delay {
		writeState("usb-replug-serial.txt", "")
		addDevice(serial)
	}
}

func mdnsVisible() bool {
	raw := strings.TrimSpace(readState("mdns-delay-ms.txt"))
	if raw == "" {
		return true
	}
	delay, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || delay <= 0 {
		return true
	}
	disc := readUnixMilli("disconnect-time.txt")
	if disc == 0 {
		return true
	}
	return time.Now().UnixMilli()-disc >= delay
}

func logCall(name string, args []string) {
	appendLog(name, strings.Join(args, " | "))
}

func removeDevice(serial string) {
	devices := strings.Split(readState("devices.txt"), "\n")
	var keep []string
	for _, line := range devices {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == serial {
			continue
		}
		keep = append(keep, line)
	}
	if len(keep) == 0 {
		writeState("devices.txt", "")
	} else {
		writeState("devices.txt", strings.Join(keep, "\n")+"\n")
	}
}

func clearWirelessDevices() {
	devices := strings.Split(readState("devices.txt"), "\n")
	var keep []string
	for _, line := range devices {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		serial := fields[0]
		if strings.Contains(serial, ":") || strings.Contains(serial, "_adb-tls-connect._tcp") {
			continue
		}
		keep = append(keep, line)
	}
	if len(keep) == 0 {
		writeState("devices.txt", "")
	} else {
		writeState("devices.txt", strings.Join(keep, "\n")+"\n")
	}
}

// applyServerRestartEffects 模拟真实 15037 ADB server 重启发生在重连期间时的效果：
// 清空旧无线 transport；测试若配置了 mdns-after-restart.txt，则用新 mDNS 覆盖旧缓存一次。
func applyServerRestartEffects() {
	if readUnixMilli("disconnect-time.txt") == 0 {
		return
	}
	appendLog("server-restarts.log", strconv.FormatInt(time.Now().UnixMilli(), 10))
	if readState("clear-wireless-on-server-restart.txt") == "1" {
		clearWirelessDevices()
	}
	if next := readState("mdns-after-restart.txt"); strings.TrimSpace(next) != "" {
		writeState("mdns.txt", next)
		writeState("mdns-after-restart.txt", "")
	}
}

func addDevice(serial string) {
	if strings.TrimSpace(serial) == "" {
		return
	}
	devices := readState("devices.txt")
	for _, line := range strings.Split(devices, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == serial {
			return
		}
	}
	line := serial + " device product:mock model:MockPhone device:mock transport_id:9\n"
	prefix := ""
	if strings.TrimSpace(devices) != "" {
		prefix = "\n"
	}
	writeState("devices.txt", devices+prefix+line)
}

func stopFakeServer() {
	raw := strings.TrimSpace(readState("server-pid.txt"))
	if raw != "" {
		if pid, err := strconv.Atoi(raw); err == nil && pid > 0 {
			if p, err := os.FindProcess(pid); err == nil {
				_ = p.Kill()
			}
			time.Sleep(80 * time.Millisecond)
		}
	}
	_ = os.Remove(statePath("server-pid.txt"))
}

func startFakeServer() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(exe, "fork-server", "server", "tcp:15037")
	cmd.Env = os.Environ()
	_ = cmd.Start()
}

func maybeAutoStartServer(args []string) {
	if readState("auto-server.txt") == "" || len(args) == 0 {
		return
	}
	switch args[0] {
	case "version", "kill-server", "start-server", "fork-server":
		return
	}
	if strings.TrimSpace(readState("server-pid.txt")) != "" {
		return
	}
	startFakeServer()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.TrimSpace(readState("server-pid.txt")) != "" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func mockSerialNo(serial string) string {
	if raw := readState("serialno-map.txt"); raw != "" {
		for _, line := range strings.Split(raw, "\n") {
			parts := strings.SplitN(strings.TrimSpace(line), "=", 2)
			if len(parts) == 2 && parts[0] == serial {
				return strings.TrimSpace(parts[1])
			}
		}
	}
	if v := strings.TrimSpace(readState("serialno.txt")); v != "" {
		return v
	}
	return "MOCK-SERIAL-001"
}

func mockSDK(serial string) string {
	if raw := readState("sdk-map.txt"); raw != "" {
		for _, line := range strings.Split(raw, "\n") {
			parts := strings.SplitN(strings.TrimSpace(line), "=", 2)
			if len(parts) == 2 && parts[0] == serial {
				return strings.TrimSpace(parts[1])
			}
		}
	}
	if sdk := strings.TrimSpace(readState("sdk.txt")); sdk != "" {
		return sdk
	}
	return "34"
}

func runAdb(args []string) {
	logCall("adb-calls.log", args)
	maybeAutoStartServer(args)
	if len(args) == 0 {
		fmt.Println("Android Debug Bridge version 1.0.41-mock")
		return
	}
	switch args[0] {
	case "version":
		fmt.Println("Android Debug Bridge version 1.0.41-mock")
	case "devices":
		maybeReplugUSB()
		fmt.Println("List of devices attached")
		if d := readState("devices.txt"); d != "" {
			fmt.Println(d)
		}
	case "mdns":
		fmt.Println("List of discovered mdns services")
		if mdnsVisible() {
			if m := readState("mdns.txt"); m != "" {
				fmt.Println(m)
			}
		}
	case "connect":
		if len(args) < 2 {
			os.Exit(1)
		}
		addr := args[1]
		appendLog("connect-times.log", strconv.FormatInt(time.Now().UnixMilli(), 10)+"|"+addr)
		for _, line := range strings.Split(readState("connect-already.txt"), "\n") {
			if strings.TrimSpace(line) == addr {
				fmt.Printf("already connected to %s\n", addr)
				return
			}
		}
		for _, line := range strings.Split(readState("connect-fail-addrs.txt"), "\n") {
			if strings.TrimSpace(line) == addr {
				fmt.Printf("failed to connect to '%s': Connection refused\n", addr)
				os.Exit(1)
			}
		}
		failCount := 0
		if raw := strings.TrimSpace(readState("connect-fail-count.txt")); raw != "" {
			failCount, _ = strconv.Atoi(raw)
		}
		if failCount > 0 {
			writeState("connect-fail-count.txt", strconv.Itoa(failCount-1))
			fmt.Printf("failed to connect to '%s': Connection refused\n", addr)
			os.Exit(1)
		}
		if readState("connect-fail.txt") != "" {
			fmt.Printf("failed to connect to '%s': Connection refused\n", addr)
			os.Exit(1)
		}
		serial := readState("connect-serial.txt")
		if serial == "" {
			serial = addr
		}
		addDevice(serial)
		fmt.Printf("connected to %s\n", addr)
	case "disconnect":
		if len(args) >= 2 && args[1] != "" {
			target := args[1]
			removeDevice(target)
			fmt.Printf("disconnected %s\n", target)
			return
		}
		// 与真实 adb 一致：无参数 disconnect 只断开无线 transport，不影响 USB 设备。
		devices := strings.Split(readState("devices.txt"), "\n")
		var keep []string
		for _, line := range devices {
			fields := strings.Fields(line)
			if len(fields) == 0 {
				continue
			}
			serial := fields[0]
			if strings.Contains(serial, ":") || strings.Contains(serial, "_adb-tls-connect._tcp") {
				continue
			}
			keep = append(keep, line)
		}
		if len(keep) == 0 {
			writeState("devices.txt", "")
		} else {
			writeState("devices.txt", strings.Join(keep, "\n")+"\n")
		}
		fmt.Println("disconnected everything")
	case "pair":
		if len(args) < 3 {
			os.Exit(1)
		}
		appendLog("pair-args.log", args[1]+" "+args[2])
		if readState("pair-fail.txt") != "" {
			fmt.Println("Failed: Wrong password or connection was dropped.")
			os.Exit(1)
		}
		fmt.Printf("Successfully paired to %s [guid=adb-mock]\n", args[1])
	case "kill-server":
		appendLog("server-calls.log", "kill-server")
		stopFakeServer()
	case "start-server":
		appendLog("server-calls.log", "start-server")
		startFakeServer()
		applyServerRestartEffects()
		fmt.Println("daemon started successfully")
	case "fork-server":
		writeState("server-pid.txt", strconv.Itoa(os.Getpid()))
		for {
			time.Sleep(time.Hour)
		}
	default:
		if len(args) >= 4 && args[0] == "-s" && args[2] == "push" && readState("clipboard-live.txt") == "1" {
			writeState("clipboard-last-push.txt", args[1]+"|"+strings.Join(args[3:], " "))
			return
		}
		if len(args) >= 4 && args[0] == "-s" && args[2] == "reverse" && readState("clipboard-live.txt") == "1" {
			if args[3] == "--remove" {
				if raw := strings.TrimSpace(readState("clipboard-cleanup-delay-ms.txt")); raw != "" {
					if ms, err := strconv.Atoi(raw); err == nil && ms > 0 {
						time.Sleep(time.Duration(ms) * time.Millisecond)
					}
				}
				appendLog("clipboard-calls.log", strings.Join(args, " | "))
				return
			}
			socket := strings.TrimPrefix(args[3], "localabstract:scrcpy_")
			port := strings.TrimPrefix(args[4], "tcp:")
			writeState("clipboard-port-"+socket+".txt", port)
			appendLog("clipboard-calls.log", strings.Join(args, " | "))
			return
		}
		if len(args) >= 4 && args[0] == "-s" && args[2] == "shell" && strings.HasPrefix(args[3], "CLASSPATH=") && readState("clipboard-live.txt") == "1" {
			scid := ""
			for _, a := range args[3:] {
				if strings.HasPrefix(a, "scid=") {
					scid = strings.TrimPrefix(a, "scid=")
					break
				}
			}
			port := strings.TrimSpace(readState("clipboard-port-" + scid + ".txt"))
			if port == "" {
				fmt.Println("mock clipboard: missing reverse port")
				os.Exit(1)
			}
			conn, err := net.DialTimeout("tcp", "127.0.0.1:"+port, 2*time.Second)
			if err != nil {
				fmt.Println("mock clipboard: connect failed:", err)
				os.Exit(1)
			}
			defer conn.Close()
			writeState("clipboard-pid.txt", strconv.Itoa(os.Getpid()))
			appendLog("clipboard-calls.log", "launched "+scid)
			for i := 0; i < 600; i++ {
				if readState("clipboard-exit.txt") != "" {
					writeState("clipboard-exit.txt", "")
					_ = conn.Close()
					os.Exit(2)
				}
				time.Sleep(100 * time.Millisecond)
			}
			return
		}
		if len(args) >= 4 && args[0] == "-s" && args[2] == "shell" && args[3] == "rm" && readState("clipboard-live.txt") == "1" {
			appendLog("clipboard-calls.log", strings.Join(args, " | "))
			return
		}
		if len(args) >= 4 && args[0] == "-s" && args[2] == "shell" && args[3] == "getprop" {
			serial := args[1]
			for _, line := range strings.Split(readState("getprop-delay-serials.txt"), "\n") {
				parts := strings.SplitN(strings.TrimSpace(line), "=", 2)
				if len(parts) == 2 && parts[0] == serial {
					if ms, err := strconv.Atoi(parts[1]); err == nil && ms > 0 {
						time.Sleep(time.Duration(ms) * time.Millisecond)
					}
				}
			}
			for _, line := range strings.Split(readState("getprop-bad-serials.txt"), "\n") {
				if strings.TrimSpace(line) == serial {
					fmt.Println("error: device offline")
					return
				}
			}
			if raw := strings.TrimSpace(readState("getprop-fail-count.txt")); raw != "" {
				if n, err := strconv.Atoi(raw); err == nil && n > 0 {
					writeState("getprop-fail-count.txt", strconv.Itoa(n-1))
					fmt.Println("error: device still restarting")
					return
				}
			}
			fmt.Printf("[ro.build.version.sdk]: [%s]\n", mockSDK(serial))
			fmt.Println("[ro.build.version.release]: [14]")
			fmt.Println("[ro.product.model]: [MockPhone 2206123SC]")
			fmt.Printf("[ro.serialno]: [%s]\n", mockSerialNo(serial))
			return
		}
		fmt.Println("mock adb:", strings.Join(args, " "))
	}
}

func runScrcpy(args []string) {
	logCall("scrcpy-calls.log", args)
	if len(args) > 0 && (args[0] == "--version" || args[0] == "-v") {
		fmt.Println("scrcpy 5.1-mock")
		return
	}
	fmt.Println("[server] WARN: Could not get initial audio timestamp")
	fmt.Println("[server] INFO: Mock scrcpy started")
	modesRaw := readState("scrcpy-modes.txt")
	var modes []string
	for _, line := range strings.Split(modesRaw, "\n") {
		if s := strings.TrimSpace(line); s != "" {
			modes = append(modes, s)
		}
	}
	mode := "exit0"
	if len(modes) > 0 {
		mode = modes[0]
		writeState("scrcpy-modes.txt", strings.Join(modes[1:], "\n"))
	}
	switch mode {
	case "exit2":
		writeState("devices.txt", "")
		writeTimeState("disconnect-time.txt")
		fmt.Println("WARN: Device disconnected")
		os.Exit(2)
	case "stale-exit2":
		// 模拟 adbd 刚重启：scrcpy 已退出，但 ADB 列表里旧序列号短暂仍显示为 device，
		// 且下一次 getprop 读取暂时返回空结果；健康校验应继续等待而不是接受陈旧设备。
		writeState("getprop-fail-count.txt", "1")
		writeTimeState("disconnect-time.txt")
		fmt.Println("WARN: Device disconnected (stale transport)")
		os.Exit(2)
	case "stale-stuck-exit2":
		// 模拟旧 transport 长期半开：旧序列号一直列为 device，但 getprop 会阻塞到超时；
		// 同时旧地址的 adb connect 返回 already connected，用于验证 mDNS 不会被饿死。
		serial := strings.TrimSpace(readState("stale-bad-serial.txt"))
		writeState("getprop-bad-serials.txt", serial)
		if serial != "" {
			writeState("getprop-delay-serials.txt", serial+"=2200")
		}
		writeState("getprop-fail-count.txt", "0")
		writeTimeState("disconnect-time.txt")
		fmt.Println("WARN: Device disconnected (stuck stale transport)")
		os.Exit(2)
	case "sleep":
		writeState("scrcpy-pid.txt", strconv.Itoa(os.Getpid()))
		for i := 0; i < 600; i++ {
			if readState("scrcpy-trigger-exit2.txt") != "" {
				writeState("scrcpy-trigger-exit2.txt", "")
				writeState("devices.txt", "")
				writeTimeState("disconnect-time.txt")
				fmt.Println("WARN: Device disconnected")
				os.Exit(2)
			}
			time.Sleep(100 * time.Millisecond)
		}
	default:
		time.Sleep(100 * time.Millisecond)
		os.Exit(0)
	}
}

func main() {
	base := strings.ToLower(filepath.Base(os.Args[0]))
	if base == "scrcpy.exe" {
		runScrcpy(os.Args[1:])
		return
	}
	runAdb(os.Args[1:])
}
