package php_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentlsp "github.com/hakastein/agent-lsp"
)

func TestNameFolding(t *testing.T) {
	cache(t)
	root := newRoot(t, "names")
	ix, _ := open(t, root)

	t.Run("Definition", func(t *testing.T) {
		tests := []struct {
			name string
			at   place
			want []string
		}{
			{"kelvin sign is not ASCII k", place{"src/Dial.php", "tic\u212a()"}, nil},
			{"ASCII uppercase method call", place{"src/Dial.php", "TICK()"}, []string{"root src/Dial.php:6:28 tick"}},
			{"long s is not ::class", place{"src/Dial.php", "cla\u017fs;"}, []string{"root src/Dial.php:5:18 cla\u017fs"}},
			{"latin1 different non-ASCII bytes", place{"src/latin1.php", "CAF\xc9()"}, nil},
			{"latin1 matching non-ASCII byte", place{"src/latin1.php", "caf\xe9();"}, []string{"root src/latin1.php:3:10 caf\xe9"}},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assert.Equal(t, tt.want, shownDefinition(t, ix, root, tt.at))
			})
		}
	})

	t.Run("References", func(t *testing.T) {
		assert.Equal(t,
			locations(t, root, []place{{"src/Dial.php", "TICK()"}}),
			uses(t, ix, root, place{"src/Dial.php", "tick()"}),
		)
	})

	t.Run("Rename", func(t *testing.T) {
		ren, err := ix.Rename(place{"src/Dial.php", "tick()"}.position(t, root), "tock", agentlsp.RenameOptions{})
		require.NoError(t, err)
		assert.Equal(t, renameEdits(t, root, []place{
			{"src/Dial.php", "tick()"},
			{"src/Dial.php", "TICK()"},
		}, "tock"), ren.Edits)
	})
}

func TestSymbolsNamesAndRoot(t *testing.T) {
	cache(t)
	root := newRoot(t, "names")
	ix, _ := open(t, root)

	tests := []struct {
		label string
		name  string
		want  []string
	}{
		{"kelvin sign method", "Dial::tic\u212a", nil},
		{"ASCII uppercase method", "dial::TICK", []string{"method Dial::tick: root src/Dial.php:6:28 tick"}},
		{"latin1 different byte", "CAF\xc9", nil},
		{"latin1 matching byte", "CAF\xe9", []string{"func caf\xe9: root src/latin1.php:3:10 caf\xe9"}},
		{"root class only", `\Cart`, []string{"class Cart: root src/Cart.php:3:7 Cart"}},
		{"bare name includes members", "Cart", []string{
			"class Cart: root src/Cart.php:3:7 Cart",
			"property Checkout::Cart: root src/Shop.php:8:16 Cart",
			"method Checkout::Cart: root src/Shop.php:10:21 Cart",
		}},
		{"root qualified member", `\Shop\Checkout::Cart`, []string{
			"property Checkout::Cart: root src/Shop.php:8:16 Cart",
			"method Checkout::Cart: root src/Shop.php:10:21 Cart",
		}},
		{"root misses namespaced class", `\Checkout`, nil},
		{"root stub function", `\strlen`, []string{"func strlen: std Core/Core.php:58:10 strlen"}},
	}
	for _, tt := range tests {
		t.Run(tt.label, func(t *testing.T) {
			syms, err := ix.Symbols(tt.name)
			require.NoError(t, err)
			assert.Equal(t, tt.want, shownSymbols(t, root, syms))
		})
	}
}
