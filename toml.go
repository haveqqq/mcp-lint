package main

import (
	"fmt"
	"strconv"
	"strings"
)

// parseTOML implements the subset of TOML that MCP client configs use:
// [tables], [[arrays of tables]] (syntax only), dotted/quoted keys,
// basic and literal strings, integer/float/bool values, string arrays and
// single-line inline tables. It is not a full TOML implementation; anything
// outside the subset degrades to a parse error instead of a wrong value.
func parseTOML(data []byte) (map[string]any, error) {
	root := map[string]any{}
	current := root
	text := strings.ReplaceAll(string(data), "\r\n", "\n")

	for i, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(stripTOMLComment(raw))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[[") {
			if !strings.HasSuffix(line, "]]") {
				return nil, fmt.Errorf("line %d: unterminated array-of-tables header", i+1)
			}
			if _, err := splitTOMLKeyPath(line[2 : len(line)-2]); err != nil {
				return nil, fmt.Errorf("line %d: %v", i+1, err)
			}
			// ponytail: arrays of tables are not modelled; detach so their keys
			// cannot pollute a real table. Revisit only if a client uses them for MCP.
			current = map[string]any{}
			continue
		}
		if strings.HasPrefix(line, "[") {
			if !strings.HasSuffix(line, "]") {
				return nil, fmt.Errorf("line %d: unterminated table header", i+1)
			}
			keys, err := splitTOMLKeyPath(line[1 : len(line)-1])
			if err != nil {
				return nil, fmt.Errorf("line %d: %v", i+1, err)
			}
			current = ensurePath(root, keys)
			continue
		}
		key, value, err := splitTOMLAssignment(line)
		if err != nil {
			return nil, fmt.Errorf("line %d: %v", i+1, err)
		}
		keys, err := splitTOMLKeyPath(key)
		if err != nil {
			return nil, fmt.Errorf("line %d: %v", i+1, err)
		}
		parsed, err := parseTOMLValue(value)
		if err != nil {
			return nil, fmt.Errorf("line %d: %v", i+1, err)
		}
		parent := ensurePath(current, keys[:len(keys)-1])
		parent[keys[len(keys)-1]] = parsed
	}
	return root, nil
}

func stripTOMLComment(line string) string {
	var quote rune
	escaped := false
	for i, r := range line {
		if quote != 0 {
			if quote == '"' {
				switch {
				case escaped:
					escaped = false
				case r == '\\':
					escaped = true
				case r == '"':
					quote = 0
				}
			} else if r == '\'' {
				quote = 0
			}
			continue
		}
		if r == '"' || r == '\'' {
			quote = r
			continue
		}
		if r == '#' {
			return line[:i]
		}
	}
	return line
}

// splitTOMLKeyPath splits a dotted key path, honouring quoted segments.
func splitTOMLKeyPath(s string) ([]string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, fmt.Errorf("empty key")
	}
	var parts []string
	var buf strings.Builder
	var quote rune
	for _, r := range s {
		if quote != 0 {
			if r == quote {
				quote = 0
			}
			buf.WriteRune(r)
			continue
		}
		switch r {
		case '"', '\'':
			quote = r
			buf.WriteRune(r)
		case '.', ' ', '\t':
			part := strings.TrimSpace(buf.String())
			buf.Reset()
			if part != "" {
				parts = append(parts, unquoteTOMLKey(part))
			}
		default:
			buf.WriteRune(r)
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("unterminated quoted key %q", s)
	}
	if part := strings.TrimSpace(buf.String()); part != "" {
		parts = append(parts, unquoteTOMLKey(part))
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("empty key %q", s)
	}
	return parts, nil
}

