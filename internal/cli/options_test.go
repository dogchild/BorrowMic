package cli

import "testing"

func TestParseDefaults(t *testing.T) {
	o, err := Parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	if o.Mode != "Auto" || o.Source != "mic" || o.Codec != "opus" || o.BitRate != 128 || o.BufferMs != 50 || o.WaitSec != 25 || o.ReconnectSec != 60 || !o.PauseOnError || o.Clipboard || o.NoClipboard {
		t.Fatalf("unexpected defaults: %+v", o)
	}
}

func TestClipboardFlags(t *testing.T) {
	o, err := Parse([]string{"-Clipboard"})
	if err != nil {
		t.Fatal(err)
	}
	if !o.Clipboard || o.NoClipboard {
		t.Fatalf("unexpected clipboard flags: %+v", o)
	}
	o, err = Parse([]string{"-NoClipboard"})
	if err != nil {
		t.Fatal(err)
	}
	if o.Clipboard || !o.NoClipboard {
		t.Fatalf("unexpected clipboard flags: %+v", o)
	}
	if _, err := Parse([]string{"-Clipboard", "-NoClipboard"}); err == nil {
		t.Fatal("expected error for -Clipboard with -NoClipboard")
	}
}

func TestPauseOnErrorFlag(t *testing.T) {
	for _, args := range [][]string{nil, {"-PauseOnError"}, {"-PauseOnError=true"}, {"-PauseOnError", "true"}} {
		o, err := Parse(args)
		if err != nil {
			t.Fatalf("Parse(%v): %v", args, err)
		}
		if !o.PauseOnError {
			t.Errorf("Parse(%v): PauseOnError=false, want true", args)
		}
	}
	for _, args := range [][]string{{"-PauseOnError=false"}, {"-PauseOnError:false"}, {"-PauseOnError", "false"}, {"-PauseOnError=0"}, {"-PauseOnError=off"}} {
		o, err := Parse(args)
		if err != nil {
			t.Fatalf("Parse(%v): %v", args, err)
		}
		if o.PauseOnError {
			t.Errorf("Parse(%v): PauseOnError=true, want false", args)
		}
	}
}

func TestParseFlags(t *testing.T) {
	o, err := Parse([]string{"-mode", "wireless", "-Serial", "192.168.1.2:5555", "-BitRate=64", "-Pair", "-NoSwitchDefault", "--KeepAwake"})
	if err != nil {
		t.Fatal(err)
	}
	if o.Mode != "Wireless" || o.Serial != "192.168.1.2:5555" || o.BitRate != 64 || !o.Pair || !o.NoSwitchDefault || !o.KeepAwake {
		t.Fatalf("unexpected parse: %+v", o)
	}
}

func TestIsDesktop(t *testing.T) {
	cases := []struct {
		args []string
		want bool
	}{
		{nil, true},
		{[]string{"-PauseOnError"}, true},
		{[]string{"-Tray"}, true},
		{[]string{"-Status"}, false},
		{[]string{"-Pair"}, false},
		{[]string{"-Clipboard"}, false},
		{[]string{"-NoClipboard"}, false},
		{[]string{"-Mode", "Usb"}, false},
		{[]string{"-WaitSec", "5"}, false},
		{[]string{"-Serial", "abc"}, false},
	}
	for _, c := range cases {
		o, err := Parse(c.args)
		if err != nil {
			t.Fatalf("Parse(%v): %v", c.args, err)
		}
		if got := IsDesktop(&o); got != c.want {
			t.Errorf("IsDesktop(%v)=%v, want %v", c.args, got, c.want)
		}
	}
}

func TestParseValidation(t *testing.T) {
	cases := [][]string{
		{"-ScreenOff", "-KeepAwake"},
		{"-Clipboard", "-NoClipboard"},
		{"-BitRate", "300"},
		{"-Codec", "mp3"},
		{"-WaitSec", "-1"},
		{"-Unknown"},
	}
	for _, args := range cases {
		if _, err := Parse(args); err == nil {
			t.Fatalf("expected error for %v", args)
		}
	}
}
