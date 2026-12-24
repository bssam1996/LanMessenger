package main

/*
#cgo LDFLAGS: -landroid
#include <android/multinetwork.h>
*/
import "C"

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

func main() {}

const platformWindows = false

func platformThemeChanged()         {}
func setStartup(bool, string) error { return errors.New("use Android startup settings") }
func addFirewall() error            { return errors.New("Windows only") }

type mobileSession struct {
	ui     *WebUI
	events chan any
	stop   chan struct{}
}

var mobile struct {
	sync.Mutex
	session  *mobileSession
	networks []localNetwork
}

func localNetworks() []localNetwork {
	mobile.Lock()
	defer mobile.Unlock()
	return mobile.networks // replaced wholesale, never mutated
}

// Never let Android route a LAN socket through the current default data network.
func bindNetwork(handle int64) func(string, string, syscall.RawConn) error {
	return func(_, _ string, conn syscall.RawConn) error {
		var bindErr error
		err := conn.Control(func(fd uintptr) {
			if result, e := C.android_setsocknetwork(C.net_handle_t(handle), C.int(fd)); result != 0 {
				bindErr = e
			}
		})
		if err != nil {
			return err
		}
		return bindErr
	}
}

type mobileAddress struct {
	CIDR   string
	Handle int64
}

func updateNetworks(addresses []mobileAddress) {
	var networks []localNetwork
	for _, addr := range addresses {
		ip, subnet, err := net.ParseCIDR(addr.CIDR)
		if err != nil || !privateIPv4(ip) || addr.Handle == 0 {
			continue
		}
		if prefix, bits := subnet.Mask.Size(); bits != 32 || prefix < 8 {
			continue
		}
		networks = append(networks, localNetwork{IP: ip.To4(), Subnet: subnet, control: bindNetwork(addr.Handle)})
	}
	mobile.Lock()
	mobile.networks = networks
	mobile.Unlock()
}

func validateMediaDir(dir string) error {
	mobile.Lock()
	defer mobile.Unlock()
	if mobile.session == nil || dir != mobile.session.ui.store.settings().MediaDir {
		return errors.New("Android attachments must use app storage")
	}
	return nil
}

func (s *mobileSession) emit(event any) error {
	select {
	case <-s.stop:
		return errors.New("service stopped")
	case s.events <- event:
		return nil
	}
}

func openTarget(target string) error {
	mobile.Lock()
	s := mobile.session
	mobile.Unlock()
	if s == nil {
		return errors.New("service stopped")
	}
	if target == s.ui.store.settings().MediaDir {
		return s.emit(map[string]string{"type": "folder"})
	}
	if _, err := webLink(target); err != nil {
		return err
	}
	return s.emit(map[string]string{"type": "link", "url": target})
}

func (s *mobileSession) export(m storedMessage, manual bool) error {
	prefs := s.ui.store.settings().Android
	if !manual && !prefs.AutoSave {
		return nil
	}
	return s.emit(map[string]any{
		"type": "export", "path": m.FilePath, "name": m.Filename, "mime": m.MIME,
		"folder": prefs.Folder, "tree": prefs.Tree, "manual": manual,
	})
}

func (s *mobileSession) download(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req struct {
		ID       string
		Peer     string
		Incoming bool
	}
	if err := decodeJSON(w, r, &req, 1024); err != nil {
		apiError(w, err, 400)
		return
	}
	for _, m := range s.ui.store.snapshot().Messages {
		if m.ID == req.ID && m.PeerID == req.Peer && m.Incoming == req.Incoming && m.FilePath != "" {
			if err := s.export(m, true); err != nil {
				apiError(w, err, 503)
				return
			}
			writeJSON(w, map[string]bool{"ok": true})
			return
		}
	}
	apiError(w, errors.New("attachment unavailable"), 404)
}

func startMobile(dir string) (any, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	media := filepath.Join(dir, "attachments")
	store, err := openStore(dir, media, &AndroidSettings{Background: true, AutoSave: true, Folder: "LanMessenger"})
	if err != nil {
		return nil, err
	}
	settings := store.settings()
	if settings.MediaDir != media || settings.Android == nil || !validDownloadFolder(settings.Android.Folder) {
		return nil, errors.New("invalid Android storage settings")
	}
	if err = store.prune(); err != nil {
		return nil, err
	}
	cert, identity, err := loadIdentity(dir)
	if err != nil {
		return nil, err
	}
	identity.Hostname = "Android-" + identity.ID[:8]
	lan := newLAN(store, cert, identity)
	ui := &WebUI{store: store, lan: lan}
	s := &mobileSession{ui: ui, events: make(chan any, 64), stop: make(chan struct{})}
	lan.notify = func(peer, title, body string) {
		s.emit(map[string]string{"type": "notify", "peer": peer, "title": title, "body": body})
	}
	store.onFile = func(m storedMessage) { s.export(m, false) }
	ui.exportFile = s.download
	ui.onSettings = func(prefs Settings) {
		s.emit(map[string]any{"type": "settings", "settings": prefs})
	}
	listener, err := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", lanTCPPort))
	if err != nil {
		return nil, err
	}
	if err = lan.start(listener); err != nil {
		return nil, err
	}
	address, err := ui.start()
	if err != nil {
		lan.close()
		return nil, err
	}
	mobile.Lock()
	mobile.session = s
	mobile.Unlock()
	go func() {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			select {
			case <-s.stop:
				return
			case <-t.C:
				store.prune()
			}
		}
	}()
	return map[string]any{"address": address, "settings": settings}, nil
}

// Service creation and destruction are serialized by the Android lifecycle executor.
// next blocks a dedicated worker until a local notification or UI action arrives.
func mobileCall(raw string) (any, error) {
	var request struct {
		Op        string
		Dir       string
		Addresses []mobileAddress
	}
	if err := json.Unmarshal([]byte(raw), &request); err != nil {
		return nil, err
	}
	mobile.Lock()
	s := mobile.session
	mobile.Unlock()
	switch request.Op {
	case "start":
		if s != nil {
			return nil, errors.New("already running")
		}
		return startMobile(request.Dir)
	case "networks":
		updateNetworks(request.Addresses)
	case "next":
		if s != nil {
			select {
			case event := <-s.events:
				return event, nil
			case <-s.stop:
			}
		}
		return map[string]string{"type": "stop"}, nil
	case "stop":
		if s != nil {
			mobile.Lock()
			mobile.session = nil
			mobile.networks = nil
			mobile.Unlock()
			close(s.stop)
			s.ui.server.Close()
			s.ui.lan.close()
		}
	default:
		return nil, errors.New("unknown operation")
	}
	return struct{}{}, nil
}

//export lanCall
func lanCall(request *C.char) *C.char {
	value, err := mobileCall(C.GoString(request))
	if err != nil {
		value = map[string]string{"error": err.Error()}
	}
	data, _ := json.Marshal(value)
	return C.CString(string(data))
}
