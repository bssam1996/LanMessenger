package main

import (
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

//go:embed web/*
var assets embed.FS

type WebUI struct {
	onSettings   func(Settings)
	exportFile   http.HandlerFunc
	store        *Store
	lan          *LAN
	token        string
	origin       string
	server       *http.Server
	startupError string
	settingsMu   sync.Mutex
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(value)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, value any, limit int64) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	if err := decoder.Decode(value); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("unexpected data")
	}
	return nil
}

func apiError(w http.ResponseWriter, err error, code int) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

func (u *WebUI) start() (string, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	u.origin = "http://" + listener.Addr().String()
	u.token = randomID() + randomID()
	mux := http.NewServeMux()
	web, err := fs.Sub(assets, "web")
	if err != nil {
		listener.Close()
		return "", err
	}
	mux.Handle("/", http.FileServer(http.FS(web)))
	index, err := fs.ReadFile(web, "index.html")
	if err != nil {
		listener.Close()
		return "", err
	}
	indexHTML := string(index)
	mux.HandleFunc("/{$}", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		theme := u.store.settings().Theme
		if !validTheme(theme) {
			theme = "system"
		}
		io.WriteString(w, strings.Replace(indexHTML, `data-theme-preference="system"`, `data-theme-preference="`+theme+`"`, 1))
	})
	mux.HandleFunc("/api/state", u.state)
	mux.HandleFunc("/api/messages", u.messages)
	mux.HandleFunc("/api/lookup", u.lookup)
	mux.HandleFunc("/api/connect", u.connect)
	mux.HandleFunc("/api/decision", u.decision)
	mux.HandleFunc("/api/nickname", u.nickname)
	mux.HandleFunc("/api/favorite", u.favorite)
	mux.HandleFunc("/api/send", u.send)
	mux.HandleFunc("/api/upload", u.upload)
	mux.HandleFunc("/api/media", u.media)
	if u.exportFile != nil {
		mux.HandleFunc("/api/export", u.exportFile)
	}
	mux.HandleFunc("/api/settings", u.settings)
	mux.HandleFunc("/api/firewall", u.firewall)
	mux.HandleFunc("/api/open-folder", u.openFolder)
	mux.HandleFunc("/api/open-link", openLink)
	u.server = &http.Server{
		Handler: u.protect(mux), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Minute, WriteTimeout: 15 * time.Minute, IdleTimeout: 30 * time.Second,
		MaxHeaderBytes: 16 * 1024,
	}
	go u.server.Serve(listener)
	return u.origin + "/#" + u.token, nil
}

func (u *WebUI) protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self'; media-src 'self'; style-src 'self'; script-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		if r.Method == http.MethodConnect || r.URL.IsAbs() || "http://"+r.Host != u.origin {
			http.Error(w, "invalid host", 403)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			token := r.Header.Get("X-Lan-Token")
			if r.URL.Path == "/api/media" && r.Method == http.MethodGet {
				token = r.URL.Query().Get("token")
			}
			if subtle.ConstantTimeCompare([]byte(token), []byte(u.token)) != 1 {
				apiError(w, errors.New("Open LanMessenger from its tray icon"), 401)
				return
			}
			if origin := r.Header.Get("Origin"); origin != "" && origin != u.origin {
				http.Error(w, "invalid origin", 403)
				return
			}
			if r.Method != http.MethodGet && r.Header.Get("Origin") != u.origin {
				http.Error(w, "invalid origin", 403)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func requireMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method != method {
		apiError(w, errors.New("method not allowed"), 405)
		return false
	}
	return true
}

type peerView struct {
	Peer
	Online   bool      `json:"online"`
	Favorite bool      `json:"favorite"`
	LastText string    `json:"lastText,omitempty"`
	LastAt   time.Time `json:"lastAt,omitempty"`
}

