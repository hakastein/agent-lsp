package facts

import (
	"slices"
	"strings"

	"github.com/VKCOM/php-parser/pkg/ast"
	"github.com/VKCOM/php-parser/pkg/position"
)

// docBuiltinTypes are the unqualified PHP and PHPStan PHPDoc type keywords that name no class-like unless overridden
// by an import or namespace class (see docPseudoClasses).
// Source: phpstan/phpstan-src src/PhpDoc/TypeNodeResolver.php @93d6a19 (resolveIdentifierTypeNode, resolveGenericTypeNode).
var docBuiltinTypes = map[string]bool{
	// PHP built-in and special class-relative keywords
	"int": true, "float": true, "bool": true, "string": true, "array": true, "iterable": true,
	"callable": true, "object": true, "mixed": true, "void": true, "never": true, "null": true,
	"true": true, "false": true, "self": true, "static": true, "parent": true,
	// PHPStan / PHPDoc single-word pseudo-types
	"integer": true, "boolean": true, "double": true, "scalar": true, "number": true, "numeric": true,
	"resource": true, "list": true, "noreturn": true, "empty": true, "new": true,
	// PHPStan internal type keywords
	"__recursion": true, "__recursive": true, "__benevolent": true,
	"__stringandstringable": true, "__stringnotstringable": true,
	// PHPStan hyphenated pseudo-types (names containing "-" are also rejected as non-PHP identifiers)
	"positive-int": true, "negative-int": true, "non-positive-int": true, "non-negative-int": true, "non-zero-int": true,
	"positive-float": true, "negative-float": true, "non-positive-float": true, "non-negative-float": true, "finite-float": true,
	"decimal-int-string": true, "non-decimal-int-string": true,
	"lowercase-string": true, "uppercase-string": true, "literal-string": true,
	"class-string": true, "interface-string": true, "trait-string": true, "enum-string": true, "callable-string": true,
	"array-key": true, "empty-scalar": true, "non-empty-scalar": true, "numeric-string": true,
	"non-empty-string": true, "non-empty-lowercase-string": true, "non-empty-uppercase-string": true,
	"truthy-string": true, "non-falsy-string": true, "non-empty-literal-string": true,
	"associative-array": true, "non-empty-array": true,
	"pure-callable": true, "pure-closure": true, "static-closure": true, "static-pure-closure": true,
	"open-resource": true, "closed-resource": true, "non-empty-mixed": true,
	"callable-object": true, "callable-array": true,
	"never-return": true, "never-returns": true, "no-return": true,
	"non-empty-list": true, "class-string-map": true,
	"key-of": true, "value-of": true, "int-mask-of": true, "int-mask": true, "template-type": true,
}

// docPseudoClasses are the PHPDoc pseudo-types that a class-like of the same name overrides, as in PHPStan:
// TypeNodeResolver::tryResolvePseudoTypeClassType. never and empty name no class-like in PHP.
var docPseudoClasses = map[string]bool{
	"integer": true, "boolean": true, "double": true, "number": true,
	"numeric": true, "scalar": true, "resource": true, "noreturn": true,
}

// docKeyword reports whether the unqualified PHPDoc name raw is a type keyword rather than a class-like:
// a pseudo-type of docPseudoClasses is a class when the file imports that name (case-insensitively) or, in a
// namespace, when <namespace>\raw is declared (checked at query time).
func (c *collector) docKeyword(raw string) (keyword, conditional bool) {
	lower := Fold(raw)
	if !docBuiltinTypes[lower] {
		return false, false
	}
	if !docPseudoClasses[lower] {
		return true, false
	}
	if _, err := c.ns.ResolveAlias(docNameVertex(raw), classRef); err == nil {
		return false, false
	}
	if c.ns.Namespace != "" {
		return false, true
	}
	return true, false
}

// docTypeTags are the normalized block tags (with or without phpstan-/psalm-/phan- prefix) whose payload begins with
// a PHPDoc type expression. Source: phpstan/phpdoc-parser src/Parser/PhpDocParser.php (parseTagValue).
var docTypeTags = map[string]bool{
	"param": true, "return": true, "var": true, "throws": true,
	"property": true, "property-read": true, "property-write": true, "mixin": true,
	"extends": true, "implements": true, "use": true,
	"template-extends": true, "template-implements": true, "template-use": true,
	"param-out": true, "param-closure-this": true,
}

// docPrefixedTypeTags are block tags that carry a type expression only when prefixed with phpstan-/psalm-/phan-.
// Source: phpstan/phpdoc-parser src/Parser/PhpDocParser.php (parseTagValue).
var docPrefixedTypeTags = map[string]bool{
	"require-extends": true, "require-implements": true,
	"sealed": true, "inheritors": true,
	"self-out": true, "this-out": true,
	"inherits": true, "real-return": true,
}

// docAssertTags are prefixed assertion tags (`@phpstan-assert*`, `@psalm-assert*`, `@phan-assert*`) whose type may be
// preceded by `!` and/or `=`.
var docAssertTags = map[string]bool{
	"assert": true, "assert-if-true": true, "assert-if-false": true,
}

// templateScope records template and local type alias names valid inside [start, end) byte offsets.
type templateScope struct {
	start, end int
	names      map[string]bool
}

// parsedDoc caches the raw text and parsed block tags of one docblock so each docblock is scanned once per file.
type parsedDoc struct {
	text      string
	start     int
	tags      []docTag
	collected bool
}

// docTag is one block tag scanned from a PHPDoc comment, with byte offsets relative to the docblock string.
type docTag struct {
	kind     string // normalized tag name without phpstan-/psalm-/phan- prefix
	prefix   string // "", "phpstan-", "psalm-", or "phan-"
	typStart int    // start offset of type expression in doc (for type-carrying tags)
	typEnd   int    // end offset of type expression in doc (for type-carrying tags)
	varName  string // optional variable name without "$" (for @param, @var, @param-out, @param-closure-this)
	varStart int    // start offset of varName (after "$") in doc
	varEnd   int    // end offset of varName in doc
	bodyOff  int    // start offset of the tag body (after tag name and horizontal spaces)
	bodyEnd  int    // end offset of the tag body
}

// docRef is a class link, function link, constant link or member access extracted from a PHPDoc tag.
type docRef struct {
	kind       string // classRef, functionRef, constRef, MemberMethod, MemberProperty or MemberConst
	name       string // raw class/function/constant name (for links) or member name (for member accesses)
	class      string // raw class name ("self", "static", "parent", or class name) for member accesses
	start, end int    // byte offsets in doc for Link.Name or Member.Range
}

type docVarTag struct {
	typ, name string
}

// varTags returns every `@var T $name` (and prefixed) tag in pd that names a variable.
func (pd *parsedDoc) varTags() []docVarTag {
	if pd == nil || len(pd.tags) == 0 {
		return nil
	}
	var out []docVarTag
	for _, t := range pd.tags {
		if t.kind == "var" && t.typStart < t.typEnd && t.varName != "" {
			out = append(out, docVarTag{typ: pd.text[t.typStart:t.typEnd], name: t.varName})
		}
	}
	return out
}

// docType returns the type text of the highest-priority tag of pd (phpstan- > psalm- > plain) for the variable name:
// a tag without a variable fits any name, and any tag fits the name "".
func (pd *parsedDoc) docType(tag, name string) string {
	return pd.docTypeMatch(tag, name, false)
}

func (pd *parsedDoc) docClosureThis(name string) string {
	if pd == nil || name == "" {
		return ""
	}
	return pd.docTypeMatch("param-closure-this", name, true)
}

