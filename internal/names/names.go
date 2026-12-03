// Package names prints lists of names for people: a few of them, then how many more there are.
package names

import (
	"fmt"
	"strings"
)

// shown is how many names a list shows before it counts the rest.
const shown = 3

// List joins the first few names and counts the rest: "a, b, c and 4 more".
func List(names []string) string {
	if len(names) <= shown {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:shown], ", "), len(names)-shown)
}
