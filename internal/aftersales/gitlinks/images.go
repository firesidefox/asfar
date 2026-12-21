package gitlinks

import (
	"bytes"
	"net/url"
	"path"
	"strings"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
	"golang.org/x/net/html"
)

// ImageRef identifies a literal image link and the byte range in the complete original.
type ImageRef struct {
	Path       string
	Start, End int
}

func ImageRefs(source string, body []byte) []ImageRef {
	var refs []ImageRef
	add := func(raw string, start, end int) {
		u, err := url.Parse(raw)
		if err != nil || u.IsAbs() || u.Host != "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery || u.Path == "" || path.IsAbs(u.Path) || strings.Contains(u.Path, "\\") || strings.IndexFunc(u.Path, unicode.IsControl) >= 0 {
			return
		}
		target := path.Join(path.Dir(source), u.Path)
		if !strings.HasPrefix(target, "00_产品事实/") && !strings.HasPrefix(target, "10_现场支持/") {
			return
		}
		switch strings.ToLower(path.Ext(target)) {
		case ".png", ".jpg", ".jpeg":
		default:
			return
		}
		refs = append(refs, ImageRef{target, start, end})
	}
	scanHTML := func(start, end int) {
		z := html.NewTokenizer(bytes.NewReader(body[start:end]))
		offset := start
		for {
			typ := z.Next()
			if typ == html.ErrorToken {
				return
			}
			stop := offset + len(z.Raw())
			if typ == html.StartTagToken || typ == html.SelfClosingTagToken {
				token := z.Token()
				if token.Data == "img" {
					for _, a := range token.Attr {
						if a.Key == "src" {
							add(a.Val, offset, stop)
							break
						}
					}
				}
			}
			offset = stop
		}
	}
	root := goldmark.DefaultParser().Parse(text.NewReader(body))
	_ = ast.Walk(root, func(n ast.Node, enter bool) (ast.WalkStatus, error) {
		if !enter {
			return ast.WalkContinue, nil
		}
		switch v := n.(type) {
		case *ast.Image:
			// Locate inline literal destinations within their enclosing block. Reference
			// definitions and ambiguous repeated destinations do not grant a picture.
			block := v.Parent()
			for block != nil && block.Type() != ast.TypeBlock {
				block = block.Parent()
			}
			if block != nil && block.Lines().Len() > 0 {
				start, end := block.Lines().At(0).Start, block.Lines().At(block.Lines().Len()-1).Stop
				marker := []byte("](" + string(v.Destination))
				pos := bytes.Index(body[start:end], marker)
				if pos >= 0 && bytes.Count(body[start:end], marker) == 1 {
					add(string(v.Destination), start+pos, start+pos+len(marker))
				}
			}
		case *ast.RawHTML:
			if v.Segments.Len() > 0 {
				scanHTML(v.Segments.At(0).Start, v.Segments.At(v.Segments.Len()-1).Stop)
			}
		case *ast.HTMLBlock:
			if v.Lines().Len() > 0 {
				end := v.Lines().At(v.Lines().Len() - 1).Stop
				if v.HasClosure() {
					end = v.ClosureLine.Stop
				}
				scanHTML(v.Lines().At(0).Start, end)
			}
		}
		return ast.WalkContinue, nil
	})
	return refs
}
