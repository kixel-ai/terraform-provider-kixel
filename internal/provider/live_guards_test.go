package provider

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Every resource needs live acceptance coverage, and every acceptance test
// must pass the production guard in preCheck. Offline tests cannot use the
// TestAcc prefix, which selects what CI runs against the live API.
func TestLiveCoverage(t *testing.T) {
	names, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, name := range names {
		file, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, file)
	}
	for _, failure := range acceptanceFailures(fset, files, managedTypes(t)) {
		t.Error(failure)
	}
}

var resourceBlock = regexp.MustCompile(`(?m)^\s*resource\s+"(\w+)"`)

// acceptanceFailures follows each TestAcc* function through the package-level
// functions, constants, and variables it uses, and collects the resource
// blocks in their string literals.
func acceptanceFailures(fset *token.FileSet, files []*ast.File, resources []string) []string {
	info := &types.Info{Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}}
	// Only names within these files matter, so imports stay unresolved and the
	// resulting type errors are ignored.
	config := types.Config{Error: func(error) {}, Importer: noImports{}}
	pkg, _ := config.Check("provider", fset, files, info)

	decls := map[types.Object]ast.Node{}
	var tests []*ast.FuncDecl
	for _, file := range files {
		for _, d := range file.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if d.Recv != nil {
					continue
				}
				decls[info.Defs[d.Name]] = d
				if strings.HasPrefix(d.Name.Name, "TestAcc") && isTest(d) {
					tests = append(tests, d)
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					if v, ok := spec.(*ast.ValueSpec); ok {
						for _, name := range v.Names {
							decls[info.Defs[name]] = v
						}
					}
				}
			}
		}
	}

	var failures []string
	covered := map[string]bool{}
	for _, test := range tests {
		guarded := false
		seen := map[ast.Node]bool{}
		var visit func(ast.Node)
		visit = func(n ast.Node) {
			if n == nil || seen[n] {
				return
			}
			seen[n] = true
			ast.Inspect(n, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.BasicLit:
					if n.Kind != token.STRING {
						break
					}
					if text, err := strconv.Unquote(n.Value); err == nil {
						for _, m := range resourceBlock.FindAllStringSubmatch(text, -1) {
							covered[m[1]] = true
						}
					}
				case *ast.Ident:
					if obj := info.Uses[n]; obj != nil && obj.Parent() == pkg.Scope() {
						guarded = guarded || obj.Name() == "preCheck"
						visit(decls[obj])
					}
				}
				return true
			})
		}
		visit(test)
		if !guarded {
			failures = append(failures, test.Name.Name+" never calls preCheck, which refuses production")
		}
	}
	for _, name := range resources {
		if !covered[name] {
			failures = append(failures, fmt.Sprintf("no TestAcc* function applies a %q resource", name))
		}
	}
	return failures
}

// isTest reports whether go test would run the function.
func isTest(d *ast.FuncDecl) bool {
	params := d.Type.Params.List
	return d.Type.Results == nil && len(params) == 1 && len(params[0].Names) <= 1 && types.ExprString(params[0].Type) == "*testing.T"
}

type noImports struct{}

func (noImports) Import(string) (*types.Package, error) {
	return nil, errors.New("imports are not resolved")
}

func TestLiveCoverageFailsClosed(t *testing.T) {
	const preCheckDecl = "\nfunc preCheck(t *testing.T) {}\n"
	const config = "const config = `\nresource \"kixel_thing\" \"test\" {}\n`\n"
	missing := `no TestAcc* function applies a "kixel_thing" resource`
	for name, tc := range map[string]struct {
		source string
		want   []string
	}{
		"direct":             {"func TestAccThing(t *testing.T) { preCheck(t); use(`resource \"kixel_thing\" \"test\" {}`) }", nil},
		"constant":           {config + "func TestAccThing(t *testing.T) { preCheck(t); use(config) }", nil},
		"helpers":            {config + "func TestAccThing(t *testing.T) { helper(t) }\nfunc helper(t *testing.T) { preCheck(t); use(text()) }\nfunc text() string { return config }", nil},
		"no tests":           {config, []string{missing}},
		"offline test only":  {config + "func TestThing(t *testing.T) { use(config) }", []string{missing}},
		"not run by go test": {config + "func TestAccThing() { preCheck(nil); use(config) }", []string{missing}},
		"longer type name":   {"func TestAccThing(t *testing.T) { preCheck(t); use(`resource \"kixel_thing_two\" \"test\" {}`) }", []string{missing}},
		"data source":        {"func TestAccThing(t *testing.T) { preCheck(t); use(`data \"kixel_thing\" \"test\" {}`) }", []string{missing}},
		"comments":           {"func TestAccThing(t *testing.T) { preCheck(t); /* resource \"kixel_thing\" */ use(`# resource \"kixel_thing\" \"test\" {}`) }", []string{missing}},
		"shadowed constant":  {config + "func TestAccThing(t *testing.T) { preCheck(t); config := \"\"; use(config) }", []string{missing}},
		"no preCheck":        {config + "func TestAccThing(t *testing.T) { use(config) }", []string{"TestAccThing never calls preCheck, which refuses production"}},
	} {
		t.Run(name, func(t *testing.T) {
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, "source_test.go", "package provider\nimport \"testing\"\n"+tc.source+preCheckDecl, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			if got := acceptanceFailures(fset, []*ast.File{file}, []string{"kixel_thing"}); !slices.Equal(got, tc.want) {
				t.Errorf("failures = %q, want %q", got, tc.want)
			}
		})
	}
}

