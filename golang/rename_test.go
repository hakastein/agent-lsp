package golang_test

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentlsp "github.com/hakastein/agent-lsp"
	"github.com/hakastein/agent-lsp/golang"
)

const (
	discountGo     = "cart/discount_windows.go"
	linksGo        = "cart/links.go"
	listGo         = "cart/list.go"
	restockGo      = "cart/restock_darwin.go"
	saveGo         = "cart/save.go"
	storeOtherGo   = "cart/store_other.go"
	storeWindowsGo = "cart/store_windows.go"
	namerGo        = "cart/namer.go"
	datedGo        = "cart/dated.go"
	pricersGo      = "cart/pricers.go"
	fillTestGo     = "cart/fill_test.go"
)

// Rename gives the edits of every platform: in files only one of them builds, in the methods of the types converted
// to the interface of a renamed interface method, in every declaration of a symbol declared for the platforms apart.
// The root with the edits made builds for linux, darwin and windows.
func TestRename(t *testing.T) {
	gocache := goEnv(t, "GOCACHE")
	cache(t)

	tests := []struct {
		name  string
		at    place
		to    string
		opts  agentlsp.RenameOptions
		edits []place // in the order of files, lines and columns
	}{
		{"method, from a call", place{"main.go", "Add(cart.Item"}, "Put", agentlsp.RenameOptions{}, []place{
			{cartGo, "Add puts"}, {cartGo, "Add(it Item)"}, {discountGo, "Add(it)"}, {restockGo, "Add(c.Items[0])"},
			{"main.go", "Add(cart.Item"},
		}},
		{"method with Dynamic option leaves Dynamic empty and edits unchanged", place{"main.go", "Add(cart.Item"}, "Put", agentlsp.RenameOptions{Dynamic: true}, []place{
			{cartGo, "Add puts"}, {cartGo, "Add(it Item)"}, {discountGo, "Add(it)"}, {restockGo, "Add(c.Items[0])"},
			{"main.go", "Add(cart.Item"},
		}},
		{"interface method and the implementation converted to it", place{cartGo, "Price(it Item)"}, "Cost", agentlsp.RenameOptions{}, []place{
			{cartGo, "Price is the price"}, {cartGo, "Price(it Item)"}, {discountGo, "Price(it)"},
			{listGo, "Price is the price"}, {listGo, "Price(it Item)"}, {listGo, "Price(it)"},
		}},
		{"interface type, without the types that implement it", place{cartGo, "Pricer interface"}, "Quoter", agentlsp.RenameOptions{}, []place{
			{cartGo, "Pricer prices"}, {cartGo, "Pricer interface"}, {discountGo, "Pricer, it"}, {listGo, "Pricer, it"},
			{pricersGo, "Pricer{List"},
		}},
		{"interface method, an implementation not converted to it", place{namerGo, "String() string"}, "Name", agentlsp.RenameOptions{}, []place{
			{namerGo, "String() string"},
		}},
		{"function of the tests, from a file built for windows only", place{"cart/backup_windows_test.go", "fill()"}, "empty", agentlsp.RenameOptions{},
			[]place{{"cart/backup_windows_test.go", "fill()"}, {fillTestGo, "fill is"}, {fillTestGo, "fill() *Cart"},
				{"cart/save_other_test.go", "fill()"}}},
		{"whitespace", place{"main.go", "\tbasket.Add"}, "x", agentlsp.RenameOptions{}, nil},
		{"function declared for the platforms apart", place{storeOtherGo, "store(c *Cart"}, "keep", agentlsp.RenameOptions{}, []place{
			{saveGo, "store(c, c.path())"}, {storeOtherGo, "store keeps"}, {storeOtherGo, "store(c *Cart"},
			{storeWindowsGo, "store keeps"}, {storeWindowsGo, "store(c *Cart"}, {storeWindowsGo, "store(c, c.path()+"},
		}},
		{"method declared for the platforms apart", place{storeWindowsGo, "path() string"}, "file", agentlsp.RenameOptions{}, []place{
			{saveGo, "path())"}, {storeOtherGo, "path is the file"}, {storeOtherGo, "path() string"},
			{storeWindowsGo, "path is the file"}, {storeWindowsGo, "path() string"}, {storeWindowsGo, "path()+"},
		}},
		{"files no platform builds without the name: in a comment, a string, another package, of the same name too, not after the import name",
			place{cartGo, "MinItems = 0"}, "Least", agentlsp.RenameOptions{}, []place{{cartGo, "MinItems = 0"}}},
		{"local variable with the name of a local in a file no platform builds", place{"cart/save_other_test.go", "t *testing"}, "tb", agentlsp.RenameOptions{},
			[]place{{"cart/save_other_test.go", "t *testing"}, {"cart/save_other_test.go", "t.Fatal"}}},
		{"doc comment edits only the leading name and doc links, not prose", place{linksGo, "Links = 0"}, "HardLinks", agentlsp.RenameOptions{}, []place{
			{linksGo, "Links counts"}, {linksGo, "Links] for"}, {linksGo, "Links = 0"}, {linksGo, "Links]."}, {linksGo, "Links + 1"},
		}},
		{"doc comment whose first word is not the name is not edited", place{linksGo, "Notes = Links"}, "Memos", agentlsp.RenameOptions{}, []place{
			{linksGo, "Notes = Links"},
		}},
		{"doc comment after a directive edits only the leading name of the next comment", place{linksGo, "Tags = 0"}, "Markers", agentlsp.RenameOptions{}, []place{
			{linksGo, "Tags marks"}, {linksGo, "Tags = 0"},
		}},
		{"doc comment starting with a longer word with the name as prefix is not edited", place{linksGo, "Kind = 0"}, "Sort", agentlsp.RenameOptions{}, []place{
			{linksGo, "Kind = 0"},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := newRoot(t)
			var got agentlsp.Renaming
			var err error
			session(t, root, func(ix *golang.Index) {
				got, err = ix.Rename(tt.at.position(t, root), tt.to, tt.opts)
			})
			require.NoError(t, err)
			wantEdits := renames(t, root, tt.edits, tt.to)
			assert.Equal(t, agentlsp.Renaming{Edits: wantEdits, Sums: editSums(t, wantEdits)}, got)

			apply(t, got.Edits)

			assert.Equal(t, map[string]string{"linux": "", "darwin": "", "windows": ""}, vet(t, root, gocache))
		})
	}
}