func (u *WebUI) state(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	state := u.store.snapshot()
	active := u.lan.activeDevices()
	peers := make(map[string]peerView)
	for id, p := range state.Peers {
		peers[id] = peerView{Peer: p}
	}
	for id, d := range active {
		p := peers[id]
		if p.ID == "" {
			p.Peer = Peer{ID: id, Hostname: d.Hostname, IP: d.IP}
		}
		p.Online = true
		p.IP = d.IP
		peers[id] = p
	}
	for _, m := range state.Messages {
		p := peers[m.PeerID]
		if m.At.After(p.LastAt) {
			p.LastAt = m.At
			p.LastText = m.Text
			if m.Filename != "" {
				p.LastText = m.Filename
			}
			peers[m.PeerID] = p
		}
	}
	list := make([]peerView, 0, len(peers))
	for _, p := range peers {
		for _, favorite := range state.Favorites {
			if strings.EqualFold(favorite, p.Hostname) {
				p.Favorite = true
				break
			}
		}
		list = append(list, p)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Favorite != list[j].Favorite {
			return list[i].Favorite
		}
		if list[i].Status == "pending" && list[j].Status != "pending" {
			return true
		}
		if list[j].Status == "pending" && list[i].Status != "pending" {
			return false
		}
		if list[i].Online != list[j].Online {
			return list[i].Online
		}
		if !list[i].LastAt.Equal(list[j].LastAt) {
			return list[i].LastAt.After(list[j].LastAt)
		}
		return list[i].displayName() < list[j].displayName()
	})
	addresses := []string{}
	for _, n := range localNetworks() {
		addresses = append(addresses, n.IP.String())
	}
	writeJSON(w, map[string]any{
		"identity": u.lan.identity, "settings": state.Settings, "peers": list, "favorites": state.Favorites,
		"addresses": addresses, "windows": platformWindows, "startupError": u.startupError,
	})
}

func (u *WebUI) messages(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	id := r.URL.Query().Get("peer")
	messages := []Message{}
	for _, m := range u.store.snapshot().Messages {
		if m.PeerID == id {
			messages = append(messages, m.Message)
		}
	}
	writeJSON(w, messages)
}

func (u *WebUI) lookup(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var request struct {
		IP string `json:"ip"`
	}
	if err := decodeJSON(w, r, &request, 2048); err != nil {
		apiError(w, err, 400)
		return
	}
	d, err := u.lan.lookup(strings.TrimSpace(request.IP), "")
	if err != nil {
		apiError(w, err, 400)
		return
	}
	writeJSON(w, d)
}

func (u *WebUI) connect(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var request struct {
		ID string `json:"id"`
		IP string `json:"ip"`
	}
	if err := decodeJSON(w, r, &request, 2048); err != nil {
		apiError(w, err, 400)
		return
	}
	if !validID(request.ID, 32) {
		apiError(w, errors.New("invalid device identity"), 400)
		return
	}
	p, err := u.lan.connect(request.ID, request.IP)
	if err != nil {
		apiError(w, err, 400)
		return
	}
	writeJSON(w, p)
}

func (u *WebUI) decision(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var request struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := decodeJSON(w, r, &request, 2048); err != nil {
		apiError(w, err, 400)
		return
	}
	if request.Status != "trusted" && request.Status != "blocked" && request.Status != "pending" {
		apiError(w, errors.New("invalid decision"), 400)
		return
	}
	err := u.store.update(func(state *State) error {
		p, ok := state.Peers[request.ID]
		if !ok || p.Status == "" {
			return errors.New("device has not requested a connection")
		}
		p.Status = request.Status
		state.Peers[p.ID] = p
		return nil
	})
	if err != nil {
		apiError(w, err, 400)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (u *WebUI) nickname(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var request struct {
		ID       string  `json:"id"`
		Nickname *string `json:"nickname"`
	}
	if err := decodeJSON(w, r, &request, 2048); err != nil || !validID(request.ID, 32) || request.Nickname == nil {
		apiError(w, errors.New("invalid nickname request"), 400)
		return
	}
	name := strings.TrimSpace(*request.Nickname)
	if utf8.RuneCountInString(name) > 48 || strings.IndexFunc(name, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Bidi_Control, unicode.Zl, unicode.Zp)
	}) >= 0 {
		apiError(w, errors.New("use a single line of up to 48 characters"), 400)
		return
	}
	// Take the discovery snapshot before locking the store. A nickname alone
	// never counts as a connection request or a decision to allow messages.
	discovered, online := u.lan.activeDevices()[request.ID]
	err := u.store.update(func(state *State) error {
		p, saved := state.Peers[request.ID]
		if !saved {
			if !online {
				return errors.New("device is no longer available")
			}
			if len(state.Peers) >= 1024 {
				return errors.New("device limit reached")
			}
			p = Peer{ID: request.ID, Hostname: discovered.Hostname, IP: discovered.IP}
		}
		if name == "" && p.Status == "" {
			delete(state.Peers, request.ID)
			return nil
		}
		p.Nickname = name
		state.Peers[request.ID] = p
		return nil
	})
	if err != nil {
		apiError(w, err, 400)
		return
	}
	writeJSON(w, map[string]string{"nickname": name})
}

