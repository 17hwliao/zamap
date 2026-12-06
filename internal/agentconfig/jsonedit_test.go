package agentconfig

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestJSONESetPreservesJSONCComments(t *testing.T) {
	raw := []byte(`{
  // user head comment
  "model": "old/model",
  /* block comment */
  "theme": "dark", // inline theme
  "provider": {
    "agentmesh": {
      "options": {"baseURL": "http://old"} // provider comment
    }
  },
}
`)
	out, err := jsonSet(raw, "model", "new/model")
	if err != nil {
		t.Fatalf("jsonSet: %v", err)
	}
	for _, want := range []string{"// user head comment", "/* block comment */", "// inline theme", "// provider comment"} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("comment %q lost:\n%s", want, out)
		}
	}
	blanked, _, err := decodeJSONC(out)
	if err != nil {
		t.Fatalf("decodeJSONC: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(blanked, &doc); err != nil {
		t.Fatalf("edited JSONC is not valid JSON: %v\n%s", err, out)
	}
	if doc["model"] != "new/model" {
		t.Fatalf("model = %v", doc["model"])
	}
}

func TestJSONAppendStringPreservesJSONCComments(t *testing.T) {
	raw := []byte(`{
  // providers
  "enabled_providers": ["existing"], // list
  "model": "m"
}
`)
	out, err := jsonAppendString(raw, "enabled_providers", "agentmesh")
	if err != nil {
		t.Fatalf("jsonAppendString: %v", err)
	}
	if !strings.Contains(string(out), "// providers") || !strings.Contains(string(out), "// list") {
		t.Fatalf("comments lost:\n%s", out)
	}
	if got := jsonGet(out, "enabled_providers.#"); got != "2" {
		t.Fatalf("array length = %q\n%s", got, out)
	}
}

func TestJSONGetReadsJSONC(t *testing.T) {
	raw := []byte(`{
  // comment
  "model": "provider/model"
}`)
	if got := jsonGet(raw, "model"); got != "provider/model" {
		t.Fatalf("jsonGet = %q", got)
	}
}

func TestJSONCEditAcceptsTrailingComma(t *testing.T) {
	raw := []byte("{\n  \"a\": 1,\n}\n")
	out, err := jsonSet(raw, "b", 2)
	if err != nil {
		t.Fatalf("jsonSet: %v", err)
	}
	blanked, _, err := decodeJSONC(out)
	if err != nil {
		t.Fatalf("decodeJSONC: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(blanked, &doc); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if doc["a"] != float64(1) || doc["b"] != float64(2) {
		t.Fatalf("doc = %#v", doc)
	}
}