// Rename refuses what it cannot rename whole: a name taken in the scope, a symbol declared outside the root, a type
// outside the root converted to the interface, a method fmt finds through any, a field another platform declares
// where Rename cannot find it, a name used in files no platform builds.
func TestRenameRefusals(t *testing.T) {
	cache(t)
	root := newRoot(t)

	tests := []struct {
		name string
		at   place
		to   string
		want string
	}{
		{"name of another method", place{cartGo, "Add(it Item)"}, "Total",
			filepath.Join("shop", "cart", "cart.go") + ":30:16:\twould conflict with this method"},
		{"standard library", place{"main.go", "Println"}, "Print", "Println is declared outside the root (std) at "},
		{"dependency", place{cartGo, "Plus(it.Price)"}, "Add", "Plus is declared outside the root (module) at "},
		{"interface method, a type of the standard library converted to it", place{datedGo, "Weekday() time"}, "DayOfWeek",
			"func (time.Time).Weekday() time.Weekday must be renamed too, but the renaming edits only example.com/shop/cart and the packages that import it"},
		{"method fmt looks for", place{cartGo, "String() string {"}, "Describe",
			"renaming this method \"String\" to \"Describe\" would make *example.com/shop/cart.Cart no longer implement fmt.Stringer"},
		{"field of a struct type without a name, from a file not every platform builds", place{storeWindowsGo, "count int"},
			"n", "count is a field or method of a type without a name at the package level, in a file not every platform builds"},
		{"constant used in a test under a tag and in a program of a directory no platform builds", place{cartGo, "MaxItems = 100"},
			"Most", "MaxItems is in files none of linux, darwin, windows builds, which the renaming would not edit: " +
				filepath.Join(root, "cart", "limits_integration_test.go") + ":9:5, " + filepath.Join(root, "report", "report.go") + ":10:15"},
		{"method used in a program no platform builds", place{cartGo, "Total() money"}, "Sum",
			"Total is in files none of linux, darwin, windows builds, which the renaming would not edit: " +
				filepath.Join(root, "report", "report.go") + ":10:50"},
	}
	errs := make([]error, len(tests))
	session(t, root, func(ix *golang.Index) {
		for i, tt := range tests {
			_, errs[i] = ix.Rename(tt.at.position(t, root), tt.to, agentlsp.RenameOptions{})
		}
	})
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.ErrorContains(t, errs[i], tt.want)
		})
	}
}

