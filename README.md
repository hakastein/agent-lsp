# agent-lsp

[![CI](https://github.com/hakastein/agent-lsp/actions/workflows/ci.yml/badge.svg)](https://github.com/hakastein/agent-lsp/actions/workflows/ci.yml)

agent-lsp is a Go library that answers questions about code: where a symbol is declared, where it is used, how to
rename it. A program imports it and calls it directly: no server, no daemon, no subprocess. The index lives in SQLite
on disk (`modernc.org/sqlite`, no CGO).

## API

The root package `github.com/hakastein/agent-lsp` holds the types every language shares. Each language is a package
of its own with an `Open` function; the index it returns has the same methods in every language, so a consumer
declares one interface for them and picks the package by the file extension.

```go
import (
	agentlsp "github.com/hakastein/agent-lsp"
	"github.com/hakastein/agent-lsp/golang"
)

ix, err := golang.Open(root, nil) // root holds go.mod or go.work; php.Open(root, php.Options{}, logf) takes composer.json or .git
if err != nil {
	return err
}
defer ix.Close()

pos := agentlsp.Position{File: "/abs/path/cart/cart.go", Line: 12, Column: 9}
decls, err := ix.Definition(pos)          // []agentlsp.Declaration
syms, err := ix.Symbols("cart.Cart.Add")  // []agentlsp.Symbol
refs, err := ix.References(pos)           // refs.Uses, refs.Implementations
ren, err := ix.Rename(pos, "Put", agentlsp.RenameOptions{}) // ren.Edits, ren.Sums, ren.Dynamic
```

| Method | Answer |
|---|---|
| `Definition(Position)` | the declarations of the symbol at the position |
| `References(Position)` | its uses and implementations, in separate lists |
| `Rename(Position, name, RenameOptions)` | the edits of every file, their content SHA-256 sums and unresolved member accesses; writes nothing |
| `Symbols(name)` | the declarations with that qualified name |
| `Outline(file)` | the symbols of a file |
| `Origin(path)` | the `Origin` of the file at the absolute path; the file need not exist |

- A `Declaration` is the location of the name, the `Range` of the whole declaration without its doc comment (to print
  its source), the `Signature` (the text without the body: the header of a function,
  `type T struct` of a struct or interface type, the first line of other declarations), the `Doc` comment as it
  stands in the file, comment markers included (its lines come right before `Range.Line`), and the `Origin`:
  `""` for the root, `"std"` for the standard library (the stubs in PHP), `"module"` for a dependency outside the root, `"vendor"` for
  a vendor directory of the root. A question on a declaration answers that declaration.
- A `Symbol` is a declaration with its `Name`, `Kind` and `Container` (the type of a method, a field or a property;
  `""` at the top level). The kinds are constants shared by the languages: `agentlsp.KindFunc`, `KindMethod`,
  `KindType`, `KindField`, `KindVar`, `KindConst`, `KindClass`, `KindInterface`, `KindTrait`, `KindEnum`,
  `KindClassConst`, `KindProperty`; a kind prints as `func`, `method`, `type`, `field`, `var`, `const`, `class`,
  `interface`, `trait`, `enum`, `classconst`, `property`.
- The name for `Symbols` is qualified with dots: `Func`, `Type.Method`, `pkg.Func`, `pkg.Type.Method`; the package
  is its name or its path. A bare name matches the last segment of every qualified name. In PHP the segments are
  joined with `\` and `::`: `Cart::add`, `Shop\Cart`, `\Shop\Cart::add`.

- A position is an absolute path, a 1-based line and a 1-based column in bytes. Locations in answers use the same
  units, with an exclusive end.
- A path of a file of the root, in a position and in an answer, starts with the root as `Open` got it, made absolute
  but with symlinks not resolved: a root opened through a symlink is walked through it and answers with paths through
  it. Files outside the root (the standard library, dependencies) have the paths the language tools report.
- A position that is not a place in a file of the root (a relative path, a file outside the root or one that does
  not exist, a line or a column outside the file) is an error that repeats the position and names the problem. A
  place in a file of the root where no symbol is, such as whitespace or a comment, gives an empty answer and no
  error. The file is read as it is on disk; a column may stand right after the last byte of its line, and the line
  break (`\n` or `\r\n`) is not a column.
- An operation a language does not implement fails with an error that `errors.Is(err, agentlsp.ErrNotSupported)`.
- `Open` takes an optional func for diagnostic lines (skipped files, syntax errors, whether the index was built or
  reused); they are not a contract. `Close` may be called again; the second call does nothing.

## Go

Package `golang` answers about the Go code of a root: a directory with `go.mod` or `go.work`. It calls a fork of the
internal packages of gopls directly, with no LSP server ([`internal/gopls/FORK.md`](internal/gopls/FORK.md)).

- A module the `go.work` of the root uses is a part of the root also when its directory is outside the root
  (`use ../lib`): a position in its files is a question, `Outline` and `Rename` work on them, and its declarations
  have the `Origin` of the root. A directory a `replace` names stays a dependency (`module`).
- `Index.Origin(path)` is the `Origin` of the file at the absolute path by the rule of the `Origin` of a declaration,
  for the locations of `References` and `Rename` too. The file need not exist.
- The packages of the root are loaded for each of `linux`, `darwin` and `windows`, whatever `GOOS` the environment
  sets (`GOARCH` is the one of the environment), so a file built for one of them only, such as `x_windows.go`, is
  answered about. A `.go` file none of them builds (another `GOOS`, a build tag) is an error of `Definition`,
  `References` and `Rename`.
- `Definition` resolves by types, also into the standard library and dependencies; locals, parameters, fields,
  interface methods and labels are declarations too. It answers as the first of the three platforms that builds
  the file.
- `Symbols` searches the packages of the root for all three platforms, test files included; dependencies are not
  searched. It gives all six kinds.
- `Outline` lists the declarations of a file in order: functions, methods, types, the fields of struct types and the
  methods of interface types, top-level variables and constants. It reads the syntax of the file only; a file with
  syntax errors gives what the parser recovers, and a declaration the file cuts short ends at the end of the file.
- `References` gives the uses of the symbol in the packages of the root and, in `Implementations`, the types and
  methods that implement an interface type or a method of one; for a concrete type or method that list is empty. The
  declaration itself is not a use, and a question on a use and on the declaration gets the same answer. The answers
  of the three platforms are joined: a platform that builds the file of the question is asked there, another one at
  its own declaration of the symbol, matched by the package, the type it is declared in (for a method or a field) and
  the name; a place more than one of them sees is in the answer once. Locations come in the order of files, lines
  and columns.
- A symbol declared for each platform apart (`f` in `f_unix.go` and in `f_windows.go`, a method or a field of such a
  type) is one symbol: a question on any of its declarations finds the uses of all of them, and `Rename` renames all
  of them. A field or method of a type without a name at the package level (`var cfg struct{ n int }` in `x_unix.go`
  and in `x_windows.go`) is found this way only from a file every platform builds.
- `Rename` gives the edits that rename the symbol in the packages of the root for all three platforms, joined as
  `References` joins its answers: an edit more than one platform makes is in the answer once. Edits come in the order
  of files, lines and columns and include the name in doc comments. `Sums` holds, by `Edit.File`, the SHA-256 of the
  snapshot content each edited file had when its edits were computed (`nil` when `Edits` is empty); every edit of a
  file is computed from that content. Renaming a method of an interface renames the
  methods of the types the code converts to the interface, as gopls does; a type that implements the interface and is
  never converted to it keeps its method. Go resolves every place, so `Dynamic` is always empty and
  `RenameOptions.Dynamic` has no effect. `Rename` writes nothing.
- `Rename` refuses with an error that names the place: a new name that conflicts with another symbol (the places
  gopls reports, with full paths), a file read with different content by two platforms (`changed while the platforms
  read it`, naming the file), a symbol declared outside the root (`std`, `module`, `vendor`; the place of the
  declaration), a method of a type the code converts to the interface whose method is renamed, declared in a package
  that does not import the package of the interface (`time.Time` converted to an interface of the root, a type of the
  root converted to it only in a third package; the place of the method), a field or
  method of a type without a name at the package level asked from a file not every platform builds (the place of the
  question), a method `fmt` finds through `any` — `String() string`, `Error() string`, `Format(fmt.State, rune)` of a
  concrete type, renamed alone or with an interface method (the place of the method): the type would print otherwise
  and `go vet` would fail on the verbs it served; the old name used in `.go` files of the root none of the three
  platforms builds — another `GOOS` or `GOARCH` (`x_plan9.go`), a build tag (`//go:build integration`), a
  `//go:build ignore` program, a directory none of whose files the platforms build — as gopls does not see them and
  they would keep it (each such file with the place of its first use, `path:line:column`). A use there is an
  identifier, not a word of a comment or a string, in a file that can name the symbol: a file of its package (same
  directory and `package` name) or a file that imports the package, where a symbol at the package level counts only as
  `import.Name`, and a field or method counts as any identifier of its name, a field of another type too (renaming
  `Package.Name` in `golang.org/x/tools` is refused for `decl.Name.Name` in a `//go:build ignore` program). Files are
  those `./...` of each module of the root finds (no `testdata`, `vendor`, directories starting with `.` or `_`, nested
  modules); a `package main` generator with a symbol of its own name does not stop the renaming. A field or method
  named through a value in a file that does not import its package is not found.
  Renaming a package, at its `package` clause or at an import name, fails with `agentlsp.ErrNotSupported`.
- A process has one Go index open at a time: `Open` fails until the open one is closed.

### The cache

- What gopls computes (export data, indexes of symbols, references and method sets) and the packages `go list`
  reports for the root live in one SQLite file under the user's cache directory: `agent-lsp/cache.sqlite`. Every
  call is a new process, so a call reuses what an earlier one computed.
- The packages of the root are listed again only when `go.mod`, `go.sum`, `go.work`, the set of `.go` files, or the
  package name, imports or build constraints of a file change, or the toolchain, `GOARCH`, build flags or
  the settings of `go env -w` differ; each platform has a load of its own. An edit of a function body is seen by the
  next call without listing again.
- Keys hold the schema, the fork and the Go version the binary is built with: entries of another build are not read.
- Two worktrees of one module share the entries of the standard library and the module cache; each computes the
  packages of its own files once, since gopls keys and export data hold file paths.
- An entry not used for 14 days is deleted along the way. A cache file that is not an SQLite database, or whose
  damage shows when it is opened (making its tables, sweeping them), is removed and made again empty, and the call
  goes on: what the file held is computed again. A damaged file that cannot be removed fails `Open` with an error
  that names it. Damage found later, by a load of packages (also the one of `Open`) or by `Close` writing the gopls
  cache, is an SQLite error of that call with the path of the file (a failed read of the gopls cache is a miss);
  nothing repairs it: remove the file, and the next call indexes again. SQLite keeps the file whole when a process
  dies (WAL, a transaction per write), so damage comes from outside.
- Processes open and make the cache file one at a time, under the lock of `agent-lsp/cache.sqlite.lock` next to
  it: calls that start at once on a missing or damaged file all succeed.
- The diagnostic lines say whether the packages were loaded or reused and how many cache entries were reused,
  missed and written.

Timings of a new process (`Open`, one call, `Close`), wall clock, 16 cores, Linux, a warm Go build cache, other
processes keeping the load average at 8–11, on `golang.org/x/tools` v0.47.0. In the module `golang.org/x/tools`
`Definition` is asked at the call of `goListDriver` in `go/packages/packages.go`, `References` at the declaration of
`Load` there (146 uses); in the module `golang.org/x/tools/gopls` both are asked at the call of
`NarrowestPackageForFile` in `internal/golang/definition.go` (32 uses).

| Call | `x/tools` `Definition` | `x/tools` `References` | `x/tools/gopls` `Definition` | `x/tools/gopls` `References` |
|---|---|---|---|---|
| first call, empty cache | 0.77 s | 1.37 s | 1.17 s | 1.80 s |
| next call | 0.10–0.13 s | 0.21–0.22 s | 0.28–0.34 s | 0.48–0.50 s |
| after an edit outside the imports | 0.13 s | 0.36 s | 0.28 s | 0.64 s |
| after an edit of the imports | 0.51 s | 0.74 s | 0.77 s | 1.03 s |
| first call in a second worktree | 0.59 s | 0.85 s | 1.10 s | 1.32 s |
| next call in the second worktree | 0.10 s | 0.29 s | 0.32 s | 0.57 s |

`References` of the interface type `ssa.Value` of `golang.org/x/tools` (292 uses, 33 implementations): 3.3 s on the
first call, 0.49–0.74 s on the next ones. With two worktrees of the gopls module the cache file is 13 MB after the
`Definition` calls above and 37 MB after the `References` calls.

`Rename` in the module `golang.org/x/tools`, same machine, load average 8–10, a new process each time:

| Rename | Edits | First call, empty cache | Next call: process (`Rename` alone) |
|---|---|---|---|
| `Load` in `go/packages/packages.go` | refused: four `//go:build ignore` programs call `packages.Load` | 1.09 s | 0.12–0.13 s (0.03–0.04 s) |
| `getFileID` of `internal/robustio`, declared in `robustio_posix.go` and `robustio_windows.go` | refused: `robustio_plan9.go` declares it too | 0.78 s | 0.11–0.12 s (0.03–0.04 s) |
| the interface method `ssa.Member.Name` and the methods of the types converted to it | 99 in 25 files | 1.49 s | 0.39–0.40 s (0.27–0.30 s) |
| the interface method `ssa.Member.Token` and its 4 implementations | 5 in 1 file | 1.48 s | 0.34–0.40 s (0.25–0.30 s) |

With the edits of both renamings made, the module builds and passes `go vet ./...` for linux, darwin and windows.

## PHP

Package `php` answers about the `.php` files of a root: a directory with `composer.json` or `.git` (a checkout or a
worktree). Finding the root of a file — the nearest `composer.json` above it, without one the top of the git checkout —
is left to the program, as the module root of Go is. `Open` checks `composer.json` or `.git` in `root` itself, and
looks above the resolved path of `root` only to find its enclosing git repository (`.git`) and read `.gitignore` files
from the repository top down to `root`.

- `Definition`, `Symbols` and `Outline` know classes, interfaces, traits, enums, functions, constants (`const` and
  `define('NAME', …)` with a string literal), methods, properties (also promoted constructor parameters) and class
  constants (also enum cases): kinds `class`, `interface`, `trait`, `enum`, `func`, `const`, `method`, `property`,
  `classconst`. The container of a member is its class without the namespace; a property is named without `$`.
- A name of a class, a function or a constant resolves by the namespace and the `use` statements of its file, as in
  PHP: in `new`, `extends`, `implements`, trait `use`, `instanceof`, `catch`, static calls, class constants and
  `::class`, types of parameters, returns, properties and class constants (also unions, intersections and DNF types),
  attributes, function calls, constants, and the names of `use` statements. An unqualified function or constant in a
  namespace that no `use function` or `use const` imports falls back to the global one: `strlen()` in `namespace Shop`
  is `Shop\strlen` when that is declared, `strlen` otherwise.
- Declarations come from the root, its vendor directories and the stubs of the standard library (below); `Origin` is
  `""`, `"vendor"` (for files under a vendor directory of the root) or `"std"`. When `Options.Vendor` is `nil`, the
  vendor directories of the root are its Composer dependency directory (`vendor/` or `config.vendor-dir` in
  `composer.json`) and every walked directory under the root that contains a regular `composer/installed.json` file; a
  `vendor` path segment means nothing on its own. A non-nil `Options.Vendor` replaces the discovered directories (an
  empty slice disables vendor directories; an absolute path, `.`, or a path escaping the root fails `Open`).
- When a class-like has several declarations under the root (for example, a real class and a test double), resolution
  and `Definition` follow the root's loading rules, read at `Open` from `composer.json` (`autoload`: `psr-4`, `psr-0`,
  `classmap`, `files`, `exclude-from-classmap`, merged across root `autoload`/`autoload-dev` and vendor packages and
  applied to `psr-4`/`psr-0` only when `config.classmap-authoritative` is `true`; `autoload-dev`),
  `<vendor>/composer/installed.json` of each vendor directory, the first PHPUnit configuration found in the root
  (`phpunit.xml`, `phpunit.dist.xml`, `phpunit.xml.dist`: `<testsuite>` `<directory>` matching its `prefix`/`suffix`,
  default `suffix="Test.php"`, and `<file>` minus `<exclude>`), and explicit `Options.Autoload` and `Options.Tests`
  (added on top of discovered rules; explicit paths take precedence by longest match, and the same path in both fails
  `Open`). Non-test code sees only non-test declarations, preferring those loaded by Composer or `Options.Autoload`;
  test code sees all declarations of the key, filtering member lookups to those that have the member; a key with a
  single declaration is always visible. A declaration holds its range from its first attribute, modifier or keyword, its
  signature (the text up to the body of a class-like or a function, the whole text of a method without a body, the first
  line of a constant or property) and its doc comment `/** … */` when it ends right before the declaration.
- `References` lists in `Uses` every place under the root, `vendor/` included, that names the symbol: the names
  above (also through the fallback; `extends`, `implements` and trait `use` among them), the accesses to members that
  resolve to it (including `method_exists`/`property_exists` and trait aliases), and the callback arguments that
  resolve to it. For a class-like, `Implementations` holds the class-likes of the root (`vendor/` included) that
  extend, implement or use it, also through others; for a member, the concrete (non-abstract) members of the same kind
  and name through which those class-likes implement or override it (declared directly, brought in from traits or
  inherited from a parent class). Places that cannot be resolved are not returned.
- `Symbols` takes a bare name (`Cart`, `add`), a name in its class (`Cart::add`), a name in its namespace
  (`Shop\Cart`, `Shop\Cart::add`), or a name with a leading `\` (`\Cart`, `\Shop\Cart`, `\Shop\Cart::add`), which
  matches only declarations with that full qualified name from the root; without a leading `\`, a name matches the end
  of a qualified name at a `\` or `::` boundary. Names compare as PHP compares them: ASCII case-insensitively (`A–Z`
  only) but for constants and properties. It searches the root, `vendor/` and the stubs (Go searches the code of the
  root only); the declarations of the root come first, then those of `vendor/`, then those of the stubs.
- `Outline` lists the declarations of a file of the root in the order of their ranges.
- `Index.Origin(path)` is the `Origin` of the file at the absolute path by the rule of the `Origin` of a declaration
  (`"module"` for a path outside the root and the stubs), for the locations of `References` too. The file need not exist.
- `Rename` returns the edits that rename a named symbol (class, interface, trait, enum, function, constant, method,
  property, class constant or enum case) across every resolved place under the root, narrowed to the replaced name (the
  final segment of qualified names, `use`, `define`, callbacks and known string-name calls: `defined`, `constant`,
  `class_exists`, `interface_exists`, `trait_exists`, `enum_exists`, `function_exists`, `is_a`, `is_subclass_of`,
  `method_exists`, `property_exists`, `class_alias`, `get_parent_class`, `get_class_methods`, `get_class_vars`,
  `class_implements`, `class_parents`, `class_uses`); places reached through an explicit `use ... as` alias keep the
  alias and only the `use` target is edited. Non-private methods, properties and class constants are renamed across
  their override/implementation hierarchy; private members stay local to their declaring class-like. Promoted
  constructor parameters also rename their parameter variable inside the constructor body and matching named arguments
  on resolved constructor calls and attributes (`#[Attr(…)]`). Trait aliases (`foo as bar`) rename `foo` in the
  adaptation without touching `bar`, while renaming on `bar` or a call through `bar` renames the alias. For a class-like
  member, `Dynamic` lists direct member accesses in root code with the same kind and name (ASCII case-insensitively for
  methods, case-sensitively for properties and class constants) that resolve to no symbol (unknown receiver, supertype
  without the member, `__call`, undeclared class; for private members, only inside the declaring class-like, traits it
  uses, classes using its trait, or closures with unknown class scope). Callbacks, string-name calls, PHPDoc, trait
  adaptations and vendor code are not included. With `RenameOptions.Dynamic`, `Edits` rename the places of `Dynamic`
  too; name conflicts at unknown receivers cannot be checked. `Sums` holds, by `Edit.File`, the SHA-256 of each edited
  file's content at `Open` (`nil` when `Edits` is empty; files of renamed `Dynamic` accesses enter `Sums` only with
  `RenameOptions.Dynamic`); every edit of a file is computed from that content. `Rename` runs all index reads in one
  read-only transaction and verifies that each edited file's root-map row in that transaction still matches the hash
  recorded at `Open`, and checks fresh disk reads (variables, parameters, promoted parameters) against that same hash.
  `Rename` writes nothing; edits and `Dynamic` come in file, line and column order without duplicates. It refuses
  declarations or uses in vendor code, in the PHP stubs or outside the root (naming the origin in the error), magic
  methods (`__*`), invalid or reserved names (for functions: keywords other than `readonly`, `assert` in any namespace,
  and `__autoload` in the global namespace), renaming a function to `readonly` when it has a bare `use function` import
  (including a single-segment group `use` item) or, for a namespaced function, an unqualified call, class imports that
  serve as a namespace prefix of a qualified name, `$this`, superglobals, `$http_response_header` (as source or target),
  variables or parameters named in a `compact()` literal, dynamic scopes, files changed since `Open` on disk or in the
  shared cache (`file changed since Open`, naming the file), members whose family or conflict check hits a class-like
  with several declarations of differing hierarchy (naming every declaration location), and name conflicts, each with
  the location; renaming a namespace fails with `agentlsp.ErrNotSupported`.

