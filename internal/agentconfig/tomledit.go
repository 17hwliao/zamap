package agentconfig

import (
	"regexp"
	"strconv"
	"strings"
)

type tomlDocument struct {
	lines []string
	eol   string
	final bool
}

func parseTOML(raw []byte) tomlDocument {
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
		return tomlDocument{eol: eol, final: true}
	}
	return tomlDocument{lines: strings.Split(text, eol), eol: eol, final: final}
}

func (d tomlDocument) bytes() []byte {
	if len(d.lines) == 0 {
		return []byte{}
	}
	text := strings.Join(d.lines, d.eol)
	if d.final {
		text += d.eol
	}
	return []byte(text)
}

var sectionPattern = regexp.MustCompile(`^\s*\[\[?((?:"(?:\\.|[^"\\])*"|'[^']*'|[^\]])+)\]\]?\s*(#.*)?$`)

func (d *tomlDocument) sectionRange(name string) (start, end int) {
	start = -1
	for index, line := range d.lines {
		match := sectionPattern.FindStringSubmatch(line)
		if match == nil {
			if start >= 0 {
				continue
			}
			continue
		}
		if start >= 0 {
			return start, index
		}
		if strings.TrimSpace(match[1]) == name {
			start = index
		}
	}
	if start >= 0 {
		return start, len(d.lines)
	}
	return -1, -1
}

func assignmentLine(line, key, value string) (string, bool) {
	trimmed := strings.TrimLeft(line, " \t")
	if !strings.HasPrefix(trimmed, key) {
		return "", false
	}
	rest := strings.TrimSpace(strings.TrimPrefix(trimmed, key))
	if !strings.HasPrefix(rest, "=") {
		return "", false
	}
	indent := line[:len(line)-len(trimmed)]
	return indent + key + " = " + strconv.Quote(value), true
}

func tomlSetTopLevel(raw []byte, key, value string) []byte {
	doc := parseTOML(raw)
	if len(doc.lines) == 0 {
		return []byte(key + " = " + strconv.Quote(value) + "\n")
	}
	firstSection := len(doc.lines)
	for index, line := range doc.lines {
		if sectionPattern.MatchString(line) {
			firstSection = index
			break
		}
	}
	for index := 0; index < firstSection; index++ {
		if updated, ok := assignmentLine(doc.lines[index], key, value); ok {
			doc.lines[index] = updated
			return doc.bytes()
		}
	}
	line := key + " = " + strconv.Quote(value)
	if firstSection >= len(doc.lines) {
		doc.lines = append(doc.lines, line)
		return doc.bytes()
	}
	insertAt := firstSection
	for insertAt > 0 && strings.TrimSpace(doc.lines[insertAt-1]) == "" {
		insertAt--
	}
	if insertAt == 0 {
		doc.lines = append([]string{line}, doc.lines...)
	} else {
		doc.lines = append(doc.lines[:insertAt], append([]string{line}, doc.lines[insertAt:]...)...)
	}
	return doc.bytes()
}

func tomlSetSection(raw []byte, section, key, value string) []byte {
	doc := parseTOML(raw)
	start, end := doc.sectionRange(section)
	if start < 0 {
		if len(doc.lines) > 0 && strings.TrimSpace(doc.lines[len(doc.lines)-1]) != "" {
			doc.lines = append(doc.lines, "")
		}
		doc.lines = append(doc.lines, "["+section+"]", key+" = "+strconv.Quote(value))
		doc.final = true
		return doc.bytes()
	}
	for index := start + 1; index < end; index++ {
		if updated, ok := assignmentLine(doc.lines[index], key, value); ok {
			doc.lines[index] = updated
			return doc.bytes()
		}
	}
	insertAt := end
	for insertAt > start+1 && strings.TrimSpace(doc.lines[insertAt-1]) == "" {
		insertAt--
	}
	doc.lines = append(doc.lines[:insertAt], append([]string{key + " = " + strconv.Quote(value)}, doc.lines[insertAt:]...)...)
	return doc.bytes()
}

func tomlDeleteSectionKey(raw []byte, section, key string) []byte {
	doc := parseTOML(raw)
	start, end := doc.sectionRange(section)
	if start < 0 {
		return raw
	}
	for index := start + 1; index < end; index++ {
		if _, ok := assignmentLine(doc.lines[index], key, ""); ok {
			doc.lines = append(doc.lines[:index], doc.lines[index+1:]...)
			return doc.bytes()
		}
	}
	return raw
}

func tomlGetTopLevel(raw []byte, key string) string {
	doc := parseTOML(raw)
	for _, line := range doc.lines {
		if sectionPattern.MatchString(line) {
			break
		}
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, key) {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(trimmed, key))
		if !strings.HasPrefix(rest, "=") {
			continue
		}
		return tomlValue(strings.TrimSpace(strings.TrimPrefix(rest, "=")))
	}
	return ""
}

func tomlGetSection(raw []byte, section, key string) string {
	doc := parseTOML(raw)
	start, end := doc.sectionRange(section)
	if start < 0 {
		return ""
	}
	for index := start + 1; index < end; index++ {
		trimmed := strings.TrimSpace(doc.lines[index])
		if !strings.HasPrefix(trimmed, key) {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(trimmed, key))
		if !strings.HasPrefix(rest, "=") {
			continue
		}
		return tomlValue(strings.TrimSpace(strings.TrimPrefix(rest, "=")))
	}
	return ""
}

func tomlValue(raw string) string {
	if index := strings.Index(raw, " #"); index >= 0 {
		raw = strings.TrimSpace(raw[:index])
	}
	if value, err := strconv.Unquote(raw); err == nil {
		return value
	}
	return strings.Trim(raw, `"'`)
}
