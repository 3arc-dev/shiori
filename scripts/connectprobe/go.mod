module github.com/3arc-dev/shiori/scripts/connectprobe

go 1.27

require (
	connectrpc.com/connect/v2 v2.2.0
	github.com/3arc-dev/shiori v0.0.0
	google.golang.org/protobuf v1.36.11
)

require (
	github.com/coder/websocket v1.8.15 // indirect
	golang.org/x/sys v0.30.0 // indirect
)

replace github.com/3arc-dev/shiori => ../..
