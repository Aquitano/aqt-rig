package doc

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

var (
	errINIDepth = errors.New("INI holds keys and sections of keys, nothing deeper")
	errINIValue = errors.New("INI holds only text")
	errINIKey   = errors.New("the key cannot be written in INI")
	errGitPath  = errors.New("a gitconfig leaf is section.variable or section.subsection.variable")
	errGitName  = errors.New("the name cannot be written in a gitconfig")
	errGitValue = errors.New("a gitconfig variable holds text or a list of text")
	errGitNUL   = errors.New("git reads a value only up to a NUL byte, which this value holds")
)

// section is a header and the lines under it, which WriteINI and WriteGitconfig group the leaves
// into in the order they first name each.
type section struct {
	header string
	lines  []string
}

func addLine(sections []*section, header, line string) []*section {
	i := slices.IndexFunc(sections, func(s *section) bool { return s.header == header })
	if i < 0 {
		sections, i = append(sections, &section{header: header}), len(sections)
	}
	sections[i].lines = append(sections[i].lines, line)
	return sections
}

// joinSections writes the sections in order, with gap before each header that follows a line.
func joinSections(sections []*section, gap string) []byte {
	var b strings.Builder
	for _, s := range sections {
		if s.header != "" {
			if b.Len() > 0 {
				b.WriteString(gap)
			}
			b.WriteString(s.header + "\n")
		}
		for _, line := range s.lines {
			b.WriteString(line + "\n")
		}
	}
	return []byte(b.String())
}

// WriteINI writes the leaves of an object as a whole file in the shape of .npmrc: the keys at the
// top first, then one [section] for each section after a blank line, with keys and values quoted
// as npm's ini package reads them back.
func WriteINI(leaves []Leaf) ([]byte, error) {
	sections := []*section{{}}
	for _, l := range leaves {
		if len(l.Path) == 0 || len(l.Path) > 2 {
			return nil, fmt.Errorf("%s: %w", l.Path, errINIDepth)
		}
		key, err := iniKey(l.Path[len(l.Path)-1])
		if err != nil {
			return nil, err
		}
		value, err := iniText(InFormat(INI, l.Value))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", l.Path, err)
		}
		header := ""
		if len(l.Path) == 2 {
			name, err := iniSectionName(l.Path[0])
			if err != nil {
				return nil, err
			}
			header = "[" + name + "]"
		}
		sections = addLine(sections, header, key+"="+value)
	}
	return joinSections(sections, "\n"), nil
}

// WriteGitconfig writes the leaves of an object as a whole git config file: a [section] or
// [section "subsection"] for each, a tab before each variable, a variable set once for each item
// of a list, and values quoted as git reads them back.
func WriteGitconfig(leaves []Leaf) ([]byte, error) {
	var sections []*section
	for _, l := range leaves {
		if len(l.Path) != 2 && len(l.Path) != 3 {
			return nil, fmt.Errorf("%s: %w", l.Path, errGitPath)
		}
		if err := checkGitNames(l.Path); err != nil {
			return nil, err
		}
		header, _ := gitHeader(l.Path)
		v := InFormat(Gitconfig, l.Value)
		if v == nil {
			continue
		}
		values, err := gitValues(v)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", l.Path, err)
		}
		if slices.ContainsFunc(values, func(value string) bool { return strings.ContainsRune(value, 0) }) {
			return nil, fmt.Errorf("%s: %w", l.Path, errGitNUL)
		}
		for _, value := range values {
			sections = addLine(sections, header, "\t"+l.Path[len(l.Path)-1]+gitValueText(value))
		}
	}
	return joinSections(sections, ""), nil
}

// iniUnquote reads a key or a value as npm's ini package does.
func iniUnquote(s string) string {
	s = strings.TrimSpace(s)
	if isQuoted(s) {
		if s[0] == '\'' {
			s = s[1:max(1, len(s)-1)]
		}
		var out string
		if err := json.Unmarshal([]byte(s), &out); err == nil {
			return out
		}
		return s
	}
	var b strings.Builder
	escaped := false
	for i := range len(s) {
		c := s[i]
		switch {
		case escaped:
			if c != '\\' && c != ';' && c != '#' {
				b.WriteByte('\\')
			}
			b.WriteByte(c)
			escaped = false
		case c == ';' || c == '#':
			return strings.TrimSpace(b.String())
		case c == '\\':
			escaped = true
		default:
			b.WriteByte(c)
		}
	}
	if escaped {
		b.WriteByte('\\')
	}
	return strings.TrimSpace(b.String())
}

