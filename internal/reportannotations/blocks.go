package reportannotations

import (
	"bufio"
	"bytes"
	"fmt"
	"hash/fnv"
	"html"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	goldhtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"golang.org/x/text/unicode/norm"
)

// Block identifies a unit of rendered Markdown in document order.
type Block struct {
	Index       int      `json:"index"`
	ID          string   `json:"id"`
	Type        string   `json:"type"`
	Text        string   `json:"text"`
	HeadingPath []string `json:"headingPath"`
	Occurrence  int      `json:"occurrence"`
}

func Normalize(raw string) string {
	withoutBOM := strings.ReplaceAll(norm.NFC.String(raw), "\uFEFF", "")
	return strings.Join(strings.FieldsFunc(withoutBOM, unicode.IsSpace), " ")
}

var markdown = goldmark.New(goldmark.WithExtensions(extension.GFM, extension.Footnote))

type heading struct {
	level int
	text  string
}

type blockBuilder struct {
	source []byte
	blocks []Block
	path   []heading
	seen   map[string]int
}

// BuildBlocks uses the same rendered text and identity rules as the report viewer.
func BuildBlocks(source string) []Block {
	builder := blockBuilder{source: []byte(source), blocks: []Block{}, seen: map[string]int{}}
	builder.walk(markdown.Parser().Parse(text.NewReader(builder.source)), "p")
	return builder.blocks
}

func (b *blockBuilder) add(kind, raw string) {
	value := Normalize(raw)
	if value == "" {
		return
	}
	path := make([]string, 0, len(b.path))
	for _, h := range b.path {
		path = append(path, h.text)
	}
	// The length-prefixed path keeps duplicate counting scoped to each heading path.
	var scope strings.Builder
	for _, part := range path {
		fmt.Fprintf(&scope, "%d:%s", len(part), part)
	}
	scope.WriteByte(0)
	scope.WriteString(kind + "\x1f" + value)
	key := scope.String()
	occurrence := b.seen[key]
	b.seen[key]++
	hash := fnv.New64a()
	fmt.Fprintf(hash, "%s\x1f%s\x1f%d", kind, value, occurrence)
	b.blocks = append(b.blocks, Block{len(b.blocks), fmt.Sprintf("blk-%016x", hash.Sum64()), kind, value, path, occurrence})
}

func (b *blockBuilder) walk(container ast.Node, paragraphType string) {
	for node := container.FirstChild(); node != nil; node = node.NextSibling() {
		b.walkNode(node, paragraphType)
	}
}

func (b *blockBuilder) walkNode(node ast.Node, paragraphType string) {
	switch n := node.(type) {
	case *ast.Heading:
		for len(b.path) > 0 && b.path[len(b.path)-1].level >= n.Level {
			b.path = b.path[:len(b.path)-1]
		}
		value := Normalize(b.inline(n))
		b.add("h"+strconv.Itoa(n.Level), value)
		b.path = append(b.path, heading{n.Level, value})
	case *ast.Paragraph:
		b.add(paragraphType, b.inline(n))
	case *ast.Blockquote:
		b.walk(n, "blockquote-p")
	case *ast.List:
		b.walk(n, paragraphType)
	case *ast.ListItem:
		var own []string
		for child := n.FirstChild(); child != nil; child = child.NextSibling() {
			switch child.(type) {
			case *ast.Paragraph, *ast.TextBlock:
				own = append(own, b.inline(child))
			}
		}
		b.add("li", strings.Join(own, " "))
		b.walkListChildren(n)
	case *extast.Table:
		for row := n.FirstChild(); row != nil; row = row.NextSibling() {
			var cells []string
			for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
				cells = append(cells, b.inline(cell))
			}
			b.add("tr", strings.Join(cells, " "))
		}
	case *ast.FencedCodeBlock, *ast.CodeBlock:
		var rendered strings.Builder
		for i := 0; i < n.Lines().Len(); i++ {
			line := n.Lines().At(i)
			rendered.Write(line.Value(b.source))
		}
		b.add("code", rendered.String())
	}
}

func (b *blockBuilder) walkListChildren(item ast.Node) {
	for child := item.FirstChild(); child != nil; child = child.NextSibling() {
		switch n := child.(type) {
		case *ast.Paragraph, *ast.TextBlock:
			continue
		case *ast.List:
			b.walk(n, "p")
		case *ast.Blockquote:
			b.walk(n, "blockquote-p")
		default:
			// Other block nodes inside a list item keep their own identity.
			b.walkNode(n, "p")
		}
	}
}

func (b *blockBuilder) inline(container ast.Node) string {
	var rendered strings.Builder
	for node := container.FirstChild(); node != nil; node = node.NextSibling() {
		switch n := node.(type) {
		case *ast.Text:
			value := n.Segment.Value(b.source)
			if n.IsRaw() {
				rendered.Write(value)
			} else {
				rendered.WriteString(decodeMarkdownText(value))
			}
			if n.SoftLineBreak() || n.HardLineBreak() {
				rendered.WriteByte(' ')
			}
		case *ast.String:
			if n.IsRaw() || n.IsCode() {
				rendered.Write(n.Value)
			} else {
				rendered.WriteString(decodeMarkdownText(n.Value))
			}
		case *ast.CodeSpan:
			for child := n.FirstChild(); child != nil; child = child.NextSibling() {
				segment := child.(*ast.Text).Segment
				value := segment.Value(b.source)
				if bytes.HasSuffix(value, []byte{'\n'}) {
					rendered.Write(value[:len(value)-1])
					rendered.WriteByte(' ')
				} else {
					rendered.Write(value)
				}
			}
		case *ast.AutoLink:
			rendered.Write(n.Label(b.source))
		case *ast.RawHTML:
			for i := 0; i < n.Segments.Len(); i++ {
				segment := n.Segments.At(i)
				rendered.Write(segment.Value(b.source))
			}
		case *ast.Image, *extast.TaskCheckBox:
		case *extast.FootnoteLink:
			rendered.WriteString(strconv.Itoa(n.Index))
		default:
			rendered.WriteString(b.inline(node))
		}
	}
	return rendered.String()
}

// The Goldmark writer applies CommonMark entity and backslash handling. Undo
// its HTML escaping to obtain the value a reader actually sees.
func decodeMarkdownText(value []byte) string {
	var rendered bytes.Buffer
	writer := bufio.NewWriter(&rendered)
	goldhtml.DefaultWriter.Write(writer, value)
	_ = writer.Flush()
	return html.UnescapeString(rendered.String())
}

func sameHeadingPath(a, b []string) bool {
	return slices.Equal(a, b)
}
