package agentconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type jsoncToken struct {
	offset int
	text   string
}

func prepareJSON(raw []byte) ([]byte, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return []byte("{\n}\n"), nil
	}
	blanked, _, err := decodeJSONC(raw)
	if err != nil {
		return nil, err
	}
	var probe any
	if err := json.Unmarshal(blanked, &probe); err != nil {
		return nil, errors.New("agentconfig_invalid_json")
	}
	// Keep the original document: jsonSetEscaped extracts and restores JSONC
	// comments around each surgical edit.
	return raw, nil
}

func jsonSet(raw []byte, path string, value any) ([]byte, error) {
	return jsonSetEscaped(raw, path, value)
}

// jsonSetEscaped expects the caller to have escaped individual path
// components. It is used for model IDs, whose dots are not path separators.
func jsonSetEscaped(raw []byte, escapedPath string, value any) ([]byte, error) {
	prepared, err := prepareJSON(raw)
	if err != nil {
		return nil, err
	}
	blanked, tokens, err := decodeJSONC(prepared)
	if err != nil {
		return nil, err
	}
	out, err := sjson.SetBytes(blanked, escapedPath, value)
	if err != nil {
		return nil, err
	}
	out = restoreJSONCTokens(blanked, out, tokens)
	if !bytes.HasSuffix(out, []byte("\n")) {
		out = append(out, '\n')
	}
	return out, nil
}

func jsonAppendString(raw []byte, path, value string) ([]byte, error) {
	blanked, _, err := decodeJSONC(raw)
	if err != nil {
		return nil, err
	}
	result := gjson.GetBytes(blanked, path)
	if result.IsArray() {
		for _, item := range result.Array() {
			if item.String() == value {
				return raw, nil
			}
		}
	}
	var list []string
	if result.IsArray() {
		for _, item := range result.Array() {
			list = append(list, item.String())
		}
	}
	list = append(list, value)
	return jsonSet(raw, path, list)
}

func jsonGet(raw []byte, path string) string {
	if len(raw) == 0 {
		return ""
	}
	blanked, _, err := decodeJSONC(raw)
	if err != nil {
		return ""
	}
	return gjson.GetBytes(blanked, path).String()
}

// escapeJSONPath escapes one path component. Callers must not pass a complete
// dotted path, because escaping would turn the dots into literal characters.
func escapeJSONPath(path string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `.`, `\.`, `*`, `\*`, `?`, `\?`)
	return replacer.Replace(path)
}

// prettyJSON normalizes whitespace after a surgical edit. Key order, values and
// JSON semantics are preserved; an already two-space formatted file stays
// byte-identical outside the edited members.
func prettyJSON(raw []byte) []byte {
	indent := detectIndent(raw)
	var buf bytes.Buffer
	if err := json.Indent(&buf, raw, "", indent); err != nil {
		return raw
	}
	out := buf.Bytes()
	if !bytes.HasSuffix(out, []byte("\n")) {
		out = append(out, '\n')
	}
	return out
}

func detectIndent(raw []byte) string {
	for index := 0; index < len(raw); index++ {
		if raw[index] != '\n' {
			continue
		}
		cursor := index + 1
		for cursor < len(raw) && (raw[cursor] == ' ' || raw[cursor] == '\t') {
			cursor++
		}
		if cursor > index+1 && cursor < len(raw) && raw[cursor] == '"' {
			return string(raw[index+1 : cursor])
		}
	}
	return "  "
}

// hasJSONComments reports whether a document contains // or /* comments outside
// of string literals. JSONC is common for OpenCode.
func hasJSONComments(raw []byte) bool {
	_, tokens, err := decodeJSONC(raw)
	return err == nil && len(tokens) > 0
}

// decodeJSONC returns a same-length JSON document with comments and trailing
// commas replaced by spaces, plus the original text at each position so an
// edit can restore comments without rewriting unrelated bytes.
func decodeJSONC(raw []byte) ([]byte, []jsoncToken, error) {
	out := append([]byte(nil), raw...)
	tokens := make([]jsoncToken, 0)
	inString, escaped := false, false
	for i := 0; i < len(out); i++ {
		c := out[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			continue
		}
		if c == '/' && i+1 < len(out) && out[i+1] == '/' {
			start := i
			end := i + 2
			for end < len(out) && out[end] != '\n' {
				end++
			}
			tokens = append(tokens, jsoncToken{offset: start, text: string(raw[start:end])})
			for k := start; k < end; k++ {
				if out[k] != '\r' {
					out[k] = ' '
				}
			}
			i = end - 1
			continue
		}
		if c == '/' && i+1 < len(out) && out[i+1] == '*' {
			start := i
			end := i + 2
			closed := false
			for end+1 < len(out) {
				if out[end] == '*' && out[end+1] == '/' {
					end += 2
					closed = true
					break
				}
				end++
			}
			if !closed {
				return nil, nil, errors.New("agentconfig_invalid_json")
			}
			tokens = append(tokens, jsoncToken{offset: start, text: string(raw[start:end])})
			for k := start; k < end; k++ {
				switch out[k] {
				case '\n', '\r', '\t':
				default:
					out[k] = ' '
				}
			}
			i = end - 1
			continue
		}
		if c == ',' {
			next := i + 1
			for next < len(out) && (out[next] == ' ' || out[next] == '\t' || out[next] == '\r' || out[next] == '\n') {
				next++
			}
			if next < len(out) && (out[next] == '}' || out[next] == ']') {
				out[i] = ' '
			}
		}
	}
	if inString {
		return nil, nil, errors.New("agentconfig_invalid_json")
	}
	return out, tokens, nil
}

func restoreJSONCTokens(before, after []byte, tokens []jsoncToken) []byte {
	if len(tokens) == 0 {
		return after
	}
	prefix := 0
	for prefix < len(before) && prefix < len(after) && before[prefix] == after[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(before)-prefix && suffix < len(after)-prefix &&
		before[len(before)-1-suffix] == after[len(after)-1-suffix] {
		suffix++
	}
	oldEnd := len(before) - suffix
	delta := (len(after) - suffix) - oldEnd
	var out bytes.Buffer
	last := 0
	for _, token := range tokens {
		offset := token.offset
		if offset >= oldEnd {
			offset += delta
		} else if offset >= prefix {
			// The token was inside the replaced value; do not duplicate it.
			continue
		}
		if offset < last || offset > len(after) {
			continue
		}
		out.Write(after[last:offset])
		out.WriteString(token.text)
		end := offset + len(token.text)
		if end <= len(after) && isBlankSlice(after[offset:end]) {
			last = end
		} else {
			last = offset
		}
	}
	out.Write(after[last:])
	return out.Bytes()
}

func isBlankSlice(b []byte) bool {
	for _, c := range b {
		if c != ' ' && c != '\t' && c != '\r' && c != '\n' {
			return false
		}
	}
	return true
}
