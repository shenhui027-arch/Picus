package knowledge

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	ts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars/java"
	"github.com/odvcencio/gotreesitter/grammars/javascript"
	"github.com/odvcencio/gotreesitter/grammars/python"
	"github.com/odvcencio/gotreesitter/grammars/tsx"
	"github.com/odvcencio/gotreesitter/grammars/typescript"
)

// Languages other than Go are read with gotreesitter, a pure-Go tree-sitter runtime (MIT), so the
// server stays a static binary without cgo. Only the grammar packages imported here are linked,
// and only when the build selects them: the build tags in server/build.tags (grammar_subset,
// grammar_subset_<language>, gotreesitter_no_copyleft), which deploy/Dockerfile and tools/gate.sh
// both read, keep every other grammar's tables and scanners, the GPL and MPL ones among them, out
// of the binary. Adding a language means adding its grammar_subset_<language> tag there.
//
// What is a declaration is read from the tree by the tables below, written for this package; the
// grammars' own tags queries are not used.

const (
	syntaxParseTimeout = 2_000_000 // microseconds one file may take to parse
	syntaxParseMemory  = 128 << 20 // bytes one parse may use
)

// syntaxLang says how to read declarations out of one grammar's tree.
type syntaxLang struct {
	language func() *ts.Language
	// decls maps a node type to the kind of symbol it declares. Its name is the node in field
	// "name"; its inner units are the named children of the node in field "body" (members of a
	// class, statements of a function), or none when it has no body.
	decls map[string]string
	// wrappers are node types that wrap one declaration together with what belongs to it
	// (decorators, export): the field holding the declaration. The unit spans the wrapper and
	// takes the declaration's symbol and inner units.
	wrappers map[string]string
	// declarators are node types that declare variables (const x = ..., X = 1, a field): the
	// type of their declarator children (none: the node is the declarator) and the declarator's name field. A declarator declares
	// a symbol only at file or class level, only when its name node is a plain identifier; its kind
	// is "function" when its value (field "value" or "right") is one of functionValues, whose body
	// then gives the inner units, and "var" otherwise.
	declarators    map[string]declarator
	functionValues map[string]bool
	// comments are the node types of comments. A comment directly above a declaration (no blank
	// line between) is part of that declaration's unit.
	comments map[string]bool
	// refs are the identifier node types counted as uses of a name, except where the identifier is
	// the name of a declaration found above or of a parameter (any node under a node whose type is
	// in params). Names in stop and names of one character are not counted either.
	refs   map[string]bool
	params map[string]bool
	stop   map[string]bool
	// calls maps a call node to its callee field.
	calls   map[string]string
	imports map[string]bool
}

type declarator struct {
	child, nameField string
	// functionsOnly: only a function value declares (res.send = function send() {...}); anything
	// else is an assignment, not a declaration. A member name (res.send) declares its property.
	functionsOnly bool
}

// syntaxLangs maps a lower-case file extension to its grammar.
var syntaxLangs = map[string]*syntaxLang{
	"py": pythonLang, "pyi": pythonLang,
	"js": javascriptLang, "jsx": javascriptLang, "mjs": javascriptLang, "cjs": javascriptLang,
	"ts": typescriptLang, "mts": typescriptLang, "cts": typescriptLang,
	"tsx":  tsxLang,
	"java": javaLang,
}

func init() {
	for ext, lang := range syntaxLangs {
		codeParsers[ext] = lang.units
	}
}

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

var pythonLang = &syntaxLang{
	language: python.Language,
	decls:    map[string]string{"function_definition": "function", "class_definition": "class"},
	wrappers: map[string]string{"decorated_definition": "definition"},
	declarators: map[string]declarator{
		"expression_statement": {child: "assignment", nameField: "left"},
		"assignment":           {nameField: "left"}, // gotreesitter leaves out the statement around it
	},
	functionValues: set("lambda"),
	comments:       set("comment"),
	refs:           set("identifier"),
	params:         set("parameters", "lambda_parameters"),
	stop:           set("self", "cls", "print", "len", "str", "int", "float", "bool", "dict", "list", "set", "tuple", "range", "isinstance", "super", "object", "Exception"),
	calls:          map[string]string{"call": "function"},
	imports:        set("import_statement", "import_from_statement"),
}

