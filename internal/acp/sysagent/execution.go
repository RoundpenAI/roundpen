package sysagent

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"
)

// Docker demultiplexes both streams on one goroutine. Send a bounded rolling
// snapshot, not deltas: missing a frame never corrupts the next preview.
type outputPreview struct {
	tail string
	last time.Time
	emit func(string)
}

func (p *outputPreview) Write(data []byte) (int, error) {
	const limit = 4096
	n := len(data)
	if n > limit {
		data = data[n-limit:]
	}
	p.tail += string(data)
	if len(p.tail) > limit {
		p.tail = p.tail[len(p.tail)-limit:]
	}
	if time.Since(p.last) >= time.Second {
		p.last = time.Now()
		p.emit(strings.ToValidUTF8(p.tail, "�"))
	}
	return n, nil
}

type repeatKey struct{}

var testCommand = regexp.MustCompile("^(go test|cargo test|npm test|pnpm test|pytest|python3 -m pytest|node --test)( [a-zA-Z0-9_./=-]+)*$")

func repeatableTest(ctx context.Context, name string, args json.RawMessage) bool {
	dir, _ := ctx.Value(runShellDirKey{}).(string)
	if name != "Bash" || dir == "" {
		return false
	}
	var in struct {
		Command    string
		Workdir    string
		Background bool `json:"run_in_background"`
	}
	return json.Unmarshal(args, &in) == nil && !in.Background && dir == in.Workdir && testCommand.MatchString(in.Command)
}
func approvedRepeat(ctx context.Context, name string, args json.RawMessage) bool {
	grants, _ := ctx.Value(repeatKey{}).(map[string]bool)
	return name == "Bash" && grants[string(args)]
}
