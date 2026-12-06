package config

import "testing"

func TestUntrustedMountConfig(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, setting string
		want          bool
	}{
		{name: "default trusted"},
		{name: "explicit trusted", setting: "untrusted = false"},
		{name: "external content", setting: "untrusted = true", want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := writeTempConfig(t, miniConfig+` 
[[storage.mounts]]
label = "reviews"
type = "local"
path = "/reviews"
`+tc.setting)
			cfg, err := Load(LoadOptions{Path: path, SkipEnv: true})
			if err != nil {
				t.Fatal(err)
			}
			if len(cfg.Storage.Mounts) != 1 || cfg.Storage.Mounts[0].Untrusted != tc.want {
				t.Fatalf("mount trust did not survive configuration loading: %+v", cfg.Storage.Mounts)
			}
		})
	}
}
