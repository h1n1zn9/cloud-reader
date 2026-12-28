package main

import (
	"strings"
	"testing"
)

func TestPlanMoves(t *testing.T) {
	p := planMoves([]driveItem{{Name: "a/b.txt"}})
	if len(p) != 1 || !strings.HasPrefix(p[0].TargetPath, "輕小說-TXT/") || strings.Count(p[0].TargetPath, "/") != 2 || p[0].NewName != "a_b.txt" {
		t.Fatal(p)
	}
	p = planMoves([]driveItem{{ID: "a", Name: "a/b.txt"}, {ID: "b", Name: "a_b.txt", RelPath: p[0].TargetPath}})
	if len(p) != 2 || !p[0].Conflict || !p[1].Conflict {
		t.Fatal(p)
	}
}
