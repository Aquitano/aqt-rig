package secrets

import "testing"

func TestTheMuslBuildsAreForASystemWhoseProgramsRunOnMusl(t *testing.T) {
	for _, tt := range []struct {
		name    string
		loaders []string
		want    string
	}{
		{"alpine, with or without gcompat", []string{"/lib/ld-musl-x86_64.so.1"}, "linux-musl"},
		{"alpine arm64", []string{"/lib/ld-musl-aarch64.so.1"}, "linux-musl"},
		{"alpine with a static busybox shell", []string{"", "/lib/ld-musl-x86_64.so.1"}, "linux-musl"},
		{"debian, with or without musl installed", []string{"/lib64/ld-linux-x86-64.so.2"}, "linux"},
		{"debian arm64", []string{"/lib/ld-linux-aarch64.so.1"}, "linux"},
		{"no program names a loader", []string{"", ""}, "linux"},
	} {
		if got := hostOS("linux", tt.loaders...); got != tt.want {
			t.Errorf("%s: hostOS = %q, want %q", tt.name, got, tt.want)
		}
	}
}
