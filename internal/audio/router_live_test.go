package audio

import (
	"os"
	"path/filepath"
	"testing"
)

func liveAudioTest(t *testing.T) {
	if os.Getenv("BORROWMIC_LIVE_AUDIO_TEST") == "" {
		t.Skip("set BORROWMIC_LIVE_AUDIO_TEST=1 to run live Windows audio COM tests")
	}
}

func TestLiveReadAudioEndpoints(t *testing.T) {
	liveAudioTest(t)
	renders := GetAudioEndpoints("Render")
	captures := GetAudioEndpoints("Capture")
	if len(renders) == 0 || len(captures) == 0 {
		t.Fatalf("expected online endpoints, renders=%d captures=%d", len(renders), len(captures))
	}
	pairs := GetVirtualPairs()
	if len(pairs) == 0 {
		t.Fatal("expected at least one virtual pair")
	}
	rid, err := GetDefaultRenderID(0)
	if err != nil || rid == "" {
		t.Fatalf("default render: id=%q err=%v", rid, err)
	}
	cid, err := GetDefaultCaptureID(0)
	if err != nil || cid == "" {
		t.Fatalf("default capture: id=%q err=%v", cid, err)
	}
	hr := SetAppEndpoint(999999, 0, 1, renders[0].ID)
	if hr == 0 {
		t.Fatal("SetAppEndpoint for nonexistent pid should not return S_OK")
	}
	if got := GetAppEndpoint(999999, 0, 1); got != "" {
		t.Fatalf("GetAppEndpoint for nonexistent pid=%q", got)
	}
}

func TestLiveSwitchAndRestoreCaptureOnly(t *testing.T) {
	liveAudioTest(t)
	pair := FindVirtualPair("Steam")
	if pair == nil {
		t.Skip("Steam virtual pair not available")
	}
	var origCap [3]string
	for role := 0; role <= 2; role++ {
		id, err := GetDefaultCaptureID(role)
		if err != nil {
			t.Fatalf("get capture role %d: %v", role, err)
		}
		origCap[role] = id
	}
	origRender, err := GetDefaultRenderID(0)
	if err != nil {
		t.Fatalf("get render: %v", err)
	}
	state := filepath.Join(t.TempDir(), "audio-state.json")
	restored := false
	defer func() {
		if !restored {
			for role := 0; role <= 2; role++ {
				if origCap[role] != "" {
					_ = SetDefaultCaptureID(origCap[role], role)
				}
			}
		}
		_ = os.Remove(state)
	}()
	if err := SwitchAudioToVirtual(*pair, state); err != nil {
		t.Fatalf("switch: %v", err)
	}
	got0, _ := GetDefaultCaptureID(0)
	if got0 != pair.Capture.ID {
		t.Fatalf("after switch capture0=%q want %q", got0, pair.Capture.ID)
	}
	stillRender, _ := GetDefaultRenderID(0)
	if stillRender != origRender {
		t.Fatalf("default render changed: got %q want %q", stillRender, origRender)
	}
	did, err := RestoreAudioDefaults(state, true, nil)
	if err != nil || !did {
		t.Fatalf("restore: did=%v err=%v", did, err)
	}
	restored = true
	for role := 0; role <= 2; role++ {
		got, _ := GetDefaultCaptureID(role)
		if got != origCap[role] {
			t.Errorf("after restore capture[%d]=%q want %q", role, got, origCap[role])
		}
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Errorf("state backup should be removed after restore")
	}
	afterRender, _ := GetDefaultRenderID(0)
	if afterRender != origRender {
		t.Errorf("default render changed after restore: got %q want %q", afterRender, origRender)
	}
}
