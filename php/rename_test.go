package php_test

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentlsp "github.com/hakastein/agent-lsp"
	"github.com/hakastein/agent-lsp/php"
)

const (
	renAliased        = "src/App/Aliased.php"
	renConflicts      = "src/App/Conflicts.php"
	renUsage          = "src/App/Usage.php"
	renAnon           = "src/Shop/AnonFamily.php"
	renCart           = "src/Shop/Cart.php"
	renPriced         = "src/Shop/Contracts/Priced.php"
	renOrder          = "src/Shop/Order.php"
	renParams         = "src/Shop/Params.php"
	renCaller         = "src/Shop/ParamsCaller.php"
	renStrings        = "src/Shop/Strings.php"
	renAuditable      = "src/Shop/Traits/Auditable.php"
	renTraits         = "src/Shop/TraitsAdapt.php"
	renHelpers        = "src/Shop/Util/helpers.php"
	renVars           = "src/Shop/Vars.php"
	renGlobal         = "src/global.php"
	renGlobalParams   = "src/global_params.php"
	renGlobalReadonly = "src/global_readonly.php"
	renFuncNames      = "src/Shop/FuncNames.php"
	renFuncNamesSub   = "src/Shop/FuncNamesSub.php"
	renFuncCaller     = "src/Shop/FuncNamesCaller.php"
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

func renameLocations(t *testing.T, root string, places []place) []agentlsp.Location {
	t.Helper()
	var out []agentlsp.Location
	for _, p := range places {
		out = append(out, identLocation(t, root, p))
	}
	return out
}

func renameEdits(t *testing.T, root string, places []place, name string) []agentlsp.Edit {
	t.Helper()
	var out []agentlsp.Edit
	for _, p := range places {
		out = append(out, agentlsp.Edit{Location: identLocation(t, root, p), NewText: name})
	}
	return out
}

func editSums(t *testing.T, edits []agentlsp.Edit) map[string][sha256.Size]byte {
	t.Helper()
	if len(edits) == 0 {
		return nil
	}
	out := make(map[string][sha256.Size]byte)
	for _, e := range edits {
		if _, ok := out[e.File]; ok {
			continue
		}
		src, err := os.ReadFile(e.File)
		require.NoError(t, err)
		out[e.File] = sha256.Sum256(src)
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
		dynamic   []place // unresolved member accesses in file, line, column order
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
			dynamic:   []place{{renUsage, "add(1)"}},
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
			name: "promoted constructor parameter edits property, constructor variable, captures, @param and named args",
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
			name: "global function to readonly",
			at:   place{renGlobal, "globalHelper(): int"},
			to:   "readonly",
			edits: []place{
				{renHelpers, "globalHelper() + GLOBAL_FLAG;"},
				{renGlobal, "globalHelper(): int"},
			},
			checkDecl: place{renGlobal, "readonly(): int"},
			checkUse:  place{renHelpers, "readonly() + GLOBAL_FLAG;"},
		},
		{
			name: "namespaced function to __autoload",
			at:   place{renFuncNames, "onlyQualified(): int"},
			to:   "__autoload",
			edits: []place{
				{renFuncNames, "onlyQualified(): int"},
				{renFuncNames, "onlyQualified();\n    $b"},
				{renFuncNames, "onlyQualified();\n    $c"},
				{renFuncCaller, "onlyQualified as ro;"},
			},
			checkDecl: place{renFuncNames, "__autoload(): int"},
			checkUse:  place{renFuncNames, "__autoload();\n    $b"},
		},
		{
			name: "namespaced function with only qualified and aliased calls to readonly",
			at:   place{renFuncNames, "onlyQualified(): int"},
			to:   "readonly",
			edits: []place{
				{renFuncNames, "onlyQualified(): int"},
				{renFuncNames, "onlyQualified();\n    $b"},
				{renFuncNames, "onlyQualified();\n    $c"},
				{renFuncCaller, "onlyQualified as ro;"},
			},
			checkDecl: place{renFuncNames, "readonly(): int\n{\n    return 1;"},
			checkUse:  place{renFuncNames, "readonly();\n    $b"},
		},
		{
			name: "global function with leading-backslash use function to readonly",
			at:   place{renGlobalReadonly, "globalLeadSlash(): int"},
			to:   "readonly",
			edits: []place{
				{renFuncCaller, "globalLeadSlash;\nuse function \\globalLeadSlash as"},
				{renFuncCaller, "globalLeadSlash as gls;"},
				{renFuncCaller, "globalLeadSlash() + gls();"},
				{renGlobalReadonly, "globalLeadSlash(): int"},
			},
			checkDecl: place{renGlobalReadonly, "readonly(): int"},
			checkUse:  place{renFuncCaller, "readonly() + gls();"},
		},
		{
			name: "namespaced function with multi-segment group use to readonly",
			at:   place{renFuncNamesSub, "subGrouped(): int"},
			to:   "readonly",
			edits: []place{
				{renFuncCaller, "subGrouped as sg};"},
				{renFuncNamesSub, "subGrouped(): int"},
			},
			checkDecl: place{renFuncNamesSub, "readonly(): int"},
			checkUse:  place{renFuncCaller, "readonly as sg};"},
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

			got, err := ix.Rename(atPos, tt.to, agentlsp.RenameOptions{})
			require.NoError(t, err)
			wantEdits := renameEdits(t, root, tt.edits, tt.to)
			assert.Equal(t, agentlsp.Renaming{
				Edits:   wantEdits,
				Sums:    editSums(t, wantEdits),
				Dynamic: renameLocations(t, root, tt.dynamic),
			}, got)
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

func formatLoc(l agentlsp.Location) string {
	return fmt.Sprintf("%s:%d:%d", l.File, l.Line, l.Column)
}

func TestRenameImportPrefix(t *testing.T) {
	cache(t)
	root := newRoot(t, "renameprefix")
	ix, _ := open(t, root)

	const (
		netFile       = "Net.php"
		consumersFile = "Consumers.php"
	)

	refusals := []struct {
		name string
		at   place
		want string
	}{
		{"qualified class name in code", place{netFile, "CodeClient {}"},
			"import of CodeClient is a namespace prefix at " + formatLoc(identLocation(t, root, place{consumersFile, `CodeClient\Config $cfg`}))},
		{"qualified class name in PHPDoc", place{netFile, "DocClient {}"},
			"import of DocClient is a namespace prefix at " + formatLoc(identLocation(t, root, place{consumersFile, `DocClient\Config $cfg`}))},
		{"qualified function call", place{netFile, "FuncClient {}"},
			"import of FuncClient is a namespace prefix at " + formatLoc(identLocation(t, root, place{consumersFile, `FuncClient\helper()`}))},
		{"explicit import alias as prefix", place{netFile, "AliasClient {}"},
			"import of AliasClient is a namespace prefix at " + formatLoc(identLocation(t, root, place{consumersFile, `AC\Config $cfg`}))},
		{"group use import as prefix", place{netFile, "GroupClient {}"},
			"import of GroupClient is a namespace prefix at " + formatLoc(identLocation(t, root, place{consumersFile, `GroupClient\Config $cfg`}))},
	}
	for _, tt := range refusals {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ix.Rename(startPos(identLocation(t, root, tt.at)), "HttpClient", agentlsp.RenameOptions{})
			assert.ErrorContains(t, err, tt.want)
		})
	}

	t.Run("qualified names without import prefix succeed", func(t *testing.T) {
		ren, err := ix.Rename(startPos(identLocation(t, root, place{netFile, "SafeClient\n{"})), "HttpClient", agentlsp.RenameOptions{})
		require.NoError(t, err)
		want := renameEdits(t, root, []place{
			{consumersFile, "SafeClient\n    {"},
			{consumersFile, "SafeClient();"},
			{netFile, "SafeClient\n{"},
		}, "HttpClient")
		assert.Equal(t, want, ren.Edits)
	})
}

func TestReadonlyFunctionResolution(t *testing.T) {
	cache(t)
	root := newRoot(t, "readonlyfunc")
	ix, _ := open(t, root)

	const file = "ReadonlyFunc.php"
	unqualCall := startPos(identLocation(t, root, place{file, "readonly();\n    $b"}))
	defs, err := ix.Definition(unqualCall)
	require.NoError(t, err)
	assert.Empty(t, defs)

	refs, err := ix.References(unqualCall)
	require.NoError(t, err)
	assert.Empty(t, refs.Uses)

	declRefs, err := ix.References(startPos(identLocation(t, root, place{file, "readonly(): int"})))
	require.NoError(t, err)
	assert.Equal(t, []agentlsp.Location{
		place{file, `Shop\ReadonlyFunc\readonly;`}.location(t, root),
		place{file, `\Shop\ReadonlyFunc\readonly();`}.location(t, root),
	}, declRefs.Uses)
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
			"VendorContract is declared in vendor code at " + filepath.Join(root, "vendor", "acme", "lib", "src", "VendorContract.php") + ":5:11"},
		{"method implementing vendor interface", place{renCart, "handle(): void"}, "process",
			"handle is declared in vendor code at " + filepath.Join(root, "vendor", "acme", "lib", "src", "VendorContract.php") + ":7:21"},
		{"stdlib function in stubs", place{renStrings, "strlen('Shop"}, "strLen2",
			"strlen is declared in the PHP stubs at "},
		{"method implementing stub Countable interface", place{renCart, "count(): int"}, "size",
			"count is declared in the PHP stubs at "},
		{"magic method __construct", place{renCart, "__construct(int"}, "init", "magic method __construct"},
		{"magic method __toString", place{renCart, "__toString(): string"}, "asString", "magic method __toString"},
		{"renaming normal method to __magic", place{renCart, "add(int $qty)"}, "__add", "magic name __add"},
		{"invalid identifier", place{renCart, "Cart extends BaseCart"}, "123Bad", `invalid PHP identifier "123Bad"`},
		{"dollar prefix rejected for property", place{renCart, "note = 'cart'"}, "$memo", `invalid PHP identifier "$memo"`},
		{"reserved keyword for class", place{renCart, "Cart extends BaseCart"}, "class", `"class" is a reserved name for class`},
		{"type keyword for class", place{renCart, "Cart extends BaseCart"}, "int", `"int" is a reserved name for class`},
		{"self keyword for class", place{renCart, "Cart extends BaseCart"}, "self", `"self" is a reserved name for class`},
		{"reserved keyword for function", place{renHelpers, "formatPrice(int"}, "function", `"function" is a reserved name for func`},
		{"global function to __autoload", place{renGlobal, "globalHelper(): int"}, "__autoload", `"__autoload" is a reserved name for func`},
		{"global function to __AUTOLOAD", place{renGlobal, "globalHelper(): int"}, "__AUTOLOAD", `"__AUTOLOAD" is a reserved name for func`},
		{"namespaced function to assert", place{renFuncNames, "onlyQualified(): int"}, "assert", `"assert" is a reserved name for func`},
		{"namespaced function to Assert", place{renFuncNames, "onlyQualified(): int"}, "Assert", `"Assert" is a reserved name for func`},
		{"readonly still reserved for class", place{renCart, "Cart extends BaseCart"}, "readonly", `"readonly" is a reserved name for class`},
		{"readonly still reserved for const", place{renHelpers, "TAX_RATE = 20"}, "readonly", `"readonly" is a reserved name for const`},
		{"namespaced function to readonly with unqualified call", place{renFuncNames, "directUnqual(): int"}, "readonly",
			"unqualified call would call global readonly() at " + formatLoc(identLocation(t, root, place{renFuncNames, "directUnqual();"}))},
		{"namespaced function to readonly with imported unqualified call", place{renFuncNames, "importedUnqual(): int"}, "readonly",
			"unqualified call would call global readonly() at " + formatLoc(identLocation(t, root, place{renFuncCaller, "importedUnqual();"}))},
		{"global function to readonly with bare use function", place{renGlobalReadonly, "globalImported(): int"}, "readonly",
			"cannot import readonly in use statement at " + formatLoc(identLocation(t, root, place{renFuncCaller, "globalImported;\n"}))},
		{"global function to readonly with bare aliased use function", place{renGlobalReadonly, "globalAliased(): int"}, "readonly",
			"cannot import readonly in use statement at " + formatLoc(identLocation(t, root, place{renFuncCaller, "globalAliased as ga;"}))},
		{"namespaced function to readonly with group use function", place{renFuncNames, "groupImported(): int"}, "readonly",
			"cannot import readonly in use statement at " + formatLoc(identLocation(t, root, place{renFuncCaller, "groupImported, groupAliased"}))},
		{"namespaced function to readonly with aliased group use function", place{renFuncNames, "groupAliased(): int"}, "readonly",
			"cannot import readonly in use statement at " + formatLoc(identLocation(t, root, place{renFuncCaller, "groupAliased as gga"}))},
		{"namespaced function to readonly with mixed group use function", place{renFuncNames, "mixedGroup(): int"}, "readonly",
			"cannot import readonly in use statement at " + formatLoc(identLocation(t, root, place{renFuncCaller, "mixedGroup};"}))},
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
		{"private method in nested trait conflict with method on using class", place{renTraits, "nestedPriv(): void"}, "nestedTaken",
			"would conflict with method nestedTaken at " + filepath.Join(root, "src", "Shop", "TraitsAdapt.php") + ":63:22"},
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
		{"promoted property constructor named in compact", place{renOrder, "badge)\n"}, "label",
			"cannot rename promoted parameter in constructor named in compact() at " + formatLoc(identLocation(t, root, place{renOrder, "badge');"}))},
		{"promoted property cannot rename to this", place{renOrder, "code)\n"}, "this",
			"cannot rename promoted parameter to $this at " + filepath.Join(root, "src", "Shop", "Order.php")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ix.Rename(startPos(identLocation(t, root, tt.at)), tt.to, agentlsp.RenameOptions{})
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
			_, err := ix.Rename(startPos(identLocation(t, root, tt.at)), "Renamed", agentlsp.RenameOptions{})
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
		renAliased, renConflicts, renUsage, renAnon, renCart, renPriced,
		renOrder, renParams, renCaller, renStrings, renAuditable, renTraits, renHelpers, renVars, renGlobal, renGlobalParams,
	}
	aliasedPath := filepath.Join(root, filepath.FromSlash(renAliased))
	traitsPath := filepath.Join(root, filepath.FromSlash(renTraits))
	callerPath := filepath.Join(root, filepath.FromSlash(renCaller))
	cartLabelUse := identLocation(t, root, place{renCart, "Label\n{"})
	callerAliasedUses := map[agentlsp.Location]bool{
		identLocation(t, root, place{renCaller, "fee(units: 7"}):      true,
		identLocation(t, root, place{renCaller, "sayHi(who: 'world"}): true,
	}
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
			ren, err := ix.Rename(pos, "FreshUniqueName", agentlsp.RenameOptions{})
			if err != nil {
				continue // vendor/stub-coupled, magic, or dynamic-constructor symbols refuse
			}
			checked++
			refs, err := ix.References(pos)
			require.NoError(t, err)
			for _, u := range refs.Uses {
				// Explicit `use ... as` alias uses and trait alias calls are kept unchanged when renaming the
				// underlying symbol.
				if (u.File == aliasedPath && u.Line > 8) || u == cartLabelUse || (u.File == callerPath && callerAliasedUses[u]) {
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
		{"constructor changed", "<?php\nnamespace Shop;\nclass Order { public function __construct() {} }\n", "file changed since Open"},
		{"syntax error", "<?php\nnamespace Shop;\nclass Order { public function\n", "file changed since Open"},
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

			_, err := ix.Rename(at, "partNo", agentlsp.RenameOptions{})
			assert.ErrorContains(t, err, tt.want)
			assert.ErrorContains(t, err, orderPath)
		})
	}
}

