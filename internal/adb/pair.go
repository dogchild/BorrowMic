package adb

import (
	"context"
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
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, routeExe, "print", "-4")
	cmd.WaitDelay = time.Second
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

// PairReporter 接收无线配对各阶段的进度与日志回调；所有字段均可为 nil。
type PairReporter struct {
	Stage func(stage, text string)
	Log   func(text string)
	Warn  func(text string)
	Ok    func(text string)
}

func (r PairReporter) stage(stage, text string) {
	if r.Stage != nil {
		r.Stage(stage, text)
	}
}

func (r PairReporter) log(text string) {
	if r.Log != nil && text != "" {
		r.Log(text)
	}
}

func (r PairReporter) warn(text string) {
	if r.Warn != nil && text != "" {
		r.Warn(text)
	}
}

func (r PairReporter) ok(text string) {
	if r.Ok != nil && text != "" {
		r.Ok(text)
	}
}

type PairRequest struct {
	PairAddress    string
	Code           string
	ConnectAddress string
	Hint           *LanHint
}

type PairResult struct {
	Address string
	Info    DeviceInfo
}

// PairStageError 携带配对失败所处阶段；NeedConnectAddress 表示配对已成功，但需要用户填写无线调试主页上的连接地址。
type PairStageError struct {
	Stage              string
	NeedConnectAddress bool
	Message            string
	AllCandidates      int
	SameHostCandidates int
}

func (e *PairStageError) Error() string { return e.Message }

var rePaired = regexp.MustCompile(`(?i)Successfully paired`)

const pairNeedConnectMessage = "没找到刚配对的 mDNS 服务（可能稍后才广播），请手动填写手机“无线调试”主页上显示的 IP 地址和端口（不是上面的配对端口）。"

const adbPairTimeout = 20 * time.Second

// PairWireless 执行非交互的无线 ADB 配对：校验地址 → adb pair → 等待 → 同 IP mDNS 自动连接 →（可选）手动连接地址兜底。
func PairWireless(ctx context.Context, adbPath string, req PairRequest, rep PairReporter) (*PairResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	hint := req.Hint
	if hint == nil {
		hint = GetLanIPv4Hint()
	}
	prefix := ""
	if hint != nil {
		prefix = hint.Prefix
	}
	addr, err := ParseWirelessAddress(req.PairAddress, prefix)
	if err != nil {
		return nil, &PairStageError{Stage: "address", Message: err.Error()}
	}
	code := strings.TrimSpace(req.Code)
	if code == "" {
		return nil, &PairStageError{Stage: "pair", Message: "未输入配对码，已取消。"}
	}
	rep.stage("pairing", "正在配对："+addr+" ...")
	pairCtx, pairCancel := context.WithTimeout(ctx, adbPairTimeout)
	out, _, runErr := RunContext(pairCtx, adbPath, "pair", addr, code)
	pairTimedOut := pairCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil
	pairCancel()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if pairTimedOut {
		return nil, &PairStageError{Stage: "pair", Message: "配对超时；请确认手机仍停留在无线调试配对弹窗、电脑与手机在同一 Wi-Fi 后重试。"}
	}
	text := strings.TrimSpace(out)
	rep.log(text)
	pairOK := runErr == nil && rePaired.MatchString(text)
	if !pairOK {
		return nil, &PairStageError{Stage: "pair", Message: "配对失败；请确认配对地址、6 位配对码与手机弹窗一致，且手机仍停留在无线调试页（部分机型需打开“无线调试”开关，不要关闭）。"}
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(900 * time.Millisecond):
	}
	rep.stage("discovering", "正在查找配对手机的服务……")
	mdnsCtx, mdnsCancel := context.WithTimeout(ctx, adbMdnsTimeout)
	allCandidates := findMdnsCandidatesContext(mdnsCtx, adbPath)
	mdnsCancel()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	candidates := sameHostCandidates(allCandidates, addr)
	if len(candidates) > maxMdnsConnectAttempts {
		candidates = candidates[:maxMdnsConnectAttempts]
	}
	if len(allCandidates) > 0 && len(candidates) == 0 {
		rep.warn("发现 mDNS 候选，但 IP 与配对手机不一致；为避免连到其他手机，已跳过自动连接。")
	}
	for _, cand := range candidates {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		rep.stage("connecting", "正在连接："+cand+" ...")
		connCtx, connCancel := context.WithTimeout(ctx, adbConnectTimeout)
		out, _, _ := RunContext(connCtx, adbPath, "connect", cand)
		connCancel()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		rep.log(strings.TrimSpace(out))
		if reConnected.MatchString(out) {
			return finishPairConnect(adbPath, cand, rep), nil
		}
	}
	if strings.TrimSpace(req.ConnectAddress) != "" {
		return ConnectWireless(ctx, adbPath, req.ConnectAddress, hint, rep)
	}
	msg := pairNeedConnectMessage
	if len(allCandidates) > 0 && len(candidates) == 0 {
		msg = "没有找到与配对地址同一 IP 的 mDNS 连接服务；请手动填写手机“无线调试”主页上显示的 IP 地址和端口（不是上面的配对端口）。"
	}
	return nil, &PairStageError{
		Stage:              "connect",
		NeedConnectAddress: true,
		Message:            msg,
		AllCandidates:      len(allCandidates),
		SameHostCandidates: len(candidates),
	}
}

