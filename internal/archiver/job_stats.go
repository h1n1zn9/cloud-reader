package archiver

import (
	"fmt"
	"strings"
)

// ImageStats tracks expected vs embedded images. Any body-image failure
// fails the volume instead of silently producing an incomplete book.
//
// Executed distinguishes "image processing never ran" (a nil *ImageStats,
// or Executed=false) from "it ran and found zero images"
// (Executed=true, Expected=0). Callers must not collapse the two: a
// not-executed stats value carries no evidence about missing images.
type ImageStats struct {
	Executed       bool     `json:"executed"`
	Expected       int      `json:"expected"`
	Succeeded      int      `json:"succeeded"`
	Failed         int      `json:"failed"`
	Ignored        int      `json:"ignored,omitempty"` // tracking pixels / placeholders
	CoverExpected  int      `json:"coverExpected,omitempty"`
	CoverSucceeded int      `json:"coverSucceeded,omitempty"`
	CoverFailed    int      `json:"coverFailed,omitempty"`
	FailedChapters []string `json:"failedChapters,omitempty"`
	Warnings       []string `json:"warnings,omitempty"`
}

// newImageStats marks image processing as executed even if it later
// finds zero images.
func newImageStats() ImageStats { return ImageStats{Executed: true} }

// Clone deep-copies stats so callers never share slices with a running job.
func (s *ImageStats) Clone() *ImageStats {
	if s == nil {
		return nil
	}
	cp := *s
	cp.FailedChapters = append([]string(nil), s.FailedChapters...)
	cp.Warnings = append([]string(nil), s.Warnings...)
	return &cp
}

func (s *ImageStats) addFailure(chapter, reason string) {
	s.Executed = true
	s.Failed++
	entry := chapter + ": " + reason
	if len(s.FailedChapters) < 20 {
		s.FailedChapters = append(s.FailedChapters, entry)
	}
}

func (s *ImageStats) merge(o ImageStats) {
	if o.Executed {
		s.Executed = true
	}
	s.Expected += o.Expected
	s.Succeeded += o.Succeeded
	s.Failed += o.Failed
	s.Ignored += o.Ignored
	s.CoverExpected += o.CoverExpected
	s.CoverSucceeded += o.CoverSucceeded
	s.CoverFailed += o.CoverFailed
	for _, f := range o.FailedChapters {
		if len(s.FailedChapters) < 20 {
			s.FailedChapters = append(s.FailedChapters, f)
		}
	}
	s.Warnings = append(s.Warnings, o.Warnings...)
}

func (s ImageStats) err() error {
	if s.Failed == 0 {
		return nil
	}
	return fmt.Errorf("缺圖 %d/%d 張，未上傳未標記完成；失敗章節：%v", s.Failed, s.Expected, s.FailedChapters)
}

func isIllustrationChapter(name string) bool {
	lower := strings.ToLower(name)
	for _, kw := range []string{"插圖", "插画", "彩圖", "彩图", "illustration"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}
