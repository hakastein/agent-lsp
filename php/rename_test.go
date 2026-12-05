package php_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentlsp "github.com/hakastein/agent-lsp"
)

const (
	renAliased   = "src/App/Aliased.php"
	renConflicts = "src/App/Conflicts.php"
	renUsage     = "src/App/Usage.php"
	renCart      = "src/Shop/Cart.php"
	renPriced    = "src/Shop/Contracts/Priced.php"
	renOrder     = "src/Shop/Order.php"
	renStrings   = "src/Shop/Strings.php"
	renAuditable = "src/Shop/Traits/Auditable.php"
	renTraits    = "src/Shop/TraitsAdapt.php"
	renHelpers   = "src/Shop/Util/helpers.php"
	renGlobal    = "src/global.php"
)

// identLocation is the location of the leading PHP identifier (without backslashes) of p.needle in p.file.
func identLocation(t *testing.T, root string, p place) agentlsp.Location {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(p.file))
	src, err := os.ReadFile(path)
	require.NoError(t, err)
	text := string(src)
	require.Equal(t, 1, strings.Count(text, p.needle), "needle %q in %s", p.needle, p.file)
	at := strings.Index(text, p.needle)
	word := len(p.needle) - len(strings.TrimLeft(p.needle,
		`abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_`))
	line := strings.Count(text[:at], "\n") + 1
	column := at - strings.LastIndex(text[:at], "\n")
	return agentlsp.Location{File: path, Line: line, Column: column, EndLine: line, EndColumn: column + word}
}

func renameEdits(t *testing.T, root string, places []place, name string) []agentlsp.Edit {
	t.Helper()
	var out []agentlsp.Edit
	for _, p := range places {
		out = append(out, agentlsp.Edit{Location: identLocation(t, root, p), NewText: name})
	}
	return out
}

// applyEdits writes edits to disk from last to first so earlier line/column offsets stay valid.
func applyEdits(t *testing.T, edits []agentlsp.Edit) {
	t.Helper()
	for i := len(edits) - 1; i >= 0; i-- {
		e := edits[i]
		src, err := os.ReadFile(e.File)
		require.NoError(t, err)
		text := string(src)
		start := byteOffset(text, e.Line, e.Column)
		end := byteOffset(text, e.EndLine, e.EndColumn)
		text = text[:start] + e.NewText + text[end:]
		require.NoError(t, os.WriteFile(e.File, []byte(text), 0o600))
	}
}

func byteOffset(text string, line, column int) int {
	start := 0
	for range line - 1 {
		start += strings.Index(text[start:], "\n") + 1
	}
	return start + column - 1
}

