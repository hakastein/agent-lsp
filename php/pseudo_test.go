package php_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentlsp "github.com/hakastein/agent-lsp"
)

const (
	pseudoModel      = "src/pseudo/Model.php"
	pseudoImports    = "src/pseudo/Imports.php"
	pseudoNsDeclared = "src/pseudo/NsDeclared.php"
	pseudoNsAbsent   = "src/pseudo/NsAbsent.php"
	pseudoGlobal     = "src/pseudo/Global.php"
)

func TestPseudoTypeOverride(t *testing.T) {
	cache(t)
	root := newRoot(t, "members")
	ix, _ := open(t, root)

	badgeClass := place{pseudoModel, "Badge\n"}
	badgeInspect := place{pseudoModel, "inspect(): void"}
	gaugeMeasure := place{pseudoModel, "measure(): void"}
	holderHold := place{pseudoModel, "hold(): void"}
	markerMark := place{pseudoModel, "mark(): void"}
	nsNumericClass := place{pseudoNsDeclared, "Numeric\n"}
	nsNumericValue := place{pseudoNsDeclared, "value(): void"}
	nsCbFn := place{pseudoNsDeclared, "cbfn(): void"}
	nsAbsentPing := place{pseudoNsAbsent, "ping(): void"}
	cbFn := place{pseudoGlobal, "pseudo_cb_fn(): void"}

	t.Run("definition", func(t *testing.T) {
		tests := []struct {
			name string
			at   place
			want []place
		}{
			{"use Badge as Resource before foreach", place{pseudoImports, "inspect(/*upper*/)"}, []place{badgeInspect}},
			{"lowercase resource matches use alias", place{pseudoImports, "inspect(/*lower*/)"}, []place{badgeInspect}},
			{"regular imported class unchanged", place{pseudoImports, "mark()"}, []place{markerMark}},
			{"use Gauge as Numeric in @param", place{pseudoImports, "measure()"}, []place{gaugeMeasure}},
			{"use Holder as Integer", place{pseudoImports, "hold(/*integer*/)"}, []place{holderHold}},
			{"use Holder as Boolean", place{pseudoImports, "hold(/*boolean*/)"}, []place{holderHold}},
			{"use Holder as Double", place{pseudoImports, "hold(/*double*/)"}, []place{holderHold}},
			{"use Holder as Number", place{pseudoImports, "hold(/*number*/)"}, []place{holderHold}},
			{"use Holder as Scalar", place{pseudoImports, "hold(/*scalar*/)"}, []place{holderHold}},
			{"use Holder as Noreturn", place{pseudoImports, "hold(/*noreturn*/)"}, []place{holderHold}},
			{"Resource in global namespace without use", place{pseudoGlobal, "inspect()"}, nil},
			{"builtin int never overridden", place{pseudoImports, "hold(/*int*/)"}, nil},
			{"builtin mixed never overridden", place{pseudoImports, "hold(/*mixed*/)"}, nil},
			{"namespace class Numeric without use", place{pseudoNsDeclared, "value();"}, []place{nsNumericValue}},
			{"callback with declared namespace Scalar", place{pseudoNsDeclared, `Pseudo\WithClass\cbfn')`}, []place{nsCbFn}},
			{"absent namespace Numeric stays pseudo-type in union", place{pseudoNsAbsent, "ping();"}, []place{nsAbsentPing}},
			{"global class Numeric without use stays pseudo-type", place{pseudoGlobal, "globalVal();"}, nil},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assert.ElementsMatch(t, locations(t, root, tt.want), definition(t, ix, root, tt.at))
			})
		}
	})

	t.Run("references", func(t *testing.T) {
		tests := []struct {
			name string
			at   place
			want []place
		}{
			{
				"method through aliased pseudo-type",
				badgeInspect,
				[]place{
					{pseudoImports, "inspect(/*upper*/)"},
					{pseudoImports, "inspect(/*lower*/)"},
				},
			},
			{
				"class through aliased pseudo-type",
				badgeClass,
				[]place{
					{pseudoImports, `Pseudo\Model\Badge as Resource`},
					{pseudoImports, "Resource $row"},
					{pseudoImports, "resource $low"},
				},
			},
			{
				"namespace class Numeric through @var numeric",
				nsNumericClass,
				[]place{
					{pseudoNsDeclared, "numeric $n"},
				},
			},
			{
				"callback with imported Scalar vs plain scalar",
				cbFn,
				[]place{
					{pseudoImports, "pseudo_cb_fn')"},
				},
			},
			{
				"callback with declared namespace Scalar",
				nsCbFn,
				[]place{
					{pseudoNsDeclared, `Pseudo\WithClass\cbfn')`},
				},
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assert.ElementsMatch(t, locations(t, root, tt.want), uses(t, ix, root, tt.at))
			})
		}
	})

	t.Run("rename", func(t *testing.T) {
		tests := []struct {
			name    string
			at      place
			newName string
			want    []place
		}{
			{
				"method through aliased pseudo-type",
				badgeInspect,
				"examine",
				[]place{
					badgeInspect,
					{pseudoImports, "inspect(/*upper*/)"},
					{pseudoImports, "inspect(/*lower*/)"},
				},
			},
			{
				"class preserves pseudo-type alias in PHPDoc",
				badgeClass,
				"Emblem",
				[]place{
					badgeClass,
					{pseudoImports, "Badge as Resource"},
				},
			},
			{
				"namespace class Numeric edits @var numeric",
				nsNumericClass,
				"NumValue",
				[]place{
					nsNumericClass,
					{pseudoNsDeclared, "numeric $n"},
				},
			},
			{
				"callback function with declared namespace Scalar",
				nsCbFn,
				"cbRenamed",
				[]place{
					nsCbFn,
					{pseudoNsDeclared, "cbfn')"},
				},
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				got, err := ix.Rename(tt.at.position(t, root), tt.newName, agentlsp.RenameOptions{})
				require.NoError(t, err)
				assert.ElementsMatch(t, renameEdits(t, root, tt.want, tt.newName), got.Edits)
			})
		}
	})
}