// TestRenameVarsAndParams verifies PHP Rename for local variables, capture chains in both directions,
// inline @var, function/closure/arrow parameters, method parameter families across interfaces/traits/subclasses,
// named arguments, variadics, constructors, and promoted parameters from body/named-arg positions.
func TestRenameVarsAndParams(t *testing.T) {
	localValEdits := []place{
		{renVars, "val */\n"},
		{renVars, "val = $raw;"},
		{renVars, "val->measure();"},
		{renVars, "val:{$val}"},
		{renVars, "val}:${val}"},
		{renVars, "val}\";"},
		{renVars, "val) {\n        $inner"},
		{renVars, "val;\n        return $inner"},
		{renVars, "val) {\n        $val = new Box"},
		{renVars, "val = new Box();"},
		{renVars, "val;\n    $shadowArrow"},
		{renVars, "val) {\n        public function run"},
	}
	computeFeeUnitsEdits := []place{
		{renParams, "units\n * @phpstan-param"},
		{renParams, "units\n */"},
		{renParams, "units, int $rate"},
		{renParams, "units * $rate"},
		{renParams, "units: 3"},
		{renCaller, "units: 7"},
	}
	quoteParam0Edits := []place{
		{renParams, "amount\n     */\n    public function quote(int $amount, int $tax = 0): int;"},
		{renParams, "amount, int $tax = 0): int;"},
		{renParams, "amount\n     */\n    public function quote(int $amount, int $tax = 0): int\n    {"},
		{renParams, "amount, int $tax = 0): int\n    {"},
		{renParams, "amount + $tax;"},
		{renParams, "subtotal\n     */"},
		{renParams, "subtotal, int $tax = 0, int $bonus"},
		{renParams, "amount: $subtotal"},
		{renParams, "subtotal, tax: $tax"},
		{renParams, "amount: 100"},
		{renParams, "subtotal: 200"},
		{renParams, "subtotal: 300"},
		{renParams, "amount: 50"},
		{renCaller, "amount: 42"},
	}
	promotedSkuEdits := []place{
		{renOrder, "sku\n     */"},
		{renOrder, "sku,\n"},
		{renOrder, "sku;\n        $arrow"},
		{renOrder, "sku;\n        $shadow"},
		{renOrder, "sku) {\n            return"},
		{renOrder, "sku;\n        };\n        $isolated"},
		{renOrder, "sku) {\n            public function inside"},
		{renOrder, "sku = $copy;"},
		{renOrder, "sku;\n    }\n}\n\nclass SubOrder"},
		{renOrder, "sku: $s);"},
		{renOrder, "sku: 'A1'"},
		{renOrder, "sku;\n    $sub"},
		{renOrder, "sku: 'B2'"},
		{renOrder, "sku;\n    new OtherBox"},
		{renOrder, "sku');\n}"},
	}

	anonRunMethodEdits := []place{
		{renAnon, "run(int $a): int"},
		{renAnon, "run(int $anonA): int"},
		{renAnon, "run(a: $anonA)"},
		{renAnon, "run(anonA: 1)"},
		{renAnon, "run(a: 2);"},
		{renAnon, "run(anonA: 4);"},
		{renAnon, "run(int $inlineA): int"},
		{renAnon, "run(inlineA: 6);"},
	}
	anonActMethodEdits := []place{
		{renAnon, "act(int $x): int;"},
		{renAnon, "act(int $anonX): int"},
		{renAnon, "act(x: 3);"},
		{renAnon, "act(anonX: 5);"},
		{renAnon, "act(int $inlineX): int"},
		{renAnon, "act(inlineX: 7);"},
	}
	anonRunParamEdits := []place{
		{renAnon, "a): int\n    {\n        return $a;"},
		{renAnon, "a;\n    }\n}"},
		{renAnon, "anonA): int"},
		{renAnon, "a: $anonA)"},
		{renAnon, "anonA) + $this"},
		{renAnon, "anonA: 1)"},
		{renAnon, "a: 2);"},
		{renAnon, "anonA: 4);"},
		{renAnon, "inlineA): int"},
		{renAnon, "inlineA;\n        }"},
		{renAnon, "inlineA: 6);"},
	}
	anonActParamEdits := []place{
		{renAnon, "x): int;"},
		{renAnon, "anonX): int"},
		{renAnon, "anonX;\n        }"},
		{renAnon, "x: 3);"},
		{renAnon, "anonX: 5);"},
		{renAnon, "inlineX): int"},
		{renAnon, "inlineX;\n        }"},
		{renAnon, "inlineX: 7);"},
	}

	tests := []struct {
		name  string
		at    place
		to    string
		edits []place
	}{
		{
			name:  "local variable across inline @var, interpolation, closures by val and ref, arrows and new class",
			at:    place{renVars, "val = $raw;"},
			to:    "item",
			edits: localValEdits,
		},
		{
			name:  "local variable from leading dollar sign",
			at:    place{renVars, "$typed = $raw;"},
			to:    "boxItem",
			edits: []place{{renVars, "typed */\n"}, {renVars, "typed = $raw;"}, {renVars, "typed->measure();"}},
		},
		{
			name:  "local variable renamed from nested arrow inside closure walks capture chain both ways",
			at:    place{renVars, "val;\n        return $inner"},
			to:    "item",
			edits: localValEdits,
		},
		{
			name:  "local variable renamed from closure use (&$val) walks capture chain both ways",
			at:    place{renVars, "val) {\n        $val = new Box"},
			to:    "item",
			edits: localValEdits,
		},
		{
			name: "local variable in function with two-arg parse_str",
			at:   place{renVars, "out = [];"},
			to:   "parsed",
			edits: []place{
				{renVars, "out = [];"},
				{renVars, "out);\n    return $out"},
				{renVars, "out;\n}\n\nfunction localWithUnrelatedGlobal"},
			},
		},
		{
			name: "local variable in function with unrelated global",
			at:   place{renVars, "kept = 1;"},
			to:   "stay",
			edits: []place{
				{renVars, "kept = 1;"},
				{renVars, "kept + (int)"},
			},
		},
		{
			name: "lowercase pseudo-superglobal $_session is an ordinary local variable",
			at:   place{renVars, "_session = 1;"},
			to:   "sess",
			edits: []place{
				{renVars, "_session = 1;"},
				{renVars, "_session;\n}"},
			},
		},
		{
			name: "top-level closure own parameter",
			at:   place{renVars, "cParam) {"},
			to:   "arg",
			edits: []place{
				{renVars, "cParam) {"},
				{renVars, "cParam + 1;"},
			},
		},
		{
			name: "top-level closure own local variable",
			at:   place{renVars, "cLocal = $cParam"},
			to:   "res",
			edits: []place{
				{renVars, "cLocal = $cParam"},
				{renVars, "cLocal;\n};"},
			},
		},
		{
			name: "top-level arrow function own parameter",
			at:   place{renVars, "aParam) =>"},
			to:   "num",
			edits: []place{
				{renVars, "aParam) =>"},
				{renVars, "aParam * 2;"},
			},
		},
		{
			name: "anonymous class method parameter does not touch outer variable",
			at:   place{renVars, "val): mixed"},
			to:   "input",
			edits: []place{
				{renVars, "val): mixed"},
				{renVars, "val;\n            return $localAnon"},
			},
		},
		{
			name:  "function parameter across @param, @phpstan-param, direct and aliased cross-file named args",
			at:    place{renParams, "units, int $rate"},
			to:    "qty",
			edits: computeFeeUnitsEdits,
		},
		{
			name:  "function parameter renamed from cross-file named argument",
			at:    place{renCaller, "units: 7"},
			to:    "qty",
			edits: computeFeeUnitsEdits,
		},
		{
			name:  "function parameter renamed from @param docblock tag",
			at:    place{renParams, "units\n * @phpstan-param"},
			to:    "qty",
			edits: computeFeeUnitsEdits,
		},
		{
			name: "global function parameter called via namespace fallback",
			at:   place{renGlobalParams, "gVal): int"},
			to:   "num",
			edits: []place{
				{renParams, "gVal: 4"},
				{renGlobalParams, "gVal): int"},
				{renGlobalParams, "gVal + 1"},
			},
		},
		{
			name: "variadic function parameter skips named argument that becomes array key",
			at:   place{renParams, "items): int"},
			to:   "values",
			edits: []place{
				{renParams, "items\n */"},
				{renParams, "items): int"},
				{renParams, "items as $it"},
			},
		},
		{
			name:  "method parameter across interface, trait, subclass with different name and all resolved named args",
			at:    place{renParams, "amount, int $tax = 0): int;"},
			to:    "price",
			edits: quoteParam0Edits,
		},
		{
			name:  "method parameter family renamed from interface call named argument across files",
			at:    place{renCaller, "amount: 42"},
			to:    "price",
			edits: quoteParam0Edits,
		},
		{
			name: "variadic method parameter on same position across family",
			at:   place{renParams, "rest): array;"},
			to:   "more",
			edits: []place{
				{renParams, "rest): array;"},
				{renParams, "rest): array\n    {"},
				{renParams, "rest];"},
				{renParams, "tail): array"},
				{renParams, "tail];"},
			},
		},
		{
			name: "subclass extra optional method parameter with inheriting subclass named arg",
			at:   place{renParams, "bonus = 0): int"},
			to:   "extra",
			edits: []place{
				{renParams, "bonus = 0): int"},
				{renParams, "bonus;\n    }"},
				{renParams, "bonus: 5"},
				{renParams, "bonus: 15"},
			},
		},
		{
			name: "private method parameter has no family",
			at:   place{renParams, "privVal): int\n    {\n        return $privVal * 2"},
			to:   "secret",
			edits: []place{
				{renParams, "privVal): int\n    {\n        return $privVal * 2"},
				{renParams, "privVal * 2;"},
				{renParams, "privVal: 5"},
			},
		},
		{
			name: "method parameter called through trait alias",
			at:   place{renCaller, "who): string"},
			to:   "person",
			edits: []place{
				{renCaller, "who): string"},
				{renCaller, "who;\n    }"},
				{renCaller, "who: 'world'"},
			},
		},
		{
			name: "concrete constructor extending stdlib RuntimeException is exempt from LSP family",
			at:   place{renParams, "reason)\n    {"},
			to:   "detail",
			edits: []place{
				{renParams, "reason)\n    {"},
				{renParams, "reason);\n    }"},
				{renParams, "reason: 'bad'"},
			},
		},
		{
			name: "interface constructor contract renames across implementors and subclasses",
			at:   place{renParams, "port);\n}"},
			to:   "listenPort",
			edits: []place{
				{renParams, "port);\n}"},
				{renParams, "port)\n    {\n        echo"},
				{renParams, "port;\n    }\n}\n\nclass ServiceB"},
				{renParams, "port)\n    {\n        parent::__construct"},
				{renParams, "port: $port"},
				{renParams, "port);\n    }\n}\n\nclass DomainError"},
				{renParams, "port: 8080"},
				{renParams, "port: 9090"},
			},
		},
		{
			name:  "promoted constructor parameter renamed from constructor body delegates to property rename",
			at:    place{renOrder, "sku;\n        $arrow"},
			to:    "partNo",
			edits: promotedSkuEdits,
		},
		{
			name:  "promoted constructor parameter renamed from named argument delegates to property rename",
			at:    place{renOrder, "sku: 'A1'"},
			to:    "partNo",
			edits: promotedSkuEdits,
		},
		{
			name:  "base method rename includes overriding method in anonymous class extends Base",
			at:    place{renAnon, "run(int $a): int"},
			to:    "exec",
			edits: anonRunMethodEdits,
		},
		{
			name:  "anonymous class overriding method rename includes base method and parent-typed calls",
			at:    place{renAnon, "run(int $anonA): int"},
			to:    "exec",
			edits: anonRunMethodEdits,
		},
		{
			name:  "interface method rename includes implementing method in anonymous class implements Iface",
			at:    place{renAnon, "act(int $x): int;"},
			to:    "perform",
			edits: anonActMethodEdits,
		},
		{
			name:  "method rename from call on anonymous class object variable",
			at:    place{renAnon, "run(anonA: 4);"},
			to:    "exec",
			edits: anonRunMethodEdits,
		},
		{
			name:  "method rename from call on inline anonymous class expression",
			at:    place{renAnon, "act(inlineX: 7);"},
			to:    "perform",
			edits: anonActMethodEdits,
		},
		{
			name: "base property rename includes property in anonymous class extends Base",
			at:   place{renAnon, "label = 'base';"},
			to:   "title",
			edits: []place{
				{renAnon, "label = 'base';"},
				{renAnon, "label = 'anon';"},
			},
		},
		{
			name: "base class const rename includes class const in anonymous class extends Base",
			at:   place{renAnon, "TAG = 'b';"},
			to:   "KIND",
			edits: []place{
				{renAnon, "TAG = 'b';"},
				{renAnon, "TAG = 'a';"},
			},
		},
		{
			name:  "method parameter rename from base includes anonymous class override and parent-typed named call",
			at:    place{renAnon, "a): int\n    {\n        return $a;"},
			to:    "num",
			edits: anonRunParamEdits,
		},
		{
			name:  "method parameter rename from anonymous class override includes base method and parent-typed named call",
			at:    place{renAnon, "anonA): int"},
			to:    "num",
			edits: anonRunParamEdits,
		},
		{
			name:  "interface method parameter rename includes anonymous class implements Iface and named call",
			at:    place{renAnon, "x): int;"},
			to:    "val",
			edits: anonActParamEdits,
		},
		{
			name:  "anonymous class implements Iface parameter rename includes interface and named call",
			at:    place{renAnon, "anonX): int"},
			to:    "val",
			edits: anonActParamEdits,
		},
		{
			name:  "parameter rename from named argument on anonymous class object variable",
			at:    place{renAnon, "anonA: 4);"},
			to:    "num",
			edits: anonRunParamEdits,
		},
		{
			name:  "parameter rename from named argument on inline anonymous class expression",
			at:    place{renAnon, "inlineX: 7);"},
			to:    "val",
			edits: anonActParamEdits,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache(t)
			root := newRoot(t, "rename")
			ix, _ := open(t, root)

			atPos := tt.at.position(t, root)
			got, err := ix.Rename(atPos, tt.to, agentlsp.RenameOptions{})
			require.NoError(t, err)
			wantEdits := renameEdits(t, root, tt.edits, tt.to)
			assert.Equal(t, agentlsp.Renaming{
				Edits: wantEdits,
				Sums:  editSums(t, wantEdits),
			}, got)
			require.NoError(t, ix.Close())

			applyEdits(t, got.Edits)
			ix2, logs := open(t, root)
			assert.NotContains(t, logs, "syntax error", "syntax error after applying edits: %s", logs)
			again, err := ix2.Rename(shiftPos(atPos, got.Edits), "roundTripName", agentlsp.RenameOptions{})
			require.NoError(t, err)
			assert.Len(t, again.Edits, len(got.Edits))
		})
	}
}

