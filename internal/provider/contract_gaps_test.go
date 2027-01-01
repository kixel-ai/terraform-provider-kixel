package provider

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// contractExemptions are attributes TestContractValidators cannot send a
// future value for, with the reason. Everything else must be exercised.
var contractExemptions = map[string]string{
	"signing_key.public_key": "conflicts with algorithm, and must parse as a public JWK to keep private keys out of state",
}

// contractGaps returns the resources and configurable attributes that could
// hide a client-side copy of an API limit or enum from the forward map.
func contractGaps(schemas map[string]*tfprotov6.Schema, forward map[string]map[string]any, exempt map[string]string, enums map[string]bool) []string {
	var gaps []string
	used := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(schemas)) {
		kind := strings.TrimPrefix(name, "kixel_")
		fields, ok := forward[kind]
		if !ok {
			gaps = append(gaps, name+" is missing from the forward-compatibility map")
			continue
		}
		var walk func(prefix string, attrs []*tfprotov6.SchemaAttribute, value func(string) any)
		walk = func(prefix string, attrs []*tfprotov6.SchemaAttribute, value func(string) any) {
			for _, a := range attrs {
				if !a.Required && !a.Optional || a.ValueType().Is(tftypes.Bool) {
					continue
				}
				p := prefix + "." + a.Name
				v := value(a.Name)
				if exempt[p] != "" {
					used[p] = true
					if v != nil {
						gaps = append(gaps, p+" is exercised, so remove its exemption")
					}
					continue
				}
				if a.NestedType != nil {
					nested := map[string]tftypes.Value{}
					switch v := v.(type) {
					case map[string]tftypes.Value:
						nested = v
					case tftypes.Value:
						if err := v.As(&nested); err != nil {
							gaps = append(gaps, fmt.Sprintf("%s: %v", p, err))
							continue
						}
					}
					walk(p, a.NestedType.Attributes, func(name string) any {
						if v, ok := nested[name]; ok {
							return v
						}
						return nil
					})
					continue
				}
				// TestContractValidators sets every resource's own ID itself.
				if prefix == kind && slices.Contains([]string{"id", "project_id", "org_id"}, a.Name) {
					continue
				}
				typed, ok := v.(tftypes.Value)
				if !ok {
					typed = tftypes.NewValue(a.ValueType(), v)
				}
				leaves := contractLeaves(typed)
				if len(leaves) == 0 {
					gaps = append(gaps, p+" has no future value in the forward-compatibility map")
				}
				for _, leaf := range leaves {
					if enums[leaf] {
						gaps = append(gaps, fmt.Sprintf("%s uses %q, which the API already documents, so it cannot detect a client-side enum", p, leaf))
					}
				}
			}
		}
		walk(kind, schemas[name].Block.Attributes, func(name string) any { return fields[name] })
	}
	for _, p := range slices.Sorted(maps.Keys(exempt)) {
		if !used[p] {
			gaps = append(gaps, p+" is exempt but does not exist")
		}
	}
	return gaps
}

// contractLeaves returns the known scalars in a value as text.
func contractLeaves(v tftypes.Value) []string {
	var leaves []string
	err := tftypes.Walk(v, func(_ *tftypes.AttributePath, v tftypes.Value) (bool, error) {
		if v.IsNull() || !v.IsKnown() {
			return false, nil
		}
		switch {
		case v.Type().Is(tftypes.String):
			var s string
			if err := v.As(&s); err != nil {
				return false, err
			}
			leaves = append(leaves, s)
		case v.Type().Is(tftypes.Number):
			var n *big.Float
			if err := v.As(&n); err != nil {
				return false, err
			}
			leaves = append(leaves, n.Text('f', -1))
		}
		return true, nil
	})
	if err != nil {
		panic(err)
	}
	return leaves
}

