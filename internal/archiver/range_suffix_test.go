package archiver

import "testing"

func TestRangeSuffix(t *testing.T) {
	for _, tc := range []struct {
		req  StartRequest
		last int
		want string
	}{
		{StartRequest{IncrementalOnly: true}, 80, "_inc_ch001-080"},
		{StartRequest{IncrementalOnly: true, VolumeLabel: "第01卷"}, 10, "_第01卷_inc_ch001-010"},
		{StartRequest{StartFrom: 1}, 80, ""},
		{StartRequest{StartFrom: 1, isTruncated: true}, 80, "_ch001-080"},
		{StartRequest{VolumeLabel: "第01卷"}, 10, "_第01卷"},
		{StartRequest{VolumeLabel: "第01卷", EndAt: 10}, 10, "_第01卷_ch001-010"},
		{StartRequest{IncrementalOnly: true, VolumeLabel: "第01卷"}, 0, ""},
	} {
		if tc.last > 0 {
			tc.req.Chapters = []ChapterInput{{Index: 1}, {Index: tc.last}}
		}
		if got := rangeSuffix(tc.req); got != tc.want {
			t.Errorf("rangeSuffix(%+v) = %q, want %q", tc.req, got, tc.want)
		}
	}
}

func TestPartialSuffix(t *testing.T) {
	for _, tc := range []struct {
		inc       bool
		vol, want string
	}{
		{true, "第01卷", "_第01卷_inc_ch003-009"},
		{false, "第01卷", "_第01卷_ch003-009"},
		{true, "", "_inc_ch003-009"},
		{false, "", "_ch003-009"},
	} {
		if got := partialSuffix(StartRequest{IncrementalOnly: tc.inc, VolumeLabel: tc.vol}, 3, 9); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}
