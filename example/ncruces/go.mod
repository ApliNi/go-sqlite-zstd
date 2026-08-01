module github.com/ApliNi/go-sqlite-zstd/example/ncruces

go 1.26.4

require (
	github.com/ApliNi/go-sqlite-zstd v0.0.0
	github.com/ApliNi/go-sqlite-zstd/ncruces v0.0.0
	github.com/ncruces/go-sqlite3 v0.35.2
)

require (
	github.com/klauspost/compress v1.19.1 // indirect
	github.com/ncruces/go-sqlite3-wasm/v3 v3.2.35303 // indirect
	github.com/ncruces/julianday v1.0.0 // indirect
	golang.org/x/sys v0.46.0 // indirect
)

replace github.com/ApliNi/go-sqlite-zstd/ncruces => ../../src/ncruces

replace github.com/ApliNi/go-sqlite-zstd => ../../src
