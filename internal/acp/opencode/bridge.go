package opencode

import (
	"context"
	"io"

	acp "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/RoundpenAI/roundpen/internal/sandbox"
)

// Connect a local stdio MCP client to the host via a second authenticated
// sandbox exec. No listener, API key or host filesystem mount is needed.
// Each endpoint opens its descriptors in the same order, then the relay
// removes both FIFO names. The client receives no inherited Go credentials.
const clientRelay = `
umask 077
mkdir "$1"
trap 'rm -f "$1/req" "$1/res"; rmdir "$1" 2>/dev/null || :' EXIT
mkfifo "$1/req" "$1/res"
exec 3>"$1/req" 4<"$1/res"
cat <&4 3>&- &
pid=$!
cat >&3
kill "$pid" 2>/dev/null || :
`

const hostRelay = `
n=0
while ! test -p "$1/res" || ! test -p "$1/req"; do
  n=$((n+1))
  test "$n" -lt 1200 || exit 1
  sleep 0.1
done
exec 3<"$1/req" 4>"$1/res"
rm -f "$1/req" "$1/res"
cat <&3 4>&- &
pid=$!
cat >&4
kill "$pid" 2>/dev/null || :
`

func relay(script, dir string) []string {
	return []string{"/usr/bin/env", "-i", "PATH=/usr/bin:/bin", "timeout", "2h", "/bin/sh", "-ec", script, "roundpen", dir}
}

func Bridge(ctx context.Context, sb sandbox.Manager, id string, server *mcp.Server) acp.McpServer {
	dir := "/tmp/rp-mcp-" + uuid.NewString()
	cmd := relay(clientRelay, dir)
	ctx, cancel := context.WithCancel(ctx)
	requests, guestOut := io.Pipe()
	guestIn, responses := io.Pipe()
	context.AfterFunc(ctx, func() {
		_ = requests.Close()
		_ = responses.Close()
		_ = guestIn.Close()
		_ = guestOut.Close()
	})
	go func() {
		defer cancel()
		_ = server.Run(ctx, &mcp.IOTransport{Reader: requests, Writer: responses, MaxLineLength: 1 << 20})
	}()
	go func() {
		defer cancel()
		_ = sb.AttachExec(ctx, id, sandbox.AttachExecOpts{Cmd: relay(hostRelay, dir), WorkDir: "/tmp"}, guestIn, guestOut, io.Discard)
	}()
	return acp.McpServer{Stdio: &acp.McpServerStdio{Name: "roundpen", Command: cmd[0], Args: cmd[1:], Env: []acp.EnvVariable{}}}
}
