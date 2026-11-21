package agentconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func prepareJSON(raw []byte) ([]byte, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return []byte("{\n}\n"), nil
	}
	if hasJSONComments(raw) {
		return nil, ErrJSONComments
	}
	var probe any
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, errors.New("agentconfig_invalid_json")
	}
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
	out, err := sjson.SetBytes(prepared, escapedPath, value)
	if err != nil {
		return nil, err
	}
	if !bytes.HasSuffix(out, []byte("\n")) {
		out = append(out, '\n')
	}
	return out, nil
}

func jsonAppendString(raw []byte, path, value string) ([]byte, error) {
	prepared, err := prepareJSON(raw)
	if err != nil {
		return nil, err
	}
	result := gjson.GetBytes(prepared, path)
	if result.IsArray() {
		for _, item := range result.Array() {
			if item.String() == value {
				return prepared, nil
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
	return jsonSet(prepared, path, list)
}

func jsonGet(raw []byte, path string) string {
	if len(raw) == 0 {
		return ""
	}
	return gjson.GetBytes(raw, path).String()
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
// of string literals. JSONC is common for OpenCode, but silently stripping its
// comments would rewrite the user's file.
func hasJSONComments(raw []byte) bool {
	inString, escaped := false, false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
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
		if c == '/' && i+1 < len(raw) && (raw[i+1] == '/' || raw[i+1] == '*') {
			return true
		}
	}
	return false
}
