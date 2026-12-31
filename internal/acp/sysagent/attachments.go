package sysagent

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	acp "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"

	"github.com/RoundpenAI/roundpen/internal/acp/sysagent/tools"
)

// The composer appends a final block of workspace references. Only process
// that exact format on newly submitted messages, never on replayed history,
// project notes, tool output, or a patch under review.
var imageLine = regexp.MustCompile(`^\[Image #([1-4])\] (/workspace/attachments/rp-[0-9a-f]{32}\.(?:png|jpg|gif|webp))$`)

func promptImages(text string) []string {
	at := strings.LastIndex(text, "\n\n[Image #1] ")
	if at < 0 {
		return nil
	}
	lines := strings.SplitN(text[at+2:], "\n", 5)
	if len(lines) > 4 {
		return nil
	}
	var paths []string
	for i, line := range lines {
		match := imageLine.FindStringSubmatch(line)
		if match == nil || int(match[1][0]-'1') != i {
			return nil
		}
		paths = append(paths, match[2])
	}
	return paths
}

// Resolve each attachment through the registered tool and workspace policy.
// Keep only the reference in history. Image bytes belong to this model call.
func (a *Agent) attachImages(ctx context.Context, sid string, messages []chatMessage, start int) error {
	for i := start; i < len(messages); i++ {
		m := &messages[i]
		if m.Role != "user" || m.referenceOnly || len(m.ContentParts) > 0 {
			continue
		}
		for n, path := range promptImages(m.Content) {
			args, _ := json.Marshal(map[string]string{"file_path": path})
			tc := toolCall{ID: "image-" + uuid.NewString(), Type: "function", Function: toolCallFn{Name: "ReadImage", Arguments: string(args)}}
			prep, err := a.prepareToolCall(ctx, sid, tc, messages, 0)
			if err != nil {
				return err
			}
			if prep.ready {
				prep.result, prep.status = a.invokePrepared(ctx, sid, prep)
			}
			summary, mime, b64, ok := tools.StripVisionPayload("ReadImage", prep.result)
			if !ok || prep.status != acp.ToolCallStatusCompleted {
				_ = a.finishToolCall(ctx, sid, tc.ID, acp.ToolCallStatusFailed, "Cannot read attached image.")
				return fmt.Errorf("cannot read attached image #%d, check the workspace file and assistant access", n+1)
			}
			if err := a.finishToolCall(ctx, sid, tc.ID, prep.status, summary); err != nil {
				return err
			}
			if n == 0 {
				m.ContentParts = []contentPart{{Type: "text", Text: m.Content}}
			}
			m.ContentParts = append(m.ContentParts, contentPart{Type: "image_url", ImageURL: &imageURLPart{URL: "data:" + mime + ";base64," + b64}})
		}
	}
	return nil
}
