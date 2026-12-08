package php_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentlsp "github.com/hakastein/agent-lsp"
)

// The syntax root holds valid PHP that the parser must not lose: a class named Enum and its subclass, strings
// with the b prefix, a real enum next to them, and simple string interpolation with a literal tail.
var (
	enumLabel  = place{"src/Shop/Enum.php", "label(string $lang)"}
	enumCall   = place{"src/enums.php", "label('en')"}
	methodCall = place{"src/enums.php", "label('fr')"}
	syntaxAdd  = place{"src/Shop/Cart.php", "add(string $sku)"}
	bytesPack  = place{"src/bytes.php", "pack(string $y)"}
	packCall   = place{"src/bytes.php", "pack($y)"}
	suitColor  = place{"src/Shop/Suit.php", "color()"}

	bytesAddCalls = []place{
		{"src/bytes.php", "add(b'bin')"},
		{"src/bytes.php", `add(b"x{$y}")`},
	}

	interpInnerLabel = place{"src/interp.php", "label = 'in'"}
	interpOuterName  = place{"src/interp.php", "name = 'n'"}
	interpNameTail   = place{"src/interp.php", "name->x {"}
	interpTailX      = place{"src/interp.php", "x {$this->inner->label}"}
	interpLabelUse   = place{"src/interp.php", "label}"}
	interpNameIndex  = place{"src/interp.php", "name[0]"}
	interpVarDecl    = place{"src/interp.php", "o = new Outer()"}
	interpVarUse     = place{"src/interp.php", `o->name->x"`}
	interpVarName    = place{"src/interp.php", `name->x"`}
)

func TestSyntaxDefinition(t *testing.T) {
	cache(t)
	root := newRoot(t, "syntax")
	ix, _ := open(t, root)

	tests := []struct {
		name string
		at   place
		want []place
	}{
		{"call on a class named Enum", enumCall, []place{enumLabel}},
		{"call on a subclass of Enum that inherits the method", methodCall, []place{enumLabel}},
		{"call with a b string argument", bytesAddCalls[0], []place{syntaxAdd}},
		{"call with an interpolated b string argument", bytesAddCalls[1], []place{syntaxAdd}},
		{"method of a class with b strings", packCall, []place{bytesPack}},
		{"method of a real enum, asked at its declaration", suitColor, []place{suitColor}},
		{"property in simple interpolation followed by ->x tail", interpNameTail, []place{interpOuterName}},
		{"literal ->x tail after simple interpolation resolves to nothing", interpTailX, nil},
		{"member in brace interpolation after simple interpolation with ->x tail", interpLabelUse, []place{interpInnerLabel}},
		{"property in simple interpolation followed by [0] tail", interpNameIndex, []place{interpOuterName}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.ElementsMatch(t, locations(t, root, tt.want), definition(t, ix, root, tt.at))
		})
	}
}

func TestSyntaxReferences(t *testing.T) {
	cache(t)
	root := newRoot(t, "syntax")
	ix, _ := open(t, root)

	tests := []struct {
		name string
		at   place
		want []place
	}{
		{"method of a class named Enum", enumLabel, []place{enumCall, methodCall}},
		{"method called with b string arguments", syntaxAdd, bytesAddCalls},
		{"method of a class with b strings", bytesPack, []place{packCall}},
		{"property used inside brace interpolation after simple interpolation with ->x tail", interpInnerLabel, []place{interpLabelUse}},
		{"property used in simple interpolations with literal tails", interpOuterName, []place{interpNameTail, interpNameIndex, interpVarName}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.ElementsMatch(t, locations(t, root, tt.want), uses(t, ix, root, tt.at))
		})
	}
}

func TestSyntaxRename(t *testing.T) {
	tests := []struct {
		name  string
		at    place
		to    string
		edits []place
	}{
		{
			name:  "property in brace interpolation after simple interpolation with ->x tail",
			at:    interpInnerLabel,
			to:    "title",
			edits: []place{interpInnerLabel, interpLabelUse},
		},
		{
			name:  "variable in simple interpolation with ->x tail leaves tail untouched",
			at:    interpVarUse,
			to:    "item",
			edits: []place{interpVarDecl, interpVarUse},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache(t)
			root := newRoot(t, "syntax")
			ix, _ := open(t, root)

			got, err := ix.Rename(tt.at.position(t, root), tt.to, agentlsp.RenameOptions{})
			require.NoError(t, err)
			wantEdits := renameEdits(t, root, tt.edits, tt.to)
			assert.Equal(t, agentlsp.Renaming{Edits: wantEdits, Sums: editSums(t, wantEdits)}, got)
		})
	}
}
