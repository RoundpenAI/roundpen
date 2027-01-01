package preview

import (
	"bytes"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/RoundpenAI/roundpen/internal/httpx"
)

//go:embed worker.js
var previewWorker string

// Sites serves built assets without starting a project process. A capability
// only reaches one output directory and its temporary, in-memory JSON store.
type Sites struct {
	mu   sync.Mutex
	live map[string]*site
}

type site struct {
	owner, project string
	shared         bool
	index          os.FileInfo
	timer          *time.Timer
	root           *os.Root
	expires        time.Time
	mu             sync.Mutex
	data           map[string][]byte
}

const (
	MaxHTMLBytes  = 2 << 20
	siteLifetime  = time.Hour
	maxOwnerSites = 32
	maxSites      = 256
)

var ErrSiteLimit = errors.New("too many active previews")

func (s *Sites) Mount(mux *http.ServeMux) {
	mux.HandleFunc("/p/site/{ticket}/", s.serve)
}

// Issue consumes root on success. An ordinary visit reuses the same build
// without extending its lifetime. Explicit shares always have isolated data.
func (s *Sites) Issue(root *os.Root, owner, project string, shared bool) (string, error) {
	index, err := root.Lstat("index.html")
	if err != nil || !index.Mode().IsRegular() || owner == "" || project == "" {
		return "", errors.New("invalid site")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	token := hex.EncodeToString(nonce[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.live == nil {
		s.live = make(map[string]*site)
	}
	now := time.Now()
	count := 0
	for key, old := range s.live {
		if !now.Before(old.expires) {
			s.removeLocked(key)
			continue
		}
		if old.owner != owner {
			continue
		}
		if !shared && !old.shared && old.project == project {
			if os.SameFile(old.index, index) && old.index.ModTime().Equal(index.ModTime()) && old.index.Size() == index.Size() {
				root.Close()
				return key, nil
			}
			s.removeLocked(key)
			continue
		}
		count++
	}
	if count >= maxOwnerSites || len(s.live) >= maxSites {
		return "", ErrSiteLimit
	}
	item := &site{root: root, owner: owner, project: project, shared: shared, index: index,
		expires: now.Add(siteLifetime), data: make(map[string][]byte)}
	s.live[token] = item
	item.timer = time.AfterFunc(siteLifetime, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.removeLocked(token)
	})
	return token, nil
}

// RevokeProject also closes the pinned directory and releases temporary data.
func (s *Sites) RevokeProject(owner, project string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for token, item := range s.live {
		if item.owner == owner && item.project == project {
			s.removeLocked(token)
		}
	}
}

func (s *Sites) removeLocked(token string) {
	if item := s.live[token]; item != nil {
		delete(s.live, token)
		item.timer.Stop()
		item.root.Close()
	}
}

func (s *Sites) serve(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("ticket")
	s.mu.Lock()
	item := s.live[token]
	s.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if item == nil || !time.Now().Before(item.expires) {
		http.Error(w, "Preview expired. Open the preview again from the project.", http.StatusNotFound)
		return
	}
	// Do not grant same-origin privileges to user HTML on the console host.
	// A sandboxed module loader sends Origin: null and no console cookies.
	w.Header().Set("Content-Security-Policy", "sandbox allow-scripts allow-forms; default-src 'none'; script-src 'self' 'unsafe-inline' 'wasm-unsafe-eval' blob:; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self'; worker-src 'self' blob:; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	w.Header().Set("Access-Control-Allow-Origin", "null")
	prefix := "/p/site/" + token + "/"
	name := strings.TrimPrefix(r.URL.Path, prefix)
	if key, ok := strings.CutPrefix(name, "_data/"); ok {
		item.json(w, r, key)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if name == "" || strings.HasSuffix(name, "/") {
		name += "index.html"
	}
	if !allowedAsset(name) {
		http.NotFound(w, r)
		return
	}
	info, err := item.root.Stat(name)
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	f, err := item.root.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", mime.TypeByExtension(path.Ext(name)))
	if strings.EqualFold(path.Ext(name), ".html") {
		if info.Size() > MaxHTMLBytes {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		body, err := io.ReadAll(io.LimitReader(f, 2<<20))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if httpx.UIBase() != "" {
			doc, err := FrameHTML(item.root, body, false)
			if err != nil {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				http.Error(w, "Preview could not load build assets: "+err.Error(), http.StatusUnprocessableEntity)
				return
			}
			w.Header().Set("Content-Security-Policy", FramePolicy)
			w.Header().Del("Access-Control-Allow-Origin")
			io.WriteString(w, doc)
			return
		}
		head := regexp.MustCompile(`(?i)<head(?:\s[^>]*)?>`).FindIndex(body)
		at := 0
		if head != nil {
			at = head[1]
		}
		w.Write(body[:at])
		io.WriteString(w, "<script>"+previewWorker+"</script>")
		w.Write(relativeAssets(body[at:]))
		return
	}
	http.ServeContent(w, r, name, info.ModTime(), f)
}

func relativeAssets(body []byte) []byte {
	return bytes.ReplaceAll(body, []byte(`="/assets/`), []byte(`="./assets/`))
}

func allowedAsset(name string) bool {
	if !fs.ValidPath(name) || strings.ContainsAny(name, "\\:") || strings.HasPrefix(name, ".") || strings.Contains(name, "/.") {
		return false
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".html", ".css", ".js", ".mjs", ".wasm", ".json", ".webmanifest", ".png", ".jpg", ".jpeg", ".webp", ".avif", ".gif", ".svg", ".ico", ".woff", ".woff2", ".ttf", ".otf", ".mp3", ".wav", ".mp4", ".webm":
		return true
	}
	return false
}

var dataKey = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func (s *site) json(w http.ResponseWriter, r *http.Request, key string) {
	if !dataKey.MatchString(key) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch r.Method {
	case http.MethodOptions:
		w.Header().Set("Access-Control-Allow-Methods", "GET, PUT, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.WriteHeader(http.StatusNoContent)
	case http.MethodGet:
		s.mu.Lock()
		data := s.data[key]
		s.mu.Unlock()
		if data == nil {
			// The authenticated frame can probe for an optional value without
			// generating a browser network error on every first visit.
			if r.URL.Query().Get("optional") == "1" {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Write(data)
	case http.MethodPut:
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<10))
		if err != nil {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		if !json.Valid(body) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if len(s.data) >= 32 && s.data[key] == nil {
			w.WriteHeader(http.StatusInsufficientStorage)
			return
		}
		s.data[key] = body
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}
