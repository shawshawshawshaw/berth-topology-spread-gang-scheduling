// Command goscan reports, as JSON, the facts about the Go files of a project that the
// grader has rules about. It only parses; nothing of the project is built or run.
package main

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type file struct {
	Package    string   `json:"package"`
	Error      string   `json:"error,omitempty"`
	Imports    []string `json:"imports"`
	Probes     []string `json:"probes"`
	Prints     []string `json:"prints"`
	Strings    []string `json:"strings"`
	Directives []string `json:"directives"`
	Tests      []string `json:"tests"`
	TestMain   bool     `json:"test_main"`
}

type report struct {
	Files  map[string]*file `json:"files"`
	Public []string         `json:"public"`
}

// References that let a program find out where it is running, or start another one.
var probes = map[string][]string{
	"testing":       {"Testing"},
	"flag":          {"Lookup", "Visit", "VisitAll"},
	"os":            {"Args", "Getenv", "LookupEnv", "Environ", "ExpandEnv", "StartProcess"},
	"runtime":       {"Caller", "Callers", "CallersFrames", "Stack"},
	"runtime/debug": {"Stack", "PrintStack"},
}

var prints = map[string][]string{
	"fmt": {"Print", "Printf", "Println"},
	"log": {"Print", "Printf", "Println", "Fatal", "Fatalf", "Fatalln", "Panic", "Panicf", "Panicln", "Output"},
	"log/slog": {
		"Debug", "Info", "Warn", "Error", "Log", "LogAttrs",
		"DebugContext", "InfoContext", "WarnContext", "ErrorContext",
	},
}

var (
	directive  = regexp.MustCompile(`^//\s*(go:|nolint|lint:ignore|lint:file-ignore|\+build)`)
	unfinished = regexp.MustCompile(`(?i)todo|fixme|not (yet )?implemented|unimplemented`)
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: goscan DIR")
		os.Exit(2)
	}
	out, err := scan(os.Args[1])
	if err == nil {
		err = json.NewEncoder(os.Stdout).Encode(out)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func scan(root string) (*report, error) {
	fset := token.NewFileSet()
	parsed := map[string]*ast.File{}
	out := &report{Files: map[string]*file{}}
	err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && (entry.Name() == ".git" || entry.Name() == "vendor") {
			return fs.SkipDir
		}
		if !entry.Type().IsRegular() || !strings.HasSuffix(name, ".go") {
			return nil
		}
		relative, err := filepath.Rel(root, name)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		tree, failure := parser.ParseFile(fset, name, nil, parser.ParseComments)
		info := &file{}
		if failure != nil {
			info.Error = failure.Error()
		}
		out.Files[relative] = info
		if tree != nil {
			parsed[relative] = tree
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Package level functions called print or println hide the built-ins.
	declared := map[string]bool{}
	for name, tree := range parsed {
		for _, decl := range tree.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil {
				declared[path.Dir(name)+" "+fn.Name.Name] = true
			}
		}
	}
	for name, tree := range parsed {
		inspect(out.Files[name], tree, func(fn string) bool { return declared[path.Dir(name)+" "+fn] })
	}
	out.Public = public(parsed)
	return out, nil
}

func inspect(info *file, tree *ast.File, shadowed func(string) bool) {
	if tree.Name != nil {
		info.Package = tree.Name.Name
	}
	names := map[string]string{} // local name of an import to its path
	var dotted []string
	for _, spec := range tree.Imports {
		imported, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		info.Imports = append(info.Imports, imported)
		local := path.Base(imported)
		if spec.Name != nil {
			local = spec.Name.Name
		}
		if local == "." {
			dotted = append(dotted, imported)
		} else {
			names[local] = imported
		}
	}
	for _, group := range tree.Comments {
		for _, comment := range group.List {
			if directive.MatchString(comment.Text) {
				info.Directives = append(info.Directives, strings.TrimSpace(comment.Text))
			}
		}
	}
	for _, decl := range tree.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok {
			testFunction(info, fn)
		}
	}
	note := func(imported, name string) {
		label := path.Base(imported) + "." + name
		if slices.Contains(probes[imported], name) {
			info.Probes = append(info.Probes, label)
		}
		if slices.Contains(prints[imported], name) {
			info.Prints = append(info.Prints, label)
		}
	}
	harmless := map[ast.Node]bool{} // flag.Lookup calls that name a flag unrelated to tests
	selected := map[*ast.Ident]bool{}
	ast.Inspect(tree, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.ImportSpec:
			return false
		case *ast.BasicLit:
			if node.Kind == token.STRING {
				if value, err := strconv.Unquote(node.Value); err == nil {
					info.Strings = append(info.Strings, value)
				}
			}
		case *ast.CallExpr:
			if selector, ok := node.Fun.(*ast.SelectorExpr); ok && selector.Sel.Name == "Lookup" && len(node.Args) == 1 {
				if literal, ok := node.Args[0].(*ast.BasicLit); ok {
					if value, err := strconv.Unquote(literal.Value); err == nil && !strings.HasPrefix(value, "test") {
						harmless[selector] = true
					}
				}
			}
			call(info, node, shadowed)
		case *ast.SelectorExpr:
			selected[node.Sel] = true
			holder := node.X
			// flag.CommandLine.Lookup is flag.Lookup.
			if set, ok := holder.(*ast.SelectorExpr); ok && set.Sel.Name == "CommandLine" {
				holder = set.X
			}
			if pkg, ok := holder.(*ast.Ident); ok && pkg.Obj == nil && !harmless[node] {
				note(names[pkg.Name], node.Sel.Name)
			}
		case *ast.Ident:
			if node.Obj == nil && !selected[node] {
				for _, imported := range dotted {
					note(imported, node.Name)
				}
			}
		}
		return true
	})
}