func unquoteTOMLKey(k string) string {
	if len(k) >= 2 && (k[0] == '"' || k[0] == '\'') {
		inner := k[1 : len(k)-1]
		if k[0] == '"' {
			inner = strings.ReplaceAll(strings.ReplaceAll(inner, `\\`, `\`), `\"`, `"`)
		}
		return inner
	}
	return k
}

func splitTOMLAssignment(line string) (string, string, error) {
	var quote rune
	escaped := false
	for i, r := range line {
		if quote != 0 {
			if quote == '"' {
				switch {
				case escaped:
					escaped = false
				case r == '\\':
					escaped = true
				case r == '"':
					quote = 0
				}
			} else if r == '\'' {
				quote = 0
			}
			continue
		}
		if r == '"' || r == '\'' {
			quote = r
			continue
		}
		if r == '=' {
			key := strings.TrimSpace(line[:i])
			if key == "" {
				return "", "", fmt.Errorf("missing key before =")
			}
			return key, strings.TrimSpace(line[i+1:]), nil
		}
	}
	return "", "", fmt.Errorf("expected key = value, got %q", line)
}

func parseTOMLValue(s string) (any, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, fmt.Errorf("empty value")
	}
	switch s[0] {
	case '"':
		end := findStringEnd(s, '"', true)
		if end < 0 {
			return nil, fmt.Errorf("unterminated string")
		}
		if v, err := strconv.Unquote(s[:end+1]); err == nil {
			return v, nil
		}
		return unescapeBasic(s[1:end]), nil
	case '\'':
		end := findStringEnd(s, '\'', false)
		if end < 0 {
			return nil, fmt.Errorf("unterminated literal string")
		}
		return s[1:end], nil
	case '[':
		return parseTOMLArray(s)
	case '{':
		return parseTOMLInlineTable(s)
	}
	if s == "true" {
		return true, nil
	}
	if s == "false" {
		return false, nil
	}
	if v, err := strconv.ParseInt(s, 10, 64); err == nil {
		return v, nil
	}
	if v, err := strconv.ParseFloat(s, 64); err == nil {
		return v, nil
	}
	return nil, fmt.Errorf("unsupported value %q", s)
}

// findStringEnd returns the index of the closing quote of s[0], or -1.
func findStringEnd(s string, quote byte, escape bool) int {
	for i := 1; i < len(s); i++ {
		if escape && s[i] == '\\' {
			i++
			continue
		}
		if s[i] == quote {
			return i
		}
	}
	return -1
}

func unescapeBasic(s string) string {
	replacer := strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\n`, "\n", `\t`, "\t", `\r`, "\r")
	return replacer.Replace(s)
}

func parseTOMLArray(s string) ([]string, error) {
	end := findArrayEnd(s)
	if end < 0 {
		return nil, fmt.Errorf("unterminated array")
	}
	body := strings.TrimSpace(s[1:end])
	if body == "" {
		return []string{}, nil
	}
	items, err := splitTopLevel(body, ',')
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		v, err := parseTOMLValue(item)
		if err != nil {
			return nil, err
		}
		str, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("non-string array element %v", v)
		}
		out = append(out, str)
	}
	return out, nil
}

func parseTOMLInlineTable(s string) (map[string]any, error) {
	end := findInlineTableEnd(s)
	if end < 0 {
		return nil, fmt.Errorf("unterminated inline table")
	}
	body := strings.TrimSpace(s[1:end])
	out := map[string]any{}
	if body == "" {
		return out, nil
	}
	pairs, err := splitTopLevel(body, ',')
	if err != nil {
		return nil, err
	}
	for _, pair := range pairs {
		key, value, err := splitTOMLAssignment(pair)
		if err != nil {
			return nil, err
		}
		parsed, err := parseTOMLValue(value)
		if err != nil {
			return nil, err
		}
		out[unquoteTOMLKey(strings.TrimSpace(key))] = parsed
	}
	return out, nil
}

// splitTopLevel splits on sep outside strings and brackets.
func splitTopLevel(s string, sep byte) ([]string, error) {
	var out []string
	var buf strings.Builder
	var quote byte
	escaped := false
	depth := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			buf.WriteByte(c)
			if quote == '"' {
				switch {
				case escaped:
					escaped = false
				case c == '\\':
					escaped = true
				case c == '"':
					quote = 0
				}
			} else if c == '\'' {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
			buf.WriteByte(c)
		case '[', '{':
			depth++
			buf.WriteByte(c)
		case ']', '}':
			depth--
			buf.WriteByte(c)
		default:
			if c == sep && depth == 0 {
				out = append(out, strings.TrimSpace(buf.String()))
				buf.Reset()
				continue
			}
			buf.WriteByte(c)
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("unterminated string")
	}
	if depth != 0 {
		return nil, fmt.Errorf("unbalanced brackets")
	}
	if tail := strings.TrimSpace(buf.String()); tail != "" {
		out = append(out, tail)
	}
	return out, nil
}

func findArrayEnd(s string) int {
	depth := 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func findInlineTableEnd(s string) int {
	depth := 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// ensurePath creates/returns the nested map at keys.
func ensurePath(root map[string]any, keys []string) map[string]any {
	cur := root
	for _, k := range keys {
		next, ok := cur[k].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[k] = next
		}
		cur = next
	}
	return cur
}
