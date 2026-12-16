package cli

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

// Varlock loads a plugin only at an exact version.
const (
	opPlugin        = "@varlock/1password-plugin"
	opPluginVersion = "2.0.7"
)

var (
	opReference = regexp.MustCompile(`^op://[^/?]+/[^/?]+/(?:[^/?]+/)?[^/?]+(?:\?attribute=otp)?$`)
	pluginLine  = regexp.MustCompile(`^#\s*(?:@.*\s)?@plugin\(\s*["']?` + regexp.QuoteMeta(opPlugin) + `(?:@|["')\s])`)
	divider     = regexp.MustCompile(`^#\s*---+$`)
)

// checkFrom says what is wrong with reading name from a 1Password reference, without quoting the
// reference, since a wrong one may be a pasted secret.
func checkFrom(name, ref string) error {
	switch {
	case command.ServiceToken(name):
		return errors.New(name + " is the token that signs in to 1Password, so its value cannot come from there; put it in " + secrets.Local)
	case !strings.HasPrefix(ref, "op://"):
		return errors.New("--from takes a 1Password reference, op://vault/item/field; op:// is the one source env add supports")
	case strings.ContainsFunc(ref, func(r rune) bool { return strings.ContainsRune("\"\\$`", r) || unicode.IsControl(r) }):
		return errors.New("--from cannot hold \", \\, $, a backtick or a control character, since it goes into a double-quoted Varlock string")
	case !opReference.MatchString(ref):
		return errors.New("--from needs op://vault/item/field, with an optional section before the field and an optional ?attribute=otp")
	}
	return nil
}

// withOnePassword adds Varlock's 1Password plugin and its default instance to the header of
// schema, the comments before its first item, unless the header loads the plugin already. It says
// whether it added them.
func withOnePassword(schema, newline string) (string, bool) {
	lines := strings.Split(schema, "\n")
	at, loaded := -1, false
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			break
		}
		if at < 0 && divider.MatchString(line) {
			at = i
		}
		loaded = loaded || pluginLine.MatchString(line)
	}
	if loaded {
		return schema, false
	}
	header := []string{"# @plugin(" + opPlugin + "@" + opPluginVersion + ")", "# @initOp(token=$OP_TOKEN, allowAppAuth=true)"}
	// Varlock reads comments right after the # --- line as header too, so a blank line keeps
	// those of the first item with it.
	if at < 0 {
		at, header = 0, append(header, "# ---")
		if strings.TrimSpace(schema) != "" {
			header = append(header, "")
		}
	}
	cr := strings.TrimSuffix(newline, "\n")
	for i := range header {
		header[i] += cr
	}
	return strings.Join(slices.Insert(lines, at, header...), "\n"), true
}