// isQuoted says whether npm reads s as quoted: it starts and ends with one kind of quote, which a
// quote character alone does.
func isQuoted(s string) bool {
	return s != "" && (s[0] == '"' && s[len(s)-1] == '"' || s[0] == '\'' && s[len(s)-1] == '\'')
}

// iniText writes a value so that iniUnquote reads it back: as it is when npm reads it the same,
// otherwise as a JSON string. JavaScript ends a line at U+2028 and U+2029, which JSON escapes,
// and trims U+FEFF, which Go keeps.
func iniText(v *Value) (string, error) {
	if v == nil || v.Kind != String {
		return "", errINIValue
	}
	if iniPlain(v.Text) {
		return v.Text, nil
	}
	return iniQuote(v.Text)
}

func iniPlain(s string) bool {
	return iniUnquote(s) == s && !strings.ContainsAny(s, "\r\n\u2028\u2029\uFEFF")
}

func iniQuote(s string) (string, error) {
	quoted, err := json.Marshal(s)
	return string(quoted), err
}

// iniKey writes a key so that npm reads it back, quoted when a line that starts with it could be
// read as a [section]. npm ends a key at the first =, reads a key that ends in [] as a list, and
// drops a key or a section named __proto__, so such keys cannot be written.
func iniKey(key string) (string, error) {
	if key == "" || key == "__proto__" || strings.ContainsAny(key, "=\r\n") || len(key) > 2 && strings.HasSuffix(key, "[]") {
		return "", fmt.Errorf("%q: %w", key, errINIKey)
	}
	if iniPlain(key) && !strings.HasPrefix(key, "[") {
		return key, nil
	}
	return iniQuote(key)
}

// iniSectionName writes a section name so that npm reads it back: without a ] or a line break.
// npm ends a key at the first = and reads a section's name whole, so a name may hold one. It
// reads a dot in a name as a section inside a section, which this package does not write.
func iniSectionName(name string) (string, error) {
	if name == "" || name == "__proto__" || strings.ContainsAny(name, "].\r\n") {
		return "", fmt.Errorf("[%s]: %w", name, errINIKey)
	}
	if iniPlain(name) {
		return name, nil
	}
	quoted, err := iniQuote(name)
	if err != nil || strings.Contains(quoted, "]") {
		return "", fmt.Errorf("[%s]: %w", name, errINIKey)
	}
	return quoted, nil
}

// checkININames says whether aqt-rig can write the keys of a leaf.
func checkININames(path Path) error {
	if len(path) == 2 {
		if _, err := iniSectionName(path[0]); err != nil {
			return err
		}
	}
	_, err := iniKey(path[len(path)-1])
	return err
}

// checkGitNames says whether aqt-rig can write the names of a leaf: git takes a section of
// letters, digits and -, a variable of those that starts with a letter, and a subsection without a
// line break or NUL. aqt-rig writes no empty subsection.
func checkGitNames(path Path) error {
	if _, err := gitHeader(path); err != nil {
		return err
	}
	if name := path[len(path)-1]; !validGitName(name, false) {
		return fmt.Errorf("%q: %w", name, errGitName)
	}
	return nil
}

func gitHeader(path Path) (string, error) {
	if !validGitName(path[0], true) {
		return "", fmt.Errorf("%q: %w", path[0], errGitName)
	}
	if len(path) == 2 {
		return "[" + path[0] + "]", nil
	}
	if path[1] == "" || strings.ContainsAny(path[1], "\n\x00") {
		return "", fmt.Errorf("%q: %w", path[1], errGitName)
	}
	sub := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(path[1])
	return "[" + path[0] + ` "` + sub + `"]`, nil
}

func gitValues(v *Value) ([]string, error) {
	switch v.Kind {
	case String:
		return []string{v.Text}, nil
	case Array:
		out := make([]string, len(v.Items))
		for i, item := range v.Items {
			if item == nil || item.Kind != String {
				return nil, errGitValue
			}
			out[i] = item.Text
		}
		return out, nil
	case Object, Integer, Float, Bool, Null, Datetime:
	}
	return nil, errGitValue
}

func gitValueText(value string) string {
	if value == "" {
		return " ="
	}
	escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`, "\b", `\b`).Replace(value)
	if strings.ContainsAny(value, ";#\r") || isGitSpace(value[0]) || isGitSpace(value[len(value)-1]) {
		return ` = "` + escaped + `"`
	}
	return " = " + escaped
}

func validGitName(name string, section bool) bool {
	if name == "" || !section && !isAlpha(name[0]) {
		return false
	}
	for i := range len(name) {
		c := name[i]
		if !isAlpha(c) && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

func isGitSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

func isAlpha(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