func fakeEnv(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestLiveEndpoint(t *testing.T) {
	const (
		unset   = "KIXEL_ENDPOINT must be set"
		refused = "production"
	)
	for _, tc := range []struct{ endpoint, allow, want string }{
		{"", "", unset},
		{"", "1", unset},
		{"https://api.kixel.ai/v1", "", refused},
		{"https://api.kixel.ai/v1", "true", refused},
		{"https://api.kixel.ai/v1", "1", ""},
		{"https://API.KIXEL.AI./v1", "", refused},
		{"https://api.kixel.ai:443/v1", "", refused},
		// Go's HTTP client maps these to api.kixel.ai before dialing.
		{"https://ａｐｉ.kixel.ai/v1", "", refused},
		{"https://api。kixel。ai/v1", "", refused},
		{"https://%61pi.kixel.ai/v1", "", "must be"},
		{"api.kixel.ai/v1", "", "must be"},
		{" https://api.kixel.ai/v1", "", "must be"},
		{"https://api.kixel.wtf/v1", "", ""},
		{"http://127.0.0.1:8080/v1", "", ""},
	} {
		got, err := acceptanceEndpoint(fakeEnv(map[string]string{"KIXEL_ENDPOINT": tc.endpoint, "KIXEL_ACC_ALLOW_PROD": tc.allow}))
		if tc.want == "" {
			if err != nil || got != tc.endpoint {
				t.Errorf("%q, allow %q: got %q, %v", tc.endpoint, tc.allow, got, err)
			}
		} else if err == nil || got != "" || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q, allow %q: want an error containing %q, got %q, %v", tc.endpoint, tc.allow, tc.want, got, err)
		}
	}
}

// fatalRecorder stops the goroutine on Fatal like a real test, without failing.
type fatalRecorder struct {
	testing.TB
	message string
}

func (r *fatalRecorder) Helper() {}
func (r *fatalRecorder) Fatal(args ...any) {
	r.message = fmt.Sprint(args...)
	runtime.Goexit()
}

// Both callers must apply the guard, not just the helper. No case holds a
// usable token and a reachable non-loopback endpoint.
func TestLiveEndpointCallers(t *testing.T) {
	for _, endpoint := range []string{"", "https://api.kixel.ai/v1"} {
		t.Setenv("KIXEL_ENDPOINT", endpoint)
		t.Setenv("KIXEL_ACC_ALLOW_PROD", "")
		t.Setenv("KIXEL_TOKEN", "kixel_test")
		recorder := &fatalRecorder{TB: t}
		done := make(chan struct{})
		go func() {
			defer close(done)
			preCheck(recorder)
		}()
		<-done
		if !strings.Contains(recorder.message, "KIXEL_ENDPOINT") {
			t.Errorf("preCheck accepted endpoint %q: %q", endpoint, recorder.message)
		}
		// An empty token keeps a broken guard from reaching the network.
		err := sweepProjects(fakeEnv(map[string]string{"KIXEL_ENDPOINT": endpoint}))
		if err == nil || !strings.Contains(err.Error(), "KIXEL_ENDPOINT") {
			t.Errorf("the sweeper accepted endpoint %q: %v", endpoint, err)
		}
	}

	var deleted []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deleted = append(deleted, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"items":[{"id":"leftover","name":"tfacc-x"},{"id":"keep","name":"Production"}],"nextCursor":null}`)
	}))
	defer server.Close()
	if err := sweepProjects(fakeEnv(map[string]string{"KIXEL_ENDPOINT": server.URL + "/v1", "KIXEL_TOKEN": "kixel_test"})); err != nil {
		t.Fatal(err)
	}
	if want := []string{"/v1/projects/leftover"}; !slices.Equal(deleted, want) {
		t.Errorf("swept %q, want %q", deleted, want)
	}
}
