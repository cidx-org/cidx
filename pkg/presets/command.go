package presets

import (
	"fmt"
	"strings"
	"unicode"
)

// SplitCommand splits a command into the arguments its container receives, the
// way a POSIX shell reads quotes: single quotes keep their content as it is,
// double quotes keep it in one argument, a backslash keeps the next character.
// Nothing else of a shell is read: no pattern, no pipe, no semicolon.
//
// Quotes are read in the command as written, then each piece outside single
// quotes is expanded like ExpandCommand does. In the other order, an apostrophe
// inside a variable's value would open a quote nobody wrote.
//
// shown is the command with those expansions made, for display.
func SplitCommand(command string, env map[string]string) (args []string, shown string, err error) {
	var word, out strings.Builder
	inWord := false // '' is an argument too, so an empty word is not "no word"
	add := func(text string) {
		word.WriteString(text)
		inWord = true
	}
	end := func() {
		if inWord {
			args = append(args, word.String())
			word.Reset()
			inWord = false
		}
	}
	expand := func(text string) string {
		text = ExpandEnv(expandPlaceholders(text, env))
		out.WriteString(text)
		return text
	}

	rest := command
	for rest != "" {
		special := strings.IndexAny(rest, `'"\`)
		if special < 0 {
			special = len(rest)
		}
		text := expand(rest[:special])
		for text != "" {
			switch space := strings.IndexFunc(text, unicode.IsSpace); space {
			case -1:
				add(text)
				text = ""
			case 0:
				end()
				text = strings.TrimLeftFunc(text, unicode.IsSpace)
			default:
				add(text[:space])
				text = text[space:]
			}
		}
		rest = rest[special:]
		if rest == "" {
			break
		}

		opened := rest
		rest = rest[1:]
		switch opened[0] {
		case '\'':
			n := strings.IndexByte(rest, '\'')
			if n < 0 {
				return nil, "", unclosedQuote(opened)
			}
			add(rest[:n])
			out.WriteString(opened[:n+2])
			rest = rest[n+1:]
		case '"':
			out.WriteByte('"')
			for closed := false; !closed; {
				n := strings.IndexAny(rest, `"\`)
				if n < 0 {
					return nil, "", unclosedQuote(opened)
				}
				add(expand(rest[:n]))
				closed = rest[n] == '"'
				out.WriteByte(rest[n])
				rest = rest[n+1:]
				if closed {
					break
				}
				// Between double quotes a backslash only protects these.
				switch {
				case strings.HasPrefix(rest, "\n"):
					out.WriteByte('\n')
					rest = rest[1:]
				case rest != "" && strings.IndexByte("$`\"\\", rest[0]) >= 0:
					add(rest[:1])
					out.WriteString(rest[:1])
					rest = rest[1:]
				default:
					add(`\`)
				}
			}
		case '\\':
			out.WriteByte('\\')
			if rest == "" {
				add(`\`)
				break
			}
			if rest[0] != '\n' { // backslash-newline continues the line
				add(rest[:1])
			}
			out.WriteString(rest[:1])
			rest = rest[1:]
		}
	}
	end()
	return args, out.String(), nil
}

func unclosedQuote(from string) error {
	return fmt.Errorf("a quote is never closed: %s", from)
}

// ReplacesEntrypoint reports an entrypoint override that names a program. Such
// a container receives its command whole, as one argument; [""] only clears the
// image's entrypoint and leaves the command to be split.
func ReplacesEntrypoint(entrypoint []string) bool {
	return len(entrypoint) > 0 && entrypoint[0] != ""
}

// CommandProblem reports why the command of a container cannot be split into
// arguments, or nil. It is asked before anything starts, and by `cidx validate`.
func CommandProblem(name, command string, entrypoint []string) error {
	if ReplacesEntrypoint(entrypoint) {
		return nil
	}
	if err := quoteProblem(command); err != nil {
		return fmt.Errorf("container %s: command: %w", name, err)
	}
	return nil
}

func quoteProblem(command string) error {
	script, isShell := strings.CutPrefix(strings.TrimSpace(command), shellCommandPrefix)
	if !isShell {
		_, _, err := SplitCommand(command, nil)
		return err
	}
	// `sh -c ` hands over everything between the first and the last quote; what
	// is inside is the shell's to judge. Only an opening quote that never comes
	// back is certain to be wrong.
	script = strings.TrimSpace(script)
	if script != "" && (script[0] == '\'' || script[0] == '"') && !strings.Contains(script[1:], script[:1]) {
		return unclosedQuote(script)
	}
	return nil
}
