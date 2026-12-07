package retention

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
)

// Patterns for repositories and tags work like the glob patterns of
// docker-cleanup (picomatch with dot: true):
//
//	*        any characters except '/'
//	**       any characters including '/' (a whole segment: "a/**" matches
//	         "a/b/c" and "a")
//	?        one character except '/'
//	[abc]    one of the characters, [a-z] a range, [!a] or [^a] negated
//	{a,b}    one of the alternatives (which may contain patterns)
//	\x       the character x
//
// Patterns match the whole name and are case sensitive.

var (
	globMu    sync.Mutex
	globCache = map[string]*regexp.Regexp{}
)

// MatchesAnyPattern reports whether value matches one of the patterns. An
// invalid pattern matches nothing.
func MatchesAnyPattern(value string, patterns []string) bool {
	for _, p := range patterns {
		re, err := compileGlob(p)
		if err == nil && re.MatchString(value) {
			return true
		}
	}
	return false
}

// CheckPattern returns an error if p is not a valid pattern.
func CheckPattern(p string) error {
	if strings.TrimSpace(p) == "" {
		return fmt.Errorf("empty pattern")
	}
	_, err := compileGlob(p)
	return err
}

func compileGlob(p string) (*regexp.Regexp, error) {
	globMu.Lock()
	defer globMu.Unlock()
	if re, ok := globCache[p]; ok {
		return re, nil
	}
	src, err := globToRegexp(p)
	if err != nil {
		return nil, err
	}
	re, err := regexp.Compile("^(?:" + src + ")$")
	if err != nil {
		return nil, fmt.Errorf("pattern %q: %w", p, err)
	}
	if len(globCache) < 1000 {
		globCache[p] = re
	}
	return re, nil
}

func globToRegexp(p string) (string, error) {
	var b strings.Builder
	depth := 0 // open braces
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch c {
		case '\\':
			if i+1 >= len(p) {
				return "", fmt.Errorf("pattern %q ends with a backslash", p)
			}
			i++
			b.WriteString(regexp.QuoteMeta(string(p[i])))
		case '/':
			if p[i:] == "/**" {
				// "a/**" matches "a" and everything below it.
				b.WriteString(`(?:/.*)?`)
				i = len(p)
				continue
			}
			b.WriteByte('/')
		case '*':
			if i+1 < len(p) && p[i+1] == '*' {
				segStart := i == 0 || p[i-1] == '/'
				segEnd := i+2 == len(p) || p[i+2] == '/'
				switch {
				case segStart && segEnd && i+2 < len(p):
					// "**/": zero or more whole segments.
					b.WriteString(`(?:.*/)?`)
					i += 2
				case segStart && segEnd:
					b.WriteString(`.*`)
					i++
				default:
					b.WriteString(`[^/]*`)
					i++
				}
				continue
			}
			b.WriteString(`[^/]*`)
		case '?':
			b.WriteString(`[^/]`)
		case '[':
			j := i + 1
			if j < len(p) && (p[j] == '!' || p[j] == '^') {
				j++
			}
			if j < len(p) && p[j] == ']' {
				j++
			}
			for j < len(p) && p[j] != ']' {
				j++
			}
			if j >= len(p) {
				b.WriteString(regexp.QuoteMeta("["))
				continue
			}
			class := p[i+1 : j]
			neg := false
			if class != "" && (class[0] == '!' || class[0] == '^') {
				neg, class = true, class[1:]
			}
			b.WriteByte('[')
			if neg {
				b.WriteString("^/")
			}
			for k := 0; k < len(class); k++ {
				ch := class[k]
				if ch == '\\' || ch == '[' || ch == ']' || ch == '^' {
					b.WriteByte('\\')
				}
				b.WriteByte(ch)
			}
			b.WriteByte(']')
			i = j
		case '{':
			depth++
			b.WriteString("(?:")
		case '}':
			if depth == 0 {
				b.WriteString(regexp.QuoteMeta("}"))
				continue
			}
			depth--
			b.WriteByte(')')
		case ',':
			if depth > 0 {
				b.WriteByte('|')
			} else {
				b.WriteByte(',')
			}
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	if depth != 0 {
		return "", fmt.Errorf("pattern %q has an unclosed {", p)
	}
	return b.String(), nil
}
