package binaries

import (
	"maps"
	"os"
	"slices"
)

// envAllowlist names the only parent variables an installer sees; proxy and CA variables keep an operator's network setup working.
var envAllowlist = []string{
	"PATH", "LANG", "LC_ALL", "LC_CTYPE", "TZ", "TERM",
	"SSL_CERT_FILE", "SSL_CERT_DIR",
	"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy",
}

// installEnv builds the environment for every installer subprocess: allowlisted parent values, a relocated HOME and extra.
func installEnv(prefix string, extra map[string]string) []string {
	env := make([]string, 0, len(envAllowlist)+len(extra)+1)
	// DECISION: ParentEnv's lookup is copied, not imported, so this leaf package does not depend on internal/compute.
	for _, name := range envAllowlist {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	env = append(env, "HOME="+installHome(prefix))
	for _, k := range slices.Sorted(maps.Keys(extra)) {
		env = append(env, k+"="+extra[k])
	}
	return env
}

// installHome returns a HOME inside the install prefix so tool caches land in the only writable tree.
func installHome(prefix string) string {
	if prefix == "" {
		// DECISION: the shared temp dir, not a per-install dir that would leak; user-mode installs with no prefix are refused anyway.
		return os.TempDir()
	}
	home := prefix + "/home"
	_ = os.MkdirAll(home, 0o700)
	return home
}