func TestRenameVarsPreserveResolution(t *testing.T) {
	tests := []struct {
		name      string
		at        place
		to        string
		checkDecl place
		checkUse  place
	}{
		{
			name:      "typed local variable with inline @var preserves method Definition and References",
			at:        place{renVars, "$typed = $raw;"},
			to:        "boxItem",
			checkDecl: place{renVars, "measure(): int"},
			checkUse:  place{renVars, "measure();\n}\n\nfunction twoArgParseStr"},
		},
		{
			name:      "method parameter rename preserves method Definition and References",
			at:        place{renParams, "amount, int $tax = 0): int;"},
			to:        "price",
			checkDecl: place{renParams, "quote(int $price, int $tax = 0): int;"},
			checkUse:  place{renCaller, "quote(price: 42"},
		},
		{
			name:      "promoted constructor parameter from body preserves property Definition and References",
			at:        place{renOrder, "sku;\n        $arrow"},
			to:        "partNo",
			checkDecl: place{renOrder, "partNo,\n"},
			checkUse:  place{renOrder, "partNo;\n    $sub"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache(t)
			root := newRoot(t, "rename")
			ix, _ := open(t, root)

			got, err := ix.Rename(tt.at.position(t, root), tt.to, agentlsp.RenameOptions{})
			require.NoError(t, err)
			require.NoError(t, ix.Close())

			applyEdits(t, got.Edits)
			ix2, _ := open(t, root)
			declLoc := tt.checkDecl.location(t, root)
			useLoc := identLocation(t, root, tt.checkUse)

			defs, err := ix2.Definition(startPos(useLoc))
			require.NoError(t, err)
			var gotDefs []agentlsp.Location
			for _, d := range defs {
				gotDefs = append(gotDefs, d.Location)
			}
			assert.Contains(t, gotDefs, declLoc)

			refs, err := ix2.References(startPos(declLoc))
			require.NoError(t, err)
			assert.Contains(t, refs.Uses, useLoc)
		})
	}
}

