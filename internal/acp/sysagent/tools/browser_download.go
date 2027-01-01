package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/RoundpenAI/roundpen/internal/browser"
)

func (b *BrowserBinder) downloadTool() Tool {
	return Tool{
		Name: "browser_download", Mutating: true,
		Description: "After explicit confirmation, save one exact downloadId from the latest browser_snapshot (download.id) to a new file in /workspace/outputs. Supports PDF, CSV, XLSX or TXT up to 32 MiB. Verify the contents and account separately. HostCopy requires separate authorization to deliver to NAS.",
		Parameters:  objectSchema(map[string]any{"downloadId": map[string]any{"type": "string"}}, "downloadId"),
		Call: func(ctx context.Context, actor Actor, args json.RawMessage) (string, error) {
			var in struct {
				DownloadID string `json:"downloadId"`
			}
			s := ctx.Value(browserSessionKey{}).(*browser.Session)
			e, ok := s.Engine.(*browser.PlaywrightEngine)
			if !ok || b.Workspace.Files == nil || json.Unmarshal(args, &in) != nil || in.DownloadID == "" {
				return "", errors.New("缺少可用的下载记录")
			}
			id, err := b.Workspace.ensureID(ctx, actor)
			if err != nil {
				return "", err
			}
			info, data, err := e.TakeDownload(ctx, in.DownloadID)
			if err != nil {
				return "", err
			}
			dir := OutputDirectory(ctx)
			if dir == "" {
				dir = "outputs"
			}
			rel := dir + "/browser-" + info.ID + info.Extension
			if err = b.Workspace.Files.WriteFile(ctx, id, rel, bytes.NewReader(data)); err != nil {
				return "", err
			}
			f, err := b.Workspace.Files.ReadFile(ctx, id, rel)
			if err != nil {
				return "", err
			}
			defer f.Close()
			digest := sha256.Sum256(data)
			written, err := io.ReadAll(io.LimitReader(f, int64(len(data))+1))
			if err != nil || len(written) != len(data) || sha256.Sum256(written) != digest {
				return "", errors.New("文件回读校验失败")
			}
			out, _ := json.Marshal(map[string]any{"path": "/workspace/" + rel, "bytes": len(data), "sha256": fmt.Sprintf("%x", digest)})
			return string(out), nil
		},
	}
}
