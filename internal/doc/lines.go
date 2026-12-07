package doc

import (
	"bytes"
	"strings"
)

// blankLineBefore is what goes before a new section at the end of data so that an empty line
// sets it apart.
func blankLineBefore(data []byte) string {
	switch {
	case len(data) == 0 || bytes.HasSuffix(data, []byte("\n\n")) || bytes.HasSuffix(data, []byte("\n\r\n")):
		return ""
	case data[len(data)-1] == '\n':
		return "\n"
	}
	return "\n\n"
}

// lineBreaks gives new lines the line ending the file already uses.
func lineBreaks(data []byte, text string) string {
	if bytes.Contains(data, []byte("\r\n")) {
		return strings.ReplaceAll(text, "\n", "\r\n")
	}
	return text
}

func newlineBefore(data []byte, at int) string {
	if at > 0 && data[at-1] != '\n' {
		return "\n"
	}
	return ""
}

// commentsAbove moves an offset at the start of a line up over the comment lines directly above
// it, which belong to what follows.
func commentsAbove(data []byte, at int) int {
	for at > 0 {
		start := lineStart(data, at-1)
		line := strings.TrimSpace(string(data[start:at]))
		if line == "" || (line[0] != '#' && line[0] != ';') {
			return at
		}
		at = start
	}
	return at
}

func lineStart(data []byte, offset int) int {
	return bytes.LastIndexByte(data[:offset], '\n') + 1
}

// lineEnd is the offset after the newline that ends the line holding offset, or the end of data.
func lineEnd(data []byte, offset int) int {
	if i := bytes.IndexByte(data[offset:], '\n'); i >= 0 {
		return offset + i + 1
	}
	return len(data)
}

func splice(data []byte, start, end int, text string) []byte {
	out := make([]byte, 0, len(data)-(end-start)+len(text))
	out = append(out, data[:start]...)
	out = append(out, text...)
	return append(out, data[end:]...)
}

type span struct {
	start, end int
	text       string
}

// rewrite replaces spans given in file order that do not overlap.
func rewrite(data []byte, spans []span) []byte {
	out := make([]byte, 0, len(data))
	at := 0
	for _, s := range spans {
		out = append(out, data[at:s.start]...)
		out = append(out, s.text...)
		at = s.end
	}
	return append(out, data[at:]...)
}
