package workbuddy

import (
	"agentmesh/internal/provider"
	"context"
	"io"
	"strings"
	"testing"
)

func TestAnthropicCacheWritesReachUsage(t *testing.T) {
	body := strings.Join([]string{`event: message_start`, `data: {"type":"message_start","message":{"usage":{"input_tokens":10,"output_tokens":3,"cache_read_input_tokens":4,"cache_creation_input_tokens":2}}}`, "", `event: message_stop`, `data: {"type":"message_stop"}`, "", ""}, "\n")
	var got *provider.Usage
	e := (&Adapter{}).consumeAnthropicSSE(context.Background(), io.NopCloser(strings.NewReader(body)), provider.ChatRequest{}, func(c provider.Chunk) error {
		if c.Usage != nil {
			got = c.Usage
		}
		return nil
	})
	if e != nil || got == nil || got.InputTokens != 16 || got.CachedInputTokens != 4 || got.CacheWriteInputTokens != 2 {
		t.Fatalf("%+v %v", got, e)
	}
}
