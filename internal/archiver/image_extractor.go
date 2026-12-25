package archiver

import (
	"bytes"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// imageCandidate is one <img>/<picture> occurrence with ordered URL candidates.
// Ignored marks tracking pixels / placeholders: they are removed from the
// output but must NOT count as expected (or missing) illustrations.
type imageCandidate struct {
	URLs    []string
	Alt     string
	Ignored bool
	Reason  string
}

type srcsetCandidate struct {
	URL     string
	Width   int     // 0 = absent
	Height  int     // 0 = absent
	Density float64 // 0 = absent
}

// parseSrcsetCandidates implements the WHATWG "parse a srcset attribute"
// algorithm (https://html.spec.whatwg.org/multipage/images.html#parsing-a-srcset-attribute):
// commas inside a URL (e.g. data: URLs) do not split candidates, a URL
// ending in a comma has no descriptors, and candidates with invalid,
// duplicated, zero/negative, or conflicting (w+x, h without w) descriptors
// are dropped.
func parseSrcsetCandidates(srcset string) []srcsetCandidate {
	var out []srcsetCandidate
	pos := 0
	n := len(srcset)
	isSpace := func(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\f' || c == '\r' }
	for pos < n {
		// Splitting loop: skip spaces and commas.
		for pos < n && (isSpace(srcset[pos]) || srcset[pos] == ',') {
			pos++
		}
		if pos >= n {
			break
		}
		// Collect URL: run of non-space characters.
		start := pos
		for pos < n && !isSpace(srcset[pos]) {
			pos++
		}
		rawURL := srcset[start:pos]
		if strings.HasSuffix(rawURL, ",") {
			// Trailing comma(s): no descriptors for this candidate.
			rawURL = strings.TrimRight(rawURL, ",")
			if rawURL != "" {
				out = append(out, srcsetCandidate{URL: rawURL})
			}
			continue
		}
		// Descriptor parser: tokens until comma or end, parentheses group.
		var descriptors []string
		for pos < n {
			for pos < n && isSpace(srcset[pos]) {
				pos++
			}
			if pos >= n {
				break
			}
			if srcset[pos] == ',' {
				pos++
				break
			}
			dstart := pos
			depth := 0
			for pos < n {
				c := srcset[pos]
				if depth == 0 && (isSpace(c) || c == ',') {
					break
				}
				if c == '(' {
					depth++
				} else if c == ')' && depth > 0 {
					depth--
				}
				pos++
			}
			if tok := srcset[dstart:pos]; tok != "" {
				descriptors = append(descriptors, tok)
			}
		}
		cand, ok := validateSrcsetDescriptors(rawURL, descriptors)
		if ok {
			out = append(out, cand)
		}
	}
	return out
}

func validateSrcsetDescriptors(rawURL string, descriptors []string) (srcsetCandidate, bool) {
	cand := srcsetCandidate{URL: rawURL}
	seen := map[byte]bool{}
	for _, d := range descriptors {
		if len(d) < 2 {
			return cand, false
		}
		kind := d[len(d)-1]
		num := d[:len(d)-1]
		if seen[kind] {
			return cand, false
		}
		seen[kind] = true
		switch kind {
		case 'w', 'h':
			v, err := strconv.Atoi(num)
			if err != nil || v <= 0 {
				return cand, false
			}
			if kind == 'w' {
				cand.Width = v
			} else {
				cand.Height = v
			}
		case 'x':
			v, err := strconv.ParseFloat(num, 64)
			if err != nil || v <= 0 {
				return cand, false
			}
			cand.Density = v
		default:
			return cand, false
		}
	}
	// WHATWG validation: density conflicts with width; height needs width.
	if cand.Density > 0 && cand.Width > 0 {
		return cand, false
	}
	if cand.Height > 0 && cand.Width == 0 {
		return cand, false
	}
	return cand, true
}

// parseSrcset returns candidate URLs largest first (width, then density).
func parseSrcset(srcset string) []string {
	cands := parseSrcsetCandidates(srcset)
	score := func(c srcsetCandidate) float64 {
		if c.Width > 0 {
			return float64(c.Width)
		}
		if c.Density > 0 {
			return c.Density * 1000
		}
		return 1
	}
	sort.SliceStable(cands, func(i, j int) bool { return score(cands[i]) > score(cands[j]) })
	out := make([]string, 0, len(cands))
	seen := map[string]bool{}
	for _, c := range cands {
		if !seen[c.URL] {
			seen[c.URL] = true
			out = append(out, c.URL)
		}
	}
	return out
}

func attrVal(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return strings.TrimSpace(a.Val)
		}
	}
	return ""
}

