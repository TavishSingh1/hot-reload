package main

import "testing"

func TestDiff(t *testing.T) {
	prev := map[string]fileState{
		"a.go": {modTime: 1, size: 10},
		"b.go": {modTime: 1, size: 10},
	}
	next := map[string]fileState{
		"a.go": {modTime: 2, size: 10}, // updated
		"c.go": {modTime: 1, size: 10}, // created
	}

	changes := diff(prev, next)
	if len(changes) != 3 {
		t.Fatalf("expected 3 changes, got %d (%v)", len(changes), changes)
	}
}

func TestShouldIgnoreDir(t *testing.T) {
	if !shouldIgnoreDir(".git") {
		t.Fatal("expected .git to be ignored")
	}
	if shouldIgnoreDir("cmd") {
		t.Fatal("expected cmd not to be ignored")
	}
}

func TestShouldIgnoreFile(t *testing.T) {
	cases := []struct {
		name   string
		ignore bool
	}{
		{name: ".#main.go", ignore: true},
		{name: "main.go~", ignore: true},
		{name: "main.go.swp", ignore: true},
		{name: "main.go.tmp", ignore: true},
		{name: "main.go", ignore: false},
	}

	for _, tc := range cases {
		got := shouldIgnoreFile(tc.name)
		if got != tc.ignore {
			t.Fatalf("file=%q expected ignore=%v got=%v", tc.name, tc.ignore, got)
		}
	}
}

