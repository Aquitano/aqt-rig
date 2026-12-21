package doc

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

type tomlCodec struct{}

// tomlSection is the root or one [table]: the lines from its header to the next header.
type tomlSection struct {
	path      Path
	start     int
	headerEnd int
	end       int
	lastEnd   int
	indent    string
	entries   int
	editable  bool
	comment   string
}

type tomlEntry struct {
	path       Path
	section    *tomlSection
	lineStart  int
	lineEnd    int
	valueStart int
	valueEnd   int
	inline     bool
}

type tomlFile struct {
	data     []byte
	root     *Value
	sections []*tomlSection
	entries  map[string]*tomlEntry
	// owners maps an object to the section whose lines hold its keys: its own [table], or the
	// section where dotted keys made it. An object only a deeper header made has no owner.
	owners map[string]*tomlSection
	// inline maps an inline table to the entry that holds it.
	inline map[string]*tomlEntry
	// endings is the file whose line endings new lines take, when data is that file with a
	// line cut out, which may have been its only one.
	endings []byte
}

func (f *tomlFile) lineBreaks(text string) string {
	if f.endings != nil {
		return lineBreaks(f.endings, text)
	}
	return lineBreaks(f.data, text)
}

var (
	errTOMLNull    = errors.New("TOML has no null")
	errTOMLInteger = errors.New("TOML holds no integer that needs more than 64 bits")
	errTOMLNoPlace = errors.New("the leaf has no line of its own to edit")
)

func (tomlCodec) parse(data []byte) (*Value, error) {
	f, err := readTOML(data)
	if err != nil {
		return nil, err
	}
	return f.root, nil
}

func readTOML(data []byte) (*tomlFile, error) {
	var check map[string]any
	if err := toml.Unmarshal(data, &check); err != nil {
		return nil, err
	}
	root := &tomlSection{editable: true}
	f := &tomlFile{
		data:     data,
		root:     newObject(),
		sections: []*tomlSection{root},
		entries:  map[string]*tomlEntry{},
		owners:   map[string]*tomlSection{pathKey(nil): root},
		inline:   map[string]*tomlEntry{},
	}
	current, object := root, f.root
	var p unstable.Parser
	p.Reset(data)
	for p.NextExpression() {
		e := p.Expression()
		var err error
		switch e.Kind {
		case unstable.KeyValue:
			err = f.keyValue(e, current, object)
		case unstable.Table, unstable.ArrayTable:
			current, object, err = f.header(e)
		case unstable.Invalid, unstable.Comment, unstable.Key, unstable.Array, unstable.InlineTable, unstable.String,
			unstable.Bool, unstable.Float, unstable.Integer, unstable.LocalDate, unstable.LocalTime, unstable.LocalDateTime,
			unstable.DateTime:
		}
		if err != nil {
			return nil, err
		}
	}
	if err := p.Error(); err != nil {
		return nil, err
	}
	f.sections[len(f.sections)-1].end = len(data)
	return f, nil
}

func (f *tomlFile) header(e *unstable.Node) (*tomlSection, *Value, error) {
	path, first, last := tomlKey(e.Key())
	start := lineStart(f.data, first)
	end := lineEnd(f.data, last)
	f.sections[len(f.sections)-1].end = start
	object, editable, err := f.open(path, e.Kind == unstable.ArrayTable)
	if err != nil {
		return nil, nil, err
	}
	s := &tomlSection{path: path, start: start, headerEnd: end, lastEnd: end, editable: editable}
	if i := bytes.IndexByte(f.data[last:end], '#'); i >= 0 {
		s.comment = strings.TrimRight(string(f.data[last+i:end]), "\r\n")
	}
	f.sections = append(f.sections, s)
	if editable {
		f.owners[pathKey(path)] = s
	}
	return s, object, nil
}