var javascriptLang = &syntaxLang{
	language: javascript.Language,
	decls: map[string]string{
		"function_declaration": "function", "generator_function_declaration": "function",
		"class_declaration": "class", "method_definition": "method",
	},
	wrappers: map[string]string{"export_statement": "declaration"},
	declarators: map[string]declarator{
		"lexical_declaration":   {child: "variable_declarator", nameField: "name"},
		"variable_declaration":  {child: "variable_declarator", nameField: "name"},
		"expression_statement":  {child: "assignment_expression", nameField: "left", functionsOnly: true},
		"assignment_expression": {nameField: "left", functionsOnly: true},
	},
	functionValues: set("arrow_function", "function_expression", "function", "generator_function"),
	comments:       set("comment"),
	refs:           set("identifier", "property_identifier", "shorthand_property_identifier"),
	params:         set("formal_parameters"),
	stop:           set("undefined", "console", "require", "module", "exports", "window", "document"),
	calls:          map[string]string{"call_expression": "function", "new_expression": "constructor"},
	imports:        set("import_statement", "variable_declarator"),
}

// typescriptDecls adds the type-level declarations of TypeScript to those of JavaScript.
var typescriptDecls = map[string]string{
	"function_declaration": "function", "generator_function_declaration": "function", "function_signature": "function",
	"class_declaration": "class", "abstract_class_declaration": "class", "method_definition": "method",
	"method_signature": "method", "abstract_method_signature": "method",
	"interface_declaration": "interface", "type_alias_declaration": "type", "enum_declaration": "enum",
	"internal_module": "type", "module": "type",
}

var typescriptLang = &syntaxLang{
	language:       typescript.Language,
	decls:          typescriptDecls,
	wrappers:       javascriptLang.wrappers,
	declarators:    javascriptLang.declarators,
	functionValues: javascriptLang.functionValues,
	comments:       javascriptLang.comments,
	refs:           set("identifier", "property_identifier", "shorthand_property_identifier", "type_identifier"),
	params:         javascriptLang.params,
	stop:           set("undefined", "console", "require", "module", "exports", "window", "document", "string", "number", "boolean", "any", "unknown", "void", "never", "Promise"),
	calls:          javascriptLang.calls,
	imports:        javascriptLang.imports,
}

var tsxLang = &syntaxLang{
	language:       tsx.Language,
	decls:          typescriptDecls,
	wrappers:       typescriptLang.wrappers,
	declarators:    typescriptLang.declarators,
	functionValues: typescriptLang.functionValues,
	comments:       typescriptLang.comments,
	refs:           typescriptLang.refs,
	params:         typescriptLang.params,
	stop:           typescriptLang.stop,
	calls:          typescriptLang.calls,
	imports:        typescriptLang.imports,
}

var javaLang = &syntaxLang{
	language: java.Language,
	decls: map[string]string{
		"class_declaration": "class", "record_declaration": "class", "interface_declaration": "interface",
		"annotation_type_declaration": "interface", "enum_declaration": "enum",
		"method_declaration": "method", "constructor_declaration": "method",
	},
	declarators: map[string]declarator{
		"field_declaration":    {child: "variable_declarator", nameField: "name"},
		"constant_declaration": {child: "variable_declarator", nameField: "name"},
	},
	comments: set("line_comment", "block_comment"),
	refs:     set("identifier", "type_identifier"),
	params:   set("formal_parameters"),
	stop:     set("String", "Object", "Override", "System", "out", "println", "this", "super"),
	calls:    map[string]string{"method_invocation": "name", "object_creation_expression": "type"},
	imports:  set("import_declaration"),
}