func (pd *parsedDoc) docTypeMatch(tag, name string, exactVar bool) string {
	if pd == nil || len(pd.tags) == 0 {
		return ""
	}
	bestPrio := -1
	best := ""
	for _, t := range pd.tags {
		if t.kind != tag || t.typStart >= t.typEnd {
			continue
		}
		if exactVar {
			if t.varName != name {
				continue
			}
		} else if t.varName != "" && name != "" && t.varName != name {
			continue
		}
		prio := 0
		switch t.prefix {
		case "psalm-":
			prio = 1
		case "phpstan-":
			prio = 2
		}
		if prio > bestPrio {
			bestPrio = prio
			best = pd.text[t.typStart:t.typEnd]
		}
	}
	return best
}

// parseDoc returns the cached parsedDoc directly before node, or nil for none.
func (c *collector) parseDoc(node ast.Vertex) *parsedDoc {
	t := docToken(firstToken(node))
	if t == nil {
		return nil
	}
	open := t.Position.StartPos
	if pd, ok := c.docs[open]; ok {
		return pd
	}
	text := string(t.Value)
	pd := &parsedDoc{text: text, start: open}
	if strings.ContainsRune(text, '@') {
		forEachBlockTag(text, func(t docTag) bool {
			pd.tags = append(pd.tags, t)
			return true
		})
	}
	c.docs[open] = pd
	return pd
}

// docTypes is the class-likes of a PHPDoc type at the byte offset at: each union branch as a class key or an
// `&`-joined intersection, a generic class without its parameters, Static for `static` and `$this`, Self for `self`
// in a trait. Arrays, scalars, templates and names that are not names of classes are none.
func (c *collector) docTypes(text string, at int) []string {
	if text == "" {
		return nil
	}
	branches := parseDocTopTypes(text)
	var out []string
	for _, branch := range branches {
		var parts []string
		for _, raw := range branch {
			if k := c.resolveDocValueType(raw, at); k != "" {
				parts = append(parts, k)
			}
		}
		parts = compactStrings(parts)
		if len(parts) == 0 {
			continue
		}
		if len(parts) > 1 {
			slices.Sort(parts)
		}
		out = append(out, strings.Join(parts, "&"))
	}
	return out
}

