package guard

import (
	"bytes"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"log"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

var safeReaderAssetRe = regexp.MustCompile(`^/api/books/[A-Za-z0-9_-]+/(?:epub-asset|md-asset)/`)

func Write(path string, r io.Reader) error {
	if _, blocked := unsafeState.Load(path); blocked {
		return fmt.Errorf("refusing to overwrite unbacked corrupt state %s", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".*.tmp")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = io.Copy(f, r)
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return os.Rename(f.Name(), path)
}

func WriteJSON(dst string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return Write(dst, bytes.NewReader(b))
}

func isSafeReaderAssetPath(raw string) bool {
	if !strings.HasPrefix(raw, "/api/") || strings.Contains(raw, "..") || strings.ContainsRune(raw, '\\') {
		return false
	}
	if strings.HasPrefix(raw, "/api/img-proxy?") {
		return true
	}
	if u, err := url.Parse(raw); err == nil && u.Scheme == "" && u.Host == "" {
		clean := path.Clean(u.Path)
		return safeReaderAssetRe.MatchString(clean)
	}
	return false
}

func isSafeHTMLURL(key, raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, "\x00\r\n\t\\") {
		return false
	}
	if strings.HasPrefix(s, "//") {
		return false
	}
	if key == "href" && strings.HasPrefix(s, "#") {
		return true
	}
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	if u.Scheme != "" {
		return strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https")
	}
	if u.Host != "" {
		return false
	}
	if strings.HasPrefix(s, "/") {
		return isSafeReaderAssetPath(s)
	}
	// Block relative /api/ bypasses or traversal in src/href
	p := u.Path
	for depth := 0; depth < 4; depth++ {
		if strings.ContainsAny(p, "\\\x00") || strings.HasPrefix(p, "/") {
			return false
		}
		clean := strings.ToLower(path.Clean(p))
		if clean == "api" || strings.HasPrefix(clean, "api/") || strings.HasPrefix(clean, "..") {
			return false
		}
		if !strings.Contains(p, "%") {
			return true
		}
		p, err = url.PathUnescape(p)
		if err != nil {
			return false
		}
	}
	return false
}

func Clean(s string) string { return clean(s, false) }

// CleanXHTML preserves only generated EPUB illustration paths for image sources.
func CleanXHTML(s string) string { return clean(s, true) }

var illustrationPath = regexp.MustCompile(`^\.\./Images/img_[0-9]+\.[a-zA-Z0-9]+$`)

func clean(s string, xhtml bool) string {
	ns, e := html.ParseFragment(strings.NewReader(s), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
	if e != nil {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(html.EscapeString(n.Data))
			return
		}
		if n.Type != html.ElementNode {
			return
		}
		if n.Namespace == "svg" {
			if !xhtml && n.Data == "image" {
				for _, a := range n.Attr {
					if a.Key == "href" && isSafeReaderAssetPath(strings.TrimSpace(a.Val)) {
						b.WriteString("<img src=\"" + html.EscapeString(strings.TrimSpace(a.Val)) + "\">")
						break
					}
				}
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Namespace == "svg" {
					walk(c)
				}
			}
			return
		}
		if n.Namespace != "" {
			return
		}
		switch n.Data {
		case "script", "style", "iframe", "object", "embed", "form", "svg", "math", "template", "noscript":
			return
		}
		allowed := strings.Contains(" p div span section article aside header footer figure figcaption h1 h2 h3 h4 h5 h6 a img br hr strong em b i u s small big sub sup ruby rt rp rb pre code blockquote ul ol li dl dt dd table thead tbody tr td th caption center del ins mark q cite abbr wbr ", " "+n.Data+" ")
		if allowed {
			b.WriteString("<" + n.Data)
			for _, a := range n.Attr {
				switch a.Key {
				case "src", "href":
					if xhtml && a.Key == "src" {
						if n.Data != "img" || !illustrationPath.MatchString(a.Val) {
							continue
						}
					} else if !isSafeHTMLURL(a.Key, a.Val) {
						continue
					}
				case "id", "title", "alt", "width", "height", "lang", "dir", "colspan", "rowspan", "align", "loading", "decoding":
				default:
					continue
				}
				b.WriteString(" " + a.Key + "=\"" + html.EscapeString(a.Val) + "\"")
			}
			if xhtml && (n.Data == "img" || n.Data == "br" || n.Data == "hr" || n.Data == "wbr") {
				b.WriteString("/>")
				return
			}
			b.WriteString(">")
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if allowed && n.Data != "img" && n.Data != "br" && n.Data != "hr" && n.Data != "wbr" {
			b.WriteString("</" + n.Data + ">")
		}
	}
	for _, n := range ns {
		walk(n)
	}
	return b.String()
}

var locks [128]sync.Mutex

// Lock uses a fixed number of stripes to bound memory across arbitrary user IDs.
// Take it before releasing the snapshot lock to preserve write order.
func Lock(path string) func() {
	l := &locks[stripe(path)]
	l.Lock()
	return l.Unlock
}
func stripe(path string) uint32 {
	h := fnv.New32a()
	h.Write([]byte(path))
	return h.Sum32() % uint32(len(locks))
}

// LockPaths takes each stripe once in global order, even for colliding paths.
func LockPaths(paths []string) func() {
	var used [len(locks)]bool
	for _, path := range paths {
		used[stripe(path)] = true
	}
	for i, ok := range used {
		if ok {
			locks[i].Lock()
		}
	}
	return func() {
		for i, ok := range used {
			if ok {
				locks[i].Unlock()
			}
		}
	}
}

var unsafeState sync.Map

// DecodeState preserves the exact bytes read, even if another reader reloads the file.
func DecodeState(path string, data []byte, dst any) error {
	err := json.Unmarshal(data, dst)
	if err == nil || len(data) == 0 {
		return err
	}
	log.Printf("[WARN] corrupt JSON %s: %v", path, err)
	unsafeState.Store(path, true)
	for stamp := time.Now().UnixNano(); ; stamp++ {
		name := fmt.Sprintf("%s.corrupt.%d", path, stamp)
		file, e := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if os.IsExist(e) {
			continue
		}
		if e == nil {
			_, e = file.Write(data)
			if ce := file.Close(); e == nil {
				e = ce
			}
		}
		if e != nil {
			log.Printf("[ERROR] cannot preserve %s: %v", path, e)
		} else {
			unsafeState.Delete(path)
			log.Printf("[WARN] preserved corrupt state in %s", name)
		}
		return err
	}
}
