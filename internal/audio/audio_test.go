package audio

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"borrowmic/internal/console"
)

func TestWaitForDefaultIDsPollsUntilAllMatch(t *testing.T) {
	expected := []expectedDefault{
		{flow: flowCapture, role: 0, want: "cap-0"},
		{flow: flowCapture, role: 1, want: "cap-1"},
		{flow: flowRender, role: 0, want: "ren-0"},
	}
	attempts := 0
	get := func(flow, role int) (string, error) {
		if flow == flowCapture && role == 1 {
			attempts++
			if attempts < 3 {
				return "still-old", nil
			}
		}
		switch flow {
		case flowRender:
			return "ren-0", nil
		case flowCapture:
			return fmt.Sprintf("cap-%d", role), nil
		}
		return "", nil
	}
	if err := waitForDefaultIDs(500*time.Millisecond, 5*time.Millisecond, expected, get); err != nil {
		t.Fatalf("expected eventual match, got %v", err)
	}
	if attempts < 3 {
		t.Fatalf("expected polling retries, attempts=%d", attempts)
	}

	failGet := func(flow, role int) (string, error) {
		if flow == flowRender {
			return "ren-0", nil
		}
		if role == 2 {
			return "wrong", nil
		}
		return fmt.Sprintf("cap-%d", role), nil
	}
	expected = append(expected, expectedDefault{flow: flowCapture, role: 2, want: "cap-2"})
	err := waitForDefaultIDs(30*time.Millisecond, 5*time.Millisecond, expected, failGet)
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if !strings.Contains(err.Error(), "Capture[2]") || !strings.Contains(err.Error(), "预期") {
		t.Errorf("unexpected error detail: %v", err)
	}
}

func TestPackUnpackEndpointID(t *testing.T) {
	id := "{0.0.0.00000000}.{54927952-c845-44b6-929f-d3280bac2405}"
	packed := PackEndpointID(id, 0)
	if packed != `\\?\SWD#MMDEVAPI#`+id+RenderInterfaceSuffix {
		t.Errorf("packed=%q", packed)
	}
	if got := UnpackEndpointID(packed, 0); got != id {
		t.Errorf("render unpack=%q want %q", got, id)
	}
	packedCap := PackEndpointID("{0.0.1.00000000}.{abc}", 1)
	if got := UnpackEndpointID(packedCap, 1); got != "{0.0.1.00000000}.{abc}" {
		t.Errorf("capture unpack=%q", got)
	}
	if UnpackEndpointID("", 0) != "" {
		t.Error("empty should stay empty")
	}
	// 大小写不敏感前缀/后缀
	upper := `\\?\swd#mmdevapi#{id}` + `#{E6327CAD-DCEC-4949-AE8A-991E976A79D2}`
	upper = `\\?\swd#mmdevapi#` + id + `#{E6327CAD-DCEC-4949-AE8A-991E976A79D2}`
	if got := UnpackEndpointID(upper, 0); got != id {
		t.Errorf("case-insensitive unpack=%q", got)
	}
}

func TestMatchPattern(t *testing.T) {
	if !MatchPattern("Steam Streaming Microphone", "steam streaming microphone") {
		t.Error("should be case-insensitive")
	}
	if !MatchPattern("^CABLE Input", "CABLE Input (VB-Audio Virtual Cable)") {
		t.Error("anchored pattern should match")
	}
	if MatchPattern("^CABLE Input", "CABLE Output (VB-Audio Virtual Cable)") {
		t.Error("should not match output")
	}
}

