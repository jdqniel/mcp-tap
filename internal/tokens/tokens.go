// Package tokens estimates how much of a model's context window an MCP tool
// definition occupies.
package tokens

import (
	"bytes"
	"encoding/json"
	"unicode/utf8"
)

// CharsPerToken is the usual rule of thumb for English text and JSON. Real
// tokenizers differ per model, so treat results as good for ranking and
// budgeting, not billing.
const CharsPerToken = 4

// Estimate returns the approximate token count of s, rounded up.
func Estimate(s string) int {
	return (utf8.RuneCountInString(s) + CharsPerToken - 1) / CharsPerToken
}

// ToolCost is the estimated context cost of one tool definition.
type ToolCost struct {
	Name        string `json:"name"`
	NameTokens  int    `json:"name_tokens"`
	Description int    `json:"description_tokens"`
	Schema      int    `json:"schema_tokens"`
	Total       int    `json:"total_tokens"`
}

// Tool is the part of an MCP tool definition that counts toward the estimate.
// Fields such as annotations and outputSchema are left out because they are
// client-side metadata rather than required model input.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// Cost estimates a tool's cost. The schema is measured in compact form so that
// a server's pretty-printing does not skew the comparison.
func (t Tool) Cost() ToolCost {
	schema := string(t.InputSchema)
	var buf bytes.Buffer
	if json.Compact(&buf, t.InputSchema) == nil {
		schema = buf.String()
	}
	c := ToolCost{
		Name:        t.Name,
		NameTokens:  Estimate(t.Name),
		Description: Estimate(t.Description),
		Schema:      Estimate(schema),
	}
	c.Total = c.NameTokens + c.Description + c.Schema
	return c
}