An access to a member — `->add()`, `?->add()`, `->items`, `?->items`, `::create()`, `::$count`, `::TAX` — resolves
through its receiver:

- `new Cart()` and a class name before `::`; `self` names the class-like of the access's class scope, `parent` its
  parent (with late static binding of `static` return types to the access's `static` class), and `static` the class of
  the bound `$this` or, when `$this` is unbound, the class scope. A named function (`function f() {}`) has no class
  scope wherever it is declared, while closures, arrow functions and classes declared inside it keep their own. `$this`
  in a method or property hook names the class-like of its class scope. In a closure or arrow function, both `$this` and
  the class scope are inherited from the enclosing scope unless visibly rebound (including closures stored in variables,
  passed to unresolved callees, or wrapped in `Closure::fromCallable`; a `static` closure has no `$this` while keeping
  the class scope). Visible rebindings are `Closure::bind(lit, ...)`, `lit->bindTo(...)`, and `lit->call(...)` (also
  `?->`, with positional or named arguments) on a closure/arrow-function literal or on a variable whose only write in
  the body is that literal (with no `&`, `global`, `static`, `use (&...)`, by-reference call argument, or dynamic scope;
  any other read of the variable, including in an arrow function, unions the rebindings with the enclosing scope;
  rebinding the result of a rebinding, rebinding a variable captured via `use` or an arrow function, argument unpacking
  `...$a`, or an unprovable variable leaves `$this` and the scope unknown). In a rebinding, `$this` is `newThis` (`null`
  or a `static` closure has no `$this`) and the class scope is `newScope` (`X::class`, a class-name string, or the
  declared class of the object, subclasses not considered; omitted or `'static'` keeps the enclosing scope; `null`
  removes the class scope; `call` uses the declared class of `newThis`). A closure passed to a parameter declaring
  `@param-closure-this` takes `$this` and `static` from that tag while its class scope (`self`, `parent`, and `private`
  visibility) is unknown. A closure or arrow-function literal is itself a receiver of class `Closure`, so `->call` and
  `->bindTo` resolve to `Closure` methods. `clone $c` takes the receiver of `$c`; an anonymous class and a dynamic class
  or member name (`$x->$m()`, `Foo::$m()`, `Foo::{$n}`) give nothing.
- A function call (`helper()->add()`): takes the return type of the function (with namespace fallback).
- A chain: `->add()` and `::create()` take the return type of the method, `->items` and `::$count` the type of the
  property, `::CASE` the type of the class constant or enum case (enums implicitly implement `UnitEnum` /
  `BackedEnum`, so `Suit::from()` resolves through the stubs).
- A variable inside a function, method or closure body where every write to it in that body gives the same receiver,
  the first write comes before the access and nothing can bind the variable to another value. A write is an assignment
  of an expression with a receiver, or of any expression right after `/** @var Cart $cart */`, or a by-value typed
  parameter (also typed by compatible `@param`); a write that reads its own variable (`$q = $q->where()`) gives
  nothing. Inside a `catch (A|B $e) { ... }` block, `$e` has that `catch`'s types for the block unless overwritten
  inside it. An inline `/** @var Cart $z */` before any statement in a block gives `$z` that type in the block until a
  later write (before `foreach (... as $z)` by value, it takes effect after that statement's write to `$z`). `catch`
  and inline `@var` bindings do not apply to a variable bound by reference anywhere in the scope (`&`, `global`,
  `static`, `use (&...)`, `foreach (... as &...)`, `&$param`). An arrow function sees the variables of its parent; a
  closure sees those it imports with `use` by value. Such a variable is known when, following the chain of arrow
  functions and `use` captures outward, it comes from a function, method or closure body where it is known; a chain
  that reaches the top level of the file or a class-like body gives an unknown variable.
- A variable at the top level of a file or in a class-like body outside a method, function or closure (such as a
  property hook or promoted property hook) is never known, also inside an arrow function or a closure that takes it
  from there; a class-like body (from `{` to `}`, including an anonymous class) does not see or spoil variables of an
  enclosing function or method, while arguments of `new class($x)` stay in the enclosing scope. A superglobal
  (`$GLOBALS`, `$_SERVER`, `$_GET`, `$_POST`, `$_FILES`, `$_COOKIE`, `$_SESSION`, `$_REQUEST`, `$_ENV`,
  case-sensitive) is never known in any scope.
- Any other write makes the variable unknown: an assignment of an expression without a receiver, a compound
  assignment, `++`/`--`, an untyped or by-reference (`Cart &$x`) parameter, `foreach` (also by reference), `list(...)`
  and `[...]` destructuring (also with keys), `global`, `static`, `unset`, a reference (`$y = &$x`, `use (&$x)`).
- Passing a plain variable `$x` (not `...$x`, `$x->p`, `$x[0]`) as a call argument attaches a guard checked at query
  time against the callee's declarations (root, `vendor/` and stubs): `$x` keeps its type only if the callee resolves
  (or is a declared class with no `__construct`) and the matching parameter (including `&...$a`) is not by-reference;
  an unresolved callee (`$f($x)`, `__call`, undeclared function) or a by-reference parameter makes `$x` unknown (typed
  parameters included). A method call on the variable itself and passing it inside an array literal without `&`
  (`[$x, 'm']`) do not.
- Every variable of the body is unknown when the body has `$$name` or `${...}` (also in `global $$name`), `extract`,
  `eval`, `include`, `include_once`, `require`, `require_once`, or `parse_str` or `mb_parse_str` with one argument.
- A type is the classes of the native type (`?Cart`, unions, intersections, DNF) and of PHPDoc (`@return`, `@var`,
  `@param`): PHPDoc classes are used when every union branch of PHPDoc is compatible with at least one branch of the
  native type (untyped, `mixed` or `object` accepts any class; a native class `X` accepts `X` and its subtypes; an
  intersection `A&B` requires a subtype of every member; `iterable` accepts `Traversable` subtypes; `callable` accepts
  `\Closure` and classes with `__invoke`; `static`/`$this`/`self` require a compatible native type), and the native
  type otherwise; hierarchy compatibility is checked at query time. A generic
  class in PHPDoc counts without its parameters; arrays and scalars are no classes, except that the eight PHPDoc
  pseudo-types (`integer`, `boolean`, `double`, `number`, `numeric`, `scalar`, `resource`, `noreturn`,
  case-insensitively) resolve to a class-like when imported by `use` or when `<namespace>\<name>` is declared in a
  namespace (matching PHPStan). `static` and `$this` are the class
  of the receiver (or the enclosing class for `parent::`); `self` in a trait is the class-like that uses the trait.
- The member is looked up as PHP does: in the class-like, then in its traits (honoring `insteadof` and `as`), its
  parents and its interfaces. For `->`/`?->` accesses inside an ancestor class that declares a private method or
  property with that name, PHP binds directly to that ancestor's private member (`::` accesses look up on the receiver
  class first). A private member resolves only from the scope of its declaring class-like (for a trait, also from the
  class using the trait), otherwise lookup skips it and continues; a PHPDoc reference `Foo::m()` names own and trait
  private members of `Foo` from any scope. Inside a closure whose runtime class scope is unknown or ambiguous — passed
  to a callee parameter declaring `@param-closure-this`, with an unresolved scope argument, with argument unpacking,
  rebinding of a rebinding result or captured variable, or an unprovable variable on a visible rebinding, or with
  multiple class scopes — a private member does not resolve on any receiver. Concrete declarations take precedence over
  abstract ones (an abstract trait method does not hide an inherited concrete method, and a class's own abstract method
  is not hidden by an interface method). When the receiver's class equals the access's class scope and the access's file
  declares that key, lookup reads that file's declaration (unless the file itself declares differing hierarchies);
  parent and trait lookups stay by key. For any other receiver, when a key has several declarations across the root,
  `vendor/` and stubs whose return/member types or hierarchies differ, the receiver is unknown; identical declarations
  resolve as one. The lookup runs at the question over the declarations of the root, `vendor/` and the stubs, so an edit
  of a parent changes the answer without parsing its subclasses.
- String literals are resolved only as callbacks or in `method_exists`/`property_exists`:
  - an argument of a call whose resolved parameter accepts a callable of that form (string or array) without accepting
    plain `string` (for strings) or `array`/`iterable` (for arrays) outside `callable` (native `callable`, `?callable`,
    variadic `callable ...$cbs`, or PHPDoc `@param` `callable`, `callable(…): …`, `callable-string`; `\Closure` is not
    counted), matched by position (before any `...$args`) or case-sensitive argument name: `'func'` (function),
    `'Foo::m'` and `['Foo', 'm']` (class and method), `[Foo::class, 'm']` and `[$obj, 'm']` (method). String names
    ignore `namespace` and `use` (leading `\` is stripped); `Foo::class` resolves by `use`.
  - unqualified or global `method_exists(X, 'm')` and `property_exists(X, 'p')`, where `X` is an expression,
    `Foo::class` or a class-name string. `method_exists` on an object expression matches any method of the class
    regardless of visibility, including inherited private methods and private methods of traits used by ancestors;
    `method_exists` and `property_exists` on `Foo::class` or a class-name string match own and trait private members
    regardless of caller scope, never inherited private members. `property_exists` on an object expression also
    matches an inherited private property from inside the class that declares it.
- Not followed: `foreach` and array element types, `@property`, `@method`, `@mixin`, `@template`, narrowing by
  `instanceof`, `self`/`static` in PHPDoc or parameter types of a rebound closure, `instanceof self`, `$x::bind(...)`
  with a class in a variable, `new Cart()` as a use of `Cart::__construct`, and strings outside callbacks.

These rules are recorded in [ADR 0001](docs/adr/0001-workspace-index-on-disk.md) (in Russian).

### The index

- The facts of a file — its declarations and the places that name them — depend on its content only. They live in
  the cache database of the user, `agent-lsp/cache.sqlite` under `os.UserCacheDir()`, the file the Go cache is in,
  keyed by the sha256 of the content and by the build: the rules of the package and the PHP parser the binary is
  linked with. Facts of another build are not read.
- A root keeps only its map «path → content hash», with the size and modification time each file was hashed at.
  `Open` walks the root: a file whose size and time are the same is not read; a changed one is hashed again; a
  content whose facts the cache holds is not parsed. An edit is seen by the next call, which parses only the edited
  file. A second worktree or copy of a project reads and hashes its files but parses none that the first had.
- Answers come from the files as they were at `Open`.
- Entries not used for 14 days are deleted along the way; damage of the cache file is handled as for Go (above).
- The walk applies rules in order: git ignore rules, PHP's default rule for the Composer dependency directory, and
  extra `Options.Ignore` lines passed to `Open` (gitignore syntax relative to the root; `nil` adds none). Explicit
  `Options.Vendor` and `composer/installed.json` do not change the walk.
  - For a root inside a git repository — nearest `.git` upward from the resolved (canonical) path of `root`, matching
    git's own check (a `.git` directory with `HEAD`, `objects/` and `refs/` or `reftable/`, or a `.git` file whose
    `gitdir:` points to a valid git directory; a broken `.git` file encountered upward fails `Open` with its path) —
    git rules come from `core.excludesFile` (repository config, `~/.gitconfig`, `$XDG_CONFIG_HOME/git/config` or
    `~/.config/git/config`, defaulting to `$XDG_CONFIG_HOME/git/ignore` or `~/.config/git/ignore`),
    `<commondir>/info/exclude`, and `.gitignore` files from the repository top down to each walked directory (including
    levels above the root). A `.gitignore` that is itself a symlink is not read. If the root lies inside a directory
    ignored by the enclosing repository, git rules of that repository do not apply (and `Open` logs a diagnostic line);
    a root outside any git repository likewise has no git rules.
  - The Composer dependency directory of the root (`vendor/`, or a relative `config.vendor-dir` from `composer.json`)
    is walked by default even when excluded by git rules; git ignore rules and nested `.git` skipping do not apply
    inside it. Extra `Options.Ignore` rules passed to `Open` apply last and work inside the dependency directory too (for
    example, `/vendor/` or `/vendor/acme/big/` excludes dependencies, including symlinked vendor directories and
    Composer path repositories, and `!` re-includes a git-ignored directory).
  - `.git` entries are never read or walked. Any subdirectory under the root (outside the Composer dependency
    directory) that is a git repository of its own (a valid `.git` directory or a `.git` file whose `gitdir:` points
    to a valid git directory — an empty `.git` directory or a broken `.git` file does not stop the walk) is skipped and
    reported in diagnostics.
- Symbolic links to files and directories are followed, also outside the root; a file is named by its path through
  the link, and ignore rules apply to that path. For git rules a symlink to a directory is a file (`x/` does not
  exclude it, `x` does); for PHP's Composer vendor-dir rule and caller `ignore` rules it is a directory (`x/` matches
  it). A symlink target directory outside the root does not contribute its own `.gitignore`, and a directory already on
  the path from the root is not walked again. Only regular files are read.
- Skipped on purpose, and only these: ignored entries, `.git` entries, nested repositories, entries that are not
  regular files (named pipes, sockets, devices), directories already on the path from the root, and broken symlinks
  whose name does not end in `.php` (or that are ignored). A symlink is broken only when its target is missing or its
  chain of links never ends. Any other entry or rule file that cannot be read makes `Open` fail with the path and the
  error: a directory that cannot be listed, an entry that cannot be stat-ed (also a symlink whose target path runs
  through a regular file or a directory without permission), an unreadable `.gitignore`, git config, `info/exclude`,
  `commondir` or invalid `composer.json`, a `.php` file that cannot be opened or read, or a non-ignored broken `.php`
  symlink.
- The diagnostic lines say how many files of the stubs and of the root there are and how many were parsed.

### The stubs

The declarations of the standard library and the extensions of PHP are the JetBrains
[phpstorm-stubs](https://github.com/JetBrains/phpstorm-stubs) (Apache-2.0), embedded in the binary from `php/stubs`;
[`php/stubs/STUBS.md`](php/stubs/STUBS.md) records their version and how to update them. They add about 8.8 MB to a
program. They are parsed once for a cache, named by the hash of their content. A file of the stubs that an answer
points to is written on first need to `agent-lsp/php-stubs/<hash>/` under the user's cache directory, so that the
place can be opened; these files take up to about 8.6 MB for a version of the stubs.

Timings of `Open` and `Definition` as new processes, 16 cores, Linux, on `laravel/laravel` with its `vendor/`
directory (8215 `.php` files), median of three runs:

| Call | Time |
|---|---|
| first call, empty cache (the stubs and every file parsed) | 2.6 s |
| next call | 0.10 s |
| after an edit of one file (that file parsed) | 0.12 s |
| first call in a second worktree (every file hashed, none parsed) | 0.74 s |
| next call in the second worktree | 0.10 s |

The cache file grows to about 61 MB with `laravel/laravel`, its `vendor/` directory and the stubs, and by about 5 MB
with each next root of the same files, such as a worktree; most of it is declarations with their doc comments.

### Replaced forks

PHP uses two forks that `go.mod` puts in place with `replace`. Go applies `replace` only in the main module, so a
program that imports agent-lsp copies both `replace` lines into its own `go.mod`:

```
replace (
	github.com/VKCOM/php-parser => github.com/hakastein/php-parser v0.8.3-0.20261208195825-03ca2540d6e8
	github.com/go-git/go-git/v6 => github.com/hakastein/go-git/v6 v6.0.0-20261204120950-4eab87ae5321
)
```

- **PHP parser** (`github.com/VKCOM/php-parser`): beyond upstream, the fork's `php8` grammar parses a class named
  `Enum`, strings with the `b` prefix, DNF types (`(A&B)|null`), dynamic class constant fetch (`Foo::{$name}`), typed
  class constants, property hooks (including with default values and on promoted constructor parameters), asymmetric
  visibility (`private(set)`, `protected(set)`, `public(set)`), `new` without parentheses before `->`, `::` and `[`,
  `readonly` anonymous classes, `function readonly()` declarations and `readonly()` calls, attributes on `const`,
  reserved words as enum `case` names, and `exit`/`die`/`clone` declarations in the stubs; simple string interpolation
  takes a single property or index, leaving a trailing `->x` or `[0]` as literal text. The removed PHP 7 curly-brace
  offset rules (`$a{0}`) are dropped from the grammar (it was already a parse error; only the recovered tree changes).
  Without the `replace` line the program is built with the upstream parser, which loses code that uses this syntax.
- **gitignore matcher** (`github.com/go-git/go-git/v6`): beyond upstream `go-git/v6`, the fork's
  `plumbing/format/gitignore` matches git's directory-first evaluation, exact-path pattern matching, `[!x]` wildmatch
  brackets, and trailing segment alignment after `**` (such as `a/**/*` with `!a/b`). Without the `replace` line the
  program builds with upstream `go-git/v6`, which diverges from git on those patterns.

## Development

Requires Go 1.26 or later. The build does not use CGO; the library builds for Linux, macOS and Windows.

```bash
make go   # gofmt, go vet for linux, darwin and windows, go test
```

## Documentation

- Decisions: [docs/adr/](docs/adr/) (in Russian).
- Glossary: [CONTEXT.md](CONTEXT.md) (in Russian).
- Changes: [CHANGELOG.md](CHANGELOG.md) (in Russian).

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md).

## License

[MIT](LICENSE). The fork of gopls in `internal/gopls` keeps the BSD-3 license of the Go Authors
([`internal/gopls/LICENSE`](internal/gopls/LICENSE)). The phpstorm-stubs in `php/stubs` keep the Apache-2.0 license
of JetBrains ([`php/stubs/LICENSE`](php/stubs/LICENSE)).