func (c *collector) resolveDocValueType(raw string, at int) string {
	lower := Fold(raw)
	if lower == "$this" || lower == "static" {
		return Static
	}
	if lower == "self" && c.inTrait(at) {
		return Self
	}
	var conditional bool
	if !strings.Contains(raw, `\`) {
		if lower == "self" {
			return c.classKeyAt(at)
		}
		if lower == "parent" {
			if k := c.classDeclAt(at); k != nil {
				return k.parent
			}
			return ""
		}
		var kw bool
		kw, conditional = c.docKeyword(raw)
		if kw || c.isTemplateAt(raw, at) {
			return ""
		}
	}
	if !isValidDocName(raw) {
		return ""
	}
	key := c.classKeyOf(docNameVertex(raw), &position.Position{StartPos: at})
	if conditional {
		return ConditionalKey(key)
	}
	return key
}

// collectDoc scans the docblock directly before node (once per docblock) and records its links and member accesses,
// returning the cached parsedDoc for callers that also inspect its tags. When scopeNode is true (class-like,
// function, method, closure or arrow function), `@template` and local type alias names are registered for node's range.
func (c *collector) collectDoc(node ast.Vertex, scopeNode bool) *parsedDoc {
	if node == nil {
		return nil
	}
	p := node.GetPosition()
	if p == nil {
		return nil
	}
	pd := c.parseDoc(node)
	if pd == nil || pd.collected {
		return pd
	}
	pd.collected = true

	doc := pd.text
	hasInline := strings.Contains(doc, "{@")
	if len(pd.tags) == 0 && !hasInline {
		return pd
	}

	// Pass 1: gather template and local type alias names declared in this docblock.
	var declared map[string]bool
	addDecl := func(name string) {
		if !isPHPIdent(name) {
			return
		}
		if declared == nil {
			declared = map[string]bool{}
		}
		declared[name] = true
	}
	for _, t := range pd.tags {
		switch t.kind {
		case "template", "template-covariant", "template-contravariant":
			if name, _ := scanIdentAt(doc, t.bodyOff, t.bodyEnd); name != "" {
				addDecl(name)
			}
		case "type":
			if t.prefix != "" {
				if name, _ := scanIdentAt(doc, t.bodyOff, t.bodyEnd); name != "" {
					addDecl(name)
				}
			}
		case "import-type":
			if t.prefix != "" {
				if name := parseImportTypeAlias(doc, t.bodyOff, t.bodyEnd); name != "" {
					addDecl(name)
				}
			}
		}
	}
	if scopeNode && len(declared) > 0 {
		c.templateScopes = append(c.templateScopes, templateScope{start: p.StartPos, end: p.EndPos, names: declared})
	}

	templates := c.templatesAt(p.StartPos)
	if !scopeNode && len(declared) > 0 {
		merged := map[string]bool{}
		for k := range templates {
			merged[k] = true
		}
		for k := range declared {
			merged[k] = true
		}
		templates = merged
	}

	// Pass 2: collect links and member sites from every block tag and inline tag.
	var refs []docRef
	emit := func(r docRef) { refs = append(refs, r) }
	for _, t := range pd.tags {
		switch {
		case docTypeTags[t.kind], t.prefix != "" && (docPrefixedTypeTags[t.kind] || docAssertTags[t.kind]):
			if t.typStart < t.typEnd {
				c.walkDocType(doc, t.typStart, t.typEnd, templates, emit)
			}
		case t.kind == "method":
			c.parseDocMethod(doc, t.bodyOff, t.bodyEnd, templates, emit)
		case t.kind == "template" || t.kind == "template-covariant" || t.kind == "template-contravariant":
			c.parseDocTemplateBounds(doc, t.bodyOff, t.bodyEnd, templates, emit)
		case t.prefix != "" && t.kind == "type":
			c.parseDocTypeAlias(doc, t.bodyOff, t.bodyEnd, templates, emit)
		case t.prefix != "" && t.kind == "import-type":
			c.parseDocImportType(doc, t.bodyOff, t.bodyEnd, templates, emit)
		case (t.kind == "see" || t.kind == "uses") && t.prefix == "":
			c.parseDocFQSEN(doc, t.bodyOff, t.bodyEnd, templates, emit)
		}
	}
	if hasInline {
		c.scanInlineDocTags(doc, templates, emit)
	}

	at := p.StartPos
	selfClass := c.classKeyAt(at)
	docStart := pd.start
	for _, r := range refs {
		span := Range{Start: c.lines.at(docStart + r.start), End: c.lines.at(docStart + r.end)}
		switch r.kind {
		case classRef, functionRef, constRef:
			if key, fallback, aliased, unqual, prefix := c.resolveLink(docNameVertex(r.name), r.kind); key != "" {
				var edit Range
				if !aliased {
					segOff := strings.LastIndex(r.name, `\`) + 1
					edit = Range{Start: c.lines.at(docStart + r.start + segOff), End: c.lines.at(docStart + r.end)}
				}
				c.links = append(c.links, Link{Key: key, Fallback: fallback, Name: span, Edit: edit, Unqual: unqual, NS: c.nsID})
				if prefix != "" {
					c.prefixes = append(c.prefixes, Prefix{Target: prefix, Name: span})
				}
			}
		case MemberMethod, MemberProperty, MemberConst:
			rec := c.docStaticRecv(r.class, at)
			if !rec.known() {
				continue
			}
			c.sites = append(c.sites, site{
				kind:         r.kind,
				name:         r.name,
				r:            rec,
				caller:       selfClass,
				staticAccess: true,
				indirect:     true,
				memberScope:  ScopeClass,
				offset:       at,
				at:           span,
			})
		}
	}
	return pd
}

func (c *collector) docStaticRecv(class string, at int) recv {
	caller := c.classKeyAt(at)
	if !strings.Contains(class, `\`) {
		switch Fold(class) {
		case "self", "static":
			return recv{classes: classList(caller), caller: caller}
		case "parent":
			if k := c.classDeclAt(at); k != nil {
				return recv{classes: classList(k.parent), caller: caller, parent: true}
			}
			return recv{}
		}
	}
	if !isValidDocName(class) {
		return recv{}
	}
	key := c.classKeyOf(docNameVertex(class), &position.Position{StartPos: at})
	return recv{classes: classList(key), caller: caller}
}

func (c *collector) templatesAt(at int) map[string]bool {
	var out map[string]bool
	for _, ts := range c.templateScopes {
		if ts.start <= at && at < ts.end {
			if out == nil {
				out = map[string]bool{}
			}
			for k := range ts.names {
				out[k] = true
			}
		}
	}
	return out
}

func (c *collector) isTemplateAt(name string, at int) bool {
	for _, ts := range c.templateScopes {
		if ts.start <= at && at < ts.end && ts.names[name] {
			return true
		}
	}
	return false
}

// forEachBlockTag walks every recognized block tag at line starts in doc.
func forEachBlockTag(doc string, fn func(docTag) bool) {
	if len(doc) < 5 || !strings.HasPrefix(doc, "/**") || !strings.HasSuffix(doc, "*/") {
		return
	}
	limit := len(doc) - 2
	i := 3
	for i < limit && doc[i] == '*' {
		i++
	}
	firstLine := true
	for i < limit {
		for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
			i++
		}
		if !firstLine && i < limit && doc[i] == '*' {
			i++
			for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
				i++
			}
		}
		firstLine = false
		if i < limit && doc[i] == '@' {
			tagStart := i + 1
			j := tagStart
			for j < limit && (isIdentChar(doc[j]) || doc[j] == '-') {
				j++
			}
			if j > tagStart && (j == limit || doc[j] == ' ' || doc[j] == '\t' || doc[j] == '\n' || doc[j] == '\r') {
				rawTag := doc[tagStart:j]
				prefix, kind := splitTagPrefix(rawTag)
				bodyOff := j
				for bodyOff < limit && (doc[bodyOff] == ' ' || doc[bodyOff] == '\t') {
					bodyOff++
				}
				switch {
				case docTypeTags[kind], prefix != "" && docPrefixedTypeTags[kind]:
					typStart, typEnd := scanDocTypeRange(doc, bodyOff, limit)
					varName, varStart, varEnd := scanDocVar(doc, typEnd, limit)
					if !fn(docTag{kind: kind, prefix: prefix, typStart: typStart, typEnd: typEnd, varName: varName, varStart: varStart, varEnd: varEnd, bodyOff: bodyOff, bodyEnd: typEnd}) {
						return
					}
					i = nextLineStart(doc, typEnd, limit)
					continue
				case prefix != "" && docAssertTags[kind]:
					tOff := skipAssertModifiers(doc, bodyOff, limit)
					typStart, typEnd := scanDocTypeRange(doc, tOff, limit)
					if !fn(docTag{kind: kind, prefix: prefix, typStart: typStart, typEnd: typEnd, bodyOff: bodyOff, bodyEnd: typEnd}) {
						return
					}
					i = nextLineStart(doc, typEnd, limit)
					continue
				case kind == "method":
					sigEnd := scanMethodEnd(doc, bodyOff, limit)
					if !fn(docTag{kind: "method", prefix: prefix, bodyOff: bodyOff, bodyEnd: sigEnd}) {
						return
					}
					i = nextLineStart(doc, sigEnd, limit)
					continue
				case kind == "template" || kind == "template-covariant" || kind == "template-contravariant":
					tEnd := scanTemplateEnd(doc, bodyOff, limit)
					if !fn(docTag{kind: kind, prefix: prefix, bodyOff: bodyOff, bodyEnd: tEnd}) {
						return
					}
					i = nextLineStart(doc, tEnd, limit)
					continue
				case prefix != "" && kind == "type":
					tEnd := scanTypeAliasEnd(doc, bodyOff, limit)
					if !fn(docTag{kind: "type", prefix: prefix, bodyOff: bodyOff, bodyEnd: tEnd}) {
						return
					}
					i = nextLineStart(doc, tEnd, limit)
					continue
				case prefix != "" && kind == "import-type":
					lineEnd := endOfLine(doc, bodyOff, limit)
					if !fn(docTag{kind: "import-type", prefix: prefix, bodyOff: bodyOff, bodyEnd: lineEnd}) {
						return
					}
					i = nextLineStart(doc, lineEnd, limit)
					continue
				case prefix == "" && (kind == "see" || kind == "uses"):
					lineEnd := endOfLine(doc, bodyOff, limit)
					if !fn(docTag{kind: kind, bodyOff: bodyOff, bodyEnd: lineEnd}) {
						return
					}
					i = nextLineStart(doc, lineEnd, limit)
					continue
				}
			}
		}
		i = nextLineStart(doc, i, limit)
	}
}

func splitTagPrefix(raw string) (prefix, kind string) {
	if rest, ok := strings.CutPrefix(raw, "phpstan-"); ok {
		return "phpstan-", rest
	}
	if rest, ok := strings.CutPrefix(raw, "psalm-"); ok {
		return "psalm-", rest
	}
	if rest, ok := strings.CutPrefix(raw, "phan-"); ok {
		return "phan-", rest
	}
	return "", raw
}

// skipAssertModifiers skips optional `!` (negation) and `=` (equality) before the type in `@phpstan-assert*`.
func skipAssertModifiers(doc string, i, limit int) int {
	if i < limit && doc[i] == '!' {
		i++
		for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
			i++
		}
	}
	if i < limit && doc[i] == '=' {
		i++
		for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
			i++
		}
	}
	return i
}

func endOfLine(doc string, i, limit int) int {
	if rel := strings.IndexAny(doc[i:limit], "\n\r"); rel >= 0 {
		return i + rel
	}
	return limit
}

func nextLineStart(doc string, i, limit int) int {
	if rel := strings.IndexByte(doc[i:limit], '\n'); rel >= 0 {
		return i + rel + 1
	}
	return limit
}

// isNextLineBlockTag reports whether the line starting after the newline at i begins with a block tag `@...`.
func isNextLineBlockTag(doc string, i, limit int) bool {
	for i < limit && (doc[i] == '\r' || doc[i] == '\n') {
		i++
	}
	for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
		i++
	}
	if i < limit && doc[i] == '*' {
		i++
		for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
			i++
		}
	}
	return i < limit && doc[i] == '@'
}

// scanDocTypeRange scans one PHPDoc type expression starting at start (up to limit), keeping balanced brackets
// (including multiline shapes/generics), `|`/`&` with spaces, and callable return types (`callable(Foo): Bar`) intact.
// A type never begins with `$var` (other than `$this`), `&` or `...`: those are typeless parameter tags.
func scanDocTypeRange(doc string, start, limit int) (int, int) {
	if start >= limit ||
		(doc[start] == '$' && !isThisPrefix(doc, start, limit)) ||
		doc[start] == '&' ||
		(start+3 <= limit && doc[start:start+3] == "...") {
		return start, start
	}
	i, depth := start, 0
	afterOp := false
	afterCloseParen := false
	for i < limit {
		ch := doc[i]
		if ch == '\'' || ch == '"' {
			i = skipQuoted(doc, i, limit)
			afterOp = false
			afterCloseParen = false
			continue
		}
		if ch == '\n' || ch == '\r' {
			if depth == 0 || isNextLineBlockTag(doc, i, limit) {
				break
			}
			i++
			continue
		}
		switch ch {
		case '(', '<', '{', '[':
			depth++
			afterOp = false
			afterCloseParen = false
			i++
		case ')', '>', '}', ']':
			if depth == 0 {
				goto done
			}
			depth--
			afterOp = false
			afterCloseParen = depth == 0 && ch == ')'
			i++
		case '|', '&':
			if depth == 0 {
				afterOp = true
				afterCloseParen = false
			}
			i++
		case ':':
			if i+1 < limit && doc[i+1] == ':' {
				afterOp = false
				afterCloseParen = false
				i += 2
				continue
			}
			if depth == 0 {
				if afterCloseParen {
					afterOp = true
					afterCloseParen = false
					i++
					continue
				}
				goto done
			}
			i++
		case ',', ';', '=':
			if depth == 0 {
				goto done
			}
			i++
		case ' ', '\t':
			if depth > 0 {
				i++
				continue
			}
			k := i
			for k < limit && (doc[k] == ' ' || doc[k] == '\t') {
				k++
			}
			if k >= limit || doc[k] == '\n' || doc[k] == '\r' {
				goto done
			}
			if afterOp {
				if (doc[k] != '$' || isThisPrefix(doc, k, limit)) && !(doc[k] == '&' && k+1 < limit && doc[k+1] == '$') {
					afterOp = false
					afterCloseParen = false
					i = k
					continue
				}
				goto done
			}
			if afterCloseParen && doc[k] == ':' && !(k+1 < limit && doc[k+1] == ':') {
				afterOp = true
				afterCloseParen = false
				i = k + 1
				continue
			}
			if doc[k] == '|' {
				afterOp = true
				afterCloseParen = false
				i = k + 1
				continue
			}
			if doc[k] == '&' && !(k+1 < limit && doc[k+1] == '$') {
				afterOp = true
				afterCloseParen = false
				i = k + 1
				continue
			}
			goto done
		default:
			afterOp = false
			afterCloseParen = false
			i++
		}
	}
done:
	end := i
	for end > start && (doc[end-1] == ' ' || doc[end-1] == '\t') {
		end--
	}
	return start, end
}

func skipQuoted(doc string, i, limit int) int {
	quote := doc[i]
	i++
	for i < limit && doc[i] != '\n' && doc[i] != '\r' {
		if doc[i] == '\\' && i+1 < limit {
			i += 2
			continue
		}
		if doc[i] == quote {
			return i + 1
		}
		i++
	}
	return i
}

func isThisPrefix(doc string, i, limit int) bool {
	if i+5 > limit || Fold(doc[i:i+5]) != "$this" {
		return false
	}
	return i+5 == limit || !isIdentChar(doc[i+5])
}

// scanDocVar scans an optional parameter/variable name (`&$x`, `...$x`, `$x`) after a PHPDoc type on the same line.
func scanDocVar(doc string, i, limit int) (string, int, int) {
	for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
		i++
	}
	if i < limit && doc[i] == '&' {
		i++
	}
	if i+3 <= limit && doc[i:i+3] == "..." {
		i += 3
	}
	if i >= limit || doc[i] != '$' {
		return "", 0, 0
	}
	i++
	start := i
	for i < limit && isIdentChar(doc[i]) {
		i++
	}
	return doc[start:i], start, i
}

// scanMethodEnd finds the end offset of a `@method` signature, spanning lines while inside balanced brackets.
func scanMethodEnd(doc string, start, limit int) int {
	i, depth := start, 0
	for i < limit {
		ch := doc[i]
		if ch == '\'' || ch == '"' {
			i = skipQuoted(doc, i, limit)
			continue
		}
		if ch == '\n' || ch == '\r' {
			if depth == 0 || isNextLineBlockTag(doc, i, limit) {
				break
			}
			i++
			continue
		}
		switch ch {
		case '(', '<', '{', '[':
			depth++
		case ')', '>', '}', ']':
			if depth > 0 {
				depth--
			}
		}
		i++
	}
	return i
}

// scanTemplateEnd finds the end offset of a `@template` tag, spanning lines when its bound or default type is multiline.
func scanTemplateEnd(doc string, start, limit int) int {
	_, i := scanIdentAt(doc, start, limit)
	for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
		i++
	}
	if kw, after := scanIdentAt(doc, i, limit); (Fold(kw) == "of" || Fold(kw) == "as") &&
		after < limit && (doc[after] == ' ' || doc[after] == '\t') {
		for after < limit && (doc[after] == ' ' || doc[after] == '\t') {
			after++
		}
		_, i = scanDocTypeRange(doc, after, limit)
	}
	for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
		i++
	}
	if i < limit && doc[i] == '=' {
		i++
		for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
			i++
		}
		_, i = scanDocTypeRange(doc, i, limit)
	}
	return endOfLine(doc, i, limit)
}

func (c *collector) parseDocTemplateBounds(doc string, start, limit int, templates map[string]bool, emit func(docRef)) {
	_, i := scanIdentAt(doc, start, limit)
	for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
		i++
	}
	if kw, after := scanIdentAt(doc, i, limit); (Fold(kw) == "of" || Fold(kw) == "as") &&
		after < limit && (doc[after] == ' ' || doc[after] == '\t') {
		for after < limit && (doc[after] == ' ' || doc[after] == '\t') {
			after++
		}
		bStart, bEnd := scanDocTypeRange(doc, after, limit)
		if bStart < bEnd {
			c.walkDocType(doc, bStart, bEnd, templates, emit)
		}
		i = bEnd
	}
	for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
		i++
	}
	if i < limit && doc[i] == '=' {
		i++
		for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
			i++
		}
		dStart, dEnd := scanDocTypeRange(doc, i, limit)
		if dStart < dEnd {
			c.walkDocType(doc, dStart, dEnd, templates, emit)
		}
	}
}

// scanTypeAliasEnd finds the end offset of `@phpstan-type Alias[<T>] [=] Type`, supporting multiline types.
func scanTypeAliasEnd(doc string, start, limit int) int {
	_, i := scanIdentAt(doc, start, limit)
	for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
		i++
	}
	if i < limit && doc[i] == '<' {
		if closeIdx := findMatchingBracket(doc, i, limit, '<', '>'); closeIdx >= 0 {
			i = closeIdx + 1
		}
	}
	for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
		i++
	}
	if i < limit && doc[i] == '=' {
		i++
		for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
			i++
		}
	}
	_, end := scanDocTypeRange(doc, i, limit)
	return endOfLine(doc, end, limit)
}

// parseDocTypeAlias parses `@phpstan-type Alias[<T of Bound>] [=] Type` and emits links from the template bounds
// and the alias body type; the alias name itself is not a link.
func (c *collector) parseDocTypeAlias(doc string, start, limit int, templates map[string]bool, emit func(docRef)) {
	alias, i := scanIdentAt(doc, start, limit)
	if alias == "" {
		return
	}
	for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
		i++
	}
	scope := templates
	if i < limit && doc[i] == '<' {
		if closeIdx := findMatchingBracket(doc, i, limit, '<', '>'); closeIdx >= 0 {
			scope = c.parseInlineTemplateList(doc, i+1, closeIdx, templates, emit)
			i = closeIdx + 1
		}
	}
	for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
		i++
	}
	if i < limit && doc[i] == '=' {
		i++
		for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
			i++
		}
	}
	tStart, tEnd := scanDocTypeRange(doc, i, limit)
	if tStart < tEnd {
		c.walkDocType(doc, tStart, tEnd, scope, emit)
	}
}

func parseImportTypeAlias(doc string, start, limit int) string {
	orig, i := scanIdentAt(doc, start, limit)
	if orig == "" {
		return ""
	}
	for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
		i++
	}
	kw, i := scanIdentAt(doc, i, limit)
	if Fold(kw) != "from" {
		return ""
	}
	for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
		i++
	}
	_, i = scanDocTypeRange(doc, i, limit)
	for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
		i++
	}
	if asKw, after := scanIdentAt(doc, i, limit); Fold(asKw) == "as" {
		for after < limit && (doc[after] == ' ' || doc[after] == '\t') {
			after++
		}
		if alias, _ := scanIdentAt(doc, after, limit); alias != "" {
			return alias
		}
	}
	return orig
}

// parseDocImportType parses `@phpstan-import-type Orig from Class [as Alias]` and emits the class link after `from`.
func (c *collector) parseDocImportType(doc string, start, limit int, templates map[string]bool, emit func(docRef)) {
	orig, i := scanIdentAt(doc, start, limit)
	if orig == "" {
		return
	}
	for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
		i++
	}
	kw, i := scanIdentAt(doc, i, limit)
	if Fold(kw) != "from" {
		return
	}
	for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
		i++
	}
	cStart := i
	for i < limit && (isIdentChar(doc[i]) || doc[i] == '\\') {
		i++
	}
	if cStart < i {
		raw := doc[cStart:i]
		if c.isDocClassLink(raw, templates) {
			emit(docRef{kind: classRef, name: raw, start: cStart, end: i})
		}
	}
}

// parseDocMethod parses `@method [static] [ReturnType] name[<Templates>](Params...)` and emits class links in the
// return type, template bounds and parameter types; the virtual method name itself is not a symbol.
func (c *collector) parseDocMethod(doc string, start, limit int, templates map[string]bool, emit func(docRef)) {
	i := start
	for i < limit && (doc[i] == ' ' || doc[i] == '\t') {
		i++
	}
	// Optional leading `static` modifier (not when part of `static|...` or `static&...`).
	if kw, after := scanIdentAt(doc, i, limit); Fold(kw) == "static" &&
		after < limit && (doc[after] == ' ' || doc[after] == '\t') {
		k := after
		for k < limit && (doc[k] == ' ' || doc[k] == '\t') {
			k++
		}
		if k < limit && doc[k] != '|' && doc[k] != '&' && doc[k] != '(' {
			i = k
		}
	}

	// Scan a candidate return type; if followed by `name[<...>](...)`, it is the return type.
	candStart, candEnd := scanDocTypeRange(doc, i, limit)
	if candStart >= candEnd {
		return
	}
	afterCand := candEnd
	for afterCand < limit && (doc[afterCand] == ' ' || doc[afterCand] == '\t') {
		afterCand++
	}

	var retStart, retEnd int
	var tmplStart, tmplEnd int
	var paramsStart, paramsEnd int

	if tS, tE, pS, pE, ok := matchMethodNameAndParams(doc, afterCand, limit); ok {
		retStart, retEnd = candStart, candEnd
		tmplStart, tmplEnd = tS, tE
		paramsStart, paramsEnd = pS, pE
	} else if tS, tE, pS, pE, ok := matchMethodNameAndParams(doc, candStart, limit); ok {
		// No return type: `@method name(Foo $a)`
		tmplStart, tmplEnd = tS, tE
		paramsStart, paramsEnd = pS, pE
	} else {
		return
	}

	scope := templates
	if tmplStart < tmplEnd {
		scope = c.parseInlineTemplateList(doc, tmplStart, tmplEnd, templates, emit)
	}
	if retStart < retEnd {
		c.walkDocType(doc, retStart, retEnd, scope, emit)
	}
	if paramsStart < paramsEnd {
		c.parseDocMethodParams(doc, paramsStart, paramsEnd, scope, emit)
	}
}

// matchMethodNameAndParams matches `<ident>[<...>](...)` starting at i, returning inner ranges of `<...>` and `(...)`.
func matchMethodNameAndParams(doc string, i, limit int) (tmplStart, tmplEnd, paramsStart, paramsEnd int, ok bool) {
	name, j := scanIdentAt(doc, i, limit)
	if name == "" {
		return 0, 0, 0, 0, false
	}
	if j < limit && doc[j] == '<' {
		closeIdx := findMatchingBracket(doc, j, limit, '<', '>')
		if closeIdx < 0 {
			return 0, 0, 0, 0, false
		}
		tmplStart, tmplEnd = j+1, closeIdx
		j = closeIdx + 1
	}
	if j >= limit || doc[j] != '(' {
		return 0, 0, 0, 0, false
	}
	closeParen := findMatchingBracket(doc, j, limit, '(', ')')
	if closeParen < 0 {
		return 0, 0, 0, 0, false
	}
	return tmplStart, tmplEnd, j + 1, closeParen, true
}

func (c *collector) parseDocMethodParams(doc string, start, end int, templates map[string]bool, emit func(docRef)) {
	for _, item := range splitTopLevel(doc, start, end, ',') {
		p := docTypeParser{doc: doc, pos: item.start, end: item.end}
		p.skipWS()
		if p.pos >= p.end {
			continue
		}
		tStart, tEnd := scanDocTypeRange(doc, p.pos, p.end)
		if tStart < tEnd {
			c.walkDocType(doc, tStart, tEnd, templates, emit)
		}
	}
}

// scanInlineDocTags finds `{@see ...}` and `{@link ...}` anywhere in doc and parses their FQSEN targets.
func (c *collector) scanInlineDocTags(doc string, templates map[string]bool, emit func(docRef)) {
	if len(doc) < 5 || !strings.HasPrefix(doc, "/**") || !strings.HasSuffix(doc, "*/") {
		return
	}
	limit := len(doc) - 2
	i := 3
	for i < limit {
		rel := strings.Index(doc[i:limit], "{@")
		if rel < 0 {
			return
		}
		j := i + rel + 2
		tagEnd := j
		for tagEnd < limit && (isIdentChar(doc[tagEnd]) || doc[tagEnd] == '-') {
			tagEnd++
		}
		tag := doc[j:tagEnd]
		if (tag == "see" || tag == "link") && tagEnd < limit && (doc[tagEnd] == ' ' || doc[tagEnd] == '\t') {
			k := tagEnd
			for k < limit && (doc[k] == ' ' || doc[k] == '\t') {
				k++
			}
			closeBrace := strings.IndexAny(doc[k:limit], "}\n\r")
			targetLimit := limit
			if closeBrace >= 0 {
				targetLimit = k + closeBrace
			}
			c.parseDocFQSEN(doc, k, targetLimit, templates, emit)
		}
		i = tagEnd
	}
}

// parseDocFQSEN parses the first token in doc[start:limit] as a PHPDoc FQSEN:
// Class or constant, Class::method(), Class::$prop, Class::CONST, or func(); URLs and non-FQSEN tokens are skipped.
func (c *collector) parseDocFQSEN(doc string, start, limit int, templates map[string]bool, emit func(docRef)) {
	for start < limit && (doc[start] == ' ' || doc[start] == '\t') {
		start++
	}
	end := start
	for end < limit && doc[end] != ' ' && doc[end] != '\t' && doc[end] != '\n' && doc[end] != '\r' && doc[end] != '}' {
		end++
	}
	if start >= end {
		return
	}
	tok := doc[start:end]
	if strings.Contains(tok, "://") || strings.HasPrefix(Fold(tok), "mailto:") {
		return
	}
	if sep := strings.Index(tok, "::"); sep >= 0 {
		classPart := tok[:sep]
		memberPart := tok[sep+2:]
		if classPart == "" || memberPart == "" || strings.Contains(memberPart, "::") {
			return
		}
		lowerClass := Fold(classPart)
		isRelativeClass := lowerClass == "self" || lowerClass == "static" || lowerClass == "parent"
		if !isRelativeClass {
			if !c.isDocClassLink(classPart, templates) {
				return
			}
			emit(docRef{kind: classRef, name: classPart, start: start, end: start + len(classPart)})
		}
		mOff := start + sep + 2
		switch {
		case strings.HasSuffix(memberPart, "()"):
			mName := memberPart[:len(memberPart)-2]
			if isPHPIdent(mName) {
				emit(docRef{kind: MemberMethod, name: mName, class: classPart, start: mOff, end: mOff + len(mName)})
			}
		case strings.HasPrefix(memberPart, "$"):
			mName := memberPart[1:]
			if isPHPIdent(mName) {
				emit(docRef{kind: MemberProperty, name: mName, class: classPart, start: mOff + 1, end: mOff + 1 + len(mName)})
			}
		default:
			if isPHPIdent(memberPart) && Fold(memberPart) != "class" {
				emit(docRef{kind: MemberConst, name: memberPart, class: classPart, start: mOff, end: mOff + len(memberPart)})
			}
		}
		return
	}
	if strings.HasSuffix(tok, "()") {
		fnName := tok[:len(tok)-2]
		if isValidDocName(fnName) {
			emit(docRef{kind: functionRef, name: fnName, start: start, end: start + len(fnName)})
		}
		return
	}
	// A bare FQSEN without `::` or `()` may name either a class-like or a constant (their keys are disjoint).
	if c.isDocClassLink(tok, templates) {
		emit(docRef{kind: classRef, name: tok, start: start, end: end})
		emit(docRef{kind: constRef, name: tok, start: start, end: end})
	}
}

func (c *collector) isDocClassLink(raw string, templates map[string]bool) bool {
	if !isValidDocName(raw) {
		return false
	}
	if !strings.Contains(raw, `\`) {
		kw, _ := c.docKeyword(raw)
		if kw || templates[raw] {
			return false
		}
	}
	return true
}

// walkDocType walks every type node in doc[start:end] and emits class links and class constant accesses.
func (c *collector) walkDocType(doc string, start, end int, templates map[string]bool, emit func(docRef)) {
	p := docTypeParser{c: c, doc: doc, pos: start, end: end, templates: templates, emit: emit}
	p.parseType()
}

// parseDocTopTypes parses text as a PHPDoc type and returns top-level union branches, each as a list of
// intersection class/special names (generic arguments stripped; arrays, shapes, constants and callables omitted).
func parseDocTopTypes(text string) [][]string {
	p := docTypeParser{doc: text, pos: 0, end: len(text)}
	return p.parseTopUnion()
}

// splitDocTopTerms returns the top-level union/intersection type slices of text (unwrapping outer parentheses),
// used by callback type analysis.
func splitDocTopTerms(text string) []string {
	var out []string
	var walk func(start, end int)
	walk = func(start, end int) {
		for _, part := range splitTopLevelAny(text, start, end, "|&") {
			p := docTypeParser{doc: text, pos: part.start, end: part.end}
			p.skipWS()
			s := p.pos
			e := part.end
			for e > s && (text[e-1] == ' ' || text[e-1] == '\t' || text[e-1] == '\n' || text[e-1] == '\r') {
				e--
			}
			if s >= e {
				continue
			}
			if text[s] == '(' && findMatchingBracket(text, s, e, '(', ')') == e-1 {
				walk(s+1, e-1)
				continue
			}
			out = append(out, text[s:e])
		}
	}
	walk(0, len(text))
	return out
}

type span struct {
	start, end int
}

type docTypeParser struct {
	c         *collector
	doc       string
	pos, end  int
	templates map[string]bool
	emit      func(docRef)
}

func (p *docTypeParser) skipWS() {
	for p.pos < p.end {
		switch p.doc[p.pos] {
		case ' ', '\t', '\r':
			p.pos++
		case '\n':
			p.pos++
			for p.pos < p.end && (p.doc[p.pos] == ' ' || p.doc[p.pos] == '\t') {
				p.pos++
			}
			if p.pos < p.end && p.doc[p.pos] == '*' {
				p.pos++
			}
		default:
			return
		}
	}
}

func (p *docTypeParser) parseType() {
	p.parseConditional()
}

func (p *docTypeParser) parseConditional() {
	p.parseUnion()
	p.skipWS()
	saved := p.pos
	if kw, after := scanIdentAt(p.doc, p.pos, p.end); Fold(kw) == "is" &&
		after < p.end && isWS(p.doc[after]) {
		p.pos = after
		p.skipWS()
		if notKw, afterNot := scanIdentAt(p.doc, p.pos, p.end); Fold(notKw) == "not" &&
			afterNot < p.end && isWS(p.doc[afterNot]) {
			p.pos = afterNot
		}
		p.parseUnion()
		p.skipWS()
		if p.pos < p.end && p.doc[p.pos] == '?' {
			p.pos++
			p.parseType()
			p.skipWS()
			if p.pos < p.end && p.doc[p.pos] == ':' {
				p.pos++
				p.parseType()
			}
			return
		}
		p.pos = saved
	}
}

func (p *docTypeParser) parseUnion() {
	p.parseIntersection()
	for {
		p.skipWS()
		if p.pos >= p.end || p.doc[p.pos] != '|' {
			return
		}
		p.pos++
		p.parseIntersection()
	}
}

func (p *docTypeParser) parseIntersection() {
	p.parseUnary()
	for {
		p.skipWS()
		if p.pos >= p.end || p.doc[p.pos] != '&' {
			return
		}
		// Do not consume `&$var` (callable parameter by-reference marker).
		if p.pos+1 < p.end && p.doc[p.pos+1] == '$' {
			return
		}
		p.pos++
		p.parseUnary()
	}
}

func (p *docTypeParser) parseUnary() {
	p.skipWS()
	for p.pos < p.end && p.doc[p.pos] == '?' {
		p.pos++
		p.skipWS()
	}
	p.parsePostfix()
}

func (p *docTypeParser) parsePostfix() {
	isPlainVar := p.parsePrimary()
	for {
		p.skipWS()
		if p.pos >= p.end || p.doc[p.pos] != '[' {
			return
		}
		closeIdx := findMatchingBracket(p.doc, p.pos, p.end, '[', ']')
		if closeIdx < 0 {
			p.pos++
			return
		}
		inner := p.pos + 1
		p.pos = closeIdx + 1
		if isPlainVar {
			continue
		}
		sub := docTypeParser{c: p.c, doc: p.doc, pos: inner, end: closeIdx, templates: p.templates, emit: p.emit}
		sub.skipWS()
		if sub.pos < sub.end {
			sub.parseType()
		}
	}
}

// parsePrimary parses a primary type and reports whether it was a plain `$var` (not `$this`).
func (p *docTypeParser) parsePrimary() bool {
	p.skipWS()
	if p.pos >= p.end {
		return false
	}
	ch := p.doc[p.pos]
	switch {
	case ch == '(':
		closeIdx := findMatchingBracket(p.doc, p.pos, p.end, '(', ')')
		if closeIdx < 0 {
			p.pos++
			return false
		}
		inner := p.pos + 1
		p.pos = closeIdx + 1
		p.c.walkDocType(p.doc, inner, closeIdx, p.templates, p.emit)
	case ch == '\'' || ch == '"':
		p.pos = skipQuoted(p.doc, p.pos, p.end)
	case ch == '$':
		isThis := isThisPrefix(p.doc, p.pos, p.end)
		p.pos++
		for p.pos < p.end && isIdentChar(p.doc[p.pos]) {
			p.pos++
		}
		return !isThis
	case ch == '*':
		p.pos++
	case ch >= '0' && ch <= '9' || (ch == '-' && p.pos+1 < p.end && p.doc[p.pos+1] >= '0' && p.doc[p.pos+1] <= '9'):
		p.pos++
		for p.pos < p.end && (isIdentChar(p.doc[p.pos]) || p.doc[p.pos] == '.') {
			p.pos++
		}
	case isNameStart(ch):
		nameStart := p.pos
		p.pos++
		for p.pos < p.end && (isIdentChar(p.doc[p.pos]) || p.doc[p.pos] == '\\' || p.doc[p.pos] == '-') {
			p.pos++
		}
		nameEnd := p.pos
		raw := p.doc[nameStart:nameEnd]
		lower := Fold(raw)

		// Class constant fetch: `Foo::CONST`, `Foo::class`, `Foo::PREFIX_*`.
		if p.pos+2 <= p.end && p.doc[p.pos:p.pos+2] == "::" {
			p.pos += 2
			cStart := p.pos
			for p.pos < p.end && (isIdentChar(p.doc[p.pos]) || p.doc[p.pos] == '*') {
				p.pos++
			}
			constName := p.doc[cStart:p.pos]
			isRelative := lower == "self" || lower == "static" || lower == "parent"
			if !isRelative && p.c.isDocClassLink(raw, p.templates) && p.emit != nil {
				p.emit(docRef{kind: classRef, name: raw, start: nameStart, end: nameEnd})
			}
			if (isRelative || p.c.isDocClassLink(raw, p.templates)) &&
				isPHPIdent(constName) && Fold(constName) != "class" && p.emit != nil {
				p.emit(docRef{kind: MemberConst, name: constName, class: raw, start: cStart, end: p.pos})
			}
			return false
		}

		if p.c.isDocClassLink(raw, p.templates) && p.emit != nil {
			p.emit(docRef{kind: classRef, name: raw, start: nameStart, end: nameEnd})
		}

		// Check postfix generic `<...>`, shape `{...}`, or callable `(...): Ret`.
		p.skipWS()
		scope := p.templates
		if p.pos < p.end && p.doc[p.pos] == '<' {
			closeIdx := findMatchingBracket(p.doc, p.pos, p.end, '<', '>')
			if closeIdx >= 0 {
				innerStart, innerEnd := p.pos+1, closeIdx
				p.pos = closeIdx + 1
				p.skipWS()
				if p.pos < p.end && p.doc[p.pos] == '(' {
					// Generic callable: `callable<T of Foo>(T $x): T`
					scope = p.c.parseInlineTemplateList(p.doc, innerStart, innerEnd, p.templates, p.emit)
				} else {
					p.c.parseGenericArgs(p.doc, innerStart, innerEnd, lower, p.templates, p.emit)
				}
			}
		}
		if p.pos < p.end && p.doc[p.pos] == '{' {
			closeIdx := findMatchingBracket(p.doc, p.pos, p.end, '{', '}')
			if closeIdx >= 0 {
				p.c.parseShapeItems(p.doc, p.pos+1, closeIdx, scope, p.emit)
				p.pos = closeIdx + 1
			}
			return false
		}
		if p.pos < p.end && p.doc[p.pos] == '(' {
			closeIdx := findMatchingBracket(p.doc, p.pos, p.end, '(', ')')
			if closeIdx >= 0 {
				p.c.parseCallableParams(p.doc, p.pos+1, closeIdx, scope, p.emit)
				p.pos = closeIdx + 1
				p.skipWS()
				if p.pos < p.end && p.doc[p.pos] == ':' && !(p.pos+1 < p.end && p.doc[p.pos+1] == ':') {
					p.pos++
					retParser := docTypeParser{c: p.c, doc: p.doc, pos: p.pos, end: p.end, templates: scope, emit: p.emit}
					retParser.parseType()
					p.pos = retParser.pos
				}
			}
		}
	default:
		p.pos++
	}
	return false
}

// parseTopUnion extracts top-level union/intersection class or special names for receiver type resolution.
func (p *docTypeParser) parseTopUnion() [][]string {
	var branches [][]string
	for _, bSpan := range splitTopLevel(p.doc, p.pos, p.end, '|') {
		bp := docTypeParser{doc: p.doc, pos: bSpan.start, end: bSpan.end}
		bp.skipWS()
		s := bp.pos
		e := bSpan.end
		for e > s && isWS(p.doc[e-1]) {
			e--
		}
		if s >= e {
			continue
		}
		if p.doc[s] == '(' && findMatchingBracket(p.doc, s, e, '(', ')') == e-1 {
			sub := docTypeParser{doc: p.doc, pos: s + 1, end: e - 1}
			branches = append(branches, sub.parseTopUnion()...)
			continue
		}
		var parts []string
		for _, iSpan := range splitTopLevel(p.doc, s, e, '&') {
			parts = append(parts, parseTopAtomic(p.doc, iSpan.start, iSpan.end)...)
		}
		if len(parts) > 0 {
			branches = append(branches, parts)
		}
	}
	return branches
}

func parseTopAtomic(doc string, start, end int) []string {
	p := docTypeParser{doc: doc, pos: start, end: end}
	p.skipWS()
	for p.pos < p.end && doc[p.pos] == '?' {
		p.pos++
		p.skipWS()
	}
	for p.end > p.pos && isWS(doc[p.end-1]) {
		p.end--
	}
	if p.pos >= p.end {
		return nil
	}
	if doc[p.pos] == '(' && findMatchingBracket(doc, p.pos, p.end, '(', ')') == p.end-1 {
		sub := docTypeParser{doc: doc, pos: p.pos + 1, end: p.end - 1}
		var out []string
		for _, br := range sub.parseTopUnion() {
			out = append(out, br...)
		}
		return out
	}
	if isThisPrefix(doc, p.pos, p.end) && p.pos+5 == p.end {
		return []string{"$this"}
	}
	if !isNameStart(doc[p.pos]) {
		return nil
	}
	nameStart := p.pos
	p.pos++
	for p.pos < p.end && (isIdentChar(doc[p.pos]) || doc[p.pos] == '\\' || doc[p.pos] == '-') {
		p.pos++
	}
	raw := doc[nameStart:p.pos]
	p.skipWS()
	// Bare class or generic class (`Collection<int, Foo>` -> `Collection`); reject `Foo[]`, `Foo::C`, `array{...}`, `callable(...)`.
	if p.pos == p.end {
		return []string{raw}
	}
	if doc[p.pos] == '<' {
		closeIdx := findMatchingBracket(doc, p.pos, p.end, '<', '>')
		if closeIdx >= 0 {
			rest := docTypeParser{doc: doc, pos: closeIdx + 1, end: p.end}
			rest.skipWS()
			if rest.pos == rest.end {
				return []string{raw}
			}
		}
	}
	return nil
}

// parseInlineTemplateList parses `T of Foo, U` inside `method<...>`, `type<...>` or `callable<...>`, returning a
// scope extended with the declared template names and emitting links in their bounds.
func (c *collector) parseInlineTemplateList(doc string, start, end int, parent map[string]bool, emit func(docRef)) map[string]bool {
	items := splitTopLevel(doc, start, end, ',')
	scope := map[string]bool{}
	for k := range parent {
		scope[k] = true
	}
	for _, it := range items {
		p := docTypeParser{doc: doc, pos: it.start, end: it.end}
		p.skipWS()
		if name, _ := scanIdentAt(doc, p.pos, it.end); name != "" {
			scope[name] = true
		}
	}
	for _, it := range items {
		p := docTypeParser{doc: doc, pos: it.start, end: it.end}
		p.skipWS()
		c.parseDocTemplateBounds(doc, p.pos, it.end, scope, emit)
	}
	return scope
}

func (c *collector) parseGenericArgs(doc string, start, end int, baseLower string, templates map[string]bool, emit func(docRef)) {
	items := splitTopLevel(doc, start, end, ',')
	scope := templates
	isNumericRange := baseLower == "int" || baseLower == "float"
	isDependentArray := baseLower == "array" || baseLower == "non-empty-array" || baseLower == "class-string-map"

	for idx, it := range items {
		p := docTypeParser{doc: doc, pos: it.start, end: it.end}
		p.skipWS()
		if p.pos >= it.end {
			continue
		}
		// Optional call-site variance keyword (`covariant Foo`, `contravariant Bar`).
		if kw, after := scanIdentAt(doc, p.pos, it.end); (Fold(kw) == "covariant" || Fold(kw) == "contravariant") &&
			after < it.end && isWS(doc[after]) {
			p.pos = after
			p.skipWS()
		}
		// `int<min, max>` / `float<min, max>`: `min` and `max` are range bounds, not classes.
		if isNumericRange {
			if kw, after := scanIdentAt(doc, p.pos, it.end); kw == "min" || kw == "max" {
				tail := docTypeParser{doc: doc, pos: after, end: it.end}
				tail.skipWS()
				if tail.pos == it.end {
					continue
				}
			}
		}
		// Dependent array key template: `array<K of key-of<Config>, Config[K]>` or `class-string-map<T of Foo, T>`.
		if isDependentArray && idx == 0 {
			if tName, after := scanIdentAt(doc, p.pos, it.end); tName != "" {
				q := docTypeParser{doc: doc, pos: after, end: it.end}
				q.skipWS()
				if ofKw, afterOf := scanIdentAt(doc, q.pos, it.end); (Fold(ofKw) == "of" || Fold(ofKw) == "as") &&
					afterOf < it.end && isWS(doc[afterOf]) {
					scope = cloneSet(scope, tName)
					c.walkDocType(doc, afterOf, it.end, scope, emit)
					continue
				}
				if baseLower == "class-string-map" && q.pos == it.end {
					scope = cloneSet(scope, tName)
					continue
				}
			}
		}
		c.walkDocType(doc, p.pos, it.end, scope, emit)
	}
}

func cloneSet(base map[string]bool, add string) map[string]bool {
	out := make(map[string]bool, len(base)+1)
	for k := range base {
		out[k] = true
	}
	out[add] = true
	return out
}

func (c *collector) parseShapeItems(doc string, start, end int, templates map[string]bool, emit func(docRef)) {
	for _, it := range splitTopLevel(doc, start, end, ',') {
		p := docTypeParser{doc: doc, pos: it.start, end: it.end}
		p.skipWS()
		if p.pos >= it.end {
			continue
		}
		// Unsealed tail: `...` or `...<K, V>`.
		if p.pos+3 <= it.end && doc[p.pos:p.pos+3] == "..." {
			p.pos += 3
			p.skipWS()
			if p.pos < it.end && doc[p.pos] == '<' {
				if closeIdx := findMatchingBracket(doc, p.pos, it.end, '<', '>'); closeIdx >= 0 {
					c.parseGenericArgs(doc, p.pos+1, closeIdx, "array", templates, emit)
				}
			}
			continue
		}
		// Check whether item has a shape key `<key>[?]: <ValueType>`.
		if colon := findShapeKeyColon(doc, p.pos, it.end); colon >= 0 {
			keyEnd := colon
			for keyEnd > p.pos && isWS(doc[keyEnd-1]) {
				keyEnd--
			}
			if keyEnd > p.pos && doc[keyEnd-1] == '?' {
				keyEnd--
				for keyEnd > p.pos && isWS(doc[keyEnd-1]) {
					keyEnd--
				}
			}
			// Only class constant keys (`Foo::KEY`) produce links; plain identifiers/strings/ints are shape keys.
			if strings.Contains(doc[p.pos:keyEnd], "::") {
				c.walkDocType(doc, p.pos, keyEnd, templates, emit)
			}
			c.walkDocType(doc, colon+1, it.end, templates, emit)
			continue
		}
		c.walkDocType(doc, p.pos, it.end, templates, emit)
	}
}

// findShapeKeyColon returns the offset of the `:` separating a shape key from its value type, or -1 if the item has
// no key (such as `array{Foo}` or `array{callable(Foo): Bar}`).
func findShapeKeyColon(doc string, start, end int) int {
	i := start
	if i >= end {
		return -1
	}
	// Key may be a quoted string, an integer, a simple/hyphenated identifier, or `Class::CONST`.
	if doc[i] == '\'' || doc[i] == '"' {
		i = skipQuoted(doc, i, end)
	} else {
		for i < end {
			ch := doc[i]
			if isIdentChar(ch) || ch == '-' || ch == '\\' {
				i++
				continue
			}
			if ch == ':' && i+1 < end && doc[i+1] == ':' {
				i += 2
				continue
			}
			break
		}
	}
	if i == start {
		return -1
	}
	p := docTypeParser{doc: doc, pos: i, end: end}
	p.skipWS()
	if p.pos < end && doc[p.pos] == '?' {
		p.pos++
		p.skipWS()
	}
	if p.pos < end && doc[p.pos] == ':' && !(p.pos+1 < end && doc[p.pos+1] == ':') {
		return p.pos
	}
	return -1
}

func (c *collector) parseCallableParams(doc string, start, end int, templates map[string]bool, emit func(docRef)) {
	for _, it := range splitTopLevel(doc, start, end, ',') {
		p := docTypeParser{c: c, doc: doc, pos: it.start, end: it.end, templates: templates, emit: emit}
		p.skipWS()
		if p.pos >= it.end {
			continue
		}
		p.parseType()
	}
}

func splitTopLevel(doc string, start, end int, sep byte) []span {
	return splitTopLevelAny(doc, start, end, string(sep))
}

func splitTopLevelAny(doc string, start, end int, seps string) []span {
	var out []span
	depth, segStart := 0, start
	for i := start; i < end; {
		ch := doc[i]
		if ch == '\'' || ch == '"' {
			i = skipQuoted(doc, i, end)
			continue
		}
		switch ch {
		case '(', '<', '{', '[':
			depth++
		case ')', '>', '}', ']':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 && strings.IndexByte(seps, ch) >= 0 {
				out = append(out, span{segStart, i})
				segStart = i + 1
			}
		}
		i++
	}
	out = append(out, span{segStart, end})
	return out
}

func findMatchingBracket(doc string, openIdx, limit int, openCh, closeCh byte) int {
	depth := 0
	for i := openIdx; i < limit; {
		ch := doc[i]
		if ch == '\'' || ch == '"' {
			i = skipQuoted(doc, i, limit)
			continue
		}
		if ch == openCh {
			depth++
		} else if ch == closeCh {
			depth--
			if depth == 0 {
				return i
			}
		}
		i++
	}
	return -1
}

func scanIdentAt(doc string, i, limit int) (string, int) {
	if i >= limit || !isPHPIdentStart(doc[i]) {
		return "", i
	}
	j := i + 1
	for j < limit && isIdentChar(doc[j]) {
		j++
	}
	return doc[i:j], j
}

func isPHPIdentStart(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b == '_'
}

func isNameStart(b byte) bool {
	return isPHPIdentStart(b) || b == '\\'
}

func isWS(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

func isPHPIdent(s string) bool {
	if s == "" || !isPHPIdentStart(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !isIdentChar(s[i]) {
			return false
		}
	}
	return true
}

func isValidDocName(raw string) bool {
	if raw == "" {
		return false
	}
	trimmed := strings.TrimPrefix(raw, `\`)
	if trimmed == "" {
		return false
	}
	segs := strings.Split(trimmed, `\`)
	for _, seg := range segs {
		if !isPHPIdent(seg) {
			return false
		}
	}
	if !strings.HasPrefix(raw, `\`) && len(segs) == 1 && Fold(segs[0]) == "namespace" {
		return false
	}
	return true
}

func docNameVertex(raw string) ast.Vertex {
	fullyQualified := strings.HasPrefix(raw, `\`)
	trimmed := strings.TrimPrefix(raw, `\`)
	segs := strings.Split(trimmed, `\`)
	relative := false
	if !fullyQualified && len(segs) > 1 && Fold(segs[0]) == "namespace" {
		relative = true
		segs = segs[1:]
	}
	parts := make([]ast.Vertex, len(segs))
	for i, seg := range segs {
		parts[i] = &ast.NamePart{Value: []byte(seg)}
	}
	switch {
	case fullyQualified:
		return &ast.NameFullyQualified{Parts: parts}
	case relative:
		return &ast.NameRelative{Parts: parts}
	default:
		return &ast.Name{Parts: parts}
	}
}
