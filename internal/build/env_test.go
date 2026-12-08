package build

import (
	"strings"
	"testing"
)

func TestDenoEnvDropsSecrets(t *testing.T) {
	t.Setenv("TSBOX_TEST_SECRET", "s3cret")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "s3cret")
	t.Setenv("DENO_DIR", "/tmp/deno-cache")
	env := strings.Join(denoEnv(), "\n")
	if strings.Contains(env, "s3cret") {
		t.Fatalf("secret reached the build environment:\n%s", env)
	}
	for _, want := range []string{"NO_COLOR=1", "DENO_DIR=/tmp/deno-cache"} {
		if !strings.Contains(env, want) {
			t.Fatalf("%s missing in:\n%s", want, env)
		}
	}
}
