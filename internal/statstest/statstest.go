// Package statstest validates public stats documents against the shared
// revival-stats/v1 schema (docs/stats-api.md) in tests.
package statstest

import (
	"bytes"
	_ "embed"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Schema is stats-v1.schema.json, copied verbatim from the shared spec.
//
//go:embed stats-v1.schema.json
var Schema []byte

// Validate fails the test unless body is a valid revival-stats/v1 document.
func Validate(t testing.TB, body []byte) {
	t.Helper()
	compiler := jsonschema.NewCompiler()
	compiler.AssertFormat()
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(Schema))
	if err != nil {
		t.Fatalf("schema: %v", err)
	}
	const url = "stats-v1.schema.json"
	if err := compiler.AddResource(url, doc); err != nil {
		t.Fatalf("schema: %v", err)
	}
	schema, err := compiler.Compile(url)
	if err != nil {
		t.Fatalf("schema: %v", err)
	}
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("stats body is not JSON: %v\n%s", err, body)
	}
	if err := schema.Validate(value); err != nil {
		t.Fatalf("stats body does not match the schema: %v\n%s", err, body)
	}
}
