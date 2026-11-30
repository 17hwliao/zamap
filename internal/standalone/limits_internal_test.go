package standalone

import (
	"crypto/sha256"
	"encoding/json"
	"testing"

	"agentmesh/internal/catalog"
)

func TestMaxOutputTokensHonorsConfiguredDefault(t *testing.T) {
	manager := &Manager{}
	manager.current.Store(&Snapshot{
		Models: map[string]ModelView{
			"provider/model": {
				Catalog: catalog.Model{
					PublicID:        "provider/model",
					MaxOutputTokens: catalog.DefaultModelOutputTokens,
				},
			},
		},
	})

	if got := manager.maxOutputTokensForModel("provider/model"); got != catalog.DefaultModelOutputTokens {
		t.Fatalf("max output tokens = %d, want configured %d", got, catalog.DefaultModelOutputTokens)
	}
}

func TestCodexCatalogForAPIKeyUsesClientAllowlist(t *testing.T) {
	plaintext := "agm_restricted_test_key"
	digest := sha256.Sum256([]byte(plaintext))
	manager := &Manager{}
	manager.current.Store(&Snapshot{
		Models: map[string]ModelView{
			"provider/allowed": {
				Catalog: catalog.Model{
					PublicID: "provider/allowed", UpstreamID: "allowed", Tools: true,
				},
			},
			"provider/blocked": {
				Catalog: catalog.Model{
					PublicID: "provider/blocked", UpstreamID: "blocked", Tools: true,
				},
			},
		},
		ModelList: []string{"provider/allowed", "provider/blocked"},
		Keys: []catalog.ClientKey{{
			ID: "key_restricted", Enabled: true, Hash: digest[:],
			ModelAllowlist: []string{"provider/allowed"},
		}},
	})

	raw, err := manager.RenderCodexCatalogJSONForKey("", "provider/blocked", plaintext)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Models []struct {
			Slug string `json:"slug"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Models) != 1 || doc.Models[0].Slug != "provider/allowed" {
		t.Fatalf("restricted catalog = %+v, want only provider/allowed", doc.Models)
	}
}
