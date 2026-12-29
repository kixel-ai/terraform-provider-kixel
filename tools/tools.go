//go:build generate

package tools

// Format the examples the docs embed, then generate docs/ from the schema,
// templates/, and examples/.
//go:generate terraform fmt -recursive ../examples/
//go:generate go tool tfplugindocs generate --provider-dir .. --provider-name kixel