func TestAnonClassSyntheticKeysNotLeaked(t *testing.T) {
	cache(t)
	root := newRoot(t, "rename")
	ix, _ := open(t, root)

	outline, err := ix.Outline(filepath.Join(root, filepath.FromSlash(renAnon)))
	require.NoError(t, err)
	var outlineNames []string
	for _, s := range outline {
		outlineNames = append(outlineNames, s.Name)
	}
	assert.Equal(t, []string{"AnonContract", "act", "AnonBase", "TAG", "label", "run", "makeAnons"}, outlineNames)

	runSyms, err := ix.Symbols("run")
	require.NoError(t, err)
	var runContainers []string
	for _, s := range runSyms {
		if s.File == filepath.Join(root, filepath.FromSlash(renAnon)) {
			runContainers = append(runContainers, s.Container)
		}
	}
	assert.Equal(t, []string{"AnonBase"}, runContainers)

	baseRefs, err := ix.References(startPos(identLocation(t, root, place{renAnon, "AnonBase\n{"})))
	require.NoError(t, err)
	assert.Empty(t, baseRefs.Implementations)

	methodRefs, err := ix.References(startPos(identLocation(t, root, place{renAnon, "run(int $a): int"})))
	require.NoError(t, err)
	assert.Empty(t, methodRefs.Implementations)

	anonDefs, err := ix.Definition(startPos(identLocation(t, root, place{renAnon, "run(int $anonA): int"})))
	require.NoError(t, err)
	assert.Empty(t, anonDefs)

	for _, call := range []place{
		{renAnon, "run(anonA: 4);"},
		{renAnon, "act(anonX: 5);"},
		{renAnon, "run(inlineA: 6);"},
		{renAnon, "act(inlineX: 7);"},
	} {
		callPos := startPos(identLocation(t, root, call))
		defs, err := ix.Definition(callPos)
		require.NoError(t, err)
		assert.Empty(t, defs, "Definition on %s", call.needle)
		refs, err := ix.References(callPos)
		require.NoError(t, err)
		assert.Empty(t, refs.Uses, "References.Uses on %s", call.needle)
		assert.Empty(t, refs.Implementations, "References.Implementations on %s", call.needle)
	}
}

