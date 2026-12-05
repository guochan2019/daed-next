package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the production validation subprocess contract without requiring
// a privileged kernel, a network download or an active dae service on the host.
func TestRuleSetStagingAndRejectedValidation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DAE_LOCATION_ASSET", dir)
	for _, name := range []string{"geosite.dat", "geoip.dat", SiteAsset, IPAsset} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	stage := t.TempDir()
	if err := os.WriteFile(filepath.Join(stage, "geoip.dat"), []byte("new geoip"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := stageAssetSiblings(dir, stage); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"geoip.dat": "new geoip", "geosite.dat": "geosite.dat", SiteAsset: SiteAsset, IPAsset: IPAsset} {
		b, e := os.ReadFile(filepath.Join(stage, name))
		if e != nil || string(b) != want {
			t.Fatalf("staged %s = %q: %v", name, b, e)
		}
	}
	bin := filepath.Join(dir, "test-dae")
	cfg := filepath.Join(dir, "config.dae")
	script := `#!/bin/sh
set -eu
test "$1" = validate && test "$2" = -c && test "$3" = "$TEST_CONFIG" || exit 2
test "$DAE_LOCATION_ASSET" != "$TEST_LIVE" || exit 2
for name in geoip.dat geosite.dat daestudio-site.dat daestudio-ip.dat; do test -f "$DAE_LOCATION_ASSET/$name"; done
echo "rejected staged set" >&2
exit 1
`
	t.Setenv("TEST_LIVE", dir)
	t.Setenv("TEST_CONFIG", cfg)
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	m := Manager{configPath: cfg, daeBin: bin}
	err := m.InstallRuleSets(context.Background(), t.TempDir(), nil, func() error { t.Fatal("committed despite failed validation"); return nil })
	if err == nil || !strings.Contains(err.Error(), "rejected staged set") {
		t.Fatal(err)
	}
	for _, name := range ruleAssets {
		b, e := os.ReadFile(filepath.Join(dir, name))
		if e != nil || string(b) != name {
			t.Fatalf("changed live %s", name)
		}
	}
}

func TestCompiledRuleAssetPermissions(t *testing.T) {
	stage := t.TempDir()
	for _, name := range ruleAssets {
		path := filepath.Join(stage, name)
		// Simulate restrictive creation permissions without changing process-wide umask.
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := compileAsset(stage, t.TempDir(), name, nil); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o644 {
			t.Errorf("%s permissions = %04o, want 0644", name, got)
		}
	}
}