func (u *WebUI) favorite(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var request struct {
		Hostname string `json:"hostname"`
		Enabled  bool   `json:"enabled"`
	}
	if err := decodeJSON(w, r, &request, 2048); err != nil {
		apiError(w, err, 400)
		return
	}
	request.Hostname = strings.TrimSpace(request.Hostname)
	if !validHostname(request.Hostname) {
		apiError(w, errors.New("enter a valid hostname"), 400)
		return
	}
	err := u.store.update(func(state *State) error {
		for i, name := range state.Favorites {
			if strings.EqualFold(name, request.Hostname) {
				if !request.Enabled {
					state.Favorites = append(state.Favorites[:i], state.Favorites[i+1:]...)
				}
				return nil
			}
		}
		if request.Enabled {
			state.Favorites = append(state.Favorites, request.Hostname)
		}
		return nil
	})
	if err != nil {
		apiError(w, err, 400)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (u *WebUI) send(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var request struct {
		Peer string `json:"peer"`
		Text string `json:"text"`
	}
	if err := decodeJSON(w, r, &request, maxTextBytes*6+2048); err != nil {
		apiError(w, err, 400)
		return
	}
	if !validText(request.Text) {
		apiError(w, errors.New("enter a message of at most 64 KB"), 400)
		return
	}
	m := storedMessage{Message: Message{ID: randomID(), PeerID: request.Peer, At: time.Now(), Text: request.Text}}
	if err := u.lan.send(request.Peer, m); err != nil {
		apiError(w, err, 400)
		return
	}
	writeJSON(w, m.Message)
}

func (u *WebUI) upload(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	peer := r.URL.Query().Get("peer")
	if u.store.peer(peer).Status != "trusted" {
		apiError(w, errors.New("connect to this device first"), 403)
		return
	}
	filename := r.URL.Query().Get("name")
	settings := u.store.settings()
	if filename == "" || r.ContentLength < 0 || r.ContentLength > int64(settings.MaxFileMB)*1024*1024 {
		apiError(w, errors.New("attachment exceeds your file limit or is invalid"), 400)
		return
	}
	m, err := saveAttachment(settings.MediaDir, filename, r.ContentLength, r.Body)
	if err != nil {
		apiError(w, err, 400)
		return
	}
	m.ID, m.PeerID, m.At = randomID(), peer, time.Now()
	if err = u.lan.send(peer, m); err != nil {
		os.Remove(m.FilePath)
		apiError(w, err, 400)
		return
	}
	writeJSON(w, m.Message)
}

func (u *WebUI) media(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	query := r.URL.Query()
	for _, m := range u.store.snapshot().Messages {
		if m.ID != query.Get("id") || m.PeerID != query.Get("peer") ||
			fmt.Sprint(m.Incoming) != query.Get("incoming") || m.FilePath == "" {
			continue
		}
		file, err := os.Open(m.FilePath)
		if err != nil {
			http.Error(w, "file is no longer available", 404)
			return
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			http.Error(w, "file is unavailable", 404)
			return
		}
		disposition := "attachment"
		contentType := "application/octet-stream"
		// Serve only known passive media inline and force all other files to download.
		if query.Get("download") != "1" && previewAllowed(m.MIME) {
			var head [512]byte
			n, _ := file.Read(head[:])
			file.Seek(0, io.SeekStart)
			if http.DetectContentType(head[:n]) == m.MIME {
				disposition, contentType = "inline", m.MIME
			}
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": m.Filename}))
		http.ServeContent(w, r, m.Filename, info.ModTime(), file)
		return
	}
	http.Error(w, "attachment not found", 404)
}

func (u *WebUI) settings(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	u.settingsMu.Lock()
	defer u.settingsMu.Unlock()
	old := u.store.settings()
	var settings Settings
	if err := decodeJSON(w, r, &settings, 8192); err != nil {
		apiError(w, err, 400)
		return
	}
	if settings.Theme == "" {
		settings.Theme = old.Theme
	}
	if !validTheme(settings.Theme) {
		apiError(w, errors.New("choose System, Light or Dark appearance"), 400)
		return
	}
	settings.MediaDir = filepath.Clean(strings.TrimSpace(settings.MediaDir))
	if old.Android == nil {
		settings.Android = nil
	} else if settings.Android == nil || !validDownloadFolder(settings.Android.Folder) || settings.MediaDir != old.MediaDir {
		apiError(w, errors.New("choose a single folder name under Downloads"), 400)
		return
	}
	if settings.RetentionDays < 0 || settings.RetentionDays > 36500 || settings.MaxFileMB < 1 || settings.MaxFileMB > 2048 {
		apiError(w, errors.New("retention must be 0–36500 days and file limit 1–2048 MB"), 400)
		return
	}
	if err := validateMediaDir(settings.MediaDir); err != nil {
		apiError(w, err, 400)
		return
	}
	if err := os.MkdirAll(settings.MediaDir, 0700); err != nil {
		apiError(w, err, 400)
		return
	}
	if platformWindows && settings.Startup != old.Startup {
		if err := setStartup(settings.Startup, filepath.Dir(u.store.path)); err != nil {
			apiError(w, err, 400)
			return
		}
	}
	err := u.store.update(func(state *State) error { state.Settings = settings; return nil })
	if err != nil {
		if platformWindows && settings.Startup != old.Startup {
			setStartup(old.Startup, filepath.Dir(u.store.path))
		}
		apiError(w, err, 500)
		return
	}
	if settings.Theme != old.Theme {
		platformThemeChanged()
	}
	if u.onSettings != nil {
		u.onSettings(settings)
	}
	if err := u.store.prune(); err != nil {
		apiError(w, err, 500)
		return
	}
	writeJSON(w, settings)
}

func (u *WebUI) firewall(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	if err := addFirewall(); err != nil {
		apiError(w, err, 400)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func webLink(raw string) (string, error) {
	invalid := errors.New("Only valid HTTP and HTTPS links can be opened")
	if strings.ContainsAny(raw, "\\\"<>") || strings.IndexFunc(raw, unicode.IsSpace) >= 0 ||
		strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return "", invalid
	}
	target, err := url.Parse(raw)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") ||
		target.Hostname() == "" || target.User != nil || strings.HasSuffix(target.Host, ":") {
		return "", invalid
	}
	if port := target.Port(); port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return "", invalid
		}
	}
	return target.String(), nil
}

func openLink(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var request struct {
		URL string `json:"url"`
	}
	if err := decodeJSON(w, r, &request, maxTextBytes*9+1024); err != nil {
		apiError(w, err, http.StatusBadRequest)
		return
	}
	target, err := webLink(request.URL)
	if err != nil {
		apiError(w, err, http.StatusBadRequest)
		return
	}
	if err := openTarget(target); err != nil {
		apiError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (u *WebUI) openFolder(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	dir := u.store.settings().MediaDir
	if err := validateMediaDir(dir); err != nil {
		apiError(w, err, 400)
		return
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		apiError(w, err, 400)
		return
	}
	if err := openTarget(dir); err != nil {
		apiError(w, err, 400)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}
