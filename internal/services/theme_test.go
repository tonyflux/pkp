package services

import "testing"

func TestParseThemeDark(t *testing.T) {
	cases := []struct {
		name     string
		input    any
		wantDark bool
		wantOK   bool
	}{
		{name: "map true", input: map[string]any{"dark": true}, wantDark: true, wantOK: true},
		{name: "map false", input: map[string]any{"dark": false}, wantDark: false, wantOK: true},
		{name: "slice wrapped map", input: []any{map[string]any{"dark": true}}, wantDark: true, wantOK: true},
		{name: "bare bool", input: true, wantDark: true, wantOK: true},
		{name: "missing field", input: map[string]any{"mode": "dark"}, wantDark: false, wantOK: false},
		{name: "wrong type", input: "dark", wantDark: false, wantOK: false},
		{name: "nil", input: nil, wantDark: false, wantOK: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dark, ok := parseThemeDark(tc.input)
			if dark != tc.wantDark || ok != tc.wantOK {
				t.Fatalf("got (%v, %v), want (%v, %v)", dark, ok, tc.wantDark, tc.wantOK)
			}
		})
	}
}
