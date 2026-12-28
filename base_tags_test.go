package main

import (
	"slices"
	"testing"
)

func TestFilterBaseTags(t *testing.T) {
	cases := []struct {
		name string
		raw  []string
		pref string
		want []string
	}{
		{
			name: "alpine drops YYYYMMDD snapshots and keeps 3.x",
			raw: []string{
				"20261128", "20260805", "20260127", "20251224",
				"3", "3.25", "3.25.1", "3.24", "3.23", "3.22", "3.21", "3.20",
				"latest", "edge",
			},
			pref: "3",
			want: []string{"3", "3.25", "3.24", "3.23", "3.22", "3.21", "3.20", "latest", "edge"},
		},
		{
			name: "debian drops date snapshots and ancient releases",
			raw: []string{
				"stable-slim", "stable", "latest",
				"13", "13-slim", "13.1", "13.1-slim",
				"12", "12-slim", "12.11", "12.11-slim",
				"11", "11-slim", "10", "10-slim", "9", "8", "7",
				"bookworm-20261128", "wheezy-20190228", "wheezy-backports",
			},
			pref: "stable-slim",
			want: []string{"stable-slim", "13", "13-slim", "12", "12-slim", "11", "11-slim", "10", "10-slim", "latest", "stable"},
		},
		{
			name: "two-major linux distro with slim suffixes still omits point releases",
			raw: []string{
				"latest", "13", "13-slim", "13.1", "13.1-slim",
				"12", "12-slim", "12.11", "12.11-slim",
			},
			pref: "latest",
			want: []string{"latest", "13", "13-slim", "12", "12-slim"},
		},
		{
			name: "ubuntu prioritizes even-year .04 LTS over EOL interims",
			raw: []string{
				"latest", "rolling", "devel",
				"26.10", "26.04", "25.10", "25.04", "24.10", "24.04",
				"23.10", "23.04", "22.10", "22.04", "20.04", "18.04",
				"noble-20261128", "jammy-20261128",
			},
			pref: "latest",
			want: []string{"latest", "26.10", "26.04", "24.04", "22.04", "20.04", "rolling", "devel"},
		},
		{
			name: "ubuntu without newer LTS keeps current interim and LTS series",
			raw: []string{
				"latest", "rolling",
				"25.10", "25.04", "24.10", "24.04", "23.10", "23.04", "22.04", "20.04",
			},
			pref: "latest",
			want: []string{"latest", "25.10", "24.04", "22.04", "20.04", "rolling"},
		},
		{
			name: "ubuntu drops older interims when latest release is LTS",
			raw: []string{
				"latest", "26.04", "25.10", "25.04", "24.10", "24.04", "23.10", "22.04",
			},
			pref: "latest",
			want: []string{"latest", "26.04", "24.04", "22.04"},
		},
		{
			name: "arch keeps rolling named tags without dated builds",
			raw: []string{
				"latest", "base", "base-devel",
				"20261220", "base-20261220.0.641360", "multilib-devel-20261220.0.641360",
			},
			pref: "latest",
			want: []string{"latest", "base", "base-devel"},
		},
		{
			name: "freebsd official keeps rolling snaps and drops released betas rcs and patch tags",
			raw: []string{
				"16.snap", "15.snap", "14.snap", "13.snap",
				"15.snap20250515052010", "15.2.beta1", "15.2.rc1", "15.2",
				"15.1", "15.0", "14.5", "14.4", "14.2p0",
			},
			pref: "",
			want: []string{"15.2", "15.1", "15.0", "14.5", "14.4", "16.snap", "15.snap", "14.snap"},
		},
		{
			name: "freebsd official keeps active unreleased rc or beta and drops released or older ones",
			raw: []string{
				"15.3.beta1", "15.3.rc1", "15.3.rc2",
				"15.2.rc1", "15.2", "15.1",
				"14.5.beta1", "14.5.beta2", "14.4", "14.0.beta1",
				"16.snap", "15.snap", "15.snap20261201",
			},
			pref: "",
			want: []string{"15.2", "15.1", "14.4", "15.3.rc2", "14.5.beta2", "16.snap", "15.snap"},
		},
		{
			name: "daemonless with canonical branch suffixes keeps minor latest and drops legacy pkg aliases",
			raw: []string{
				"sha256-abc", "15-amd64", "15.1-RELEASE-p8-15.1", "15.2.rc1",
				"15", "15-latest", "15-quarterly", "15-pkg", "15-pkg-latest",
				"15.2", "15.2-latest", "15.2-pkg", "15.2-pkg-latest",
				"15.1", "15.1-latest", "15.1-pkg", "15.1-pkg-latest",
				"latest", "pkg", "pkg-latest",
			},
			pref: "15",
			want: []string{
				"15", "15-latest", "15-quarterly",
				"15.2", "15.2-latest", "15.1", "15.1-latest",
				"latest",
			},
		},
		{
			name: "legacy repo without canonical branch suffixes keeps pkg and pkg-latest tags",
			raw: []string{
				"15", "15-pkg", "15-pkg-latest",
				"14", "14-pkg",
				"15.2", "15.1", "15.1-pkg", "14.3",
				"latest", "pkg",
			},
			pref: "15",
			want: []string{
				"15", "15-pkg", "15-pkg-latest", "14", "14-pkg",
				"15.2", "15.1", "15.1-pkg", "14.3", "latest", "pkg",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := FilterBaseTags(tc.raw, tc.pref)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("FilterBaseTags() = %v, want %v", got, tc.want)
			}
		})
	}
}
