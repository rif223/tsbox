package tsbox

import "testing"

func TestGatewayLocation(t *testing.T) {
	const prefix, host = "/web", "gw.example:8080"
	for _, c := range []struct {
		in, want string
		ok       bool
	}{
		{"/info", "/web/info", true}, // absolute path: keeps the box prefix
		{"info", "info", true},       // relative path
		{"?page=2", "?page=2", true}, // relative query
		{"http://gw.example:8080/web/x", "http://gw.example:8080/web/x", true}, // the gateway itself
		{"https://evil.example/", "", false},
		{"//evil.example/", "", false}, // protocol-relative
		{`\\evil.example/`, "", false}, // browsers read \ as /
		{`/\evil.example/`, "", false}, // also protocol-relative for browsers
		{"javascript:alert(1)", "", false},
		{"http://gw.example:8081/", "", false}, // other port = other origin
		{"/a\r\nSet-Cookie: x=1", "", false},
	} {
		got, ok := gatewayLocation(c.in, prefix, host)
		if ok != c.ok || got != c.want {
			t.Errorf("gatewayLocation(%q) = %q, %v; want %q, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestForwardHeader(t *testing.T) {
	for _, c := range []struct {
		header, token string
		want          bool
	}{
		{"Cookie", "", false},
		{"Cookie", "s3cret", false},
		{"Authorization", "s3cret", false}, // carried the gateway token
		{"Authorization", "", true},        // no gateway token: the box's own authentication
		{"Accept", "s3cret", true},
		{"X-In", "", true},
	} {
		if got := forwardHeader(c.header, c.token); got != c.want {
			t.Errorf("forwardHeader(%q, token=%q) = %v, want %v", c.header, c.token, got, c.want)
		}
	}
}