// A package is not renamed, at its clause or at its import name.
func TestRenameOfAPackageIsNotSupported(t *testing.T) {
	cache(t)
	root := newRoot(t)
	var clauseErr, importErr error
	session(t, root, func(ix *golang.Index) {
		_, clauseErr = ix.Rename(place{cartGo, "cart\n\nimport"}.position(t, root), "basket", agentlsp.RenameOptions{})
		_, importErr = ix.Rename(place{"main.go", "cart.Item"}.position(t, root), "basket", agentlsp.RenameOptions{})
	})
	assert.ErrorIs(t, clauseErr, agentlsp.ErrNotSupported)
	assert.ErrorIs(t, importErr, agentlsp.ErrNotSupported)
}

// A symbol of a vendored dependency is outside the root too, though its file is under the root.
func TestRenameInVendor(t *testing.T) {
	cache(t)
	root := filepath.Join(filepath.Dir(newRoot(t)), "vendored")
	var err error
	session(t, root, func(ix *golang.Index) {
		_, err = ix.Rename(place{"main.go", "Amount(300)"}.position(t, root), "Sum", agentlsp.RenameOptions{})
	})
	assert.ErrorContains(t, err, "Amount is declared outside the root (vendor) at "+
		filepath.Join(root, "vendor", "example.com", "money", "money.go")+":5:6")
}

// A file loaded into the snapshot at Open and then edited on disk (with multibyte characters before the renamed name
// on the same line) still produces edits and Sums matching the Open snapshot content, not the changed disk file.
func TestRenameAfterDiskChange(t *testing.T) {
	gocache := goEnv(t, "GOCACHE")
	cache(t)
	root := newRoot(t)

	cartPath := filepath.Join(root, filepath.FromSlash(cartGo))
	oldCart, err := os.ReadFile(cartPath)
	require.NoError(t, err)
	wantEdits := renames(t, root, []place{
		{cartGo, "Add puts"}, {cartGo, "Add(it Item)"}, {discountGo, "Add(it)"}, {restockGo, "Add(c.Items[0])"},
		{"main.go", "Add(cart.Item"},
	}, "Put")
	wantSums := editSums(t, wantEdits)

	var got agentlsp.Renaming
	var diskSum [sha256.Size]byte
	session(t, root, func(ix *golang.Index) {
		edit(t, root, cartGo, "func (c *Cart) Add(it Item)", "/* привет */ func (c *Cart) Add(it Item)")
		changed, err := os.ReadFile(cartPath)
		require.NoError(t, err)
		diskSum = sha256.Sum256(changed)
		got, err = ix.Rename(place{"main.go", "Add(cart.Item"}.position(t, root), "Put", agentlsp.RenameOptions{})
		require.NoError(t, err)
	})

	assert.NotEqual(t, diskSum, got.Sums[cartPath])
	assert.Equal(t, agentlsp.Renaming{Edits: wantEdits, Sums: wantSums}, got)

	require.NoError(t, os.WriteFile(cartPath, oldCart, 0o600))
	apply(t, got.Edits)
	assert.Equal(t, map[string]string{"linux": "", "darwin": "", "windows": ""}, vet(t, root, gocache))
}
