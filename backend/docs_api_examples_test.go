package main

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/marketing"
	"gopkg.in/yaml.v3"
)

// #469: the flow YAML in docs/api.md was written in a format the parser
// rejects. Every flow example in the doc and in openapi.yaml (#472) must
// parse with the real parser.
func TestAPIDocFlowExamplesParse(t *testing.T) {
	doc := docFlowExamples(t)
	if len(doc) < 2 {
		t.Fatalf("found %d flow examples in docs/api.md, want at least 2", len(doc))
	}
	spec := specFlowExamples(t)
	if len(spec) == 0 {
		t.Fatal("found no yaml_definition example in openapi.yaml")
	}
	for _, y := range append(doc, spec...) {
		if _, err := marketing.ParseFlow(y); err != nil {
			t.Errorf("flow example does not parse: %v\n%s", err, y)
		}
	}
}

// docFlowExamples returns the fenced YAML blocks that define a flow and the
// "yaml_definition" values of JSON examples in docs/api.md.
func docFlowExamples(t *testing.T) []string {
	doc := readRepoFile(t, "docs/api.md")
	var examples []string
	for _, m := range regexp.MustCompile("(?s)```yaml\n(.*?)```").FindAllStringSubmatch(doc, -1) {
		if strings.HasPrefix(m[1], "flow:") {
			examples = append(examples, m[1])
		}
	}
	for _, m := range regexp.MustCompile(`"yaml_definition": ("(?:[^"\\]|\\.)*")`).FindAllStringSubmatch(doc, -1) {
		var y string
		if err := json.Unmarshal([]byte(m[1]), &y); err != nil {
			t.Fatalf("yaml_definition is not a JSON string: %s", m[1])
		}
		examples = append(examples, y)
	}
	return examples
}

// specFlowExamples returns every string value of a "yaml_definition" key in
// openapi.yaml: the request and schema examples. Schema properties of that
// name are maps and are skipped.
func specFlowExamples(t *testing.T) []string {
	var root yaml.Node
	if err := yaml.Unmarshal(openAPISpec, &root); err != nil {
		t.Fatalf("openapi.yaml: %v", err)
	}
	var out []string
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if n.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(n.Content); i += 2 {
				k, v := n.Content[i], n.Content[i+1]
				if k.Value == "yaml_definition" && v.Kind == yaml.ScalarNode {
					out = append(out, v.Value)
				}
			}
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(&root)
	return out
}
