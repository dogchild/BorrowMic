package adb

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"borrowmic/internal/config"
	"borrowmic/internal/console"
)

type LanHint struct {
	LocalIP string
	Prefix  string
	Alias   string
}

type lanCandidate struct {
	ip       string
	alias    string
	score    int
	metric   int
	ifMetric int
}

var (
	reVirtualAdapter = regexp.MustCompile(`(?i)WSL|vEthernet|Hyper-V|VMware|VirtualBox|Docker|Loopback|TAP|TUN|VPN|WireGuard|Clash|Mihomo|Tailscale|ZeroTier|Bluetooth|Npcap|Parsec|Steam`)
	rePrivateIPv4    = regexp.MustCompile(`^(10\.|192\.168\.|172\.(1[6-9]|2[0-9]|3[01])\.)`)
	reRouteLine      = regexp.MustCompile(`^\s*0\.0\.0\.0\s+0\.0\.0\.0\s+\S+\s+(\d{1,3}(?:\.\d{1,3}){3})\s+(\d+)\s*$`)
	reIPv4Full       = regexp.MustCompile(`^\d{1,3}(\.\d{1,3}){3}$`)
	reOctet          = regexp.MustCompile(`^\d{1,3}$`)
)

func defaultRouteMetrics() map[string]int {
	metrics := map[string]int{}
	routeExe := filepath.Join(os.Getenv("SystemRoot"), "System32", "route.exe")
	if _, err := os.Stat(routeExe); err != nil {
		if p, e := exec.LookPath("route"); e == nil {
			routeExe = p
		} else {
			routeExe = "route"
		}
	}
	cmd := exec.Command(routeExe, "print", "-4")
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	out, err := cmd.Output()
	if err != nil {
		return metrics
	}
	for _, line := range strings.Split(string(out), "\n") {
		m := reRouteLine.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if len(m) != 3 {
			continue
		}
		metric, err := strconv.Atoi(m[2])
		if err != nil {
			continue
		}
		ip := m[1]
		if old, ok := metrics[ip]; !ok || metric < old {
			metrics[ip] = metric
		}
	}
	return metrics
}

func GetLanIPv4Hint() *LanHint {
	metrics := defaultRouteMetrics()
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var candidates []lanCandidate
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil || ip.To4() == nil {
				continue
			}
			ip4 := ip.To4().String()
			if strings.HasPrefix(ip4, "127.") || strings.HasPrefix(ip4, "169.254.") {
				continue
			}
			score := 0
			isVirtual := reVirtualAdapter.MatchString(iface.Name)
			if !isVirtual {
				score += 500
			}
			isPrivate := rePrivateIPv4.MatchString(ip4)
			if isPrivate {
				score += 100
			}
			metric := 999999
			if m, ok := metrics[ip4]; ok {
				metric = m
				score += 200
			}
			candidates = append(candidates, lanCandidate{
				ip: ip4, alias: iface.Name, score: score, metric: metric, ifMetric: 999999,
			})
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.score != b.score {
			return a.score > b.score
		}
		if a.metric != b.metric {
			return a.metric < b.metric
		}
		if a.ifMetric != b.ifMetric {
			return a.ifMetric < b.ifMetric
		}
		return a.alias < b.alias
	})
	best := candidates[0]
	parts := strings.Split(best.ip, ".")
	prefix := strings.Join(parts[:3], ".") + "."
	return &LanHint{LocalIP: best.ip, Prefix: prefix, Alias: best.alias}
}

var ErrEmptyWirelessAddress = errors.New("empty wireless address")

func ParseWirelessAddress(raw, hintPrefix string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ErrEmptyWirelessAddress
	}
	s = strings.ReplaceAll(s, ":", " ")
	s = strings.ReplaceAll(s, "：", " ")
	fields := strings.Fields(s)
	if len(fields) != 2 {
		return "", errors.New("需要 IP 和端口两项，中间用空格分隔；例如：123 45678（自动补全前三段内网 IP）")
	}
	ipPart, portPart := fields[0], fields[1]
	var ip string
	if reOctet.MatchString(ipPart) {
		if hintPrefix == "" {
			return "", errors.New("未能自动识别本机内网 IP 的前三段，请输入完整 IP 与端口，例如：192.168.1.100 45678")
		}
		ip = hintPrefix + ipPart
	} else if reIPv4Full.MatchString(ipPart) {
		ip = ipPart
	} else {
		return "", errors.New("IP 格式不对；可只输入最后一段（如 123 45678），或输入完整 IP + 空格 + 端口（如 192.168.1.123 45678）")
	}
	for _, part := range strings.Split(ip, ".") {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || n > 255 {
			return "", errors.New("IP 每段必须是 0-255 的数字")
		}
	}
	port, err := strconv.Atoi(portPart)
	if err != nil || port < 1 || port > 65535 {
		return "", errors.New("端口必须是 1-65535 的数字")
	}
	return ip + ":" + strconv.Itoa(port), nil
}

