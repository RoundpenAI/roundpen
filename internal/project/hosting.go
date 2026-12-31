package project

import (
	"io"
	"io/fs"
	"net/http"
	"os"
	"regexp"
	"strings"

	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/httpx"
	"github.com/RoundpenAI/roundpen/internal/preview"
)

type releaseField struct {
	Name     string `json:"name"`
	Required bool   `json:"required"`
}

type hostingInfo struct {
	ProjectKey   string              `json:"projectKey"`
	RepoPath     string              `json:"repoPath"`
	PreviewPath  string              `json:"previewPath,omitempty"`
	SettingsPath string              `json:"settingsPath,omitempty"`
	Directory    string              `json:"directory,omitempty"`
	Assets       *preview.AssetCheck `json:"assetCheck,omitempty"`
	Script       bool                `json:"script"`
	Variables    []releaseField      `json:"variables,omitempty"`
	Tools        []string            `json:"tools,omitempty"`
}

var shellInput = regexp.MustCompile(`\$\{([A-Z][A-Z0-9_]{0,79}):([?-])`)

// Read names and required/optional markers only. Never source the script or
// send literal defaults, which can include passwords, to the browser.
func releaseInputs(body string) hostingInfo {
	info := hostingInfo{Script: true}
	seen := map[string]int{}
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		for _, m := range shellInput.FindAllStringSubmatch(line, -1) {
			if i, ok := seen[m[1]]; ok {
				info.Variables[i].Required = info.Variables[i].Required || m[2] == "?"
			} else if len(seen) < 32 {
				seen[m[1]] = len(info.Variables)
				info.Variables = append(info.Variables, releaseField{Name: m[1], Required: m[2] == "?"})
			}
		}
	}
	for _, name := range []string{"ssh", "rsync", "curl", "pnpm", "npm", "docker"} {
		if regexp.MustCompile(`\b` + name + `\b`).MatchString(body) {
			info.Tools = append(info.Tools, name)
		}
	}
	return info
}

func inspectHosting(repo *os.Root) (hostingInfo, *os.Root) {
	var info hostingInfo
	if st, err := repo.Lstat("deploy.sh"); err == nil && st.Mode().IsRegular() {
		if f, err := repo.Open("deploy.sh"); err == nil {
			body, err := io.ReadAll(io.LimitReader(f, 64<<10))
			f.Close()
			if err == nil {
				info = releaseInputs(string(body))
			}
		}
	}
	for _, dir := range []string{"dist", "build", "out", "public"} {
		st, err := repo.Lstat(dir)
		if err != nil || !st.IsDir() {
			continue
		}
		root, err := repo.OpenRoot(dir)
		if err != nil {
			continue
		}
		index, err := root.Lstat("index.html")
		if err == nil && index.Mode().IsRegular() && index.Size() > 0 && index.Size() <= preview.MaxHTMLBytes {
			info.Directory = dir
			return info, root
		}
		root.Close()
	}
	return info, nil
}

func (h *Handler) mountHosting(mux *http.ServeMux) {
	h.sites.Mount(mux)
	load := func(w http.ResponseWriter, r *http.Request, launch bool) {
		user := auth.GetUser(r.Context())
		if user == nil {
			httpx.WriteErr(w, 401, "unauthorized")
			return
		}
		p, err := h.Store.Get(r.Context(), user.Username, r.PathValue("key"))
		if err != nil {
			writeStoreErr(w, err)
			return
		}
		if r.Method == http.MethodDelete {
			h.sites.RevokeProject(user.Username, p.ID)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if !fs.ValidPath(p.RepoPath) || strings.Contains(p.RepoPath, "\\") {
			httpx.WriteErr(w, 400, "invalid project directory")
			return
		}
		base, err := h.Workspace(r.Context(), user.Username)
		if err != nil {
			httpx.WriteErr(w, 404, "workspace unavailable")
			return
		}
		ws, err := os.OpenRoot(base)
		if err != nil {
			httpx.WriteErr(w, 404, "workspace unavailable")
			return
		}
		defer ws.Close()
		repo, err := ws.OpenRoot(p.RepoPath)
		if err != nil {
			httpx.WriteErr(w, 404, "project directory unavailable")
			return
		}
		defer repo.Close()
		info, root := inspectHosting(repo)
		w.Header().Set("Cache-Control", "no-store")
		if !launch {
			info.ProjectKey, info.RepoPath = p.Key, p.RepoPath
			info.SettingsPath = httpx.ConsolePath("/projects/" + p.Key + "#hosting")
			if root != nil {
				info.Assets = preview.CheckAssets(root)
				root.Close()
				// The owner entry rechecks authentication on open. Do not issue
				// a bearer ticket just to describe a build to a Run.
				info.PreviewPath = httpx.ConsolePath("/v1/projects/" + p.Key + "/preview")
			}
			httpx.WriteJSON(w, 200, info)
			return
		}
		if root == nil {
			httpx.WriteErr(w, 404, "build a site with index.html in dist, build, out or public")
			return
		}
		// The browser check receives an isolated copy without a share ticket or
		// credentials. It cannot read or modify the owner's preview data.
		if r.Method == http.MethodGet && r.URL.Query().Get("check") == "1" {
			defer root.Close()
			f, err := root.Open("index.html")
			if err != nil {
				httpx.WriteErr(w, 404, "preview entry missing")
				return
			}
			defer f.Close()
			body, err := io.ReadAll(io.LimitReader(f, preview.MaxHTMLBytes+1))
			if err != nil {
				httpx.WriteErr(w, 422, "preview entry unreadable")
				return
			}
			doc, err := preview.FrameHTML(root, body, true)
			if err != nil {
				httpx.WriteErr(w, 422, err.Error())
				return
			}
			w.Header().Set("X-Content-Type-Options", "nosniff")
			httpx.WriteJSON(w, 200, map[string]string{"document": doc})
			return
		}
		share := r.Method == http.MethodPost
		token, err := h.sites.Issue(root, user.Username, p.ID, share)
		if err != nil {
			root.Close()
			if err == preview.ErrSiteLimit {
				httpx.WriteErr(w, 429, "preview limit reached, revoke existing previews or wait for expiry")
			} else {
				httpx.WriteErr(w, 503, "preview unavailable")
			}
			return
		}
		// A concurrent deletion may have revoked the project before Issue.
		if _, err := h.Store.Get(r.Context(), user.Username, p.ID); err != nil {
			h.sites.RevokeProject(user.Username, p.ID)
			writeStoreErr(w, err)
			return
		}
		if share {
			httpx.WriteJSON(w, 201, map[string]string{"path": "/p/site/" + token + "/"})
			return
		}
		// Keep the external console prefix behind the fnOS gateway.
		w.Header().Set("Location", "../../../p/site/"+token+"/")
		w.WriteHeader(http.StatusFound)
	}
	mux.HandleFunc("GET /v1/projects/{key}/hosting", func(w http.ResponseWriter, r *http.Request) { load(w, r, false) })
	for _, method := range []string{"GET", "POST", "DELETE"} {
		mux.HandleFunc(method+" /v1/projects/{key}/preview", func(w http.ResponseWriter, r *http.Request) { load(w, r, true) })
	}
}
