package daemon

import "testing"

func TestLoopbackAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1:8080": true, "[::1]:8080": true, "localhost:8080": true,
		"0.0.0.0:8080": false, ":8080": false, "[::]:8080": false, "192.168.1.5:8080": false, "bad": false,
	} {
		if got := loopbackAddr(addr); got != want {
			t.Errorf("loopbackAddr(%q) = %v, want %v", addr, got, want)
		}
	}
}

func TestRequireIsolation(t *testing.T) {
	for _, c := range []struct {
		cfg  Config
		want bool
	}{
		{Config{}, false},                                   // user daemon: the dev driver runs as the user
		{Config{System: true}, true},                        // system daemon (root): no dev driver
		{Config{System: true, AllowDevDriver: true}, false}, // explicit opt-in
	} {
		if got := requireIsolation(c.cfg); got != c.want {
			t.Errorf("requireIsolation(System=%v, AllowDevDriver=%v) = %v, want %v", c.cfg.System, c.cfg.AllowDevDriver, got, c.want)
		}
	}
}