// isPlaceholderURL reports URLs that are known lazy-load placeholders,
// spacers, or tracking beacons rather than illustrations.
func isPlaceholderURL(raw string) bool {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return true
	}
	if strings.HasPrefix(s, "data:") {
		// Tiny transparent data URIs are placeholders; a real embedded
		// illustration data URI is far longer.
		return len(s) < 512
	}
	u, err := url.Parse(s)
	path := s
	host := ""
	if err == nil {
		path = u.Path
		host = u.Hostname()
	}
	for _, h := range []string{"placehold.co", "via.placeholder.com", "placehold.it", "dummyimage.com"} {
		if host == h || strings.HasSuffix(host, "."+h) {
			return true
		}
	}
	base := path
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[i+1:]
	}
	for _, kw := range []string{
		"placeholder", "spacer", "blank.gif", "blank.png", "transparent.gif",
		"transparent.png", "1x1", "pixel.gif", "pixel.png", "tracking",
		"tracker", "beacon", "analytics", "collect.gif",
	} {
		if strings.Contains(base, kw) || strings.Contains(path, "/"+kw) {
			return true
		}
	}
	return false
}

func parseDimension(v string) (float64, bool) {
	v = strings.TrimSpace(strings.ToLower(v))
	v = strings.TrimSuffix(v, "px")
	if v == "" || strings.HasSuffix(v, "%") {
		return 0, false
	}
	f, err := strconv.ParseFloat(v, 64)
	return f, err == nil
}

// decorativeReason returns a non-empty reason when the element is a
// tracking pixel / decorative placeholder that must not count as a
// missing illustration. Conservative: alt="" alone is not enough.
func decorativeReason(n *html.Node) string {
	if n == nil {
		return ""
	}
	role := strings.ToLower(attrVal(n, "role"))
	if role == "presentation" || role == "none" {
		return "decorative role"
	}
	if strings.EqualFold(attrVal(n, "aria-hidden"), "true") {
		return "aria-hidden"
	}
	style := strings.ReplaceAll(strings.ToLower(attrVal(n, "style")), " ", "")
	for _, kw := range []string{"display:none", "visibility:hidden", "opacity:0", "width:0", "height:0", "width:1px", "height:1px"} {
		if strings.Contains(style, kw) {
			// width:1px alone could be a hairline; require a second signal
			// unless it is display/visibility/opacity hiding.
			if kw == "width:1px" || kw == "height:1px" {
				if strings.Contains(style, "width:1px") && strings.Contains(style, "height:1px") {
					return "1x1 style"
				}
				continue
			}
			return "hidden style"
		}
	}
	w, wok := parseDimension(attrVal(n, "width"))
	h, hok := parseDimension(attrVal(n, "height"))
	if wok && hok && w <= 1 && h <= 1 {
		return "1x1 size"
	}
	if (wok && w == 0) || (hok && h == 0) {
		return "zero size"
	}
	ident := strings.ToLower(attrVal(n, "class") + " " + attrVal(n, "id"))
	for _, kw := range []string{"tracking-pixel", "tracking_pixel", "tracker-pixel", "beacon", "spacer", "placeholder-img", "lazy-placeholder"} {
		if strings.Contains(ident, kw) {
			return "placeholder class/id"
		}
	}
	return ""
}