func TestRenameVarParseErrorPosition(t *testing.T) {
	cache(t)
	root := newRoot(t, "rename")

	varsPath := filepath.Join(root, filepath.FromSlash(renVars))
	at := startPos(identLocation(t, root, place{renVars, "val = $raw;"}))
	broken := "<?php\nnamespace Shop\\Vars;\nfunction ok() {}\nfunction broken( { }\n" + strings.Repeat(strings.Repeat(" ", 20)+"\n", 40)
	require.NoError(t, os.WriteFile(varsPath, []byte(broken), 0o600))
	ix, _ := open(t, root)

	_, err := ix.Rename(at, "item", agentlsp.RenameOptions{})
	assert.ErrorContains(t, err, "cannot parse file for variable rename at "+varsPath+":4:")
}

func TestRenameVarAndParamRefusals(t *testing.T) {
	cache(t)
	root := newRoot(t, "rename")
	ix, _ := open(t, root)

	tests := []struct {
		name string
		at   place
		to   string
		want string
	}{
		{"top-level variable directly", place{renVars, "topVar = 10;"}, "renamed", "cannot rename top-level variable $topVar"},
		{"top-level variable from closure use", place{renVars, "topVar) {"}, "renamed", "cannot rename top-level variable $topVar"},
		{"top-level variable from closure body", place{renVars, "topVar;\n};"}, "renamed", "cannot rename top-level variable $topVar"},
		{"top-level variable from arrow function", place{renVars, "topVar + 1;"}, "renamed", "cannot rename top-level variable $topVar"},
		{"$this", place{renVars, "this->measure();"}, "selfObj", "cannot rename $this"},
		{"superglobal $_GET", place{renVars, "_GET['k']"}, "query", "cannot rename superglobal $_GET"},
		{"$http_response_header on read", place{renVars, "http_response_header[0]"}, "headers", "cannot rename $http_response_header"},
		{"$http_response_header on closure use", place{renVars, "http_response_header) {"}, "headers", "cannot rename $http_response_header"},
		{"$http_response_header on parameter", place{renVars, "http_response_header): array"}, "headers", "cannot rename $http_response_header"},
		{"variable variables $$", place{renVars, "dynTarget = 'a'"}, "other", "variable variables"},
		{"brace variable ${...}", place{renVars, "braceTarget = 1"}, "other", "variable variables"},
		{"extract in scope", place{renVars, "extVar = 1"}, "other", "with extract"},
		{"eval in scope", place{renVars, "evalVar = 1"}, "other", "with eval"},
		{"include in scope", place{renVars, "incVar = 1"}, "other", "with include"},
		{"get_defined_vars in scope", place{renVars, "defVar = 1"}, "other", "with get_defined_vars"},
		{"one-arg parse_str in scope", place{renVars, "psVar = 1"}, "other", "with parse_str"},
		{"non-literal compact variable argument", place{renVars, "cmpVar = 1"}, "other", "with dynamic compact at " + filepath.Join(root, "src", "Shop", "Vars.php")},
		{"compact spread argument", place{renVars, "cmpSpread = 1"}, "other", "with dynamic compact at " + filepath.Join(root, "src", "Shop", "Vars.php")},
		{"compact array with non-literal item", place{renVars, "cmpArr = 1"}, "other", "with dynamic compact at " + filepath.Join(root, "src", "Shop", "Vars.php")},
		{"local variable named in compact literal", place{renVars, "tones = ['red']"}, "palette",
			"cannot rename variable named in compact() at " + formatLoc(identLocation(t, root, place{renVars, "tones', ['free'])"}))},
		{"local variable named in compact nested array literal", place{renVars, "free = 1;"}, "other",
			"cannot rename variable named in compact() at " + formatLoc(identLocation(t, root, place{renVars, "free']);"}))},
		{"local variable conflict with compact literal", place{renVars, "srcCompact = 1;"}, "keptKey",
			"would conflict with variable $keptKey at " + formatLoc(identLocation(t, root, place{renVars, "keptKey')"}))},
		{"function parameter named in compact literal", place{renParams, "packedUnit): array"}, "item",
			"cannot rename parameter named in compact() at " + formatLoc(identLocation(t, root, place{renParams, "packedUnit');"}))},
		{"method parameter family named in compact literal in implementation", place{renParams, "contractItem): array"}, "entry",
			"cannot rename parameter named in compact() at " + formatLoc(identLocation(t, root, place{renParams, "implItem');"}))},
		{"base method rename conflict with anonymous subclass method", place{renAnon, "run(int $a): int"}, "clash",
			"would conflict with method clash at " + filepath.Join(root, "src", "Shop", "AnonFamily.php")},
		{"global $globVar on declaration", place{renVars, "globVar;\n    return"}, "other", "bound with global $globVar"},
		{"global $globVar on use", place{renVars, "globVar;\n}\n\nfunction usesSuperglobal"}, "other", "bound with global $globVar"},
		{"conflict with local variable", place{renVars, "srcVar = 1;"}, "takenLocal", "would conflict with variable $takenLocal"},
		{"conflict with parameter", place{renVars, "srcVar = 1;"}, "existingParam", "would conflict with parameter $existingParam"},
		{"conflict with closure parameter in capture chain", place{renVars, "srcVar = 1;"}, "closureParam", "would conflict with parameter $closureParam"},
		{"conflict with closure local in capture chain", place{renVars, "srcVar = 1;"}, "closureLocal", "would conflict with variable $closureLocal"},
		{"closure local conflict with captured use", place{renVars, "closureLocal = $srcVar"}, "existingParam", "would conflict with captured variable $existingParam"},
		{"arrow parameter hijacking outer variable capture", place{renVars, "arrowX) =>"}, "outerY", "would conflict with variable $outerY"},
		{"renaming variable to this", place{renVars, "kept = 1;"}, "this", "cannot rename variable to $this"},
		{"renaming variable to superglobal", place{renVars, "kept = 1;"}, "_GET", "cannot rename variable to superglobal $_GET"},
		{"renaming variable to $http_response_header", place{renVars, "kept = 1;"}, "http_response_header", "cannot rename variable to $http_response_header"},
		{"dollar prefix rejected for variable", place{renVars, "kept = 1;"}, "$stay", `invalid PHP identifier "$stay"`},
		{"function parameter conflict with sibling parameter", place{renParams, "units, int $rate"}, "rate", "would conflict with parameter $rate"},
		{"method parameter implementing vendor interface", place{renParams, "limit): void"}, "max",
			"apply is declared in vendor code at " + filepath.Join(root, "vendor", "acme", "lib", "src", "VendorParams.php")},
		{"method parameter implementing stdlib interface", place{renParams, "offset): mixed"}, "key",
			"offsetGet is declared in the PHP stubs at "},
		{"named argument of stdlib function", place{renParams, "class: PricingPolicy"}, "cls",
			"class_exists is declared in the PHP stubs at "},
		{"method parameter conflict with parameter on subclass", place{renParams, "first, int $second"}, "other",
			"would conflict with parameter $other at " + filepath.Join(root, "src", "Shop", "Params.php")},
		{"method parameter conflict with local variable on subclass", place{renParams, "first, int $second"}, "bodyTaken",
			"would conflict with variable $bodyTaken at " + filepath.Join(root, "src", "Shop", "Params.php")},
		{"subclass extra parameter conflict with parameter on interface", place{renParams, "bonus = 0): int"}, "amount",
			"would conflict with parameter $amount at " + filepath.Join(root, "src", "Shop", "Params.php")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ix.Rename(startPos(identLocation(t, root, tt.at)), tt.to, agentlsp.RenameOptions{})
			assert.ErrorContains(t, err, tt.want)
		})
	}
}

