module github.com/hakastein/agent-lsp

go 1.26.0

require (
	github.com/VKCOM/php-parser v0.8.2
	github.com/go-git/go-git/v6 v6.0.0-beta.2
	github.com/stretchr/testify v1.12.1
	golang.org/x/mod v0.42.0
	golang.org/x/sync v0.25.0
	golang.org/x/sys v0.50.0
	golang.org/x/tools v0.52.0
	modernc.org/sqlite v1.61.1
)

require (
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/go-git/gcfg/v2 v2.0.3 // indirect
	github.com/go-git/go-billy/v6 v6.0.0-beta.1 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/ncruces/go-strftime v1.1.0 // indirect
	github.com/pjbgf/sha1cd v0.8.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	go.yaml.in/yaml/v3 v3.0.5 // indirect
	modernc.org/libc v1.79.0 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.12.1 // indirect
)

replace (
	github.com/VKCOM/php-parser => github.com/hakastein/php-parser v0.8.3-0.20261203163711-18a1b3420854
	github.com/go-git/go-git/v6 => github.com/hakastein/go-git/v6 v6.0.0-20261204120950-4eab87ae5321
)
