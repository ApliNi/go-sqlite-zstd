module github.com/ApliNi/go-sqlite-zstd/example/zombiezen

go 1.26.4

require (
	github.com/ApliNi/go-sqlite-zstd v0.0.0
	github.com/ApliNi/go-sqlite-zstd/zombiezen v0.0.0
	zombiezen.com/go/sqlite v1.4.2
)

require (
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/klauspost/compress v1.19.1 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	github.com/ncruces/go-strftime v0.1.9 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	golang.org/x/exp v0.0.0-20250408133849-7e4ce0ab07d0 // indirect
	golang.org/x/sys v0.33.0 // indirect
	modernc.org/libc v1.65.7 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.11.0 // indirect
	modernc.org/sqlite v1.37.1 // indirect
)

replace github.com/ApliNi/go-sqlite-zstd/zombiezen => ../../src/zombiezen

replace github.com/ApliNi/go-sqlite-zstd => ../../src
