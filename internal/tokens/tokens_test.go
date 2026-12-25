package tokens

import (
	"encoding/json"
	"testing"
)

func TestEstimate(t *testing.T) {
	for in, want := range map[string]int{"": 0, "a": 1, "abcd": 1, "abcde": 2, "ññññ": 1} {
		if got := Estimate(in); got != want {
			t.Errorf("Estimate(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestCostBreakdown(t *testing.T) {
	compact := Tool{Name: "echo", Description: "12345678", InputSchema: json.RawMessage(`{"type":"object"}`)}
	got := compact.Cost()
	want := ToolCost{Name: "echo", NameTokens: 1, Description: 2, Schema: 5, Total: 8}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	pretty := compact
	pretty.InputSchema = json.RawMessage("{\n    \"type\":   \"object\"\n}")
	if pretty.Cost() != want {
		t.Errorf("whitespace changed the estimate: %+v", pretty.Cost())
	}
}