// open finds or makes the object a header names. A [[table]] adds an element to its array,
// and a header below an array of tables names the array's last element. Neither is editable
// key by key: the array is one leaf.
func (f *tomlFile) open(path Path, array bool) (*Value, bool, error) {
	v, editable := f.root, true
	for i, key := range path {
		child := get(v.Members, key)
		if i == len(path)-1 && array {
			if child == nil {
				child = &Value{Kind: Array}
				v.Members = append(v.Members, Member{key, child})
			}
			item := newObject()
			child.Items = append(child.Items, item)
			return item, false, nil
		}
		if child == nil {
			child = newObject()
			v.Members = append(v.Members, Member{key, child})
		}
		if child.Kind == Array && len(child.Items) > 0 {
			editable = false
			child = child.Items[len(child.Items)-1]
		}
		if child.Kind != Object {
			return nil, false, fmt.Errorf("%s: %w", path, errThroughLeaf)
		}
		v = child
	}
	return v, editable, nil
}

func (f *tomlFile) keyValue(e *unstable.Node, s *tomlSection, object *Value) error {
	keys, first, keyEnd := tomlKey(e.Key())
	value, err := tomlValue(e.Value())
	if err != nil {
		return err
	}
	full := append(append(Path{}, s.path...), keys...)
	parent := object
	for i, key := range keys[:len(keys)-1] {
		child := get(parent.Members, key)
		if child == nil {
			child = newObject()
			parent.Members = append(parent.Members, Member{key, child})
		}
		if child.Kind != Object {
			return fmt.Errorf("%s: %w", full, errThroughLeaf)
		}
		if k := pathKey(full[:len(s.path)+i+1]); s.editable && f.owners[k] == nil {
			f.owners[k] = s
		}
		parent = child
	}
	parent.Members = append(parent.Members, Member{keys[len(keys)-1], value})
	end := int(e.Raw.Offset + e.Raw.Length)
	s.lastEnd = lineEnd(f.data, end)
	if !s.editable {
		return nil
	}
	entry := &tomlEntry{
		path:       full,
		section:    s,
		lineStart:  lineStart(f.data, first),
		lineEnd:    lineEnd(f.data, end),
		valueStart: valueStart(f.data, keyEnd),
		valueEnd:   end,
		inline:     e.Value().Kind == unstable.InlineTable,
	}
	f.entries[pathKey(full)] = entry
	if entry.inline {
		f.inline[pathKey(full)] = entry
	}
	s.entries++
	s.indent = string(f.data[entry.lineStart:first])
	return nil
}

func tomlKey(it unstable.Iterator) (Path, int, int) {
	var path Path
	first, last := -1, 0
	for it.Next() {
		n := it.Node()
		path = append(path, string(n.Data))
		if first < 0 {
			first = int(n.Raw.Offset)
		}
		last = int(n.Raw.Offset + n.Raw.Length)
	}
	return path, first, last
}

func tomlValue(n *unstable.Node) (*Value, error) {
	switch n.Kind {
	case unstable.String:
		return &Value{Kind: String, Text: string(n.Data)}, nil
	case unstable.Integer:
		return &Value{Kind: Integer, Text: string(n.Data), NumberOffset: int(n.Raw.Offset)}, nil
	case unstable.Float:
		return &Value{Kind: Float, Text: string(n.Data), NumberOffset: int(n.Raw.Offset)}, nil
	case unstable.Bool:
		return &Value{Kind: Bool, Text: string(n.Data)}, nil
	case unstable.LocalDate, unstable.LocalTime, unstable.LocalDateTime, unstable.DateTime:
		return &Value{Kind: Datetime, Text: string(n.Data)}, nil
	case unstable.Array:
		return tomlArray(n)
	case unstable.InlineTable:
		return tomlInlineTable(n)
	case unstable.Invalid, unstable.Comment, unstable.Key, unstable.Table, unstable.ArrayTable, unstable.KeyValue:
	}
	return nil, fmt.Errorf("unexpected TOML node %s", n.Kind)
}

func tomlArray(n *unstable.Node) (*Value, error) {
	v := &Value{Kind: Array}
	for it := n.Children(); it.Next(); {
		if it.Node().Kind == unstable.Comment {
			continue
		}
		item, err := tomlValue(it.Node())
		if err != nil {
			return nil, err
		}
		v.Items = append(v.Items, item)
	}
	return v, nil
}

