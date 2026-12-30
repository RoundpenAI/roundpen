package browser

import (
	"os"
	"path/filepath"
	"time"

	"github.com/mxschmitt/playwright-go"
)

// A browserless session can end before Close gets a chance to read its
// cookies. Coalesce bursts of activity and save while the context is live.
func (e *PlaywrightEngine) saveSoon() {
	if e.storageStatePath == "" || !e.savePending.CompareAndSwap(false, true) {
		return
	}
	time.AfterFunc(time.Second, func() {
		e.savePending.Store(false)
		e.saveProfile(false)
	})
}

func (e *PlaywrightEngine) saveProfile(closing bool) {
	if e.storageStatePath == "" {
		return
	}
	e.saveMu.Lock()
	defer e.saveMu.Unlock()
	if e.profileClosed {
		return
	}
	e.profileClosed = closing
	if !e.browser.IsConnected() {
		return
	}
	// Never truncate the last good profile on a disconnect or a partial write.
	dir := filepath.Dir(e.storageStatePath)
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".storage-*.json")
	if err != nil {
		return
	}
	defer os.Remove(tmp.Name())
	if tmp.Close() != nil {
		return
	}
	if _, err := e.bctx.StorageState(playwright.BrowserContextStorageStateOptions{
		Path: playwright.String(tmp.Name()),
	}); err == nil {
		_ = os.Rename(tmp.Name(), e.storageStatePath)
	}
}
