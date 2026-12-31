package mobileconfig

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestProfileXML(t *testing.T) {
	u := "https://example.org/?a=1&b=2"
	for _, name := range []string{"A", "B"} {
		data := Generate(" \x00"+name+"\ufffe\x1f ", u)
		var root struct{ XMLName xml.Name }
		if err := xml.Unmarshal(data, &root); err != nil || root.XMLName.Local != "plist" {
			t.Fatal(err)
		}
		for _, prefix := range []string{"webclip:", "profile:"} {
			if !strings.Contains(string(data), deterministicUUID(prefix+u+"\x00"+name)) {
				t.Fatal(prefix)
			}
		}
	}
	if strings.Contains(string(Generate(strings.Repeat("書", 81), u)), strings.Repeat("書", 81)) {
		t.Fatal("long title")
	}
}
