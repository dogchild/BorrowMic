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
	{
		Key:            "NetEase",
		Label:          "网易虚拟音频设备",
		RenderPattern:  `网易虚拟音频设备`,
		CapturePattern: `网易虚拟音频设备`,
		Dshow:          "麦克风阵列 (网易虚拟音频设备)",
	},
}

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
