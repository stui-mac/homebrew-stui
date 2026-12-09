package pty

import (
	"regexp"
)

// ansiRegex matches standard ANSI escape sequences (CSI, OSC, etc.).
var ansiRegex = regexp.MustCompile(`(?:\x1B[@-Z\\-_]|[\x80-\x9A\x9C-\x9F]|(?:\x1B\[|\x9B)[0-?]*[ -/]*[@-~])`)

// StripANSI removes ANSI escape sequences from input string.
func StripANSI(str string) string {
	return ansiRegex.ReplaceAllString(str, "")
}

// StripANSIBytes removes ANSI escape sequences from byte slice.
func StripANSIBytes(b []byte) []byte {
	return ansiRegex.ReplaceAll(b, nil)
}