// TestRename verifies PHP Rename across every named symbol kind, alias handling, PHPDoc, callbacks, string-names,
// member hierarchies, trait adaptations/aliases, and promoted constructor parameters. After applying the edits to
// a fresh copy of the root, re-opening the index and querying Definition and References on the renamed symbol
// confirms the edits stay consistent and leave no stale name at any edited place.
func TestRename(t *testing.T) {
	tests := []struct {
		name      string
		at        place
		to        string
		edits     []place // in file, line, column order
		checkDecl place   // after applying edits, needle of the renamed declaration (empty for no-op / trait alias)
		checkUse  place   // after applying edits, needle of a renamed use that must resolve to checkDecl
	}{
		{
			name: "class across use, explicit alias target only, PHPDoc, callbacks, extends and string-names",
			at:   place{renCart, "Cart extends BaseCart"},
			to:   "Trolley",
			edits: []place{
				{renAliased, "Cart as Basket"},
				{renConflicts, "Cart;\nuse Other"},
				{renConflicts, "Cart $c): ImportedTarget"},
				{renUsage, "Cart;\nuse Shop\\Contracts"},
				{renUsage, "Cart $c\n"},
				{renUsage, "Cart::add()"},
				{renUsage, "Cart::DEFAULT_QTY\n"},
				{renUsage, "Cart $c, $unknown"},
				{renUsage, "Cart::DEFAULT_QTY);"},
				{renUsage, "Cart::class;\n"},
				{renUsage, "Cart::add');"},
				{renUsage, "Cart', 'add']);"},
				{renUsage, "Cart::class, 'add']);"},
				{renCart, "Cart extends BaseCart"},
				{renCart, "Cart\n{\n}\n\nclass SpecialCart"},
				{renStrings, "Cart::DEFAULT_QTY');\n    constant"},
				{renStrings, "Cart::DEFAULT_QTY');\n    class_exists"},
				{renStrings, "Cart');\n    class_exists(class:"},
				{renStrings, "Cart');\n    interface_exists"},
				{renStrings, "Cart');\n    is_a('Shop"},
				{renStrings, "Cart', true);"},
				{renStrings, "Cart');\n    is_subclass_of('Shop\\\\SpecialCart', 'Shop\\\\Cart');"},
				{renStrings, "Cart');\n    is_subclass_of('Shop\\\\SpecialCart', 'Shop\\\\Cart', false);"},
				{renStrings, "Cart', false);"},
				{renStrings, "Cart', 'add');"},
				{renStrings, "Cart', 'note');"},
				{renStrings, "Cart', 'CartAlias');"},
				{renStrings, "Cart');\n    get_class_methods"},
				{renStrings, "Cart');\n    get_class_vars"},
				{renStrings, "Cart');\n    class_implements"},
				{renStrings, "Cart');\n    class_parents"},
				{renStrings, "Cart');\n    class_uses"},
				{renStrings, "Cart');\n    strlen"},
			},
			checkDecl: place{renCart, "Trolley extends BaseCart"},
			checkUse:  place{renUsage, "Trolley::class;\n"},
		},
		{
			name: "class renamed from explicit alias usage edits only non-aliased places and use target",
			at:   place{renAliased, "Basket();\n"},
			to:   "Trolley",
			edits: []place{
				{renAliased, "Cart as Basket"},
				{renConflicts, "Cart;\nuse Other"},
				{renConflicts, "Cart $c): ImportedTarget"},
				{renUsage, "Cart;\nuse Shop\\Contracts"},
				{renUsage, "Cart $c\n"},
				{renUsage, "Cart::add()"},
				{renUsage, "Cart::DEFAULT_QTY\n"},
				{renUsage, "Cart $c, $unknown"},
				{renUsage, "Cart::DEFAULT_QTY);"},
				{renUsage, "Cart::class;\n"},
				{renUsage, "Cart::add');"},
				{renUsage, "Cart', 'add']);"},
				{renUsage, "Cart::class, 'add']);"},
				{renCart, "Cart extends BaseCart"},
				{renCart, "Cart\n{\n}\n\nclass SpecialCart"},
				{renStrings, "Cart::DEFAULT_QTY');\n    constant"},
				{renStrings, "Cart::DEFAULT_QTY');\n    class_exists"},
				{renStrings, "Cart');\n    class_exists(class:"},
				{renStrings, "Cart');\n    interface_exists"},
				{renStrings, "Cart');\n    is_a('Shop"},
				{renStrings, "Cart', true);"},
				{renStrings, "Cart');\n    is_subclass_of('Shop\\\\SpecialCart', 'Shop\\\\Cart');"},
				{renStrings, "Cart');\n    is_subclass_of('Shop\\\\SpecialCart', 'Shop\\\\Cart', false);"},
				{renStrings, "Cart', false);"},
				{renStrings, "Cart', 'add');"},
				{renStrings, "Cart', 'note');"},
				{renStrings, "Cart', 'CartAlias');"},
				{renStrings, "Cart');\n    get_class_methods"},
				{renStrings, "Cart');\n    get_class_vars"},
				{renStrings, "Cart');\n    class_implements"},
				{renStrings, "Cart');\n    class_parents"},
				{renStrings, "Cart');\n    class_uses"},
				{renStrings, "Cart');\n    strlen"},
			},
			checkDecl: place{renCart, "Trolley extends BaseCart"},
			checkUse:  place{renUsage, "Trolley::class;\n"},
		},
		{
			name: "interface across group use, implements, PHPDoc and interface_exists",
			at:   place{renPriced, "Priced\n{"},
			to:   "Valued",
			edits: []place{
				{renUsage, "Priced;\nuse Shop\\Suit"},
				{renUsage, "Priced\n * @see"},
				{renUsage, "Priced\n{"},
				{renCart, "Priced, Named"},
				{renCart, "Priced\n{\n    public const CURRENCY = 'EUR'"},
				{renPriced, "Priced\n{"},
				{renStrings, "Priced');"},
			},
			checkDecl: place{renPriced, "Valued\n{"},
			checkUse:  place{renStrings, "Valued');"},
		},
		{
			name: "interface imported with explicit alias in group use edits only group use item",
			at:   place{renPriced, "Named\n{"},
			to:   "Titled",
			edits: []place{
				{renCart, "Named as Label"},
				{renPriced, "Named\n{"},
			},
			checkDecl: place{renPriced, "Titled\n{"},
			checkUse:  place{renCart, "Titled as Label"},
		},
		{
			name: "trait across use, trait use and trait_exists",
			at:   place{renAuditable, "Auditable\n{"},
			to:   "Trackable",
			edits: []place{
				{renCart, "Auditable;\n\nenum"},
				{renCart, "Auditable;\n\n    public const"},
				{renStrings, "Auditable');"},
				{renAuditable, "Auditable\n{"},
			},
			checkDecl: place{renAuditable, "Trackable\n{"},
			checkUse:  place{renStrings, "Trackable');"},
		},
		{
			name: "enum across use, case fetch and enum_exists",
			at:   place{renCart, "Suit: string"},
			to:   "CardSuit",
			edits: []place{
				{renUsage, "Suit;\nuse Shop\\Util"},
				{renUsage, "Suit::Hearts"},
				{renCart, "Suit: string"},
				{renStrings, "Suit');"},
			},
			checkDecl: place{renCart, "CardSuit: string"},
			checkUse:  place{renStrings, "CardSuit');"},
		},
		{
			name: "subclass in is_a and is_subclass_of respects allow_string",
			at:   place{renCart, "SpecialCart extends"},
			to:   "VipCart",
			edits: []place{
				{renCart, "SpecialCart extends"},
				{renStrings, "SpecialCart', 'Shop\\\\Cart', true);"},
				{renStrings, "SpecialCart', 'Shop\\\\Cart');\n    is_subclass_of('Shop\\\\SpecialCart', 'Shop\\\\Cart', false);"},
			},
			checkDecl: place{renCart, "VipCart extends"},
			checkUse:  place{renStrings, "VipCart', 'Shop\\\\Cart', true);"},
		},
		{
			name: "function across use, explicit alias target, partial namespace alias, callback and function_exists",
			at:   place{renHelpers, "formatPrice(int"},
			to:   "renderPrice",
			edits: []place{
				{renAliased, "formatPrice as fmt"},
				{renUsage, "formatPrice;\nuse const"},
				{renUsage, "formatPrice(TAX_RATE);"},
				{renUsage, "formatPrice(GLOBAL_FLAG);"},
				{renUsage, "formatPrice');"},
				{renStrings, "formatPrice');"},
				{renHelpers, "formatPrice(int"},
			},
			checkDecl: place{renHelpers, "renderPrice(int"},
			checkUse:  place{renStrings, "renderPrice');"},
		},
		{
			name: "global function called via namespace fallback",
			at:   place{renGlobal, "globalHelper(): int"},
			to:   "worldHelper",
			edits: []place{
				{renHelpers, "globalHelper() + GLOBAL_FLAG;"},
				{renGlobal, "globalHelper(): int"},
			},
			checkDecl: place{renGlobal, "worldHelper(): int"},
			checkUse:  place{renHelpers, "worldHelper() + GLOBAL_FLAG;"},
		},
		{
			name: "top-level const across use and explicit alias target",
			at:   place{renHelpers, "TAX_RATE = 20"},
			to:   "VAT_RATE",
			edits: []place{
				{renAliased, "TAX_RATE as RATE"},
				{renUsage, "TAX_RATE;\n\n/**"},
				{renUsage, "TAX_RATE);"},
				{renHelpers, "TAX_RATE = 20"},
			},
			checkDecl: place{renHelpers, "VAT_RATE = 20"},
			checkUse:  place{renUsage, "VAT_RATE);"},
		},
		{
			name: "global define constant across code, defined and constant",
			at:   place{renGlobal, "GLOBAL_FLAG', 1)"},
			to:   "APP_FLAG",
			edits: []place{
				{renUsage, "GLOBAL_FLAG);"},
				{renStrings, "GLOBAL_FLAG');\n    defined('Shop"},
				{renStrings, "GLOBAL_FLAG');\n    constant('Shop"},
				{renHelpers, "GLOBAL_FLAG;\n}"},
				{renGlobal, "GLOBAL_FLAG', 1)"},
				{renGlobal, "GLOBAL_FLAG;\n}"},
			},
			checkDecl: place{renGlobal, "APP_FLAG', 1)"},
			checkUse:  place{renStrings, "APP_FLAG');\n    defined('Shop"},
		},
		{
			name: "namespaced define constant narrows both declaration and defined string to last segment",
			at:   place{renHelpers, "SCOPED_FLAG', 2)"},
			to:   "LOCAL_FLAG",
			edits: []place{
				{renUsage, "SCOPED_FLAG;\n"},
				{renStrings, "SCOPED_FLAG');"},
				{renHelpers, "SCOPED_FLAG', 2)"},
			},
			checkDecl: place{renHelpers, `Shop\\LOCAL_FLAG', 2)`},
			checkUse:  place{renStrings, "LOCAL_FLAG');"},
		},
		{
			name: "class constant across self, qualified, PHPDoc, defined and constant",
			at:   place{renCart, "DEFAULT_QTY = 1"},
			to:   "MIN_QTY",
			edits: []place{
				{renUsage, "DEFAULT_QTY\n"},
				{renUsage, "DEFAULT_QTY);"},
				{renCart, "DEFAULT_QTY = 1"},
				{renCart, "DEFAULT_QTY;\n    }"},
				{renStrings, "DEFAULT_QTY');\n    constant"},
				{renStrings, "DEFAULT_QTY');\n    class_exists"},
			},
			checkDecl: place{renCart, "MIN_QTY = 1"},
			checkUse:  place{renStrings, "MIN_QTY');\n    constant"},
		},
		{
			name: "class constant hierarchy across interface and implementing class",
			at:   place{renCart, "CURRENCY = 'EUR'"},
			to:   "ISO_CODE",
			edits: []place{
				{renCart, "CURRENCY = 'EUR'"},
				{renPriced, "CURRENCY = 'USD'"},
			},
			checkDecl: place{renCart, "ISO_CODE = 'EUR'"},
			checkUse:  place{renCart, "ISO_CODE = 'EUR'"},
		},
		{
			name: "enum case",
			at:   place{renCart, "Hearts = 'h'"},
			to:   "Diamonds",
			edits: []place{
				{renUsage, "Hearts;\n"},
				{renCart, "Hearts = 'h'"},
			},
			checkDecl: place{renCart, "Diamonds = 'h'"},
			checkUse:  place{renUsage, "Diamonds;\n"},
		},
		{
			name: "method without hierarchy across calls, PHPDoc, callbacks and method_exists, skipping unknown receiver",
			at:   place{renCart, "add(int $qty)"},
			to:   "put",
			edits: []place{
				{renUsage, "add()\n"},
				{renUsage, "add(Cart::DEFAULT_QTY)"},
				{renUsage, "add');"},
				{renUsage, "add']);\n    call_user_func([Cart"},
				{renUsage, "add']);\n    call_user_func([$c"},
				{renUsage, "add']);\n    call_user_func('Shop\\\\Util"},
				{renCart, "add(int $qty)"},
				{renStrings, "add');\n    property_exists"},
			},
			checkDecl: place{renCart, "put(int $qty)"},
			checkUse:  place{renUsage, "put(Cart::DEFAULT_QTY)"},
		},
		{
			name: "method with hierarchy up and down through interface, abstract base, skip-level child and parent call",
			at:   place{renCart, "price(): int\n    {\n        return parent::price"},
			to:   "cost",
			edits: []place{
				{renUsage, "price();\n"},
				{renCart, "price(): int;\n}"},
				{renCart, "price(): int\n    {\n        return self::DEFAULT_QTY"},
				{renCart, "price(): int\n    {\n        return parent::price"},
				{renCart, "price() + 1;"},
				{renPriced, "price(): int;\n}\n\ninterface Named"},
			},
			checkDecl: place{renCart, "cost(): int\n    {\n        return self::DEFAULT_QTY"},
			checkUse:  place{renUsage, "cost();\n"},
		},
		{
			name: "private method has no family and does not rename child private method of same name",
			at:   place{renCart, "bump(int $qty): void\n    {\n        $this->secret"},
			to:   "adjust",
			edits: []place{
				{renCart, "bump($qty);"},
				{renCart, "bump(int $qty): void\n    {\n        $this->secret"},
			},
			checkDecl: place{renCart, "adjust(int $qty): void\n    {\n        $this->secret"},
			checkUse:  place{renCart, "adjust($qty);"},
		},
		{
			name: "unrelated sibling classes with same method name are not coupled",
			at:   place{renCart, "common(): void\n    {\n    }\n}\n\nclass SiblingB"},
			to:   "onlyA",
			edits: []place{
				{renCart, "common(): void\n    {\n    }\n}\n\nclass SiblingB"},
			},
			checkDecl: place{renCart, "onlyA(): void\n    {\n    }\n}\n\nclass SiblingB"},
		},
		{
			name: "trait method with insteadof and alias edits original method and adaptations, leaving alias untouched",
			at:   place{renTraits, "ping(): void\n    {\n    }\n\n    public function quiet"},
			to:   "ring",
			edits: []place{
				{renTraits, "ping(): void\n    {\n    }\n\n    public function quiet"},
				{renTraits, "ping(): void\n    {\n    }\n}\n\nclass Adapted"},
				{renTraits, "ping insteadof TraitB"},
				{renTraits, "ping as bping"},
				{renTraits, "ping();\n        $this->bping"},
			},
			checkDecl: place{renTraits, "ring(): void\n    {\n    }\n\n    public function quiet"},
			checkUse:  place{renTraits, "ring();\n        $this->bping"},
		},
		{
			name: "trait method visibility adaptation without alias",
			at:   place{renTraits, "quiet(): void"},
			to:   "silent",
			edits: []place{
				{renTraits, "quiet(): void"},
				{renTraits, "quiet as protected"},
				{renTraits, "quiet();\n    }"},
			},
			checkDecl: place{renTraits, "silent(): void"},
			checkUse:  place{renTraits, "silent();\n    }"},
		},
		{
			name: "renaming through trait alias edits alias declaration and alias calls, leaving original method untouched",
			at:   place{renTraits, "bping();\n        $this->quiet"},
			to:   "altPing",
			edits: []place{
				{renTraits, "bping;\n"},
				{renTraits, "bping();\n        $this->quiet"},
				{renTraits, "bping();\n    }\n}"},
			},
		},
		{
			name: "renaming on trait alias identifier in adaptation",
			at:   place{renTraits, "bping;\n"},
			to:   "altPing",
			edits: []place{
				{renTraits, "bping;\n"},
				{renTraits, "bping();\n        $this->quiet"},
				{renTraits, "bping();\n    }\n}"},
			},
		},
		{
			name: "non-private property hierarchy across base, subclass and property_exists",
			at:   place{renCart, "note = 'cart'"},
			to:   "memo",
			edits: []place{
				{renUsage, "note;\n"},
				{renCart, "note = '';"},
				{renCart, "note = 'cart'"},
				{renStrings, "note');\n    class_alias"},
			},
			checkDecl: place{renCart, "memo = 'cart'"},
			checkUse:  place{renUsage, "memo;\n"},
		},
		{
			name: "private property has no family and does not rename parent private property",
			at:   place{renCart, "secret = 1;"},
			to:   "hidden",
			edits: []place{
				{renCart, "secret = 1;"},
				{renCart, "secret = $init;"},
				{renCart, "secret += $qty;"},
				{renCart, "secret;\n    }\n}\n\nclass MiddleCart"},
			},
			checkDecl: place{renCart, "hidden = 1;"},
			checkUse:  place{renCart, "hidden = $init;"},
		},
		{
			name: "promoted constructor parameter edits property, constructor variable, captures, compact, @param and named args",
			at:   place{renOrder, "sku,\n"},
			to:   "partNo",
			edits: []place{
				{renOrder, "sku\n     */"},
				{renOrder, "sku,\n"},
				{renOrder, "sku;\n        $arrow"},
				{renOrder, "sku;\n        $shadow"},
				{renOrder, "sku) {\n            return"},
				{renOrder, "sku;\n        };\n        $isolated"},
				{renOrder, "sku) {\n            public function inside"},
				{renOrder, "sku');\n        $this->sku"},
				{renOrder, "sku = $copy;"},
				{renOrder, "sku;\n    }\n}\n\nclass SubOrder"},
				{renOrder, "sku: $s);"},
				{renOrder, "sku: 'A1'"},
				{renOrder, "sku;\n    $sub"},
				{renOrder, "sku: 'B2'"},
				{renOrder, "sku;\n    new OtherBox"},
				{renOrder, "sku');\n}"},
			},
			checkDecl: place{renOrder, "partNo,\n"},
			checkUse:  place{renOrder, "partNo;\n    $sub"},
		},
		{
			name: "promoted constructor parameter of attribute edits named argument in attribute usage",
			at:   place{renOrder, "label)\n"},
			to:   "title",
			edits: []place{
				{renOrder, "label)\n"},
				{renOrder, "label: 'v1'"},
				{renOrder, "label;\n    }\n}"},
			},
			checkDecl: place{renOrder, "title)\n"},
			checkUse:  place{renOrder, "title;\n    }\n}"},
		},
		{
			name:  "whitespace returns empty answer",
			at:    place{renUsage, "\nfunction runApp"},
			to:    "ignored",
			edits: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache(t)
			root := newRoot(t, "rename")
			ix, _ := open(t, root)

			atPos := startPos(identLocation(t, root, tt.at))
			beforeRefs, err := ix.References(atPos)
			require.NoError(t, err)

			got, err := ix.Rename(atPos, tt.to)
			require.NoError(t, err)
			assert.Equal(t, agentlsp.Renaming{Edits: renameEdits(t, root, tt.edits, tt.to)}, got)
			require.NoError(t, ix.Close())

			if len(got.Edits) == 0 {
				return
			}
			applyEdits(t, got.Edits)

			// Verify every edited span now contains the new name.
			for _, e := range got.Edits {
				src, err := os.ReadFile(e.File)
				require.NoError(t, err)
				shifted := shiftLocation(e.Location, got.Edits)
				off := byteOffset(string(src), shifted.Line, shifted.Column)
				assert.Equal(t, e.NewText, string(src[off:off+len(e.NewText)]), "at %s:%d:%d", e.File, shifted.Line, shifted.Column)
			}

			ix2, _ := open(t, root)
			afterAt := shiftPos(atPos, got.Edits)
			afterRefs, err := ix2.References(afterAt)
			require.NoError(t, err)
			assert.Len(t, afterRefs.Uses, len(beforeRefs.Uses))
			assert.Len(t, afterRefs.Implementations, len(beforeRefs.Implementations))

			if tt.checkDecl.file != "" {
				declLoc := tt.checkDecl.location(t, root)
				if tt.checkUse.file != "" {
					usePos := startPos(identLocation(t, root, tt.checkUse))
					defs, err := ix2.Definition(usePos)
					require.NoError(t, err)
					var gotDefs []agentlsp.Location
					for _, d := range defs {
						gotDefs = append(gotDefs, d.Location)
					}
					assert.Contains(t, gotDefs, declLoc)
				}
				refs, err := ix2.References(startPos(declLoc))
				require.NoError(t, err)
				if tt.checkUse.file != "" && tt.checkUse != tt.checkDecl {
					useLoc := identLocation(t, root, tt.checkUse)
					assert.Condition(t, func() bool {
						for _, u := range refs.Uses {
							if u.File == useLoc.File && u.Line == useLoc.Line && u.EndColumn == useLoc.EndColumn {
								return true
							}
						}
						return false
					}, "renamed use %v not found in References after reopen: %+v", useLoc, refs)
				}
			}
		})
	}
}