func candidatesFromImg(n *html.Node) []string {
	var urls []string
	seen := map[string]bool{}
	add := func(u string) {
		u = strings.TrimSpace(u)
		if u != "" && !seen[u] {
			seen[u] = true
			urls = append(urls, u)
		}
	}
	for _, key := range []string{"data-original", "data-src", "data-lazy-src", "data-lazy", "src"} {
		add(attrVal(n, key))
	}
	for _, key := range []string{"data-srcset", "srcset"} {
		for _, u := range parseSrcset(attrVal(n, key)) {
			add(u)
		}
	}
	// Drop placeholder candidates when a real candidate exists; if every
	// candidate is a placeholder the caller treats the image as ignored.
	var real []string
	for _, u := range urls {
		if !isPlaceholderURL(u) {
			real = append(real, u)
		}
	}
	if len(real) > 0 {
		return real
	}
	return urls
}

// rewriteChapterImages parses chapter HTML structurally, calls resolve for
// each image occurrence, and replaces it with replacement HTML returned by
// resolve ("" drops it). Ignored (tracking/placeholder) images are passed
// to resolve with Ignored=true so callers can count them separately; they
// are excluded from the returned expected count.
func rewriteChapterImages(chapterHTML string, resolve func(c imageCandidate) string) (string, int) {
	doc, err := html.Parse(strings.NewReader("<html><body>" + chapterHTML + "</body></html>"))
	if err != nil {
		return chapterHTML, 0
	}
	var body *html.Node
	var findBody func(*html.Node)
	findBody = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "body" {
			body = n
			return
		}
		for c := n.FirstChild; c != nil && body == nil; c = c.NextSibling {
			findBody(c)
		}
	}
	findBody(doc)
	if body == nil {
		return chapterHTML, 0
	}
	expected := 0
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil; {
			next := c.NextSibling
			if c.Type == html.ElementNode && (c.Data == "img" || c.Data == "picture") {
				var urls []string
				alt := ""
				reason := decorativeReason(c)
				if c.Data == "picture" {
					for s := c.FirstChild; s != nil; s = s.NextSibling {
						if s.Type == html.ElementNode && s.Data == "source" {
							urls = append(urls, parseSrcset(attrVal(s, "srcset"))...)
							if u := attrVal(s, "src"); u != "" {
								urls = append(urls, u)
							}
						}
						if s.Type == html.ElementNode && s.Data == "img" {
							alt = attrVal(s, "alt")
							if reason == "" {
								reason = decorativeReason(s)
							}
							urls = append(urls, candidatesFromImg(s)...)
						}
					}
				} else {
					alt = attrVal(c, "alt")
					urls = candidatesFromImg(c)
				}
				seen := map[string]bool{}
				var dedup []string
				for _, u := range urls {
					if u != "" && !seen[u] {
						seen[u] = true
						dedup = append(dedup, u)
					}
				}
				// Filter placeholder URLs when real ones remain.
				var real []string
				for _, u := range dedup {
					if !isPlaceholderURL(u) {
						real = append(real, u)
					}
				}
				if len(real) > 0 {
					dedup = real
				} else if len(dedup) > 0 && reason == "" {
					reason = "placeholder URL"
				}
				ignored := reason != ""
				if !ignored {
					expected++
				}
				repl := resolve(imageCandidate{URLs: dedup, Alt: alt, Ignored: ignored, Reason: reason})
				if repl == "" || ignored {
					n.RemoveChild(c)
				} else {
					frag, ferr := html.ParseFragment(strings.NewReader(repl), body)
					if ferr == nil && len(frag) > 0 {
						for _, fn := range frag {
							n.InsertBefore(fn, c)
						}
					}
					n.RemoveChild(c)
				}
				c = next
				continue
			}
			walk(c)
			c = next
		}
	}
	walk(body)
	var buf bytes.Buffer
	for c := body.FirstChild; c != nil; c = c.NextSibling {
		_ = html.Render(&buf, c)
	}
	return buf.String(), expected
}
