package agentconfig

import (
	"strconv"
	"strings"
)

type envDocument struct {
	lines []string
	eol   string
	final bool
}

func parseEnv(raw []byte) envDocument {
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
		return envDocument{eol: eol, final: true}
	}
	return envDocument{lines: strings.Split(text, eol), eol: eol, final: final}
}

func (d envDocument) bytes() []byte {
	if len(d.lines) == 0 {
		return []byte{}
	}
	text := strings.Join(d.lines, d.eol)
	if d.final {
		text += d.eol
	}
	return []byte(text)
}

func parseEnvLine(line string) (prefix, key, val string, ok bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return "", "", "", false
	}
	work := trimmed
	if strings.HasPrefix(work, "export ") {
		prefix = "export "
		work = strings.TrimSpace(strings.TrimPrefix(work, "export "))
	}
	eq := strings.IndexByte(work, '=')
	if eq <= 0 {
		return "", "", "", false
	}
	key = strings.TrimSpace(work[:eq])
	rawVal := strings.TrimSpace(work[eq+1:])
	if len(rawVal) >= 2 && rawVal[0] == '"' && rawVal[len(rawVal)-1] == '"' {
		if u, err := strconv.Unquote(rawVal); err == nil {
			val = u
		} else {
			val = rawVal[1 : len(rawVal)-1]
		}
	} else if len(rawVal) >= 2 && rawVal[0] == '\'' && rawVal[len(rawVal)-1] == '\'' {
		val = rawVal[1 : len(rawVal)-1]
	} else {
		val = rawVal
	}
	return prefix, key, val, true
}

func formatEnvValue(val string) string {
	if val == "" || strings.ContainsAny(val, " \t#\"'\n\r") {
		return strconv.Quote(val)
	}
	return val
}

func envGet(raw []byte, key string) string {
	doc := parseEnv(raw)
	for _, line := range doc.lines {
		_, k, v, ok := parseEnvLine(line)
		if ok && k == key {
			return v
		}
	}
	return ""
}

func envSet(raw []byte, key, value string) []byte {
	doc := parseEnv(raw)
	for i, line := range doc.lines {
		prefix, k, _, ok := parseEnvLine(line)
		if ok && k == key {
			doc.lines[i] = prefix + key + "=" + formatEnvValue(value)
			return doc.bytes()
		}
	}
	doc.lines = append(doc.lines, key+"="+formatEnvValue(value))
	return doc.bytes()
}

func envDelete(raw []byte, key string) []byte {
	doc := parseEnv(raw)
	out := make([]string, 0, len(doc.lines))
	for _, line := range doc.lines {
		_, k, _, ok := parseEnvLine(line)
		if ok && k == key {
			continue
		}
		out = append(out, line)
	}
	doc.lines = out
	return doc.bytes()
}