func shiftPos(pos agentlsp.Position, edits []agentlsp.Edit) agentlsp.Position {
	delta := 0
	for _, e := range edits {
		if e.File == pos.File && e.Line == pos.Line && e.EndLine == pos.Line && e.EndColumn <= pos.Column {
			delta += len(e.NewText) - (e.EndColumn - e.Column)
		}
	}
	pos.Column += delta
	return pos
}

func shiftLocation(loc agentlsp.Location, edits []agentlsp.Edit) agentlsp.Location {
	p := shiftPos(startPos(loc), edits)
	loc.Column = p.Column
	return loc
}

func startPos(l agentlsp.Location) agentlsp.Position {
	return agentlsp.Position{File: l.File, Line: l.Line, Column: l.Column}
}

func TestRenameRefusals(t *testing.T) {
	cache(t)
	root := newRoot(t, "rename")
	ix, _ := open(t, root)

	tests := []struct {
		name string
		at   place
		to   string
		want string
	}{
		{"vendor declaration directly", place{renCart, "VendorContract;\n"}, "MyContract",
			"VendorContract is declared outside the root (vendor) at " + filepath.Join(root, "vendor", "acme", "lib", "src", "VendorContract.php") + ":5:11"},
		{"method implementing vendor interface", place{renCart, "handle(): void"}, "process",
			"handle is declared outside the root (vendor) at " + filepath.Join(root, "vendor", "acme", "lib", "src", "VendorContract.php") + ":7:21"},
		{"stdlib function in stubs", place{renStrings, "strlen('Shop"}, "strLen2",
			"strlen is declared outside the root (std) at "},
		{"method implementing stub Countable interface", place{renCart, "count(): int"}, "size",
			"count is declared outside the root (std) at "},
		{"magic method __construct", place{renCart, "__construct(int"}, "init", "magic method __construct"},
		{"magic method __toString", place{renCart, "__toString(): string"}, "asString", "magic method __toString"},
		{"renaming normal method to __magic", place{renCart, "add(int $qty)"}, "__add", "magic name __add"},
		{"invalid identifier", place{renCart, "Cart extends BaseCart"}, "123Bad", `invalid PHP identifier "123Bad"`},
		{"dollar prefix rejected for property", place{renCart, "note = 'cart'"}, "$memo", `invalid PHP identifier "$memo"`},
		{"reserved keyword for class", place{renCart, "Cart extends BaseCart"}, "class", `"class" is a reserved name for class`},
		{"type keyword for class", place{renCart, "Cart extends BaseCart"}, "int", `"int" is a reserved name for class`},
		{"self keyword for class", place{renCart, "Cart extends BaseCart"}, "self", `"self" is a reserved name for class`},
		{"reserved keyword for function", place{renHelpers, "formatPrice(int"}, "function", `"function" is a reserved name for func`},
		{"true reserved for const", place{renHelpers, "TAX_RATE = 20"}, "true", `"true" is a reserved name for const`},
		{"class reserved for class const", place{renCart, "DEFAULT_QTY = 1"}, "class", `"class" is a reserved name for classconst`},
		{"class FQN conflict in namespace (case-insensitive)", place{renCart, "Cart extends BaseCart"}, "specialcart",
			"would conflict with class SpecialCart at " + filepath.Join(root, "src", "Shop", "Cart.php")},
		{"class import conflict in file with unqualified use", place{renCart, "Cart extends BaseCart"}, "ImportedTarget",
			"would conflict with import ImportedTarget at " + filepath.Join(root, "src", "App", "Conflicts.php")},
		{"class local declaration conflict in file with implicit use", place{renCart, "Cart extends BaseCart"}, "LocalTaken",
			"would conflict with class LocalTaken at " + filepath.Join(root, "src", "App", "Conflicts.php")},
		{"function FQN conflict", place{renHelpers, "formatPrice(int"}, "takenName",
			"would conflict with func takenName at " + filepath.Join(root, "src", "Shop", "Util", "helpers.php")},
		{"global function fallback shadowed by namespace function", place{renGlobal, "globalHelper(): int"}, "takenName",
			"would be shadowed by func takenName at " + filepath.Join(root, "src", "Shop", "Util", "helpers.php")},
		{"namespaced function capturing user global function fallback", place{renHelpers, "takenName(): void"}, "globalHelper",
			"would capture fallback func globalHelper at " + filepath.Join(root, "src", "Shop", "Util", "helpers.php")},
		{"namespaced function capturing stub global function fallback", place{renHelpers, "takenName(): void"}, "strlen",
			"would capture fallback func strlen at " + filepath.Join(root, "src", "Shop", "Util", "helpers.php")},
		{"namespaced const capturing global const fallback", place{renHelpers, "TAX_RATE = 20"}, "GLOBAL_FLAG",
			"would capture fallback const GLOBAL_FLAG at " + filepath.Join(root, "src", "Shop", "Util", "helpers.php")},
		{"method conflict on same class", place{renCart, "add(int $qty)"}, "total",
			"would conflict with method total at " + filepath.Join(root, "src", "Shop", "Cart.php")},
		{"method conflict inherited from parent", place{renCart, "add(int $qty)"}, "revealBase",
			"would conflict with method revealBase at " + filepath.Join(root, "src", "Shop", "Cart.php")},
		{"method conflict in subclass", place{renCart, "revealBase(): int"}, "total",
			"would conflict with method total at " + filepath.Join(root, "src", "Shop", "Cart.php")},
		{"trait alias conflict with existing method on class", place{renTraits, "bping;\n"}, "run",
			"would conflict with method run at " + filepath.Join(root, "src", "Shop", "TraitsAdapt.php")},
		{"trait method conflict with existing trait alias on using class", place{renTraits, "quiet(): void"}, "bping",
			"would conflict with trait alias bping at " + filepath.Join(root, "src", "Shop", "TraitsAdapt.php")},
		{"property conflict on same class", place{renCart, "note = 'cart'"}, "secret",
			"would conflict with property secret at " + filepath.Join(root, "src", "Shop", "Cart.php")},
		{"class const conflict on same class", place{renCart, "DEFAULT_QTY = 1"}, "CURRENCY",
			"would conflict with classconst CURRENCY at " + filepath.Join(root, "src", "Shop", "Cart.php")},
		{"enum case conflict on same enum", place{renCart, "Hearts = 'h'"}, "Spades",
			"would conflict with classconst Spades at " + filepath.Join(root, "src", "Shop", "Cart.php")},
		{"promoted property constructor variable conflict", place{renOrder, "code)\n"}, "taken",
			"would conflict with variable $taken at " + filepath.Join(root, "src", "Shop", "Order.php")},
		{"promoted property constructor with extract", place{renOrder, "item)\n"}, "thing",
			"cannot rename promoted parameter in constructor with extract at " + filepath.Join(root, "src", "Shop", "Order.php")},
		{"promoted property cannot rename to this", place{renOrder, "code)\n"}, "this",
			"cannot rename promoted parameter to $this at " + filepath.Join(root, "src", "Shop", "Order.php")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ix.Rename(startPos(identLocation(t, root, tt.at)), tt.to)
			assert.ErrorContains(t, err, tt.want)
		})
	}
}