func TestEndpointName(t *testing.T) {
	const cable = "VB-Audio Virtual Cable"
	const steam = "Steam Streaming Microphone"
	for _, tc := range []struct {
		name, friendly, iface, desc, want string
	}{
		{"preserve friendly name", "My mic", cable, "CABLE Output", "My mic"},
		{"generic friendly name", cable, cable, "CABLE Output", "CABLE Output (VB-Audio Virtual Cable)"},
		{"trim and fold case", " ", " vb-audio virtual cable ", " CABLE Input ", "CABLE Input (vb-audio virtual cable)"},
		{"steam interface", "", steam, "麦克风", steam},
		{"unrelated interface", "", "Realtek Audio", "CABLE Input", "Realtek Audio"},
		{"description only", "", "", "Speakers", "Speakers"},
		{"no description", "", cable, "", cable},
		{"duplicate description", "", cable, cable, cable},
		{"no properties", "", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := endpointName(tc.friendly, tc.iface, tc.desc); got != tc.want {
				t.Errorf("endpointName() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestVBCableSharedInterface(t *testing.T) {
	// 三个端点都没有 FriendlyName，且接口名完全相同。
	vb := PairDefs[1]
	for _, tc := range []struct {
		desc            string
		render, capture bool
	}{
		{"CABLE Input", true, false},
		{"CABLE Output", false, true},
		{"CABLE In 16ch", false, false},
		{"", false, false},
	} {
		name := endpointName("", "VB-Audio Virtual Cable", tc.desc)
		if MatchPattern(vb.RenderPattern, name) != tc.render || MatchPattern(vb.CapturePattern, name) != tc.capture {
			t.Errorf("unexpected VB-CABLE match for desc=%q, name=%q", tc.desc, name)
		}
	}
}

func TestVirtualPairDefinitionsAndSelection(t *testing.T) {
	if len(PairDefs) != 2 {
		t.Fatalf("expected only Steam and VB-CABLE, got %+v", PairDefs)
	}
	if PairDefs[0].Key != "Steam" || PairDefs[1].Key != "VBCable" {
		t.Fatalf("unexpected virtual pair order: %+v", PairDefs)
	}
	if !strings.Contains(VirtualPairMissingMessage, "VB-CABLE") || !strings.Contains(VirtualPairMissingMessage, VBCableDownloadURL) {
		t.Fatalf("missing-pair message should tell users to install VB-CABLE: %q", VirtualPairMissingMessage)
	}
	if !strings.Contains(VirtualPairProbeFailedMessage, "VB-CABLE") || !strings.Contains(VirtualPairProbeFailedMessage, VBCableDownloadURL) {
		t.Fatalf("probe-failed message should mention VB-CABLE: %q", VirtualPairProbeFailedMessage)
	}

	pairs := []Pair{
		{Key: "Steam", Label: "Steam Streaming Microphone"},
		{Key: "VBCable", Label: "VB-CABLE"},
	}
	cases := []struct {
		name   string
		prefer string
		want   string
	}{
		{name: "default prefers Steam", prefer: "", want: "Steam"},
		{name: "explicit VB-CABLE", prefer: "VBCable", want: "VBCable"},
		{name: "unknown legacy value falls back to Steam", prefer: "NetEase", want: "Steam"},
	}
	for _, tc := range cases {
		got := findVirtualPair(pairs, tc.prefer)
		if got == nil || got.Key != tc.want {
			t.Errorf("%s: got=%+v want=%s", tc.name, got, tc.want)
		}
	}

	onlyVBCable := []Pair{{Key: "VBCable", Label: "VB-CABLE"}}
	if got := findVirtualPair(onlyVBCable, "Steam"); got == nil || got.Key != "VBCable" {
		t.Fatalf("expected VB-CABLE fallback when Steam is absent, got=%+v", got)
	}
	if got := findVirtualPair(nil, "Steam"); got != nil {
		t.Fatalf("expected nil when no virtual pair exists, got=%+v", got)
	}
}

func TestRestoreMissingState(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "audio-state.json")
	did, err := RestoreAudioDefaults(state, true, nil)
	if err != nil || did {
		t.Fatalf("did=%v err=%v", did, err)
	}
}

func TestRestoreInvalidStateKeepsBackup(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "audio-state.json")
	if err := os.WriteFile(state, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	did, err := RestoreAudioDefaults(state, true, nil)
	if err == nil || !did {
		t.Fatalf("expected error with existing backup, did=%v err=%v", did, err)
	}
	if _, statErr := os.Stat(state); statErr != nil {
		t.Fatal("backup must be kept on restore failure")
	}
}

func TestWriteAudioStateFileReplacesAtomically(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bin", "audio-state.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeAudioStateFile(path, []byte(`{"ok":true}`+"\n")); err != nil {
		t.Fatalf("writeAudioStateFile: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"ok":true}`+"\n" {
		t.Fatalf("content=%q", string(data))
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "audio-state.json" {
		t.Fatalf("unexpected leftover temp files: %v", entries)
	}
}

func TestProbeStopsAtFirstPassingPair(t *testing.T) {
	pairs := []Pair{
		{Key: "Steam", Label: "Steam"},
		{Key: "VBCable", Label: "VB-CABLE"},
	}
	calls := 0
	test := func(ctx context.Context, p Pair) ProbeResult {
		calls++
		if p.Key == "Steam" {
			return ProbeResult{Passed: false, Detail: "静音"}
		}
		return ProbeResult{Passed: true, Detail: "有信号"}
	}
	selected, err := probeVirtualPairsWith(context.Background(), pairs, test, console.New())
	if err != nil || selected == nil || selected.Key != "VBCable" {
		t.Fatalf("selected=%+v err=%v", selected, err)
	}
	if calls != 2 {
		t.Fatalf("expected stop after first passing pair (2 calls), got %d", calls)
	}

	calls = 0
	_, err = probeVirtualPairsWith(context.Background(), pairs, func(ctx context.Context, p Pair) ProbeResult {
		calls++
		return ProbeResult{Passed: false, Detail: "静音"}
	}, console.New())
	if err == nil || calls != len(pairs) || !strings.Contains(err.Error(), "VB-CABLE") {
		t.Fatalf("all-fail: calls=%d err=%v", calls, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls = 0
	_, err = probeVirtualPairsWith(ctx, pairs, func(ctx context.Context, p Pair) ProbeResult {
		calls++
		return ProbeResult{Passed: true}
	}, console.New())
	if !errors.Is(err, context.Canceled) || calls != 0 {
		t.Fatalf("canceled: calls=%d err=%v", calls, err)
	}
}

func TestProbeVolumeRegex(t *testing.T) {
	text := `[Parsed_volumedetect_0 @ 000] mean_volume: -21.5 dB
[Parsed_volumedetect_0 @ 000] max_volume: -3.2 dB
`
	m := reAnalyzeMax.FindStringSubmatch(text)
	if len(m) != 2 || m[1] != "-3.2" {
		t.Errorf("max match=%v", m)
	}
	m = reAnalyzeMean.FindStringSubmatch(text)
	if len(m) != 2 || m[1] != "-21.5" {
		t.Errorf("mean match=%v", m)
	}
}
