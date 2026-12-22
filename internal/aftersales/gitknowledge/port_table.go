package gitknowledge

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/firesidefox/asfar/internal/types"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	table "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

const portTablePath = "00_产品事实/系统管理/系统内部网络.md"
const portFormat = "local-port-v2"

var tableListener = regexp.MustCompile(`(?i)^(?:https?|ssh|grpc|tcp(?:\+ssl)?|udp)://(127\.0\.0\.1|localhost|\[::1\]|0\.0\.0\.0|\[::\]):([1-9][0-9]{0,4})$`)

// A wildcard describes a bind, never a statement about network exposure.
// The address column can contain protocols outside generic URL redaction.
func listenerLabel(cell string) string {
	match := tableListener.FindStringSubmatch(cell)
	if match == nil {
		return types.RedactedMemoryPlaceholder
	}
	if _, err := strconv.ParseUint(match[2], 10, 16); err != nil {
		return types.RedactedMemoryPlaceholder
	}
	if match[1] == "0.0.0.0" || match[1] == "[::]" {
		return "通配监听端口 " + match[2]
	}
	return "本机端口 " + match[2]
}

// Extract only complete listeners in the reviewed table. Work on
// source offsets so ordinary Markdown and line numbers survive unchanged.
// The entire result still goes through RepositoryText before indexing.
func localPorts(body string) string {
	raw := []byte(body)
	root := goldmark.New(goldmark.WithExtensions(extension.Table)).Parser().Parse(text.NewReader(raw))
	for h := root.FirstChild(); h != nil; h = h.NextSibling() {
		if h.Kind() != ast.KindHeading || !strings.HasPrefix(body[h.Pos():], "# 端口映射表\n") {
			continue
		}
		t := h.NextSibling()
		if t == nil || t.Kind() != table.KindTable {
			return body
		}
		header := t.FirstChild()
		columns := []string{"监听地址", "作用", "所属容器", "所属服务", "API 网关路由", "备注"}
		if header.ChildCount() != len(columns) {
			return body
		}
		cell := header.FirstChild()
		for _, name := range columns {
			if string(cell.Lines().Value(raw)) != name {
				return body
			}
			cell = cell.NextSibling()
		}
		var out strings.Builder
		start := 0
		for row := header.NextSibling(); row != nil; row = row.NextSibling() {
			line, _, _ := strings.Cut(body[row.Pos():], "\n")
			if !strings.HasPrefix(line, "|") || !strings.HasSuffix(strings.TrimSpace(line), "|") ||
				strings.Count(line, "|") != len(columns)+1 || row.FirstChild().Lines().Len() != 1 {
				continue
			}
			span := row.FirstChild().Lines().At(0)
			out.WriteString(body[start:span.Start])
			out.WriteString(listenerLabel(body[span.Start:span.Stop]))
			start = span.Stop
		}
		out.WriteString(body[start:])
		return out.String()
	}
	return body
}
