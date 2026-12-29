package guard

import (
	"strings"
	"testing"
)

func BenchmarkCleanXHTML(b *testing.B) {
	s := strings.Repeat(`<p>Chapter text <em>example</em></p><img src="../Images/001.jpg" />`, 500)
	for b.Loop() {
		CleanXHTML(s)
	}
}