func TestRenameNamespaceIsNotSupported(t *testing.T) {
	cache(t)
	root := newRoot(t, "rename")
	ix, _ := open(t, root)

	tests := []struct {
		name string
		at   place
	}{
		{"namespace declaration", place{renCart, "Shop;\n\nuse Acme"}},
		{"group use prefix", place{renCart, "Contracts\\{Priced"}},
		{"namespace import target", place{renUsage, "Util as U;"}},
		{"namespace import alias", place{renUsage, "U;\nuse function"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ix.Rename(startPos(identLocation(t, root, tt.at)), "Renamed")
			assert.ErrorIs(t, err, agentlsp.ErrNotSupported)
		})
	}
}

func TestStringNameReferences(t *testing.T) {
	cache(t)
	root := newRoot(t, "rename")
	ix, _ := open(t, root)

	tests := []struct {
		name    string
		at      place
		include []place
		exclude []place
	}{
		{
			name: "defined and constant for global constant",
			at:   place{renGlobal, "GLOBAL_FLAG', 1)"},
			include: []place{
				{renStrings, "GLOBAL_FLAG');\n    defined('Shop"},
				{renStrings, "GLOBAL_FLAG');\n    constant('Shop"},
			},
		},
		{
			name: "defined and constant for class constant",
			at:   place{renCart, "DEFAULT_QTY = 1"},
			include: []place{
				{renStrings, "DEFAULT_QTY');\n    constant"},
				{renStrings, "DEFAULT_QTY');\n    class_exists"},
			},
		},
		{
			name: "class_exists, named arg, is_a, is_subclass_of, and defined/constant class part; strlen excluded",
			at:   place{renCart, "Cart extends BaseCart"},
			include: []place{
				{renStrings, `Shop\\Cart::DEFAULT_QTY');` + "\n    constant"},
				{renStrings, `Shop\\Cart::DEFAULT_QTY');` + "\n    class_exists"},
				{renStrings, `Shop\\Cart');` + "\n    class_exists(class:"},
				{renStrings, `Shop\\Cart');` + "\n    interface_exists"},
				{renStrings, `Shop\\Cart');` + "\n    is_a('Shop"},
				{renStrings, `Shop\\Cart', true);`},
				{renStrings, `Shop\\Cart');` + "\n    is_subclass_of('Shop\\\\SpecialCart', 'Shop\\\\Cart');"},
				{renStrings, `Shop\\Cart');` + "\n    is_subclass_of('Shop\\\\SpecialCart', 'Shop\\\\Cart', false);"},
				{renStrings, `Shop\\Cart', false);`},
				{renStrings, `Shop\\Cart', 'add');`},
				{renStrings, `Shop\\Cart', 'note');`},
				{renStrings, `Shop\\Cart', 'CartAlias');`},
				{renStrings, `Shop\\Cart');` + "\n    get_class_methods"},
				{renStrings, `Shop\\Cart');` + "\n    get_class_vars"},
				{renStrings, `Shop\\Cart');` + "\n    class_implements"},
				{renStrings, `Shop\\Cart');` + "\n    class_parents"},
				{renStrings, `Shop\\Cart');` + "\n    class_uses"},
			},
			exclude: []place{
				{renStrings, `Shop\\Cart');` + "\n}"},
			},
		},
		{
			name: "is_a and is_subclass_of allow_string controls first argument",
			at:   place{renCart, "SpecialCart extends"},
			include: []place{
				{renStrings, `Shop\\SpecialCart', 'Shop\\Cart', true);`},
				{renStrings, `Shop\\SpecialCart', 'Shop\\Cart');` + "\n    is_subclass_of('Shop\\\\SpecialCart', 'Shop\\\\Cart', false);"},
			},
			exclude: []place{
				{renStrings, `Shop\\SpecialCart', 'Shop\\Cart');` + "\n    is_subclass_of('Shop\\\\SpecialCart', 'Shop\\\\Cart');"},
				{renStrings, `Shop\\SpecialCart', 'Shop\\Cart', false);`},
			},
		},
		{
			name:    "interface_exists",
			at:      place{renPriced, "Priced\n{"},
			include: []place{{renStrings, `Shop\\Contracts\\Priced');`}},
		},
		{
			name:    "trait_exists",
			at:      place{renAuditable, "Auditable\n{"},
			include: []place{{renStrings, `Shop\\Traits\\Auditable');`}},
		},
		{
			name:    "enum_exists",
			at:      place{renCart, "Suit: string"},
			include: []place{{renStrings, `Shop\\Suit');`}},
		},
		{
			name:    "function_exists",
			at:      place{renHelpers, "formatPrice(int"},
			include: []place{{renStrings, `Shop\\Util\\formatPrice');`}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			refs, err := ix.References(startPos(identLocation(t, root, tt.at)))
			require.NoError(t, err)
			for _, want := range tt.include {
				assert.Contains(t, refs.Uses, want.location(t, root))
			}
			for _, unwanted := range tt.exclude {
				assert.NotContains(t, refs.Uses, unwanted.location(t, root))
			}
		})
	}
}