// ConnectWireless 使用手机“无线调试”主页上的 IP:端口 建立连接，并返回设备信息。
func ConnectWireless(ctx context.Context, adbPath, rawAddr string, hint *LanHint, rep PairReporter) (*PairResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	prefix := ""
	if hint != nil {
		prefix = hint.Prefix
	}
	addr, err := ParseWirelessAddress(rawAddr, prefix)
	if err != nil {
		return nil, &PairStageError{Stage: "connect", NeedConnectAddress: true, Message: err.Error()}
	}
	rep.stage("connecting", "正在连接："+addr+" ...")
	connCtx, connCancel := context.WithTimeout(ctx, adbConnectTimeout)
	out, _, _ := RunContext(connCtx, adbPath, "connect", addr)
	connCancel()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	rep.log(strings.TrimSpace(out))
	if !reConnected.MatchString(out) {
		return nil, &PairStageError{Stage: "connect", NeedConnectAddress: true, Message: "连接失败；请确认手机仍停留在“无线调试”页面并检查 IP/端口。"}
	}
	return finishPairConnect(adbPath, addr, rep), nil
}

func finishPairConnect(adbPath, addr string, rep PairReporter) *PairResult {
	info := resolveConnectedInfo(adbPath, addr)
	rep.stage("connected", "已连接："+addr)
	rep.ok("已连接无线设备：" + addr)
	return &PairResult{Address: addr, Info: info}
}

// resolveConnectedInfo 在刚连上的设备中查找并读取 getprop；找不到时至少保留连接地址。
func resolveConnectedInfo(adbPath, addr string) DeviceInfo {
	devices := GetDevices(adbPath)
	var target *Device
	for i := range devices {
		if devices[i].State == "device" && devices[i].Serial == addr {
			target = &devices[i]
			break
		}
	}
	if target == nil {
		var ready []Device
		for _, d := range devices {
			if d.State == "device" && d.Wireless {
				ready = append(ready, d)
			}
		}
		// mock / 部分机型 connect 后设备序列号是 mDNS 名而非输入的 IP:端口
		if len(ready) == 1 {
			target = &ready[0]
		}
	}
	if target == nil {
		return DeviceInfo{Serial: addr, Wireless: true}
	}
	info := GetDeviceInfo(adbPath, *target)
	if info.Serial == "" {
		info.Serial = addr
	}
	info.Wireless = true
	return info
}

// EnsureLegacyWirelessSaved 兼容旧版配置：旧版只记录 LastWirelessAddress/LastSerial，没有 PairedDevices。
// 若存在 IP:端口 形式的无线地址且已保存列表中还没有对应设备，则补一条以地址为标识的记录；返回是否修改了配置。
func EnsureLegacyWirelessSaved(c *config.Config) bool {
	if c == nil {
		return false
	}
	addr := strings.TrimSpace(c.LastWirelessAddress)
	if !IsIPPortSerial(addr) {
		addr = ""
		if last := strings.TrimSpace(c.LastSerial); IsIPPortSerial(last) {
			addr = last
		}
	}
	if addr == "" {
		return false
	}
	lastSerial := strings.TrimSpace(c.LastSerial)
	for _, d := range c.PairedDevices {
		id := strings.TrimSpace(d.ID)
		if strings.TrimSpace(d.Address) == addr || id == addr {
			return false
		}
		if lastSerial != "" && lastSerial != addr && id == lastSerial {
			return false
		}
	}
	c.PairedDevices = append(c.PairedDevices, config.PairedDevice{
		ID:      addr,
		Address: addr,
	})
	return true
}

// SavePairedResult 把一次成功的无线配对/连接写入配置的已保存手机列表，并更新最近连接的无线地址。
func SavePairedResult(c *config.Config, res *PairResult) {
	if c == nil || res == nil {
		return
	}
	upsertPairedDevice(c, strings.TrimSpace(res.Address), res.Info, true)
}

