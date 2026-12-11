# Linux

A Linux desktop app is planned and is not in this repository. There is no GTK binary and no `cmd/shiori-gtk` package.

The Go CLI builds on Linux:

```sh
go build -o shiori ./cmd/shiori
go test ./...
```

`shiori daemon install` creates and starts a systemd user service; use `shiori daemon status`, `start`, `stop`, `restart`, or `uninstall` to manage it. A working `systemd --user` session is required. Webhook secrets can be stored using `secret-tool` and an unlocked Secret Service keyring; see [configuration](../docs/configuration.md#completion-webhooks). Day-to-day commands are in the [CLI reference](../docs/cli.md). The [Go migration design](../docs/go-rewrite-design.md) sketches a GTK app; that sketch is not implemented.
