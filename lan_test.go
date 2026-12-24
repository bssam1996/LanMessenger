package main

import (
	"bytes"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLANAddressPolicy(t *testing.T) {
	_, subnet, _ := net.ParseCIDR("192.168.10.0/24")
	networks := []localNetwork{{IP: net.ParseIP("192.168.10.8"), Subnet: subnet}}
	for _, tc := range []struct {
		address string
		allowed bool
	}{
		{"192.168.10.9", true},
		{"192.168.11.9", false},
		{"192.168.10.0", false},
		{"192.168.10.255", false},
		{"192.168.10.8", false},
		{"8.8.8.8", false},
		{"127.0.0.1", false},
		{"::1", false},
		{"example.com", false},
	} {
		_, allowed := matchingNetwork(net.ParseIP(tc.address), nil, networks)
		if allowed != tc.allowed {
			t.Errorf("address %s allowed = %v, expected %v", tc.address, allowed, tc.allowed)
		}
	}
	if _, allowed := matchingNetwork(net.ParseIP("192.168.10.9"), net.ParseIP("192.168.11.8"), networks); allowed {
		t.Fatal("accepted a remote address on the wrong local interface")
	}
}

func TestDiscoveryReplies(t *testing.T) {
	recent := make(discoveryReplies)
	now := time.Now()
	ip := "192.168.1.2"
	if recent.allow(ip, true, now) || !recent.allow(ip, false, now) ||
		recent.allow(ip, false, now.Add(5*time.Second)) || !recent.allow(ip, false, now.Add(15*time.Second)) {
		t.Fatal("reply loop or incorrect discovery rate limit")
	}
	for i := 0; i < 600; i++ {
		recent.allow(net.IPv4(10, 1, byte(i/256), byte(i%256)).String(), false, now)
	}
	if len(recent) != 512 || !recent.allow("10.2.0.1", false, now.Add(time.Minute)) {
		t.Fatal("discovery reply history must be bounded and expire")
	}
}

func TestHandshakeAndTransfers(t *testing.T) {
	store, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mediaDir := t.TempDir()
	if err = store.update(func(s *State) error { s.Settings.MediaDir = mediaDir; return nil }); err != nil {
		t.Fatal(err)
	}
	serverCert, serverID, err := loadIdentity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	clientCert, clientID, err := loadIdentity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	lan := newLAN(store, serverCert, serverID)
	ui := &WebUI{store: store, lan: lan}
	lan.remember(device{Identity: clientID, IP: "192.168.1.42", Seen: time.Now()})
	setNickname(t, ui, clientID.ID, "Alex", 200)
	if store.peer(clientID.ID).Status != "" {
		t.Fatal("a nickname must not create a connection request")
	}
	decision, _ := json.Marshal(map[string]string{"id": clientID.ID, "status": "trusted"})
	recorder := httptest.NewRecorder()
	ui.decision(recorder, httptest.NewRequest(http.MethodPost, "/api/decision", bytes.NewReader(decision)))
	if recorder.Code != 400 {
		t.Fatal("approved a device with no handshake")
	}
	alerts := make(chan [3]string, 10)
	files := make(chan storedMessage, 4)
	lan.notify = func(peer, title, body string) { alerts <- [3]string{peer, title, body} }
	store.onFile = func(m storedMessage) { files <- m }
	mux := http.NewServeMux()
	mux.HandleFunc("/hello", lan.handleHello)
	mux.HandleFunc("/message", lan.handleMessage)
	mux.HandleFunc("/file", lan.handleFile)
	// Exercise the mutually authenticated application protocol over a test-only loopback server.
	server := httptest.NewUnstartedServer(mux)
	server.TLS = &tls.Config{
		Certificates: []tls.Certificate{serverCert}, ClientAuth: tls.RequireAnyClientCert,
		MinVersion: tls.VersionTLS13, VerifyConnection: func(state tls.ConnectionState) error {
			return validateCertificate(state, "")
		},
	}
	server.StartTLS()
	defer server.Close()
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		Certificates: []tls.Certificate{clientCert}, MinVersion: tls.VersionTLS13,
		InsecureSkipVerify: true, VerifyConnection: func(state tls.ConnectionState) error {
			return validateCertificate(state, serverID.ID)
		},
	}}}
	defer client.CloseIdleConnections()
	post := func(path string, body []byte, header string, want int) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, server.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if header != "" {
			req.Header.Set("X-Lan-File", header)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s returned %d, wanted %d", path, resp.StatusCode, want)
		}
	}
	text, _ := json.Marshal(wireMessage{ID: randomID(), Text: "Hello 😀"})
	post("/message", text, "", 403)
	hello, _ := json.Marshal(clientID)
	post("/hello", hello, "", 200)
	if store.peer(clientID.ID).Status != "pending" {
		t.Fatal("first connection must be pending")
	}
	post("/message", text, "", 403)
	payload := []byte("file payload")
	fileID := randomID()
	metadata, _ := json.Marshal(wireMessage{ID: fileID, Filename: "../../test.txt", Size: int64(len(payload))})
	header := base64.RawURLEncoding.EncodeToString(metadata)
	post("/file", payload, header, 403)
	if err = store.update(func(s *State) error {
		p := s.Peers[clientID.ID]
		p.Status = "trusted"
		s.Peers[p.ID] = p
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	post("/message", text, "", 200)
	post("/message", text, "", 200)
	post("/file", payload, header, 200)
	post("/file", payload, header, 200)
	if len(alerts) != 3 || len(files) != 1 || (<-files).ID != fileID {
		t.Fatal("expected one alert per request, message and file, with a single file export")
	}
	for _, want := range [][3]string{
		{clientID.ID, "Connection request", "Alex wants to connect"},
		{clientID.ID, "Alex", "Hello 😀"},
		{clientID.ID, "Alex", "Received test.txt"},
	} {
		if got := <-alerts; got != want {
			t.Fatalf("unexpected notification %v, want %v", got, want)
		}
	}
	if err := store.update(func(s *State) error { s.Settings.Notifications = false; return nil }); err != nil {
		t.Fatal(err)
	}
	lan.alert(clientID.ID, "test", "muted")
	if len(alerts) != 0 {
		t.Fatal("notifications were disabled")
	}
	messages := store.snapshot().Messages
	if len(messages) != 2 {
		t.Fatalf("expected deduplicated history, got %d messages", len(messages))
	}
	if messages[0].Text != "Hello 😀" || messages[1].Filename != "test.txt" {
		t.Fatal("message or filename was not preserved safely")
	}
	file := messages[1]
	if filepath.Dir(file.FilePath) != mediaDir {
		t.Fatal("attachment escaped the chosen folder")
	}
	saved, err := os.ReadFile(file.FilePath)
	if err != nil || !bytes.Equal(saved, payload) {
		t.Fatal("attachment content differs")
	}
	entries, err := os.ReadDir(mediaDir)
	if err != nil || len(entries) != 1 {
		t.Fatal("duplicate attachment was not cleaned up")
	}
	if err = store.update(func(s *State) error {
		p := s.Peers[clientID.ID]
		p.Status = "blocked"
		s.Peers[p.ID] = p
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	post("/hello", hello, "", 200)
	post("/message", text, "", 403)
	post("/file", payload, header, 403)
	reloaded, err := newStore(filepath.Dir(store.path))
	if err != nil {
		t.Fatal(err)
	}
	if peer := reloaded.peer(clientID.ID); peer.Status != "blocked" || peer.Nickname != "Alex" || len(reloaded.snapshot().Messages) != 2 {
		t.Fatal("messages, nickname or saved decision did not survive restart")
	}
	if err = reloaded.update(func(s *State) error {
		s.Settings.RetentionDays = 1
		s.Messages[0].At = time.Now().AddDate(0, 0, -3)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err = reloaded.prune(); err != nil {
		t.Fatal(err)
	}
	if len(reloaded.snapshot().Messages) != 1 {
		t.Fatal("retention did not remove expired history")
	}
}

func setNickname(t *testing.T, ui *WebUI, id, nickname string, status int) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"id": id, "nickname": nickname})
	w := httptest.NewRecorder()
	ui.nickname(w, httptest.NewRequest(http.MethodPost, "/api/nickname", bytes.NewReader(body)))
	if w.Code != status {
		t.Fatalf("nickname %q returned %d, want %d: %s", nickname, w.Code, status, w.Body.String())
	}
}

func TestNicknameAndPreviews(t *testing.T) {
	store, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, other := randomID()+randomID(), randomID()+randomID()
	msg := Message{ID: randomID(), PeerID: id, At: time.Now(), Incoming: true, Text: "private text"}
	if err := store.update(func(state *State) error {
		state.Peers[id] = Peer{ID: id, Hostname: "Laptop", Status: "trusted", RemoteStatus: "trusted"}
		state.Favorites = []string{"Laptop"}
		state.Messages = []storedMessage{{Message: msg}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	lan := newLAN(store, tls.Certificate{}, Identity{})
	ui := &WebUI{store: store, lan: lan}
	setNickname(t, ui, other, "Unknown", 400)
	lan.remember(device{Identity: Identity{ID: other, Hostname: "Laptop"}, Seen: time.Now()})
	setNickname(t, ui, other, "Guest", 200)
	setNickname(t, ui, other, "", 200)
	if store.peer(other).ID != "" {
		t.Fatal("clearing a discovery left an empty peer")
	}

	check := func(name string) {
		t.Helper()
		w := httptest.NewRecorder()
		ui.state(w, httptest.NewRequest(http.MethodGet, "/api/state", nil))
		var data struct {
			Peers []peerView `json:"peers"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil || len(data.Peers) != 2 {
			t.Fatal("missing peers", w.Body.String())
		}
		for _, p := range data.Peers {
			if p.ID == other && p.Nickname != "" {
				t.Fatal("nickname leaked to a different fingerprint")
			}
			if p.ID == id && (p.displayName() != name || p.LastText != msg.Text || !p.Favorite || p.Hostname != "Laptop" || p.Status != "trusted" || p.RemoteStatus != "trusted") {
				t.Fatalf("unexpected view: %+v", p)
			}
		}
	}
	check("Laptop")
	setNickname(t, ui, id, "  Sam 😀  ", 200)
	for _, invalid := range []string{"x\ny", "x\u202ey", strings.Repeat("a", 49)} {
		setNickname(t, ui, id, invalid, 400)
	}
	check("Sam 😀")
	setNickname(t, ui, id, "Pat", 200)
	check("Pat")
	setNickname(t, ui, id, "   ", 200)
	check("Laptop")
	if store.snapshot().Messages[0].Text != msg.Text {
		t.Fatal("renaming changed the message")
	}
}

func TestLocalUIProtection(t *testing.T) {
	ui := &WebUI{origin: "http://127.0.0.1:12345", token: randomID()}
	handler := ui.protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	for _, tc := range []struct {
		host, origin, token string
		status              int
	}{
		{"127.0.0.1:12345", "http://127.0.0.1:12345", ui.token, 200},
		{"127.0.0.1:12345", "http://127.0.0.1:12345", "", 401},
		{"127.0.0.1:12345", "https://example.com", ui.token, 403},
		{"127.0.0.1:12345", "", ui.token, 403},
		{"example.com", "http://127.0.0.1:12345", ui.token, 403},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/send", nil)
		req.Host = tc.host
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("X-Lan-Token", tc.token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Errorf("host %s origin %s returned %d, wanted %d", tc.host, tc.origin, w.Code, tc.status)
		}
	}
	proxyRequest := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
	proxyResponse := httptest.NewRecorder()
	handler.ServeHTTP(proxyResponse, proxyRequest)
	if proxyResponse.Code != http.StatusForbidden {
		t.Fatal("local UI accepted a proxy-form request")
	}
}

func TestWebLink(t *testing.T) {
	for _, address := range []string{
		"https://example.com/search?q=hello%20world&lang=en#results",
		"http://192.168.1.20:8080/docs",
		"https://[::1]/",
	} {
		if got, err := webLink(address); err != nil || got != address {
			t.Errorf("webLink(%q) = %q, %v", address, got, err)
		}
	}
	for _, address := range []string{
		"javascript:alert(1)", "file:///C:/test.txt", "data:text/plain,hello",
		"ms-settings:privacy", "//example.com", "https:example.com", "http:///path",
		"https://user@example.com", "https://example.com:99999", "http://example.com:",
		"https://example.com/\r\n", `https://example.com\folder`, `https://example.com/"`,
	} {
		if _, err := webLink(address); err == nil {
			t.Errorf("accepted invalid link %q", address)
		}
	}
}

func TestAndroidStorageAndServiceSettings(t *testing.T) {
	dir := t.TempDir()
	media := filepath.Join(dir, "attachments")
	store, err := openStore(dir, media, &AndroidSettings{Background: true, AutoSave: true, Folder: "LanMessenger"})
	if err != nil {
		t.Fatal(err)
	}
	var applied int
	ui := &WebUI{store: store, onSettings: func(Settings) { applied++ }}
	save := func(s Settings, want int) {
		t.Helper()
		body, _ := json.Marshal(s)
		resp := httptest.NewRecorder()
		ui.settings(resp, httptest.NewRequest(http.MethodPost, "/api/settings", bytes.NewReader(body)))
		if resp.Code != want {
			t.Fatalf("settings got %d, wanted %d", resp.Code, want)
		}
	}
	settings := store.settings()
	settings.Android = &AndroidSettings{}
	for _, folder := range []string{"", ".", "..", "A/B", "../outside", `A\B`, "  name", "bad\x00name"} {
		settings.Android.Folder = folder
		save(settings, http.StatusBadRequest)
	}
	settings.Android.Folder = "Chat files"
	settings.MediaDir = dir
	save(settings, http.StatusBadRequest)
	settings.MediaDir = media
	settings.Startup = false
	save(settings, http.StatusOK)
	if applied != 1 {
		t.Fatalf("expected one settings event, got %d", applied)
	}
	reopened, err := openStore(dir, media, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := reopened.settings()
	if got.Startup || got.Android == nil || *got.Android != *settings.Android {
		t.Fatal("mobile settings did not survive restart")
	}
}

func TestThemePreferencePersistence(t *testing.T) {
	store, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if store.settings().Theme != "system" {
		t.Fatal("new installations should follow the system theme")
	}

	// An existing installation without the theme field must still load.
	data, err := os.ReadFile(store.path)
	if err != nil {
		t.Fatal(err)
	}
	var legacy map[string]json.RawMessage
	if err = json.Unmarshal(data, &legacy); err != nil {
		t.Fatal(err)
	}
	var legacySettings map[string]any
	if err = json.Unmarshal(legacy["settings"], &legacySettings); err != nil {
		t.Fatal(err)
	}
	delete(legacySettings, "theme")
	legacy["settings"], _ = json.Marshal(legacySettings)
	data, _ = json.Marshal(legacy)
	if err = atomicWrite(store.path, data); err != nil {
		t.Fatal(err)
	}
	store, err = newStore(filepath.Dir(store.path))
	if err != nil || store.settings().Theme != "system" {
		t.Fatal("legacy settings did not receive the default theme", err)
	}

	ui := &WebUI{store: store}
	settings := store.settings()
	settings.MediaDir = t.TempDir()
	save := func(theme string, want int) {
		t.Helper()
		settings.Theme = theme
		body, _ := json.Marshal(settings)
		req := httptest.NewRequest(http.MethodPost, "/api/settings", bytes.NewReader(body))
		response := httptest.NewRecorder()
		ui.settings(response, req)
		if response.Code != want {
			t.Fatalf("saving theme %q returned %d, wanted %d", theme, response.Code, want)
		}
	}
	save("dark", http.StatusOK)
	save("unsupported", http.StatusBadRequest)
	save("", http.StatusOK) // Older clients preserve the saved theme.
	reloaded, err := newStore(filepath.Dir(store.path))
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.settings().Theme != "dark" {
		t.Fatal("dark theme was not preserved across restart")
	}

	ui = &WebUI{store: reloaded}
	address, err := ui.start()
	if err != nil {
		t.Fatal(err)
	}
	defer ui.server.Close()
	resp, err := http.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	page, err := io.ReadAll(resp.Body)
	if err != nil || !bytes.Contains(page, []byte(`data-theme-preference="dark"`)) {
		t.Fatal("the initial HTML did not include the saved dark theme", err)
	}
}
