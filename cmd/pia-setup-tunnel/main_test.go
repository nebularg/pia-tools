package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/alecthomas/kong"
	"github.com/nebularg/pia-tools/internal/pia"
)

func TestRegionIDs(t *testing.T) {
	for _, tc := range []struct {
		name    string
		env     string
		args    []string
		want    []string
		wantErr bool
	}{
		{name: "default"},
		{name: "auto", env: "auto"},
		{name: "blank", env: " "},
		{name: "single", env: "us_chicago", want: []string{"us_chicago"}},
		{name: "list", env: "us_chicago, us_texas,,us_chicago", want: []string{"us_chicago", "us_texas"}},
		{name: "flag list", args: []string{"--region=us_chicago,us_texas"}, want: []string{"us_chicago", "us_texas"}},
		{name: "repeated flag", args: []string{"-r", "us_chicago", "-r", "us_texas"}, want: []string{"us_chicago", "us_texas"}},
		{name: "flag overrides env", env: "ca_toronto", args: []string{"-r", "us_texas"}, want: []string{"us_texas"}},
		{name: "auto in list", env: "us_chicago,auto", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Setenv restores the original value, even if it is then unset
			t.Setenv("PIA_REGION", tc.env)
			if tc.env == "" {
				os.Unsetenv("PIA_REGION")
			}
			var cli CLI
			parser, err := kong.New(&cli)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := parser.Parse(append([]string{"-u", "user", "-p", "pass"}, tc.args...)); err != nil {
				t.Fatal(err)
			}
			got, err := regionIDs(cli.Region)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, want error %t", err, tc.wantErr)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSetupTunnelDoesNotSaveCacheOnFailure(t *testing.T) {
	for _, existingCache := range []bool{false, true} {
		t.Run(fmt.Sprintf("existing_cache=%t", existingCache), func(t *testing.T) {
			cacheDir := t.TempDir()
			cachePath := filepath.Join(cacheDir, "pia.json")
			previous := []byte("{\"interface\":\"pia\",\"peer_privkey\":\"existing-private-key\"}\n")
			if existingCache {
				if err := os.WriteFile(cachePath, previous, 0o600); err != nil {
					t.Fatal(err)
				}
			}

			cli := &CLI{
				IfName:   "pia",
				CacheDir: cacheDir,
				WGBinary: filepath.Join(cacheDir, "missing-wg"),
			}
			func() {
				defer func() {
					failure := recover()
					if failure == nil {
						t.Error("expected setup to fail")
					} else if !strings.Contains(fmt.Sprint(failure), "Could not generate keypair") {
						t.Errorf("unexpected setup failure: %v", failure)
					}
				}()
				setupTunnel(cli, &pia.Region{}, pia.Token{}, nil)
			}()

			got, err := os.ReadFile(cachePath)
			if !existingCache {
				if !os.IsNotExist(err) {
					t.Fatalf("failed setup should not create cache; read error = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(previous) {
				t.Errorf("failed setup changed cache: got %q, want %q", got, previous)
			}
		})
	}
}