func tomlInlineTable(n *unstable.Node) (*Value, error) {
	v := newObject()
	for it := n.Children(); it.Next(); {
		kv := it.Node()
		if kv.Kind != unstable.KeyValue {
			continue
		}
		keys, _, _ := tomlKey(kv.Key())
		child, err := tomlValue(kv.Value())
		if err != nil {
			return nil, err
		}
		if err := set(v, keys, child); err != nil {
			return nil, err
		}
	}
	return v, nil
}

func (tomlCodec) apply(data []byte, change Change) ([]byte, error) {
	f, err := readTOML(data)
	if err != nil {
		return nil, err
	}
	if entry := f.entries[pathKey(change.Path)]; entry != nil {
		if change.Value == nil {
			return f.removeEntry(entry), nil
		}
		text, err := tomlText(change.Value)
		if err != nil {
			return nil, err
		}
		return splice(data, entry.valueStart, entry.valueEnd, text), nil
	}
	_, state := lookup(f.root, change.Path)
	if state == blocked {
		return nil, errThroughLeaf
	}
	for i := 1; i < len(change.Path); i++ {
		if entry := f.inline[pathKey(change.Path[:i])]; entry != nil {
			return f.editInline(entry, change.Path[i:], change.Value)
		}
	}
	if s := f.owners[pathKey(change.Path)]; state == found && s != nil && slices.Equal(s.path, change.Path) {
		return f.replaceTable(s, change.Path, change.Value)
	}
	if state == found {
		return f.replaceArrayTables(change.Path, change.Value)
	}
	if change.Value == nil {
		return data, nil
	}
	return f.insert(change.Path, change.Value, "")
}

// replaceTable puts a leaf where an empty [table] stands. The header goes, and a comment on it
// moves to its own line above the new key.
func (f *tomlFile) replaceTable(s *tomlSection, path Path, value *Value) ([]byte, error) {
	if value == nil {
		return nil, errNotLeaf
	}
	rest, err := readTOML(splice(f.data, s.start, s.headerEnd, ""))
	if err != nil {
		return nil, err
	}
	rest.endings = f.data
	return rest.insert(path, value, s.comment)
}

// replaceArrayTables removes an array of [[tables]] whole, with every table under it, and writes
// a new value as one key = value line, which is simplest to get right.
func (f *tomlFile) replaceArrayTables(path Path, value *Value) ([]byte, error) {
	if v, _ := lookup(f.root, path); v.Kind != Array {
		return nil, errTOMLNoPlace
	}
	under := func(s *tomlSection) bool { return len(s.path) >= len(path) && slices.Equal(s.path[:len(path)], path) }
	var spans []span
	for i, s := range f.sections {
		if !under(s) {
			continue
		}
		end := s.end
		if i+1 == len(f.sections) || !under(f.sections[i+1]) {
			end = firstComment(f.data, s.lastEnd, s.end)
		}
		spans = append(spans, span{start: s.start, end: end})
	}
	data := rewrite(f.data, spans)
	if value == nil {
		return data, nil
	}
	rest, err := readTOML(data)
	if err != nil {
		return nil, err
	}
	rest.endings = f.data
	return rest.insert(path, value, "")
}

// firstComment is the start of the first line in data[start:end] that is not blank, or end. The
// lines from there on are comments that stay when what comes before them is removed.
func firstComment(data []byte, start, end int) int {
	for at := start; at < end; at = lineEnd(data, at) {
		if strings.TrimSpace(string(data[at:lineEnd(data, at)])) != "" {
			return at
		}
	}
	return end
}

// editInline writes an inline table again with the change made in it. An inline table the
// change leaves empty goes with its line.
func (f *tomlFile) editInline(entry *tomlEntry, rest Path, value *Value) ([]byte, error) {
	table, _ := lookup(f.root, entry.path)
	table = clone(table)
	if value == nil {
		remove(table, rest)
		if len(table.Members) == 0 {
			return f.removeEntry(entry), nil
		}
	} else if err := set(table, rest, value); err != nil {
		return nil, err
	}
	text, err := tomlText(table)
	if err != nil {
		return nil, err
	}
	return splice(f.data, entry.valueStart, entry.valueEnd, text), nil
}

