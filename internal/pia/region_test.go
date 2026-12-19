package pia

import (
	"slices"
	"testing"
)

func TestCandidateRegions(t *testing.T) {
	wg := map[string][]Server{"wg": {{Cn: "server.example"}}}
	regions := []Region{
		{Id: "pf1", PortForward: true, Servers: wg},
		{Id: "pf2", PortForward: true, Servers: wg},
		{Id: "nopf1", Servers: wg},
		{Id: "nopf2", Servers: wg},
		{Id: "nowg", PortForward: true},
	}

	for _, tc := range []struct {
		name string
		ids  []string
		want []string // nil if an error is expected
	}{
		{"all usable", []string{"pf2", "pf1"}, []string{"pf2", "pf1"}},
		{"prefers port forwarding", []string{"nopf1", "pf1", "nopf2"}, []string{"pf1"}},
		{"no port forwarding at all", []string{"nopf1", "nopf2"}, []string{"nopf1", "nopf2"}},
		{"skips unknown and no wireguard", []string{"missing", "nowg", "nopf1"}, []string{"nopf1"}},
		{"none usable", []string{"missing", "nowg"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidates, err := candidateRegions(regions, tc.ids)
			if (err != nil) != (tc.want == nil) {
				t.Fatalf("unexpected error: %v", err)
			}
			var got []string
			for _, r := range candidates {
				got = append(got, r.Id)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
