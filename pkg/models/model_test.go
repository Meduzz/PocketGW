package models

import "testing"

func TestSplit(t *testing.T) {
	for _, tc := range []struct {
		in             string
		provider, name string
		ok             bool
	}{
		{"local/llama3", "local", "llama3", true},
		{"a/b/c", "a", "b/c", true},
		{"", "", "", false},
		{"llama3", "", "", false},
		{"/llama3", "", "", false},
		{"local/", "", "", false},
	} {
		p, n, ok := Split(tc.in)
		if p != tc.provider || n != tc.name || ok != tc.ok {
			t.Errorf("Split(%q) = %q %q %v, want %q %q %v", tc.in, p, n, ok, tc.provider, tc.name, tc.ok)
		}
	}
}
