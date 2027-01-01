package browser

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/mxschmitt/playwright-go"

	"github.com/RoundpenAI/roundpen/internal/secretbox"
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

	state, err := e.bctx.StorageState()
	if err == nil {
		err = sealFile(e.box, e.storageStatePath, e.scope, state)
	}
	e.saveFailed.Store(err != nil)
}

// ScopedProfile never reuses an unbound legacy profile, including after a
// provider change. Credentials are never included in the public profile ID.
func ScopedProfile(root, user, assistant, account string, src Source) Profile {
	raw, _ := json.Marshal([]string{user, assistant, account, src.EffectiveProvider(), src.ItemID, src.Endpoint, fmt.Sprint(src.Port), src.Token})
	key := fmt.Sprintf("%x", sha256.Sum256(raw))
	return Profile{ID: key, StatePath: filepath.Join(root, key, "session.enc")}
}

// ConfigureStorage runs before any browser can attach. Quarantine legacy
// plaintext in place. There is no trustworthy provider binding for these files.
func (h *Hub) ConfigureStorage(box *secretbox.Box) error {
	if box == nil {
		return errors.New("browser encryption key missing")
	}
	h.box = box
	dirs, err := os.ReadDir(h.ProfileRoot())
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		dir := filepath.Join(h.ProfileRoot(), d.Name())
		files, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, f := range files {
			temp, _ := filepath.Match(".storage-*.json", f.Name())
			if !temp && f.Name() != "storage.json" {
				continue
			}
			if !f.Type().IsRegular() {
				continue
			}
			path := filepath.Join(dir, f.Name())
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if !secretbox.IsSealed(string(data)) {
				if err := sealFile(box, path, "legacy:"+d.Name(), string(data)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

type envelope struct {
	Scope string
	Data  json.RawMessage
}

func sealFile(box *secretbox.Box, path, scope string, value any) error {
	if box == nil || scope == "" {
		return errors.New("missing browser storage binding")
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(envelope{scope, data})
	if err != nil {
		return err
	}
	encrypted, err := box.Seal(string(payload))
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".checkpoint-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(encrypted)
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), path)
}

func openFile(box *secretbox.Box, path, scope string, out any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	invalid := errors.New("浏览器登录数据不可用，请清除登录态并重新登录")
	if box == nil || scope == "" || !secretbox.IsSealed(string(data)) {
		return invalid
	}
	plain, err := box.Open(string(data))
	var env envelope
	if err != nil || json.Unmarshal([]byte(plain), &env) != nil || env.Scope != scope || json.Unmarshal(env.Data, out) != nil {
		return invalid
	}
	return nil
}

func (a pwAttach) loadState() (*playwright.OptionalStorageState, error) {
	if a.StorageStatePath == "" {
		return nil, nil
	}
	if a.box == nil || a.scope == "" {
		return nil, errors.New("missing browser storage binding")
	}
	var state playwright.OptionalStorageState
	err := openFile(a.box, a.StorageStatePath, a.scope, &state)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &state, nil
}
