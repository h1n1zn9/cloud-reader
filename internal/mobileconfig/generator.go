package mobileconfig

import (
	"bytes"
	"crypto/sha1"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"strings"
	"sync"
)

var (
	iconOnce  sync.Once
	iconBytes []byte
)

// AppIconPNG returns a crisp 180x180 PNG icon generated programmatically (zero external asset files).
func AppIconPNG() []byte {
	iconOnce.Do(func() {
		const size = 180
		img := image.NewRGBA(image.Rect(0, 0, size, size))

		// Deep midnight-indigo to violet diagonal gradient background
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				t := float64(x+y) / float64(2*size)
				r := uint8(24 + t*52)
				g := uint8(24 + t*24)
				b := uint8(58 + t*115)
				img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
			}
		}

		// Soft radial glow in center
		cx, cy := float64(size)/2, float64(size)/2
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				dx, dy := float64(x)-cx, float64(y)-cy
				dist := math.Sqrt(dx*dx + dy*dy)
				if dist < 76 {
					f := (1 - dist/76) * 0.25
					c := img.RGBAAt(x, y)
					img.SetRGBA(x, y, color.RGBA{
						R: clamp8(float64(c.R) + f*130),
						G: clamp8(float64(c.G) + f*110),
						B: clamp8(float64(c.B) + f*255),
						A: 255,
					})
				}
			}
		}

		// Draw minimalist open-book emblem in crisp white/sky-blue
		white := color.RGBA{R: 245, G: 247, B: 255, A: 255}
		accent := color.RGBA{R: 165, G: 180, B: 252, A: 255}
		// Left page
		fillRoundedRect(img, 36, 52, 85, 130, 8, white)
		// Right page
		fillRoundedRect(img, 95, 52, 144, 130, 8, accent)
		// Spine divider
		fillRoundedRect(img, 86, 56, 94, 132, 3, color.RGBA{R: 35, G: 32, B: 74, A: 255})
		// Subtle text lines on left page
		lineCol := color.RGBA{R: 99, G: 102, B: 241, A: 200}
		fillRoundedRect(img, 46, 70, 75, 76, 2, lineCol)
		fillRoundedRect(img, 46, 86, 75, 92, 2, lineCol)
		fillRoundedRect(img, 46, 102, 68, 108, 2, lineCol)
		// Minimalist panel boxes on right page (manga motif)
		panelCol := color.RGBA{R: 49, G: 46, B: 129, A: 190}
		fillRoundedRect(img, 105, 68, 134, 92, 3, panelCol)
		fillRoundedRect(img, 105, 98, 134, 114, 3, panelCol)

		var buf bytes.Buffer
		_ = png.Encode(&buf, img)
		iconBytes = buf.Bytes()
	})
	return iconBytes
}

func clamp8(v float64) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

func fillRoundedRect(img *image.RGBA, x0, y0, x1, y1, r int, col color.RGBA) {
	for y := y0; y <= y1; y++ {
		for x := x0; x <= x1; x++ {
			inside := true
			if x < x0+r && y < y0+r {
				inside = distSq(x, y, x0+r, y0+r) <= r*r
			} else if x > x1-r && y < y0+r {
				inside = distSq(x, y, x1-r, y0+r) <= r*r
			} else if x < x0+r && y > y1-r {
				inside = distSq(x, y, x0+r, y1-r) <= r*r
			} else if x > x1-r && y > y1-r {
				inside = distSq(x, y, x1-r, y1-r) <= r*r
			}
			if inside {
				img.SetRGBA(x, y, col)
			}
		}
	}
}

func distSq(x1, y1, x2, y2 int) int {
	dx, dy := x1-x2, y1-y2
	return dx*dx + dy*dy
}

func deterministicUUID(seed string) string {
	h := sha1.Sum([]byte(seed))
	h[6] = (h[6] & 0x0f) | 0x50
	h[8] = (h[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08X-%04X-%04X-%04X-%012X",
		h[0:4], h[4:6], h[6:8], h[8:10], h[10:16])
}

func cleanXML(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' || r >= 32 && r != 0xfffe && r != 0xffff {
			return r
		}
		return -1
	}, s)
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(cleanXML(s)))
	return b.String()
}

func wrapBase64(s string, width int) string {
	var b bytes.Buffer
	for i := 0; i < len(s); i += width {
		end := i + width
		if end > len(s) {
			end = len(s)
		}
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(s[i:end])
	}
	return b.String()
}

// Generate creates a valid iOS .mobileconfig Web Clip profile with FullScreen=true.
func Generate(appTitle, targetURL string) []byte {
	title := []rune(strings.TrimSpace(cleanXML(appTitle)))
	appTitle = string(title[:min(len(title), 80)])
	if appTitle == "" {
		appTitle = "CloudReader"
	}
	iconB64 := wrapBase64(base64.StdEncoding.EncodeToString(AppIconPNG()), 76)
	clipUUID := deterministicUUID("webclip:" + targetURL + "\x00" + appTitle)
	profileUUID := deterministicUUID("profile:" + targetURL + "\x00" + appTitle)
	idSuffix := clipUUID[:8]

	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadContent</key>
	<array>
		<dict>
			<key>FullScreen</key>
			<true/>
			<key>Icon</key>
			<data>
%s
			</data>
			<key>IsRemovable</key>
			<true/>
			<key>Label</key>
			<string>%s</string>
			<key>PayloadDescription</key>
			<string>將 %s 以全螢幕 Web App 形式加入 iPhone 主畫面</string>
			<key>PayloadDisplayName</key>
			<string>%s Web Clip</string>
			<key>PayloadIdentifier</key>
			<string>local.cloudreader.webclip.%s</string>
			<key>PayloadType</key>
			<string>com.apple.webClip.managed</string>
			<key>PayloadUUID</key>
			<string>%s</string>
			<key>PayloadVersion</key>
			<integer>1</integer>
			<key>Precomposed</key>
			<true/>
			<key>URL</key>
			<string>%s</string>
		</dict>
	</array>
	<key>PayloadDescription</key>
	<string>安裝 %s 全螢幕漫畫與輕小說閱讀器主畫面捷徑（可隨時移除）</string>
	<key>PayloadDisplayName</key>
	<string>%s</string>
	<key>PayloadIdentifier</key>
	<string>local.cloudreader.profile.%s</string>
	<key>PayloadOrganization</key>
	<string>CloudReader</string>
	<key>PayloadRemovalDisallowed</key>
	<false/>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadUUID</key>
	<string>%s</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
</dict>
</plist>
`,
		iconB64,
		xmlEscape(appTitle),
		xmlEscape(appTitle),
		xmlEscape(appTitle),
		idSuffix,
		clipUUID,
		xmlEscape(targetURL),
		xmlEscape(appTitle),
		xmlEscape(appTitle),
		idSuffix,
		profileUUID,
	)

	return []byte(plist)
}