func TestRenameVendorRules(t *testing.T) {
	cache(t)
	root := newRoot(t, "vendorrules")
	defaultIx, _ := open(t, root)
	explicitIx, _ := openWith(t, root, php.Options{Vendor: []string{"views/partner/vendor"}})
	emptyIx, _ := openWith(t, root, php.Options{Vendor: []string{}})

	const (
		helpersFile  = "src/helpers.php"
		templateFile = "views/partner/vendor/acme.html.php"
		vendorFile   = "vendor/acme/lib/src/Lib.php"
	)

	editTests := []struct {
		name  string
		ix    *php.Index
		at    place
		to    string
		edits []place
	}{
		{
			name: "function used in project directory with vendor segment",
			ix:   defaultIx,
			at:   place{helpersFile, "render_input(string"},
			to:   "render_text_input",
			edits: []place{
				{helpersFile, "render_input(string"},
				{templateFile, "render_input('login')"},
			},
		},
		{
			name: "function used in vendor-dir when explicit vendor list is empty",
			ix:   emptyIx,
			at:   place{helpersFile, "shared_helper(): string"},
			to:   "shared_helper_v2",
			edits: []place{
				{helpersFile, "shared_helper(): string"},
				{vendorFile, "shared_helper();"},
			},
		},
	}
	for _, tt := range editTests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.ix.Rename(startPos(identLocation(t, root, tt.at)), tt.to, agentlsp.RenameOptions{})
			require.NoError(t, err)
			assert.Equal(t, renameEdits(t, root, tt.edits, tt.to), got.Edits)
		})
	}

	errTests := []struct {
		name string
		ix   *php.Index
		at   place
		to   string
		want string
	}{
		{
			name: "function used in vendor-dir",
			ix:   defaultIx,
			at:   place{helpersFile, "shared_helper(): string"},
			to:   "shared_helper_v2",
			want: "php: rename at " + filepath.Join(root, "src", "helpers.php") + ":8:10: shared_helper is used in vendor code at " + filepath.Join(root, "vendor", "acme", "lib", "src", "Lib.php") + ":7:12",
		},
		{
			name: "function used in explicit vendor directory",
			ix:   explicitIx,
			at:   place{helpersFile, "render_input(string"},
			to:   "render_text_input",
			want: "php: rename at " + filepath.Join(root, "src", "helpers.php") + ":3:10: render_input is used in vendor code at " + filepath.Join(root, "views", "partner", "vendor", "acme.html.php") + ":5:6",
		},
	}
	for _, tt := range errTests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := tt.ix.Rename(startPos(identLocation(t, root, tt.at)), tt.to, agentlsp.RenameOptions{})
			assert.EqualError(t, err, tt.want)
		})
	}
}

