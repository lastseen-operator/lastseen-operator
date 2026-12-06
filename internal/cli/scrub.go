package cli

import "regexp"

// forbiddenWord is the word the CLI must never print (C9), in any case.
var forbiddenWord = regexp.MustCompile(`(?i)safe`)

func scrub(s string) string { return forbiddenWord.ReplaceAllString(s, "s_fe") }
