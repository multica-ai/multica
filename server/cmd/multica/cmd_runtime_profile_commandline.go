package main

import (
	"fmt"
	"strings"
	"unicode"
)

// A runtime profile stores a command as two fields: command_name (the
// executable the daemon resolves on PATH) and fixed_args (launch arguments
// every agent on that runtime inherits). The web profile form edits them as a
// single command line, so the CLI takes the same shape and splits it here.
//
// The split is argv-only: quotes and backslashes group tokens, and nothing is
// expanded. Shell operators are rejected rather than passed through, because
// the daemon launches command_name with fixed_args directly and never runs a
// shell — accepting `|` or `$HOME` would promise behavior the launch path does
// not provide.

type parsedRuntimeProfileCommand struct {
	commandName string
	fixedArgs   []string
}

// shellControlChars are reserved by shells but have no meaning in an argv.
const shellControlChars = "|><;&"

func parseRuntimeProfileCommandLine(input string) (parsedRuntimeProfileCommand, error) {
	line := strings.TrimSpace(input)
	if line == "" {
		return parsedRuntimeProfileCommand{}, fmt.Errorf("command line is empty")
	}

	runes := []rune(line)
	tokens := make([]string, 0, 4)
	var token strings.Builder
	var quote rune // 0 outside quotes, otherwise the opening quote character
	tokenStarted := false

	for i := 0; i < len(runes); i++ {
		ch := runes[i]
		hasNext := i+1 < len(runes)
		var next rune
		if hasNext {
			next = runes[i+1]
		}

		if quote == 0 && unicode.IsSpace(ch) {
			if tokenStarted {
				tokens = append(tokens, token.String())
				token.Reset()
				tokenStarted = false
			}
			continue
		}

		if quote == 0 {
			switch {
			case ch == '$':
				return parsedRuntimeProfileCommand{}, fmt.Errorf("shell expansion is not supported; pass the literal value instead")
			case ch == '`':
				return parsedRuntimeProfileCommand{}, fmt.Errorf("shell syntax is not supported")
			case strings.ContainsRune(shellControlChars, ch):
				return parsedRuntimeProfileCommand{}, fmt.Errorf("shell syntax is not supported")
			case ch == '\\':
				if !hasNext {
					return parsedRuntimeProfileCommand{}, fmt.Errorf("command line ends with an escape character")
				}
				token.WriteRune(next)
				tokenStarted = true
				i++
			case ch == '\'' || ch == '"':
				quote = ch
				tokenStarted = true
			default:
				token.WriteRune(ch)
				tokenStarted = true
			}
			continue
		}

		if ch == quote {
			quote = 0
			tokenStarted = true
			continue
		}
		if quote == '"' && ch == '\\' {
			if !hasNext {
				return parsedRuntimeProfileCommand{}, fmt.Errorf("command line ends with an escape character")
			}
			token.WriteRune(next)
			tokenStarted = true
			i++
			continue
		}
		// Inside single quotes every character is literal; double quotes still
		// reject expansion so the stored argv matches what the user meant.
		if quote != '\'' && (ch == '$' || ch == '`') {
			if ch == '$' {
				return parsedRuntimeProfileCommand{}, fmt.Errorf("shell expansion is not supported; single-quote the literal value to keep it")
			}
			return parsedRuntimeProfileCommand{}, fmt.Errorf("shell syntax is not supported")
		}
		token.WriteRune(ch)
		tokenStarted = true
	}

	if quote != 0 {
		return parsedRuntimeProfileCommand{}, fmt.Errorf("command line has an unclosed quote")
	}
	if tokenStarted {
		tokens = append(tokens, token.String())
	}
	if len(tokens) == 0 || strings.TrimSpace(tokens[0]) == "" {
		return parsedRuntimeProfileCommand{}, fmt.Errorf("command line is empty")
	}
	return parsedRuntimeProfileCommand{commandName: tokens[0], fixedArgs: tokens[1:]}, nil
}
