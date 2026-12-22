package scrcpy

import (
	"reflect"
	"strings"
	"testing"
)

func baseOpts() Options {
	return Options{
		ScrcpyPath: `C:\x\scrcpy.exe`,
		ScrcpyDir:  `C:\x`,
		Serial:     "192.168.8.4:40087",
		Source:     "mic",
		Codec:      "opus",
		BitRate:    128,
		BufferMs:   50,
	}
}

func TestBuildArgsDefault(t *testing.T) {
	got := BuildArgs(baseOpts())
	want := []string{
		"-s", "192.168.8.4:40087",
		"--no-video", "--no-window",
		"--audio-source=mic", "--audio-codec=opus", "--audio-buffer=50",
		"--require-audio", "--audio-bit-rate=128K", "--no-control",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
}

func TestBuildArgsCodecAndControl(t *testing.T) {
	opts := baseOpts()
	opts.Codec = "raw"
	opts.Source = "mic-voice-communication"
	opts.BufferMs = 80
	opts.ScreenOff = true
	got := BuildArgs(opts)
	joined := strings.Join(got, " ")
	if strings.Contains(joined, "--audio-bit-rate") {
		t.Error("raw codec must not include --audio-bit-rate")
	}
	if !strings.Contains(joined, "--audio-source=mic-voice-communication") || !strings.Contains(joined, "--audio-buffer=80") {
		t.Errorf("missing source/buffer: %v", got)
	}
	if !strings.Contains(joined, "--turn-screen-off") || !strings.Contains(joined, "--stay-awake") {
		t.Errorf("missing screen off flags: %v", got)
	}
	if strings.Contains(joined, "--no-control") {
		t.Error("screen off must not include --no-control")
	}

	opts = baseOpts()
	opts.KeepAwake = true
	got = BuildArgs(opts)
	joined = strings.Join(got, " ")
	if !strings.Contains(joined, "--keep-active") || !strings.Contains(joined, "--stay-awake") || strings.Contains(joined, "--no-control") {
		t.Errorf("unexpected keep awake args: %v", got)
	}
}

func TestHarmlessWarnRegex(t *testing.T) {
	if !reHarmlessWarn.MatchString("[server] WARN: Could not get initial audio timestamp") {
		t.Error("should filter harmless warning")
	}
	if reHarmlessWarn.MatchString("[server] WARN: something else") {
		t.Error("should not filter other warnings")
	}
}
