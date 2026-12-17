# Connect transport probe

This is the first [migration check](../../docs/multi-machine.md#implementation-phases).
It runs synthetic Connect RPCs with Protobuf StringValue messages. The Go module,
Swift package and XcodeGen project are independent of the shipping clients.
No Shiori daemon, pairing, provider, or existing state directory is involved.

## Go and macOS

Run from this directory with Go 1.27 and Swift 6. The nested module needs its own
test invocation. The macOS runner starts the Go executable and passes one end of
a socketpair as standard input.

```sh
mise exec -- go vet ./...
mise exec -- go test -race ./...
mkdir -p .build
mise exec -- go build -o .build/probe .
swift run --disable-sandbox ConnectProbe "$PWD/.build/probe"
```

Check for five PASS lines. The intentionally wrong pin can produce a TLS
handshake error in the server log. A successful run verifies:

- TLS 1.3, pinned CA SPKI and hostname validation, rejection of a wrong pin and
  a 307 redirect, and server-observed Watch cancellation.
- A same-UID connection to each Unix endpoint. The Go test changes the expected
  UID and checks that the listener closes the real socket before dispatch.
- Separate method registration. The read-only socket permits Echo and both
  notification exceptions. It rejects SetTitle and AddProject. HTTPS rejects
  those local operations, Notify and an unknown method.
- One plaintext HTTP/2 connection per UI descriptor. SwiftNIO adopts the
  connected FD. A unary call completes during Watch, cancellation closes only
  that stream, and another call confirms cancellation with the same request ID.
  Closing the inherited connection must terminate the child and remove its
  temporary directory within five seconds.

## iOS

Generate the project with XcodeGen. Start the HTTPS-only server in one terminal
and keep the printed URL and CA pin together for the test run.

```sh
xcodegen generate
.build/probe -https 127.0.0.1
```

In a second terminal, use the two values printed by the server and an installed
simulator name:

```sh
xcodebuild -project ConnectProbe.xcodeproj -scheme ConnectProbe \
  -destination 'platform=iOS Simulator,name=iPhone 17' \
  -parallel-testing-enabled NO PROBE_ORIGIN="$origin" PROBE_PIN="$pin" test
```

For a physical iPhone, bind the server to the Mac's Tailscale IP instead of
loopback. Select a development team for the standalone app in Xcode and run it
with the arguments `--origin <printed-url> --pin <printed-pin>`. Check the PASS
line on the phone. Stop the server with Ctrl-C to remove its temporary keys.

The test server accepts a fixed, public test bearer string. Only run it on a
trusted test network with synthetic inputs. Run one client at a time and
restart the server after an interrupted test. The probe uses a fresh URLSession
per HTTPS call to force separate trust checks. Production credential handling,
scope enforcement, generated services and connection reuse remain separate work.
