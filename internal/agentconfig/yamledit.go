package agentconfig

import (
	"strconv"
	"strings"
)

type yamlDocument struct {
	lines []string
	eol   string
	final bool
}

func parseYAML(raw []byte) yamlDocument {
	text := string(raw)
	eol := "\n"
	if strings.Contains(text, "\r\n") {
		eol = "\r\n"
	}
	final := strings.HasSuffix(text, eol)
	if final {
		text = strings.TrimSuffix(text, eol)
	}
	if text == "" {
		return yamlDocument{eol: eol, final: true}
	}
	return yamlDocument{lines: strings.Split(text, eol), eol: eol, final: final}
}

func (d yamlDocument) bytes() []byte {
	if len(d.lines) == 0 {
		return []byte{}
	}
	text := strings.Join(d.lines, d.eol)
	if d.final {
		text += d.eol
	}
	return []byte(text)
}

func yamlUnquote(raw string) string {
	s := strings.TrimSpace(raw)
	// Strip inline comment when unquoted.
	if len(s) > 0 && s[0] != '"' && s[0] != '\'' {
		if idx := strings.Index(s, " #"); idx >= 0 {
			s = strings.TrimSpace(s[:idx])
		}
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if u, err := strconv.Unquote(s); err == nil {
			return u
		}
		return s[1 : len(s)-1]
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
	}
	return s
}

func yamlFormatScalar(val string) string {
	if val == "" {
		return `""`
	}
	needsQuote := strings.ContainsAny(val, ":#{}[]&*!|>'\"%@`\n\r\t") ||
		strings.HasPrefix(val, " ") || strings.HasSuffix(val, " ") ||
		strings.HasPrefix(val, "-") || strings.HasPrefix(val, "?")
	if !needsQuote {
		lower := strings.ToLower(val)
		if lower == "true" || lower == "false" || lower == "null" || lower == "~" {
			needsQuote = true
		}
	}
	if needsQuote {
		return strconv.Quote(val)
	}
	return val
}

func yamlMatchKey(line string, indent int, key string) (val string, matched bool) {
	trimmed := strings.TrimLeft(line, " ")
	if strings.HasPrefix(trimmed, "#") || trimmed == "" {
		return "", false
	}
	lineIndent := len(line) - len(trimmed)
	if lineIndent != indent {
		return "", false
	}
	if !strings.HasPrefix(trimmed, key) {
		return "", false
	}
	rest := trimmed[len(key):]
	if !strings.HasPrefix(rest, ":") {
		return "", false
	}
	afterColon := rest[1:]
	if len(afterColon) > 0 && afterColon[0] != ' ' && afterColon[0] != '\t' {
		return "", false
	}
	return yamlUnquote(afterColon), true
}

// yamlGetTopLevel reads a top-level scalar key from a YAML document.
func yamlGetTopLevel(raw []byte, key string) string {
	doc := parseYAML(raw)
	for _, line := range doc.lines {
		if v, ok := yamlMatchKey(line, 0, key); ok {
			return v
		}
	}
	return ""
}

// yamlSetTopLevel surgically updates or appends a top-level key while
// preserving comments, ordering, and unrelated sections.
func yamlSetTopLevel(raw []byte, key, value string) []byte {
	doc := parseYAML(raw)
	formatted := key + ": " + yamlFormatScalar(value)
	for i, line := range doc.lines {
		if _, ok := yamlMatchKey(line, 0, key); ok {
			doc.lines[i] = formatted
			return doc.bytes()
		}
	}
	doc.lines = append(doc.lines, formatted)
	return doc.bytes()
}

// yamlGetNested reads a key under a top-level mapping section (e.g. "provider" -> "base_url").
func yamlGetNested(raw []byte, section, key string) string {
	doc := parseYAML(raw)
	inSection := false
	childIndent := -1
	for _, line := range doc.lines {
		trimmed := strings.TrimLeft(line, " ")
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(trimmed)
		if !inSection {
			if _, ok := yamlMatchKey(line, 0, section); ok {
				inSection = true
			}
			continue
		}
		if indent == 0 {
			break
		}
		if childIndent < 0 {
			childIndent = indent
		}
		if v, ok := yamlMatchKey(line, childIndent, key); ok {
			return v
		}
	}
	return ""
}

// yamlSetNested surgically updates or inserts a key inside a top-level YAML mapping section.
func yamlSetNested(raw []byte, section, key, value string) []byte {
	doc := parseYAML(raw)
	sectionIdx := -1
	endIdx := len(doc.lines)
	childIndent := 2
	foundChildIndent := false

	for i, line := range doc.lines {
		trimmed := strings.TrimLeft(line, " ")
		if sectionIdx < 0 {
			if _, ok := yamlMatchKey(line, 0, section); ok {
				sectionIdx = i
			}
			continue
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(trimmed)
		if indent == 0 {
			endIdx = i
			break
		}
		if !foundChildIndent {
			childIndent = indent
			foundChildIndent = true
		}
		if _, ok := yamlMatchKey(line, childIndent, key); ok {
			doc.lines[i] = strings.Repeat(" ", childIndent) + key + ": " + yamlFormatScalar(value)
			return doc.bytes()
		}
	}

	entry := strings.Repeat(" ", childIndent) + key + ": " + yamlFormatScalar(value)
	if sectionIdx < 0 {
		if len(doc.lines) > 0 && strings.TrimSpace(doc.lines[len(doc.lines)-1]) != "" {
			doc.lines = append(doc.lines, "")
		}
		doc.lines = append(doc.lines, section+":", entry)
		return doc.bytes()
	}

	insertAt := endIdx
	for insertAt > sectionIdx+1 && strings.TrimSpace(doc.lines[insertAt-1]) == "" {
		insertAt--
	}
	doc.lines = append(doc.lines[:insertAt], append([]string{entry}, doc.lines[insertAt:]...)...)
	return doc.bytes()
}
