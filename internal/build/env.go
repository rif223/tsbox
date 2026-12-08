package build

import "os"

// denoEnvKeys are the variables of the host's environment a host build passes on to deno: what it needs
// to find its cache and temporary directories, nothing else. The daemon's environment may hold secrets
// (env: values of SDKs, cloud credentials); the build type-checks foreign sources and must not see them.
var denoEnvKeys = []string{
	"PATH", "HOME", "DENO_DIR", "XDG_CACHE_HOME", "TMPDIR", "LANG",
	"SystemRoot", "TEMP", "TMP", "USERPROFILE", "LOCALAPPDATA", "APPDATA", // Windows
}

// denoEnv is the environment of a deno call of a host build.
func denoEnv() []string {
	env := []string{"NO_COLOR=1", "DENO_NO_UPDATE_CHECK=1"}
	for _, k := range denoEnvKeys {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}
