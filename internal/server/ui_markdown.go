package server

import (
	"bytes"
	"html/template"
	"net/url"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// renderMarkdown turns entry Markdown into sanitized HTML for the admin UI.
// Raw HTML is disabled (goldmark's default), and link/image destinations are
// filtered to relative links and the documented schemes.
func renderMarkdown(source string) template.HTML {
	md := goldmark.New(
		goldmark.WithExtensions(extension.GFM),
		goldmark.WithParserOptions(parser.WithASTTransformers(
			util.Prioritized(markdownSanitizer{}, 100),
		)),
	)
	var buf bytes.Buffer
	if err := md.Convert([]byte(source), &buf); err != nil {
		return template.HTML("<p>" + template.HTMLEscapeString(err.Error()) + "</p>")
	}
	return template.HTML(buf.String())
}

type markdownSanitizer struct{}

func (markdownSanitizer) Transform(doc *ast.Document, reader text.Reader, _ parser.Context) {
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := node.(type) {
		case *ast.Link:
			if !safeLinkURL(string(n.Destination), false) {
				n.Destination = []byte("#")
			}
		case *ast.Image:
			if !safeLinkURL(string(n.Destination), true) {
				n.Destination = []byte("")
			}
		}
		return ast.WalkContinue, nil
	})
}

func safeLinkURL(raw string, image bool) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return true
	}
	if strings.HasPrefix(raw, "#") || strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "./") || strings.HasPrefix(raw, "../") || strings.HasPrefix(raw, "?") {
		return true
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "":
		return true
	case "http", "https", "mailto":
		return true
	case "data":
		return image && strings.HasPrefix(strings.ToLower(raw), "data:image/")
	default:
		return false
	}
}
