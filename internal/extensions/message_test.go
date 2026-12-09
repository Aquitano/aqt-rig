package extensions

import "testing"

func TestLastMessageIgnoresALeadingIndentedStackFrame(t *testing.T) {
	t.Parallel()
	for _, indent := range []string{" ", "    ", "\t"} {
		stderr := indent + "at run (index.ts:1:2)\nNode.js v26.14.0\n"
		if got := lastMessage(stderr); got != "" {
			t.Errorf("a stack frame and the Node version with no message gave %q", got)
		}
	}
}
