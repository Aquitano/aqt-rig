package config

import (
	"strings"
	"testing"
)

func TestPreferenceCaptureAllowsEqualReadsAndRejectsChangedReads(t *testing.T) {
	captures := map[string][]byte{}
	file := preferenceFile{name: "preferences/shared.json", data: []byte("one")}
	if err := capturePreference(captures, file); err != nil {
		t.Fatal(err)
	}
	if err := capturePreference(captures, file); err != nil {
		t.Fatal(err)
	}
	err := capturePreference(captures, preferenceFile{name: file.name, data: []byte("two")})
	if err == nil || !strings.Contains(err.Error(), "two different contents") {
		t.Fatalf("capturePreference = %v", err)
	}
}