func ReadWirelessAddress(label string, optional bool, hint *LanHint, con *console.Console) (string, error) {
	if hint == nil {
		hint = GetLanIPv4Hint()
	}
	for {
		if hint != nil {
			con.Color(fmt.Sprintf("（本机内网 IP：%s，网卡：%s；下面 IP 可只输入最后一段）", hint.LocalIP, hint.Alias), console.AttrDarkGray)
		} else {
			con.Color("（未自动识别到本机内网 IP，请输入完整 IP）", console.AttrDarkGray)
		}
		optText := ""
		if optional {
			optText = "（留空跳过，稍后由主程序自动发现）"
		}
		prompt := label + " IP 端口（空格分隔）" + optText + "："
		line, err := con.ReadLine(prompt)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return "", errors.New("读取输入已结束（EOF），已取消。")
			}
			return "", fmt.Errorf("读取输入失败：%w", err)
		}
		raw := strings.TrimSpace(line)
		if raw == "" && optional {
			return "", nil
		}
		prefix := ""
		if hint != nil {
			prefix = hint.Prefix
		}
		addr, err := ParseWirelessAddress(raw, prefix)
		if err != nil {
			if errors.Is(err, ErrEmptyWirelessAddress) {
				con.Warn("不能为空，请重新输入。")
			} else {
				con.Warn(err.Error())
			}
			continue
		}
		return addr, nil
	}
}

func sameHostCandidates(candidates []string, pairAddr string) []string {
	pairHost, _, err := net.SplitHostPort(strings.TrimSpace(pairAddr))
	if err != nil || pairHost == "" {
		return nil
	}
	var matched []string
	for _, cand := range candidates {
		host, _, err := net.SplitHostPort(strings.TrimSpace(cand))
		if err != nil {
			continue
		}
		if strings.EqualFold(host, pairHost) {
			matched = append(matched, cand)
		}
	}
	return matched
}

func InvokeWirelessPair(adbPath string, cfg *config.Config, save func(*config.Config) error, con *console.Console) error {
	con.Title("无线 ADB 配对向导")
	con.Plain("请先在手机上打开：开发者选项 → 无线调试（保持该页面打开，后面要输入手机显示的配对地址和配对码）。")
	con.Plain("1) 点“使用配对码配对设备”，手机会显示配对地址（IP:端口）和 6 位配对码。")
	hint := GetLanIPv4Hint()
	addr, err := ReadWirelessAddress("配对弹窗地址", false, hint, con)
	if err != nil {
		return err
	}
	codeLine, err := con.ReadLine("手机弹窗显示的 6 位配对码：")
	if err != nil {
		if errors.Is(err, io.EOF) {
			return errors.New("读取配对码时输入已结束（EOF），已取消。")
		}
		return fmt.Errorf("读取配对码失败：%w", err)
	}
	code := strings.TrimSpace(codeLine)
	if code == "" {
		return errors.New("未输入配对码，已取消。")
	}
	con.Plain("")
	con.Color("正在配对："+addr+" ...", console.AttrDarkGray)
	out, _, runErr := Run(adbPath, "pair", addr, code)
	text := strings.TrimSpace(out)
	if text != "" {
		con.Plain(text)
	}
	pairOK := false
	if runErr == nil && regexp.MustCompile(`(?i)Successfully paired`).MatchString(text) {
		pairOK = true
	}
	if !pairOK {
		return errors.New("配对失败；请确认配对地址、6 位配对码与手机弹窗一致，且手机仍停留在无线调试页（部分机型需打开“无线调试”开关，不要关闭）。")
	}
	time.Sleep(900 * time.Millisecond)
	connected := false
	allCandidates := FindMdnsCandidates(adbPath)
	candidates := sameHostCandidates(allCandidates, addr)
	if len(allCandidates) > 0 && len(candidates) == 0 {
		con.Warn("发现 mDNS 候选，但 IP 与配对手机不一致；为避免连到其他手机，已跳过自动连接。")
	}
	for _, cand := range candidates {
		out, _, _ := Run(adbPath, "connect", cand)
		if t := strings.TrimSpace(out); t != "" {
			con.Plain(t)
		}
		if reConnected.MatchString(out) {
			cfg.LastWirelessAddress = cand
			if err := save(cfg); err != nil {
				return err
			}
			con.Ok("已连接无线设备并保存地址：" + cand)
			connected = true
			break
		}
	}
	if !connected {
		con.Plain("")
		if len(allCandidates) > 0 && len(candidates) == 0 {
			con.Plain("没有找到与配对地址同一 IP 的 mDNS 连接服务；请手动填写手机“无线调试”主页上显示的 IP 地址和端口（不是上面的配对端口）。")
		} else {
			con.Plain("没找到刚配对的 mDNS 服务（可能稍后才广播），下面手动填写手机“无线调试”主页上显示的 IP 地址和端口（不是上面的配对端口）。")
		}
		connAddr, err := ReadWirelessAddress("连接地址", true, hint, con)
		if err != nil {
			return err
		}
		if connAddr != "" {
			out, _, _ := Run(adbPath, "connect", connAddr)
			con.Plain(strings.TrimSpace(out))
			if reConnected.MatchString(out) {
				cfg.LastWirelessAddress = connAddr
				if err := save(cfg); err != nil {
					return err
				}
				con.Ok("已连接无线设备并保存地址：" + connAddr)
			} else {
				con.Warn("连接失败；请确认手机仍停留在“无线调试”页面并检查 IP/端口。")
			}
		} else {
			con.Color("已跳过。稍后启动主程序时仍会自动查找无线设备。", console.AttrDarkGray)
		}
	}
	con.Plain("")
	con.Ok("配对流程结束。现在可以双击 BorrowMic.exe 开始使用。")
	return nil
}
