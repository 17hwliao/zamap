package privacy

import (
	"strings"
	"testing"
)

func TestRestoreStreamAcrossEveryMarkerSplit(t *testing.T) {
	placeholders, err := NewPlaceholders()
	if err != nil {
		t.Fatal(err)
	}
	defer placeholders.Clear()
	original := "contact alice@example.com before continuing"
	start := strings.Index(original, "alice@example.com")
	masked, err := placeholders.Mask(original, []Span{{Start: start, End: start + len("alice@example.com")}})
	if err != nil {
		t.Fatal(err)
	}
	markerStart := strings.Index(masked, markerPrefix)
	markerEnd := strings.Index(masked[markerStart:], "}}") + markerStart + 2
	for split := markerStart + 1; split < markerEnd; split++ {
		first, tail, err := placeholders.RestoreStream(masked[:split])
		if err != nil {
			t.Fatalf("split %d first: %v", split, err)
		}
		second, tail2, err := placeholders.RestoreStream(tail + masked[split:])
		if err != nil {
			t.Fatalf("split %d second: %v", split, err)
		}
		if tail2 != "" {
			t.Fatalf("split %d left unexpected tail %q", split, tail2)
		}
		if got := first + second; got != original {
			t.Fatalf("split %d restored %q, want %q", split, got, original)
		}
	}
}

func TestRestoreStreamHoldsPrefixAndCompleteMarkerDoesNotStall(t *testing.T) {
	placeholders, err := NewPlaceholders()
	if err != nil {
		t.Fatal(err)
	}
	defer placeholders.Clear()
	out, tail, err := placeholders.RestoreStream("hello {{AGM_PR")
	if err != nil || out != "hello " || tail != "{{AGM_PR" {
		t.Fatalf("partial prefix = %q, %q, %v", out, tail, err)
	}
	original := "alice@example.com"
	masked, err := placeholders.Mask(original, []Span{{Start: 0, End: len(original)}})
	if err != nil {
		t.Fatal(err)
	}
	out, tail, err = placeholders.RestoreStream("value=" + masked + " done")
	if err != nil || tail != "" || out != "value="+original+" done" {
		t.Fatalf("complete marker = %q, %q, %v", out, tail, err)
	}
}

func TestRestoreStreamLeavesInvalidMarkerForFinalization(t *testing.T) {
	placeholders, err := NewPlaceholders()
	if err != nil {
		t.Fatal(err)
	}
	defer placeholders.Clear()
	input := "literal {{AGM_PRIV_not-a-marker"
	out, tail, err := placeholders.RestoreStream(input)
	if err != nil {
		t.Fatal(err)
	}
	if out != input || tail != "" {
		t.Fatalf("invalid marker handling = %q, %q", out, tail)
	}
}
