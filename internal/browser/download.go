package browser

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/mxschmitt/playwright-go"
)

// No site-controlled filenames, signed URLs or file contents in model output.
type DownloadInfo struct {
	ID        string `json:"id"`
	Extension string `json:"extension"`
}
type pendingDownload struct {
	info   DownloadInfo
	source playwright.Download
}

func (e *PlaywrightEngine) noteDownload(d playwright.Download) {
	if e.private.Load() {
		return
	}
	ext := strings.ToLower(filepath.Ext(d.SuggestedFilename()))
	e.mu.Lock()
	defer e.mu.Unlock()
	e.latest = nil
	switch ext {
	case ".pdf", ".csv", ".xlsx", ".txt":
		e.latest = &pendingDownload{DownloadInfo{uuid.NewString(), ext}, d}
	}
}

func validateDownload(ext string, body []byte) bool {
	data := bytes.TrimSpace(body)
	if len(data) == 0 {
		return false
	}
	switch ext {
	case ".pdf":
		return bytes.HasPrefix(data, []byte("%PDF-")) && bytes.HasSuffix(data, []byte("%%EOF"))
	case ".xlsx":
		return bytes.HasPrefix(data, []byte("PK\x03\x04"))
	case ".csv", ".txt":
		data = bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
		return len(data) > 0 && data[0] != '<' && !bytes.Contains(data, []byte{0})
	}
	return false
}

// TakeDownload consumes an exact, approved browser event once. Browser files
// remain in Playwright until the temporary copy or the context is closed.
func (e *PlaywrightEngine) TakeDownload(ctx context.Context, id string) (DownloadInfo, []byte, error) {
	e.mu.Lock()
	item := e.latest
	if e.private.Load() || item == nil || item.info.ID != id || item.source.Page() != e.page {
		e.mu.Unlock()
		return DownloadInfo{}, nil, ErrPageChanged
	}
	e.latest = nil
	e.mu.Unlock()
	if !allowedPage(ctx, item.source.URL()) {
		return DownloadInfo{}, nil, ErrOutsidePolicy
	}
	fail := errors.New("下载未完成、格式不符或文件超过 32 MiB，请核对下载记录")
	dir, err := os.MkdirTemp("", "rp-download-")
	if err != nil {
		return DownloadInfo{}, nil, fail
	}
	path := filepath.Join(dir, "artifact")
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = item.source.Cancel() })
	defer stop()
	if err := item.source.SaveAs(path); err != nil || ctx.Err() != nil {
		return DownloadInfo{}, nil, fail
	}
	stat, err := os.Stat(path)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() > 32<<20 {
		return DownloadInfo{}, nil, fail
	}
	body, err := os.ReadFile(path)
	if err != nil || !validateDownload(item.info.Extension, body) {
		return DownloadInfo{}, nil, fail
	}
	return item.info, body, nil
}
