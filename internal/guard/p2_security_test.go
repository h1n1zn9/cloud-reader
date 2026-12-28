package guard

import "testing"

func TestStripOverlayClass(t *testing.T) {
	if got := Clean(`<div class="overlay">safe</div>`); got != "<div>safe</div>" {
		t.Fatal(got)
	}
}