// removeEntry takes out the lines of an entry. A [table] the removal leaves without keys and
// comments goes too, unless its header line carries a comment. The comment lines above the next
// header belong to that header.
func (f *tomlFile) removeEntry(entry *tomlEntry) []byte {
	s := entry.section
	out := splice(f.data, entry.lineStart, entry.lineEnd, "")
	if s.path == nil || s.entries > 1 || s.comment != "" {
		return out
	}
	end := s.end
	if end < len(f.data) {
		end = max(commentsAbove(f.data, end), entry.lineEnd)
	}
	removed := entry.lineEnd - entry.lineStart
	body := string(f.data[s.headerEnd:entry.lineStart]) + string(f.data[entry.lineEnd:end])
	if strings.TrimSpace(body) != "" {
		return out
	}
	return splice(out, s.start, end-removed, "")
}

// insert adds a leaf the file does not hold, with a comment line above it when comment is not
// empty. It goes after the last key of the section that holds its object's keys, or into a new
// [table] at the end when no section does.
func (f *tomlFile) insert(path Path, value *Value, comment string) ([]byte, error) {
	text, err := tomlText(value)
	if err != nil {
		return nil, err
	}
	if comment != "" {
		comment += "\n"
	}
	parent := path[:len(path)-1]
	key := tomlKeyText(path[len(path)-1:])
	if s := f.owners[pathKey(parent)]; s != nil {
		if _, state := lookup(f.root, parent); state == found {
			line := s.indent + tomlKeyText(path[len(s.path):]) + " = " + text + "\n"
			if comment != "" {
				line = s.indent + comment + line
			}
			return f.insertLine(s, line), nil
		}
	}
	table := blankLineBefore(f.data) + "[" + tomlKeyText(parent) + "]\n" + comment + key + " = " + text + "\n"
	return append(bytes.Clone(f.data), f.lineBreaks(table)...), nil
}

func (f *tomlFile) insertLine(s *tomlSection, line string) []byte {
	at := s.lastEnd
	switch {
	case s.path != nil || s.entries > 0:
	case len(f.sections) > 1:
		at = commentsAbove(f.data, f.sections[1].start)
		line += "\n"
	default:
		at = len(f.data)
	}
	return splice(f.data, at, at, f.lineBreaks(newlineBefore(f.data, at)+line))
}

func tomlText(v *Value) (string, error) {
	switch v.Kind {
	case String:
		return tomlString(v.Text), nil
	case Integer, Float, Bool, Datetime:
		return v.Text, nil
	case Null:
		return "", errTOMLNull
	case Array:
		parts := make([]string, len(v.Items))
		for i, item := range v.Items {
			text, err := tomlText(item)
			if err != nil {
				return "", err
			}
			parts[i] = text
		}
		return "[" + strings.Join(parts, ", ") + "]", nil
	case Object:
		if len(v.Members) == 0 {
			return "{}", nil
		}
		parts := make([]string, len(v.Members))
		for i, m := range v.Members {
			text, err := tomlText(m.Value)
			if err != nil {
				return "", err
			}
			parts[i] = tomlKeyText(Path{m.Key}) + " = " + text
		}
		return "{ " + strings.Join(parts, ", ") + " }", nil
	}
	return "", fmt.Errorf("unknown kind %d", v.Kind)
}

func tomlKeyText(path Path) string {
	parts := make([]string, len(path))
	for i, key := range path {
		parts[i] = key
		if !isBareKey(key) {
			parts[i] = tomlString(key)
		}
	}
	return strings.Join(parts, ".")
}

func isBareKey(key string) bool {
	const bare = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	for _, c := range []byte(key) {
		if strings.IndexByte(bare, c) < 0 {
			return false
		}
	}
	return key != ""
}

func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\r':
			b.WriteString(`\r`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func valueStart(data []byte, keyEnd int) int {
	i := keyEnd
	for i < len(data) && (data[i] == ' ' || data[i] == '\t' || data[i] == '=') {
		i++
	}
	return i
}
