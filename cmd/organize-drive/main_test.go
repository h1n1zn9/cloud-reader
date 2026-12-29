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

func TestOrganizedVolumes(t *testing.T) {
	for _, suffix := range []string{"第01卷", "第02卷", "番外", "外傳", "短篇集", "第01冊", "第1集", "第1.5卷", "第01卷_p2", "第01卷_ch001-010", "inc_ch001-010", "ch001-010"} {
		f := driveItem{Name: "某書_" + suffix + ".epub"}
		if p := planMoves([]driveItem{f}); len(p) != 1 || p[0].TargetPath != "輕小說-EPUB/未分類來源/某書" || p[0].NewName != f.Name {
			t.Fatal(p)
		}
		f.RelPath = "輕小說-EPUB/來源A/某書"
		if p := planMoves([]driveItem{f}); len(p) != 0 {
			t.Fatal(p)
		}
	}
}
