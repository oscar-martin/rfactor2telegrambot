package helper

import (
	"testing"
	"unicode/utf8"
)

func TestGetDriverCodeName(t *testing.T) {
	cases := map[string]string{
		"":               "",
		"   ":            "",
		"Oscar Martin":   "OMA",
		"Oscar":          "OSC",
		"Oscar Li":       "OLI",
		"Al":             "AAL",
		"Juan Pérez":     "JPÉ",
		"Ángel Núñez":    "ÁNÚ",
		"Oscar  Martin":  "OMA",
		" Oscar Martin ": "OMA",
	}
	for in, want := range cases {
		got := GetDriverCodeName(in)
		if got != want {
			t.Errorf("GetDriverCodeName(%q) = %q, want %q", in, got, want)
		}
		if !utf8.ValidString(got) {
			t.Errorf("GetDriverCodeName(%q) = %q is not valid UTF-8", in, got)
		}
	}
}

func TestSecondsToMinutesRounds(t *testing.T) {
	for in, want := range map[float64]string{
		95.1:     "01:35.100",
		59.9996:  "01:00.000",
		125.0004: "02:05.000",
		0.5:      "00:00.500",
		-1:       "-",
	} {
		if got := SecondsToMinutes(in); got != want {
			t.Errorf("SecondsToMinutes(%v) = %q, want %q", in, got, want)
		}
	}
}
