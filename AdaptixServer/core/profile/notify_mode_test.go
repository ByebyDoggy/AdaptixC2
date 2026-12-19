package profile

import "testing"

func TestNotifyModeValid(t *testing.T) {
	valid := []string{"", "first", "every", "FIRST", " Every "}
	for _, value := range valid {
		if !NotifyModeValid(value) {
			t.Fatalf("NotifyModeValid(%q) = false, want true", value)
		}
	}
	for _, value := range []string{"once", "all", "1", "always"} {
		if NotifyModeValid(value) {
			t.Fatalf("NotifyModeValid(%q) = true, want false", value)
		}
	}
}

func TestNormalizeNotifyMode(t *testing.T) {
	cases := map[string]string{
		"":        NotifyModeFirst,
		"first":   NotifyModeFirst,
		"every":   NotifyModeEvery,
		"EVERY":   NotifyModeEvery,
		"unknown": NotifyModeFirst,
	}
	for input, want := range cases {
		if got := NormalizeNotifyMode(input); got != want {
			t.Fatalf("NormalizeNotifyMode(%q) = %q, want %q", input, got, want)
		}
	}
}