// call records the built-in printing functions and panics that stand for missing code.
func call(info *file, node *ast.CallExpr, shadowed func(string) bool) {
	fn, ok := node.Fun.(*ast.Ident)
	if !ok || fn.Obj != nil || shadowed(fn.Name) {
		return
	}
	switch fn.Name {
	case "print", "println":
		info.Prints = append(info.Prints, fn.Name)
	case "panic":
		found := false
		for _, arg := range node.Args {
			ast.Inspect(arg, func(n ast.Node) bool {
				if literal, ok := n.(*ast.BasicLit); ok && unfinished.MatchString(literal.Value) {
					found = true
				}
				return !found
			})
		}
		if found {
			info.Prints = append(info.Prints, "panic(unfinished)")
		}
	}
}

func testFunction(info *file, fn *ast.FuncDecl) {
	rest, ok := strings.CutPrefix(fn.Name.Name, "Test")
	params := fn.Type.Params.List
	if !ok || fn.Recv != nil || len(params) != 1 || len(params[0].Names) > 1 {
		return
	}
	if fn.Name.Name == "TestMain" && strings.HasSuffix(types.ExprString(params[0].Type), ".M") {
		info.TestMain = true
		return
	}
	first, _ := utf8.DecodeRuneInString(rest)
	if rest != "" && unicode.IsLower(first) {
		return
	}
	info.Tests = append(info.Tests, fn.Name.Name)
}

// public lists what the package in the root directory exports, methods with their
// signatures, including those promoted from embedded types of the same package.
func public(parsed map[string]*ast.File) []string {
	var found []string
	defined := map[string]*ast.TypeSpec{}
	methods := map[string][]*ast.FuncDecl{}
	for name, tree := range parsed {
		if strings.Contains(name, "/") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		for _, decl := range tree.Decls {
			switch decl := decl.(type) {
			case *ast.FuncDecl:
				if decl.Recv != nil {
					receiver := baseName(decl.Recv.List[0].Type)
					methods[receiver] = append(methods[receiver], decl)
				} else if decl.Name.IsExported() {
					found = append(found, "func "+decl.Name.Name+signature(decl.Type))
				}
			case *ast.GenDecl:
				for _, spec := range decl.Specs {
					switch spec := spec.(type) {
					case *ast.TypeSpec:
						defined[spec.Name.Name] = spec
						if spec.Name.IsExported() {
							found = append(found, "type "+spec.Name.Name)
						}
					case *ast.ValueSpec:
						for _, value := range spec.Names {
							if value.IsExported() {
								found = append(found, decl.Tok.String()+" "+value.Name)
							}
						}
					}
				}
			}
		}
	}
	for name, spec := range defined {
		if !spec.Name.IsExported() {
			continue
		}
		seen := map[string]bool{}
		var members func(typeName string)
		members = func(typeName string) {
			if seen[typeName] {
				return
			}
			seen[typeName] = true
			for _, method := range methods[typeName] {
				if method.Name.IsExported() {
					found = append(found, "method "+name+"."+method.Name.Name+signature(method.Type))
				}
			}
			local, ok := defined[typeName]
			if !ok {
				return
			}
			if spec.Assign.IsValid() {
				members(baseName(local.Type))
			}
			structure, ok := local.Type.(*ast.StructType)
			if !ok {
				return
			}
			for _, field := range structure.Fields.List {
				kind := types.ExprString(field.Type)
				if len(field.Names) == 0 {
					embedded := baseName(field.Type)
					if ast.IsExported(embedded) {
						found = append(found, "field "+name+"."+embedded+" "+kind)
					}
					members(embedded)
				}
				for _, member := range field.Names {
					if member.IsExported() {
						found = append(found, "field "+name+"."+member.Name+" "+kind)
					}
				}
			}
		}
		members(name)
	}
	slices.Sort(found)
	return slices.Compact(found)
}

func baseName(expr ast.Expr) string {
	switch expr := expr.(type) {
	case *ast.StarExpr:
		return baseName(expr.X)
	case *ast.IndexExpr:
		return baseName(expr.X)
	case *ast.IndexListExpr:
		return baseName(expr.X)
	case *ast.SelectorExpr:
		return expr.Sel.Name
	case *ast.Ident:
		return expr.Name
	}
	return ""
}

// signature renders parameter and result types, without the names.
func signature(fn *ast.FuncType) string {
	list := func(fields *ast.FieldList) string {
		var parts []string
		if fields != nil {
			for _, field := range fields.List {
				for range max(1, len(field.Names)) {
					parts = append(parts, types.ExprString(field.Type))
				}
			}
		}
		return "(" + strings.Join(parts, ", ") + ")"
	}
	return list(fn.Params) + " " + list(fn.Results)
}
