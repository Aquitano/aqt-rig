package command

import (
	"runtime"
	"strings"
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