// units parses a file with the grammar. A parse that fails, stops early (time or memory limit)
// or leaves an error or missing node anywhere in the tree fails the file; so does a panic in the
// parser, which is recovered here.
//
// Units of a level (the file, a class body, a function body) are its named children: a
// declaration or wrapper as described on syntaxLang, a declarator node with its symbols, and any
// other node as a unit without symbol whose inner units are its named children. A "function"
// declared directly in a class body is a "method". Comment nodes
// are not units of their own: one directly above a declaration joins it, the others are left to
// the text between units.
//
// References: every node of a refs type, except the name nodes of the declarations, nodes under a
// params node and names in stop or of one character; one entry per name and line.
func (l *syntaxLang) units(text string) (units []codeUnit, refs []symbolRef, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			units, refs, err = nil, nil, fmt.Errorf("parse syntax: %v", recovered)
		}
	}()
	lang := l.language()
	parser := ts.NewParser(lang)
	parser.SetTimeoutMicros(syntaxParseTimeout)
	parser.SetMemoryBudgetBytes(syntaxParseMemory)
	tree, err := parser.ParseStrict([]byte(text))
	if tree != nil {
		defer tree.Release()
	}
	if err != nil {
		return nil, nil, err
	}
	root := tree.RootNode()
	if root.HasErrorOrMissing() {
		return nil, nil, fmt.Errorf("parse syntax: error or missing node")
	}
	lines := newLineIndex(text)
	declared := map[[2]uint32]bool{}
	makeSymbol := func(name *ts.Node, kind string, u codeUnit) symbol {
		declared[[2]uint32{name.StartByte(), name.EndByte()}] = true
		return symbol{
			name:      text[name.StartByte():name.EndByte()],
			kind:      kind,
			startLine: lines.line(u.start),
			endLine:   lines.line(u.end - 1),
		}
	}
	var read func(*ts.Node, string) codeUnit
	var children func(*ts.Node, string) []codeUnit
	children = func(n *ts.Node, scope string) []codeUnit {
		var level []codeUnit
		commentStart, commentEndLine := -1, 0
		for i := 0; i < n.NamedChildCount(); i++ {
			child := n.NamedChild(i)
			if l.comments[child.Type(lang)] {
				start := int(child.StartByte())
				startLine := lines.line(start)
				if strings.TrimSpace(text[lines[startLine-1]:start]) != "" {
					commentStart = -1
					continue
				}
				if commentStart < 0 || startLine > commentEndLine+1 {
					commentStart = start
				}
				commentEndLine = lines.line(int(child.EndByte()) - 1)
				continue
			}
			u := read(child, scope)
			if len(u.syms) > 0 && commentStart >= 0 && lines.line(u.start) == commentEndLine+1 {
				u.start = commentStart
				for j := range u.syms {
					u.syms[j].startLine = lines.line(commentStart)
				}
			}
			level = append(level, u)
			commentStart = -1
		}
		return level
	}
	read = func(n *ts.Node, scope string) codeUnit {
		u := codeUnit{start: int(n.StartByte()), end: int(n.EndByte())}
		typ := n.Type(lang)
		if field, ok := l.wrappers[typ]; ok {
			if declaration := n.ChildByFieldName(field, lang); declaration != nil {
				wrapped := read(declaration, scope)
				u.syms, u.inner = wrapped.syms, wrapped.inner
				for i := range u.syms {
					u.syms[i].startLine, u.syms[i].endLine = lines.line(u.start), lines.line(u.end-1)
				}
				return u
			}
		}
		if kind, ok := l.decls[typ]; ok {
			if kind == "function" && scope == "class" {
				kind = "method"
			}
			if name := n.ChildByFieldName("name", lang); name != nil {
				u.syms = []symbol{makeSymbol(name, kind, u)}
			}
			if body := n.ChildByFieldName("body", lang); body != nil {
				innerScope := ""
				if kind == "class" || kind == "interface" || kind == "enum" {
					innerScope = "class"
				}
				u.inner = children(body, innerScope)
			}
			return u
		}
		if d, ok := l.declarators[typ]; ok && (scope == "file" || scope == "class") {
			candidates := []*ts.Node{n}
			if d.child != "" {
				candidates = nil
				for i := 0; i < n.NamedChildCount(); i++ {
					if child := n.NamedChild(i); child.Type(lang) == d.child {
						candidates = append(candidates, child)
					}
				}
			}
			for _, child := range candidates {
				name := child.ChildByFieldName(d.nameField, lang)
				if name != nil && name.Type(lang) == "member_expression" {
					name = name.ChildByFieldName("property", lang)
				}
				if name == nil {
					continue
				}
				switch name.Type(lang) {
				case "identifier", "type_identifier", "property_identifier":
				default:
					continue
				}
				value := child.ChildByFieldName("value", lang)
				if value == nil {
					value = child.ChildByFieldName("right", lang)
				}
				function := value != nil && l.functionValues[value.Type(lang)]
				if d.functionsOnly && !function {
					continue
				}
				kind := "var"
				if function {
					kind = "function"
					if scope == "class" {
						kind = "method"
					}
					if body := value.ChildByFieldName("body", lang); body != nil {
						u.inner = append(u.inner, children(body, "")...)
					}
				}
				u.syms = append(u.syms, makeSymbol(name, kind, u))
			}
			if len(u.syms) > 0 {
				return u
			}
		}
		u.inner = children(n, "")
		return u
	}
	units = children(root, "file")
	seen := map[symbolRef]bool{}
	var references func(*ts.Node, bool)
	references = func(n *ts.Node, inParams bool) {
		typ := n.Type(lang)
		inParams = inParams || l.params[typ]
		if l.refs[typ] && !inParams && !declared[[2]uint32{n.StartByte(), n.EndByte()}] {
			name := text[n.StartByte():n.EndByte()]
			if !l.stop[name] && utf8.RuneCountInString(name) > 1 {
				ref := symbolRef{name: name, line: lines.line(int(n.StartByte()))}
				if !seen[ref] {
					seen[ref] = true
					refs = append(refs, ref)
				}
			}
		}
		for i := 0; i < n.NamedChildCount(); i++ {
			references(n.NamedChild(i), inParams)
		}
	}
	references(root, false)
	sort.SliceStable(refs, func(i, j int) bool { return refs[i].line < refs[j].line })
	return units, refs, nil
}
