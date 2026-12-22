package main

import "testing"

func TestPauseOnErrorFromRawArgs(t *testing.T) {
	cases := []struct {
		args []string
		want bool
	}{
		{nil, true},
		{[]string{"-Status"}, true},
		{[]string{"-PauseOnError"}, true},
		{[]string{"-pauseonerror"}, true},
		{[]string{"-PauseOnError=true"}, true},
		{[]string{"-PauseOnError:true"}, true},
		{[]string{"-PauseOnError=false"}, false},
		{[]string{"-PauseOnError:false"}, false},
		{[]string{"-PauseOnError", "false"}, false},
		{[]string{"-PauseOnError", "true"}, true},
		{[]string{"-PauseOnError", "0"}, false},
		{[]string{"--PauseOnError=no"}, false},
		{[]string{"-Status", "-PauseOnError:off"}, false},
		{[]string{"-PauseOnError=false", "-PauseOnError"}, true},
	}
	for _, c := range cases {
		if got := pauseOnErrorFromRawArgs(c.args); got != c.want {
			t.Errorf("pauseOnErrorFromRawArgs(%v)=%v want %v", c.args, got, c.want)
		}
	}
}
