package rtspec

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	single := `{"name":"v8rt-jitless","argv":["/x","{artifact}"]}`
	f, err := Parse("s", []byte(single))
	if err != nil || f.Default != "v8rt-jitless" || len(f.Runtimes) != 1 {
		t.Fatalf("single: %+v %v", f, err)
	}
	list := `{"default":"v8","runtimes":[{"name":"v8","argv":["/a"]},{"name":"quickjs","argv":["/b"],"missing":["Intl"]}]}`
	f, err = Parse("l", []byte(list))
	if err != nil || f.Default != "v8" {
		t.Fatalf("list: %+v %v", f, err)
	}
	if r, err := f.Select(""); err != nil || r.Name != "v8" {
		t.Fatalf("default: %v %v", r, err)
	}
	if r, err := f.Select("quickjs"); err != nil || r.Argv[0] != "/b" {
		t.Fatalf("quickjs: %v %v", r, err)
	}
	if _, err := f.Select("deno"); err == nil || !strings.Contains(err.Error(), "installed: v8, quickjs") {
		t.Fatalf("unknown runtime: %v", err)
	}
	for _, bad := range []string{
		`{"runtimes":[]}`,
		`{"runtimes":[{"name":"v8","argv":[]}]}`,
		`{"runtimes":[{"name":"V8!","argv":["/a"]}]}`,
		`{"runtimes":[{"name":"v8","argv":["/a"]},{"name":"v8","argv":["/b"]}]}`,
		`{"default":"x","runtimes":[{"name":"v8","argv":["/a"]}]}`,
		`[`,
	} {
		if _, err := Parse("b", []byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestBuiltinDeno(t *testing.T) {
	f, err := Parse("x", []byte(`{"default":"v8","runtimes":[{"name":"v8","argv":["/v8"]},{"name":"deno","builtin":"deno"}]}`))
	if err != nil || f.Get("deno").Builtin != "deno" {
		t.Fatalf("%v %+v", err, f)
	}
	for _, bad := range []string{
		`{"runtimes":[{"name":"x","builtin":"node"}]}`,
		`{"runtimes":[{"name":"deno","builtin":"deno","argv":["/d"]}]}`,
		`{"runtimes":[{"name":"x"}]}`,
	} {
		if _, err := Parse("x", []byte(bad)); err == nil {
			t.Errorf("%s: accepted", bad)
		}
	}
}