// TestRenameDynamic verifies that PHP Rename reports unresolved direct member accesses in Renaming.Dynamic and
// renames them when RenameOptions.Dynamic is set, respecting PHP case rules, private visibility, supertype/__call
// resolution, indirect sites and vendor boundaries.
func TestRenameDynamic(t *testing.T) {
	const (
		dynOrder     = "src/Order.php"
		dynRun       = "src/run.php"
		dynHierarchy = "src/Hierarchy.php"
		dynPrivate   = "src/PrivateAccess.php"
	)

	tests := []struct {
		name    string
		at      place
		to      string
		opts    agentlsp.RenameOptions
		edits   []place
		dynamic []place
	}{
		{
			name: "method without Dynamic lists unresolved calls including case-folded, static and named function in method, skips User, property, callback, method_exists, PHPDoc and vendor",
			at:   place{dynOrder, "save(): void\n    {\n    }\n}\n\nclass User"},
			to:   "persist",
			edits: []place{
				{dynOrder, "save(): void\n    {\n    }\n}\n\nclass User"},
				{dynRun, "save();\n    $user"},
			},
			dynamic: []place{
				{dynOrder, "save(); // named-func"},
				{dynRun, "save();\n        $work->SAVE"},
				{dynRun, "SAVE();"},
				{dynRun, "save();\n}"},
			},
		},
		{
			name: "method with Dynamic renames unresolved root calls too and still reports them in Dynamic",
			at:   place{dynOrder, "save(): void\n    {\n    }\n}\n\nclass User"},
			to:   "persist",
			opts: agentlsp.RenameOptions{Dynamic: true},
			edits: []place{
				{dynOrder, "save(); // named-func"},
				{dynOrder, "save(): void\n    {\n    }\n}\n\nclass User"},
				{dynRun, "save();\n    $user"},
				{dynRun, "save();\n        $work->SAVE"},
				{dynRun, "SAVE();"},
				{dynRun, "save();\n}"},
			},
			dynamic: []place{
				{dynOrder, "save(); // named-func"},
				{dynRun, "save();\n        $work->SAVE"},
				{dynRun, "SAVE();"},
				{dynRun, "save();\n}"},
			},
		},
		{
			name: "property matches exact case only",
			at:   place{dynOrder, "items = [];"},
			to:   "entries",
			edits: []place{
				{dynOrder, "items = [];"},
			},
			dynamic: []place{
				{dynRun, "items;\n"},
			},
		},
		{
			name: "static property with unknown class in Dynamic and edited without dollar",
			at:   place{dynOrder, "count = 0;"},
			to:   "total",
			opts: agentlsp.RenameOptions{Dynamic: true},
			edits: []place{
				{dynOrder, "count = 0;"},
				{dynRun, "count;\n"},
			},
			dynamic: []place{
				{dynRun, "count;\n"},
			},
		},
		{
			name: "class constant matches exact case across unknown variable and undeclared class",
			at:   place{dynOrder, "TAX = 20;"},
			to:   "VAT",
			opts: agentlsp.RenameOptions{Dynamic: true},
			edits: []place{
				{dynOrder, "TAX = 20;"},
				{dynRun, "TAX;\n    $_ = $cls::tax"},
				{dynRun, "TAX;\n    $cls::save"},
			},
			dynamic: []place{
				{dynRun, "TAX;\n    $_ = $cls::tax"},
				{dynRun, "TAX;\n    $cls::save"},
			},
		},
		{
			name: "method on supertype without method and class with __call enters Dynamic, method_exists does not",
			at:   place{dynHierarchy, "bark(): void"},
			to:   "speak",
			edits: []place{
				{dynHierarchy, "bark(): void"},
				{dynHierarchy, "bark();\n    $animal"},
			},
			dynamic: []place{
				{dynHierarchy, "bark();\n    $proxy"},
				{dynHierarchy, "bark();\n    method_exists"},
			},
		},
		{
			name: "private class method includes unresolved calls in declaring class, its traits and rebound closures, excluding outside typed and untyped calls",
			at:   place{dynPrivate, "secret(int $n = 0): void"},
			to:   "hidden",
			edits: []place{
				{dynPrivate, "secret(int $n = 0): void"},
				{dynPrivate, "secret(0);"},
				{dynPrivate, "secret(11);"},
			},
			dynamic: []place{
				{dynPrivate, "secret(5);"},
				{dynPrivate, "secret(1);"},
				{dynPrivate, "secret(6);"},
				{dynPrivate, "secret(7);"},
			},
		},
		{
			name: "private trait method includes unresolved calls in trait and transitive trait users, not subclasses or strangers",
			at:   place{dynPrivate, "hide(int $n = 0): void"},
			to:   "conceal",
			opts: agentlsp.RenameOptions{Dynamic: true},
			edits: []place{
				{dynPrivate, "hide(int $n = 0): void"},
				{dynPrivate, "hide(1);"},
				{dynPrivate, "hide(2);"},
			},
			dynamic: []place{
				{dynPrivate, "hide(1);"},
				{dynPrivate, "hide(2);"},
			},
		},
		{
			name: "class rename leaves Dynamic empty even with Dynamic option",
			at:   place{dynOrder, "Order\n{"},
			to:   "Purchase",
			opts: agentlsp.RenameOptions{Dynamic: true},
			edits: []place{
				{dynOrder, "Order\n{"},
				{dynRun, "Order $order"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache(t)
			root := newRoot(t, "dynamic")
			ix, _ := open(t, root)

			got, err := ix.Rename(startPos(identLocation(t, root, tt.at)), tt.to, tt.opts)
			require.NoError(t, err)
			wantEdits := renameEdits(t, root, tt.edits, tt.to)
			assert.Equal(t, agentlsp.Renaming{
				Edits:   wantEdits,
				Sums:    editSums(t, wantEdits),
				Dynamic: renameLocations(t, root, tt.dynamic),
			}, got)
			require.NoError(t, ix.Close())

			applyEdits(t, got.Edits)
			_, logs := open(t, root)
			assert.NotContains(t, logs, "syntax error", "syntax error after applying edits: %s", logs)
		})
	}
}

// TestRenameDuplicateClass verifies that Rename renames a private method of a class with a differing duplicate
// declaration (including its $this calls), while refusing non-private members whose family contains an ambiguous
// class, reporting both declaration locations.
func TestRenameDuplicateClass(t *testing.T) {
	t.Run("private method of class with duplicate renames declaration and $this call", func(t *testing.T) {
		cache(t)
		root := newRoot(t, "dupclass")
		ix, _ := open(t, root)

		got, err := ix.Rename(startPos(identLocation(t, root, place{"src/Order.php", "archive(): void"})), "moveToArchive", agentlsp.RenameOptions{})
		require.NoError(t, err)
		wantEdits := renameEdits(t, root, []place{
			{"src/Order.php", "archive();"},
			{"src/Order.php", "archive(): void"},
		}, "moveToArchive")
		assert.Equal(t, agentlsp.Renaming{
			Edits: wantEdits,
			Sums:  editSums(t, wantEdits),
		}, got)
		require.NoError(t, ix.Close())

		applyEdits(t, got.Edits)
		_, logs := open(t, root)
		assert.NotContains(t, logs, "syntax error", "syntax error after applying edits: %s", logs)
	})

	refusals := []struct {
		name      string
		at        place
		to        string
		wantParts []string
	}{
		{
			name: "public method on duplicated class refuses with both locations",
			at:   place{"src/Order.php", "close(): int"},
			to:   "finish",
			wantParts: []string{
				"Order::close: the class Order has several declarations, at ",
				filepath.Join("src", "Order.php") + ":3:7",
				filepath.Join("tests", "OrderDouble.php") + ":3:7",
			},
		},
		{
			name: "public method on parent of duplicated class refuses with both locations",
			at:   place{"src/Model.php", "touch(): void"},
			to:   "mark",
			wantParts: []string{
				"Model::touch: the class Order has several declarations, at ",
				filepath.Join("src", "Order.php") + ":3:7",
				filepath.Join("tests", "OrderDouble.php") + ":3:7",
			},
		},
		{
			name: "private method on duplicated class conflicts with inherited parent method",
			at:   place{"src/Order.php", "archive(): void"},
			to:   "touch",
			wantParts: []string{
				"would conflict with method touch at ",
				filepath.Join("src", "Model.php") + ":5:21",
			},
		},
		{
			name: "private method whose parent has differing duplicate declarations refuses with both parent locations",
			at:   place{"src/ChildOfAmbigParent.php", "hidden(): void"},
			to:   "renamed",
			wantParts: []string{
				"ChildOfAmbigParent::hidden: the class AmbigParent has several declarations, at ",
				filepath.Join("src", "AmbigParent.php") + ":3:7",
				filepath.Join("tests", "AmbigParentDouble.php") + ":3:7",
			},
		},
	}
	for _, tt := range refusals {
		t.Run(tt.name, func(t *testing.T) {
			cache(t)
			root := newRoot(t, "dupclass")
			ix, _ := open(t, root)

			_, err := ix.Rename(startPos(identLocation(t, root, tt.at)), tt.to, agentlsp.RenameOptions{})
			require.Error(t, err)
			for _, part := range tt.wantParts {
				assert.Contains(t, err.Error(), part)
			}
		})
	}
}

// TestRenamePrivateScope verifies that Rename updates object-form method_exists on inherited private methods
// (leaving class-name form untouched) and reports private member accesses inside closures rebound via
// @param-closure-this, ->call() or ->bindTo() in Dynamic rather than Edits.
func TestRenamePrivateScope(t *testing.T) {
	const ps = "src/private_scope.php"

	tests := []struct {
		name    string
		at      place
		to      string
		edits   []place
		dynamic []place
	}{
		{
			name: "inherited private method renames object-form method_exists strings only",
			at:   place{ps, "parentPrivate(): void"},
			to:   "basePrivate",
			edits: []place{
				{ps, "parentPrivate(): void"},
				{ps, "parentPrivate'); // method-exists-obj-inside"},
				{ps, "parentPrivate'); // method-exists-obj-outside"},
			},
		},
		{
			name: "private property puts rebound closure accesses in Dynamic and skips outside access",
			at:   place{ps, "mark = 'stored'"},
			to:   "stamp",
			edits: []place{
				{ps, "mark = 'stored'"},
				{ps, "mark; // inside-other-prop"},
				{ps, "mark; // closure-bindto-other-prop"},
				{ps, "mark'); // outside-prop-exists"},
			},
			dynamic: []place{
				{ps, "mark; // closure-this-prop"},
				{ps, "mark; // closure-other-prop"},
				{ps, "mark; // closure-call-other-prop"},
				{ps, "mark)->call($x); // arrow-call-other-prop"},
			},
		},
		{
			name: "rebind const rename edits lexical union and skips purely rebound closure",
			at:   place{"src/rebind.php", "N = 'A'"},
			to:   "NAME",
			edits: []place{
				{"src/rebind.php", "N = 'A'"},
				{"src/rebind.php", "N; // rebind-bindto-keep-self"},
				{"src/rebind.php", "N; // rebind-var-both"},
				{"src/rebind.php", "N; // rebind-static-fn-self"},
				{"src/rebind.php", "N; // rebind-arrow-read"},
				{"src/rebind.php", "N)(); // rebind-nested-static-plain"},
			},
			dynamic: []place{
				{"src/rebind.php", "N; // rebind-var-scope"},
				{"src/rebind.php", "N; // rebind-null-scope"},
				{"src/rebind.php", "N; // rebind-two-writes-1"},
				{"src/rebind.php", "N; // rebind-two-writes-2"},
				{"src/rebind.php", "N; // rebind-tag-self"},
				{"src/rebind.php", "N; // rebind-chain-bind-call"},
				{"src/rebind.php", "N; // rebind-chain-var-call"},
				{"src/rebind.php", "N; // rebind-arrow-rebind"},
				{"src/rebind.php", "N; // rebind-use-val"},
				{"src/rebind.php", "N; // rebind-use-ref"},
				{"src/rebind.php", "N; // rebind-byref-swap"},
			},
		},
		{
			name: "private property in saved closure renames directly and unknown rebind goes to Dynamic",
			at:   place{"src/rebind.php", "secret = 'a-secret'"},
			to:   "hidden",
			edits: []place{
				{"src/rebind.php", "secret = 'a-secret'"},
				{"src/rebind.php", "secret; // rebind-saved-a-secret"},
				{"src/rebind.php", "secret; // rebind-saved-this-secret"},
				{"src/rebind.php", "secret; // rebind-unresolved-a-secret"},
			},
			dynamic: []place{
				{"src/rebind.php", "secret; // rebind-call-a-secret-unknown"},
				{"src/rebind.php", "secret; // rebind-tag-this-secret"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache(t)
			root := newRoot(t, "members")
			ix, _ := open(t, root)

			got, err := ix.Rename(startPos(identLocation(t, root, tt.at)), tt.to, agentlsp.RenameOptions{})
			require.NoError(t, err)
			wantEdits := renameEdits(t, root, tt.edits, tt.to)
			assert.Equal(t, agentlsp.Renaming{
				Edits:   wantEdits,
				Sums:    editSums(t, wantEdits),
				Dynamic: renameLocations(t, root, tt.dynamic),
			}, got)
			require.NoError(t, ix.Close())

			applyEdits(t, got.Edits)
			_, logs := open(t, root)
			assert.NotContains(t, logs, "syntax error", "syntax error after applying edits: %s", logs)
		})
	}
}

// overwriteSameStat replaces old with replacement of the same byte length in path and restores its mtime,
// returning the SHA-256 of the new content.
func overwriteSameStat(t *testing.T, path, old, replacement string) [sha256.Size]byte {
	t.Helper()
	require.Equal(t, len(old), len(replacement))
	info, err := os.Stat(path)
	require.NoError(t, err)
	src, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(src), old))
	changed := []byte(strings.Replace(string(src), old, replacement, 1))
	require.NoError(t, os.WriteFile(path, changed, 0o600))
	require.NoError(t, os.Chtimes(path, info.ModTime(), info.ModTime()))
	return sha256.Sum256(changed)
}

