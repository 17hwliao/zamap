package mediamcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGenerate(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/images/generations" || r.Header.Get("Authorization") != "Bearer secret" {
			t.Error(r.URL, r.Header)
		}
		var in Request
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Model != "image" || in.Prompt != "tree" {
			t.Error(in)
		}
		fmt.Fprint(w, `{"data":[{"b64_json":"YWJj"},{"url":"https://example.com/image.png"}]}`)
	}))
	defer s.Close()
	out, e := (Generator{Endpoint: s.URL + "/v1", APIKey: "secret"}).Generate(context.Background(), Request{Model: "image", Prompt: "tree"})
	if e != nil || len(out) != 2 || out[0].Base64 != "YWJj" {
		t.Fatalf("%+v %v", out, e)
	}
}
