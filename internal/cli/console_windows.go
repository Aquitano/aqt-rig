package cli

import "syscall"

var getConsoleWindow = syscall.NewLazyDLL("kernel32.dll").NewProc("GetConsoleWindow")

// hasConsoleWindow says whether the console has a window, which a person could type into. The
// console `conhost.exe --headless` gives a scheduled task has none, although its handles look
// like a terminal.
func hasConsoleWindow() bool {
	window, _, _ := getConsoleWindow.Call()
	return window != 0
}
