# Linux

A Linux desktop app is planned and is not in this repository. There is no GTK binary and no `cmd/shiori-gtk` package.

The Go CLI builds on Linux:

```sh
go build -o shiori ./cmd/shiori
go test ./...
```

`shiori daemon` manages a macOS LaunchAgent and reports an error on other operating systems. Day-to-day commands are in the [CLI reference](../docs/cli.md). The [Go migration design](../docs/go-rewrite-design.md) sketches a GTK app; that sketch is not implemented.