// TestRenameSumsAfterDiskChange verifies that after a file changes on disk with the same size and mtime following
// Open, method Rename returns the Open SHA-256 in Sums (not the disk digest), while variable Rename refuses with
// "file changed since Open".
func TestRenameSumsAfterDiskChange(t *testing.T) {
	t.Run("method rename reports Open digest", func(t *testing.T) {
		cache(t)
		root := newRoot(t, "rename")
		ix, _ := open(t, root)

		at := startPos(identLocation(t, root, place{renCart, "add(int $qty)"}))
		wantEdits := renameEdits(t, root, []place{
			{renUsage, "add()\n"},
			{renUsage, "add(Cart::DEFAULT_QTY)"},
			{renUsage, "add');"},
			{renUsage, "add']);\n    call_user_func([Cart"},
			{renUsage, "add']);\n    call_user_func([$c"},
			{renUsage, "add']);\n    call_user_func('Shop\\\\Util"},
			{renCart, "add(int $qty)"},
			{renStrings, "add');\n    property_exists"},
		}, "put")
		wantSums := editSums(t, wantEdits)
		cartPath := filepath.Join(root, filepath.FromSlash(renCart))
		diskSum := overwriteSameStat(t, cartPath, "'EUR'", "'USD'")
		require.NotEqual(t, wantSums[cartPath], diskSum)

		got, err := ix.Rename(at, "put", agentlsp.RenameOptions{})
		require.NoError(t, err)
		assert.Equal(t, agentlsp.Renaming{
			Edits:   wantEdits,
			Sums:    wantSums,
			Dynamic: renameLocations(t, root, []place{{renUsage, "add(1)"}}),
		}, got)
	})

	t.Run("variable rename refuses changed file", func(t *testing.T) {
		cache(t)
		root := newRoot(t, "rename")
		ix, _ := open(t, root)

		at := startPos(identLocation(t, root, place{renVars, "val = $raw;"}))
		varsPath := filepath.Join(root, filepath.FromSlash(renVars))
		overwriteSameStat(t, varsPath, "= 99;", "= 88;")

		_, err := ix.Rename(at, "item", agentlsp.RenameOptions{})
		assert.ErrorContains(t, err, "file changed since Open at "+varsPath)
	})

	t.Run("method rename refuses file rewritten in shared cache by another Open", func(t *testing.T) {
		cache(t)
		root := newRoot(t, "rename")
		usagePath := filepath.Join(root, filepath.FromSlash(renUsage))
		v1, err := os.ReadFile(usagePath)
		require.NoError(t, err)
		at := startPos(identLocation(t, root, place{renCart, "add(int $qty)"}))

		ix1, _ := open(t, root)
		v2 := []byte(strings.Replace(string(v1), "    $c->add(", "        $c->add(", 1))
		require.NotEqual(t, v1, v2)
		require.NoError(t, os.WriteFile(usagePath, v2, 0o600))
		ix2, _ := open(t, root)
		require.NoError(t, ix2.Close())
		require.NoError(t, os.WriteFile(usagePath, v1, 0o600))

		_, err = ix1.Rename(at, "put", agentlsp.RenameOptions{})
		assert.EqualError(t, err, fmt.Sprintf("php: rename at %s:%d:%d: file changed since Open at %s",
			at.File, at.Line, at.Column, usagePath))
	})
}
