package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Updates come from GitHub releases. The download and installation run as
// root in seniortv-update.service (see install.sh); the web interface only
// checks for a new version and starts that service.

const updateRepoDefault = "ClaudeCode762/senior-tv"

type UpdateInfo struct {
	Current   string       `json:"current"`
	Latest    string       `json:"latest,omitempty"`
	Newer     bool         `json:"newer"`
	Published string       `json:"published,omitempty"`
	Notes     string       `json:"notes,omitempty"`
	URL       string       `json:"url,omitempty"`
	Error     string       `json:"error,omitempty"`
	Status    UpdateStatus `json:"status"`
	Available bool         `json:"available"`     // Update-Dienst installiert
	APK       string       `json:"apk,omitempty"` // Fire-TV-App: Adresse der neuen APK
}

const apkAsset = "seniortv-firetv.apk"

type UpdateStatus struct {
	State   string `json:"state"` // running | done | error | ""
	Message string `json:"message"`
	Version string `json:"version"`
	Time    string `json:"time"`
}

func updateRepo() string {
	b, err := os.ReadFile("/etc/seniortv/update.conf")
	if err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(l), "REPO="); ok && strings.Count(v, "/") == 1 {
				return strings.Trim(v, `"' `)
			}
		}
	}
	return updateRepoDefault
}

func (app *App) updateStatus() UpdateStatus {
	var st UpdateStatus
	b, err := os.ReadFile(filepath.Join(app.dataDir, "update.json"))
	if err == nil {
		_ = json.Unmarshal(b, &st)
	}
	return st
}

// semver parses "v1.2.3" (optionally with suffix); ok=false for git hashes / dev.
func semver(v string) ([3]int, bool) {
	var out [3]int
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// newerVersion reports whether latest should be offered over current.
// Development builds (git hash, "dev", "v1.2.3-4-gabc") always get the release
// offered unless it is older by version number.
func newerVersion(current, latest string) bool {
	if latest == "" || latest == current {
		return false
	}
	l, okL := semver(latest)
	if !okL {
		return false
	}
	c, okC := semver(current)
	if !okC {
		return true
	}
	for i := 0; i < 3; i++ {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	// gleiche Nummer: "v1.2.3-5-gabc" (Entwicklungsstand danach) ist neuer
	return false
}

func (app *App) checkUpdate(ctx context.Context) UpdateInfo {
	info := UpdateInfo{Current: version, Status: app.updateStatus()}
	_, err := os.Stat("/etc/systemd/system/seniortv-update.service")
	info.Available = err == nil || app.isApp()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/"+updateRepo()+"/releases/latest", nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "seniortv-updater")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		info.Error = "GitHub nicht erreichbar: " + err.Error()
		return info
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		info.Error = "Noch keine Version veröffentlicht"
		return info
	}
	if resp.StatusCode != http.StatusOK {
		info.Error = fmt.Sprintf("GitHub antwortet mit %d", resp.StatusCode)
		return info
	}
	var rel struct {
		Tag       string `json:"tag_name"`
		Body      string `json:"body"`
		URL       string `json:"html_url"`
		Published string `json:"published_at"`
		Assets    []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		info.Error = "Antwort von GitHub unlesbar"
		return info
	}
	info.Latest, info.URL, info.Published = rel.Tag, rel.URL, rel.Published
	if len(rel.Body) > 4000 {
		rel.Body = rel.Body[:4000] + " …"
	}
	info.Notes = rel.Body
	info.Newer = newerVersion(version, rel.Tag)
	for _, a := range rel.Assets {
		if a.Name == apkAsset {
			info.APK = a.URL
		}
	}
	if app.isApp() && info.APK == "" && info.Newer {
		info.Newer = false
		info.Error = "Das Release " + rel.Tag + " enthält noch keine Fire-TV-App"
	}
	return info
}

func (app *App) apiUpdate(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if r.URL.Query().Get("status") != "" {
			writeJSON(w, UpdateInfo{Current: version, Status: app.updateStatus()})
			return
		}
		writeJSON(w, app.checkUpdate(r.Context()))
	case http.MethodPost:
		if app.isApp() {
			info := app.checkUpdate(r.Context())
			if info.APK == "" {
				httpErr(w, 409, firstNonEmpty(info.Error, "Keine neue App-Version gefunden"))
				return
			}
			if _, err := app.mpv.Command(map[string]any{"name": "seniortv-install-update", "url": info.APK}); err != nil {
				httpErr(w, 500, "App nicht erreichbar: "+err.Error())
				return
			}
			app.log.Add("App-Update " + info.Latest + " wird geladen")
			writeJSON(w, map[string]string{"message": "Update wird geladen – am Fernseher mit OK bestätigen."})
			return
		}
		if st := app.updateStatus(); st.State == "running" {
			if t, err := time.Parse(time.RFC3339, st.Time); err == nil && time.Since(t) < 15*time.Minute {
				httpErr(w, 409, "Update läuft bereits")
				return
			}
		}
		out, err := exec.Command("systemctl", "start", "--no-block", "seniortv-update.service").CombinedOutput()
		if err != nil {
			httpErr(w, 500, "Update konnte nicht gestartet werden: "+strings.TrimSpace(string(out)))
			return
		}
		app.log.Add("Update gestartet")
		writeJSON(w, map[string]string{"message": "Update läuft – Senior-TV startet danach kurz neu."})
	default:
		httpErr(w, 405, "GET oder POST")
	}
}

// isApp: running inside the Fire TV app (player app instead of mpv).
func (app *App) isApp() bool { return app.mpv != nil && app.mpv.AppListen != "" }
