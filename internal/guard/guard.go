package guard

import (
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"hash/fnv"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

func Write(path string, r io.Reader) error {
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

func Clean(s string) string {
	ns, e := html.ParseFragment(strings.NewReader(s), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
	if e != nil {
		return ""
	}
	var b strings.Builder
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
			if n.Data == "image" {
				for _, a := range n.Attr {
					if a.Key == "href" && strings.HasPrefix(a.Val, "/api/books/") {
						b.WriteString("<img src=\"" + html.EscapeString(a.Val) + "\">")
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
					u, e := url.Parse(strings.TrimSpace(a.Val))
					if e != nil || u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https" {
						continue
					}
				case "class", "id", "title", "alt", "width", "height", "lang", "dir", "colspan", "rowspan", "align", "loading", "decoding":
				default:
					continue
				}
				b.WriteString(" " + a.Key + "=\"" + html.EscapeString(a.Val) + "\"")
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
	h := fnv.New32a()
	h.Write([]byte(path))
	l := &locks[h.Sum32()%128]
	l.Lock()
	return l.Unlock
}
