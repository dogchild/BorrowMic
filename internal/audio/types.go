package audio

import "regexp"

type Endpoint struct {
	Name  string
	ID    string
	Flow  string
	State int
}

type PairDef struct {
	Key            string
	Label          string
	RenderPattern  string
	CapturePattern string
	Dshow          string
}

var PairDefs = []PairDef{
	{
		Key:            "Steam",
		Label:          "Steam Streaming Microphone",
		RenderPattern:  `Steam Streaming Microphone`,
		CapturePattern: `Steam Streaming Microphone`,
		Dshow:          "麦克风 (Steam Streaming Microphone)",
	},
	{
		Key:            "VBCable",
		Label:          "VB-CABLE",
		RenderPattern:  `^CABLE Input`,
		CapturePattern: `^CABLE Output`,
		Dshow:          "CABLE Output (VB-Audio Virtual Cable)",
	},
}

const (
	VBCableDownloadURL            = "https://vb-audio.com/Cable/"
	VirtualPairMissingMessage     = "未找到可用的虚拟声卡端点（Steam Streaming Microphone / VB-CABLE）；请自行安装 VB-CABLE：" + VBCableDownloadURL
	VirtualPairProbeFailedMessage = "所有虚拟声卡回环测试均失败；请检查已安装的 Steam / VB-CABLE 端点是否被禁用或静音，或自行安装 VB-CABLE：" + VBCableDownloadURL
)

type Pair struct {
	Key     string
	Label   string
	Render  Endpoint
	Capture Endpoint
	Dshow   string
}

type RoleEndpoint struct {
	Role int    `json:"Role"`
	ID   string `json:"Id"`
}

type AudioState struct {
	SwitchedAt       string         `json:"SwitchedAt"`
	ProcessID        int            `json:"ProcessId"`
	VirtualCaptureID string         `json:"VirtualCaptureId"`
	Capture          []RoleEndpoint `json:"Capture"`
	Render           []RoleEndpoint `json:"Render,omitempty"`
}

func MatchPattern(pattern, s string) bool {
	re, err := regexp.Compile("(?i)" + pattern)
	if err != nil {
		return false
	}
	return re.MatchString(s)
}