// TestRenameCoversReferences checks that for every renameable symbol in the fixture, every place References returns
// in Uses is covered by an edit from Rename (narrowed to the last segment), except places reached through an explicit
// `use ... as` alias or a trait method alias.
func TestRenameCoversReferences(t *testing.T) {
	cache(t)
	root := newRoot(t, "rename")
	ix, _ := open(t, root)

	files := []string{
		renAliased, renConflicts, renUsage, renCart, renPriced,
		renOrder, renStrings, renAuditable, renTraits, renHelpers, renGlobal,
	}
	aliasedPath := filepath.Join(root, filepath.FromSlash(renAliased))
	traitsPath := filepath.Join(root, filepath.FromSlash(renTraits))
	cartLabelUse := identLocation(t, root, place{renCart, "Label\n{"})
	traitAliasUseLines := map[int]bool{
		identLocation(t, root, place{renTraits, "bping();\n        $this->quiet"}).Line: true,
		identLocation(t, root, place{renTraits, "bping();\n    }\n}"}).Line:             true,
	}

	checked := 0
	for _, rel := range files {
		syms, err := ix.Outline(filepath.Join(root, filepath.FromSlash(rel)))
		require.NoError(t, err)
		for _, s := range syms {
			pos := startPos(s.Location)
			ren, err := ix.Rename(pos, "FreshUniqueName")
			if err != nil {
				continue // vendor/stub-coupled, magic, or dynamic-constructor symbols refuse
			}
			checked++
			refs, err := ix.References(pos)
			require.NoError(t, err)
			for _, u := range refs.Uses {
				// Explicit `use ... as` alias uses and trait alias calls are kept unchanged when renaming the
				// underlying symbol.
				if (u.File == aliasedPath && u.Line > 8) || u == cartLabelUse {
					continue
				}
				if u.File == traitsPath && traitAliasUseLines[u.Line] {
					continue
				}
				assert.Condition(t, func() bool {
					for _, e := range ren.Edits {
						if e.File == u.File && e.Line == u.Line && u.Column <= e.Column && e.EndColumn == u.EndColumn {
							return true
						}
					}
					return false
				}, "symbol %s (%s:%d:%d): References use %+v missing from Rename edits %+v",
					s.Name, s.File, s.Line, s.Column, u, ren.Edits)
			}
		}
	}
	assert.Greater(t, checked, 20)
}

// TestRenamePromotedParamFileChanged verifies that Rename refuses (with the property declaration's location) when the
// file of a promoted constructor parameter changed on disk or cannot be parsed after Open.
func TestRenamePromotedParamFileChanged(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{"constructor changed", "<?php\nnamespace Shop;\nclass Order { public function __construct() {} }\n", "promoted constructor parameter not found"},
		{"syntax error", "<?php\nnamespace Shop;\nclass Order { public function\n", "cannot parse constructor file for promoted parameter"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache(t)
			root := newRoot(t, "rename")
			ix, _ := open(t, root)
			at := startPos(identLocation(t, root, place{renOrder, "sku,\n"}))
			orderPath := filepath.Join(root, filepath.FromSlash(renOrder))
			// Keep enough lines and columns so position.Check passes on the original declaration position.
			padded := tt.content + strings.Repeat(strings.Repeat(" ", 40)+"\n", 30)
			require.NoError(t, os.WriteFile(orderPath, []byte(padded), 0o600))

			_, err := ix.Rename(at, "partNo")
			assert.ErrorContains(t, err, tt.want)
			assert.ErrorContains(t, err, orderPath)
		})
	}
}