// contractEnums returns every enum value the API documents.
func contractEnums() (map[string]bool, error) {
	raw, err := os.ReadFile("../../api/openapi.json")
	if err != nil {
		return nil, err
	}
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	enums := map[string]bool{}
	var walk func(any)
	walk = func(node any) {
		switch node := node.(type) {
		case []any:
			for _, v := range node {
				walk(v)
			}
		case map[string]any:
			if values, ok := node["enum"].([]any); ok {
				for _, v := range values {
					enums[fmt.Sprint(v)] = true
				}
			}
			for _, v := range node {
				walk(v)
			}
		}
	}
	walk(doc)
	if len(enums) == 0 {
		return nil, fmt.Errorf("api/openapi.json documents no enums")
	}
	return enums, nil
}

func TestContractGapsFailClosed(t *testing.T) {
	optional := func(name string, typ tftypes.Type) *tfprotov6.SchemaAttribute {
		return &tfprotov6.SchemaAttribute{Name: name, Type: typ, Optional: true}
	}
	set := tftypes.Set{ElementType: tftypes.String}
	scope := &tfprotov6.SchemaAttribute{Name: "scope", Optional: true, NestedType: &tfprotov6.SchemaObject{
		Nesting: tfprotov6.SchemaObjectNestingModeSingle, Attributes: []*tfprotov6.SchemaAttribute{optional("publish", set)},
	}}
	strs := func(values ...string) []tftypes.Value {
		var out []tftypes.Value
		for _, v := range values {
			out = append(out, tftypes.NewValue(tftypes.String, v))
		}
		return out
	}
	type fields = map[string]any
	for name, tc := range map[string]struct {
		attr    *tfprotov6.SchemaAttribute
		forward map[string]fields
		exempt  map[string]string
		want    string
	}{
		"missing resource":    {optional("mode", tftypes.String), nil, nil, "kixel_thing is missing"},
		"string":              {optional("mode", tftypes.String), map[string]fields{"thing": {}}, nil, "thing.mode has no future value"},
		"number":              {optional("days", tftypes.Number), map[string]fields{"thing": {}}, nil, "thing.days has no future value"},
		"set":                 {optional("events", set), map[string]fields{"thing": {}}, nil, "thing.events has no future value"},
		"empty set":           {optional("events", set), map[string]fields{"thing": {"events": strs()}}, nil, "thing.events has no future value"},
		"list":                {optional("events", tftypes.List{ElementType: tftypes.String}), map[string]fields{"thing": {}}, nil, "thing.events has no future value"},
		"omitted object":      {scope, map[string]fields{"thing": {}}, nil, "thing.scope.publish has no future value"},
		"omitted nested":      {scope, map[string]fields{"thing": {"scope": map[string]tftypes.Value{}}}, nil, "thing.scope.publish has no future value"},
		"documented enum":     {optional("events", set), map[string]fields{"thing": {"events": strs("future", "known")}}, nil, `thing.events uses "known"`},
		"stale exemption":     {optional("mode", tftypes.String), map[string]fields{"thing": {"mode": "future"}}, map[string]string{"thing.gone": "why"}, "thing.gone is exempt but does not exist"},
		"redundant exemption": {optional("mode", tftypes.String), map[string]fields{"thing": {"mode": "future"}}, map[string]string{"thing.mode": "why"}, "remove its exemption"},
		"exempt":              {optional("mode", tftypes.String), map[string]fields{"thing": {}}, map[string]string{"thing.mode": "why"}, ""},
		"exercised":           {optional("mode", tftypes.String), map[string]fields{"thing": {"mode": "future"}}, nil, ""},
		"exercised nested":    {scope, map[string]fields{"thing": {"scope": map[string]tftypes.Value{"publish": tftypes.NewValue(set, strs("future"))}}}, nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			schemas := map[string]*tfprotov6.Schema{"kixel_thing": {Block: &tfprotov6.SchemaBlock{Attributes: []*tfprotov6.SchemaAttribute{tc.attr}}}}
			gaps := contractGaps(schemas, tc.forward, tc.exempt, map[string]bool{"known": true})
			if tc.want == "" {
				if len(gaps) > 0 {
					t.Error(gaps)
				}
			} else if len(gaps) != 1 || !strings.Contains(gaps[0], tc.want) {
				t.Errorf("gaps = %q, want %q", gaps, tc.want)
			}
		})
	}
}
