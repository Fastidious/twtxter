package main

import "testing"

func TestReleaseVersion(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
		ok   bool
	}{
		{"v0.1.1", "0.1.1", true},
		{"v1.2.3-rc.1", "1.2.3-rc.1", true},
		{"v0.1.1-0.20261202010023-0f99e0f7e878", "", false},
		{"v0.1.1-0.20261202010023-0f99e0f7e878+dirty", "", false},
		{"v0.1.0+dirty", "", false},
		{"(devel)", "", false},
		{"", "", false},
	} {
		if got, ok := releaseVersion(tc.in); got != tc.want || ok != tc.ok {
			t.Errorf("releaseVersion(%q) = %q, %v; want %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}
