package command

import (
	"runtime"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ShellArg is arg as a command to copy shows it, so the shell reads it back unchanged: PowerShell
// on Windows, POSIX sh elsewhere. An arg with anything but ASCII letters, digits and -_./: (and \
// on Windows) goes in single quotes.
func ShellArg(arg string) string {
	safe := "-_./:"
	quote := strings.NewReplacer("'", `'\''`)
	if runtime.GOOS == "windows" {
		// PowerShell ends a single-quoted string at any of these, and reads two in a row as one.
		safe, quote = safe+`\`, strings.NewReplacer("'", "''", "’", "’’", "‘", "‘‘", "‚", "‚‚", "‛", "‛‛")
	}
	plain := arg != "" && !strings.ContainsFunc(arg, func(r rune) bool {
		letterOrDigit := 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9'
		return !letterOrDigit && !strings.ContainsRune(safe, r)
	})
	if plain {
		return arg
	}
	return "'" + quote.Replace(arg) + "'"
}

// PathArg is path as a command to copy shows it, or <path> when the path holds a character a
// terminal does not show as written.
func PathArg(path string) string {
	if !Printable(path) {
		return "<path>"
	}
	return ShellArg(path)
}

// Printable says a terminal shows every character of s as written.
func Printable(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, func(r rune) bool { return !strconv.IsPrint(r) }) < 0
}