// RecordWirelessConnection 把后台实际连接成功（含自动重连）的无线设备按硬件序列号写入已保存列表。
// 只更新存档，不修改 LastSerial/LastMode/LastWirelessAddress；USB 设备不保存。
func RecordWirelessConnection(c *config.Config, dev Device, info DeviceInfo) {
	if c == nil || !dev.Wireless {
		return
	}
	info.Serial = dev.Serial
	if strings.TrimSpace(info.SerialNo) == "" {
		info.SerialNo = strings.TrimSpace(dev.Serial)
	}
	info.Wireless = true
	addr := ""
	devSerial := strings.TrimSpace(dev.Serial)
	if IsIPPortSerial(devSerial) {
		addr = devSerial
	} else {
		// mDNS 序列号不能作为连接地址。已有存档沿用其原地址；首次入库才用最近无线地址兜底。
		id := strings.TrimSpace(info.SerialNo)
		existing := false
		for i := range c.PairedDevices {
			if c.PairedDevices[i].ID != id {
				continue
			}
			existing = true
			if strings.TrimSpace(c.PairedDevices[i].Address) == "" && IsIPPortSerial(c.LastWirelessAddress) {
				addr = strings.TrimSpace(c.LastWirelessAddress)
			}
			break
		}
		if !existing && IsIPPortSerial(c.LastWirelessAddress) {
			addr = strings.TrimSpace(c.LastWirelessAddress)
		}
	}
	upsertPairedDevice(c, addr, info, false)
}

func upsertPairedDevice(c *config.Config, addr string, info DeviceInfo, updateLast bool) {
	serialNo := strings.TrimSpace(info.SerialNo)
	id := serialNo
	if id == "" {
		id = addr
	}
	if id == "" {
		return
	}
	now := time.Now().Format("2006-01-02 15:04:05")
	idx := -1
	for i := range c.PairedDevices {
		if c.PairedDevices[i].ID == id {
			idx = i
			break
		}
	}
	// 兼容旧记录：没有硬件序列号、以连接地址作为 ID 的条目允许按地址迁移；
	// 已有稳定硬件 ID 的记录不按地址合并，避免同 IP:端口 的不同手机被误合并。
	if idx == -1 && addr != "" {
		for i := range c.PairedDevices {
			d := &c.PairedDevices[i]
			if d.Address == addr && (d.ID == "" || d.ID == d.Address) {
				idx = i
				break
			}
		}
	}
	if idx >= 0 {
		d := &c.PairedDevices[idx]
		if d.ID == "" || (d.ID == d.Address && id != d.ID) {
			d.ID = id
		}
		if info.Model != "" {
			d.Model = info.Model
		}
		if info.Release != "" {
			d.Release = info.Release
		}
		if info.SDK != 0 {
			d.SDK = info.SDK
		}
		if addr != "" {
			d.Address = addr
		}
		if strings.TrimSpace(d.Name) == "" {
			if d.Model != "" {
				d.Name = d.Model
			} else {
				d.Name = "手机"
			}
		}
		if d.PairedAt == "" {
			d.PairedAt = now
		}
		d.LastConnectedAt = now
	} else {
		name := info.Model
		if strings.TrimSpace(name) == "" {
			name = "手机"
		}
		c.PairedDevices = append(c.PairedDevices, config.PairedDevice{
			ID:              id,
			Name:            name,
			Model:           info.Model,
			Release:         info.Release,
			SDK:             info.SDK,
			Address:         addr,
			PairedAt:        now,
			LastConnectedAt: now,
		})
	}
	if updateLast && addr != "" {
		c.LastWirelessAddress = addr
		c.LastSerial = addr
	}
}

func consolePairReporter(con *console.Console) PairReporter {
	return PairReporter{
		Stage: func(stage, text string) {
			if text != "" {
				con.Color(text, console.AttrDarkGray)
			}
		},
		Log: func(text string) {
			if text != "" {
				con.Plain(text)
			}
		},
		Warn: func(text string) { con.Warn(text) },
		Ok:   func(text string) { con.Ok(text) },
	}
}

// InvokeWirelessPair 是命令行 -Pair 的交互向导，复用 PairWireless / ConnectWireless。
// update 用于只更新配置中的连接相关字段（通过 config.Update 原子合并），不覆盖设置页改动。
func InvokeWirelessPair(adbPath string, update func(func(*config.Config)) error, con *console.Console) error {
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

	ctx := context.Background()
	rep := consolePairReporter(con)
	res, err := PairWireless(ctx, adbPath, PairRequest{PairAddress: addr, Code: code, Hint: hint}, rep)
	if err != nil {
		var pe *PairStageError
		if !errors.As(err, &pe) || !pe.NeedConnectAddress {
			return err
		}
		con.Plain("")
		con.Plain(pe.Message)
		connAddr, readErr := ReadWirelessAddress("连接地址", true, hint, con)
		if readErr != nil {
			return readErr
		}
		if connAddr == "" {
			con.Color("已跳过。稍后启动主程序时仍会自动查找无线设备。", console.AttrDarkGray)
			res = nil
		} else {
			res, err = ConnectWireless(ctx, adbPath, connAddr, hint, rep)
			if err != nil {
				if errors.Is(err, context.Canceled) {
					return err
				}
				con.Warn(err.Error())
				res = nil
			}
		}
	}
	if res != nil {
		if update != nil {
			if err := update(func(c *config.Config) { SavePairedResult(c, res) }); err != nil {
				return err
			}
		}
		con.Ok("已连接无线设备并保存地址：" + res.Address)
	}
	con.Plain("")
	con.Ok("配对流程结束。现在可以双击 BorrowMic.exe 开始使用。")
	return nil
}
