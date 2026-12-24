//go:build !android

package main

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	background := flag.Bool("background", false, "start in the Windows notification area")
	dataDir := flag.String("data-dir", "", "use a different local data directory")
	firewall := flag.Bool("firewall-add", false, "internal elevated Windows firewall helper")
	noStartup := flag.Bool("no-startup", false, "skip updating Windows startup registration for this launch")
	flag.Parse()
	if *firewall {
		if err := installFirewallRules(); err != nil {
			platformError(err.Error())
			os.Exit(1)
		}
		return
	}
	if err := run(*background, *dataDir, *noStartup); err != nil {
		platformError(err.Error())
		os.Exit(1)
	}
}

func run(background bool, dir string, noStartup bool) error {
	if dir == "" {
		config, err := localConfigDir()
		if err != nil {
			return err
		}
		dir = filepath.Join(config, "LanMessenger")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if err = validateMediaDir(dir); err != nil {
		return err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	instancePath := filepath.Join(dir, "instance")
	listener, err := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", lanTCPPort))
	if err != nil {
		for i := 0; i < 5; i++ {
			if existingInstance(instancePath, !background) {
				return nil
			}
			time.Sleep(300 * time.Millisecond)
		}
		return fmt.Errorf("LanMessenger could not listen on LAN port %d: %w", lanTCPPort, err)
	}
	defer listener.Close()
	store, err := newStore(dir)
	if err != nil {
		return fmt.Errorf("could not open local history: %w", err)
	}
	if err = store.prune(); err != nil {
		return err
	}
	cert, identity, err := loadIdentity(dir)
	if err != nil {
		return fmt.Errorf("could not load device identity: %w", err)
	}
	lan := newLAN(store, cert, identity)
	lan.notify = func(_, title, body string) { platformNotify(title, body) }
	if err = lan.start(listener); err != nil {
		return fmt.Errorf("could not start LAN discovery: %w", err)
	}
	defer lan.close()
	ui := &WebUI{store: store, lan: lan}
	if platformWindows && !noStartup && store.settings().Startup {
		if err = setStartup(true, dir); err != nil {
			ui.startupError = err.Error()
		}
	}
	address, err := ui.start()
	if err != nil {
		return err
	}
	defer ui.server.Close()
	if err = atomicWrite(instancePath, []byte(address)); err != nil {
		return err
	}
	defer os.Remove(instancePath)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				store.prune()
			}
		}
	}()
	return runTray(address, dir, background, store)
}

func existingInstance(path string, open bool) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	address := strings.TrimSpace(string(data))
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "http" || parsed.Hostname() != "127.0.0.1" ||
		parsed.Port() == "" || parsed.User != nil || !validID(parsed.Fragment, 32) {
		return false
	}
	client := &http.Client{
		Timeout: time.Second, Transport: &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirect refused") },
	}
	request, err := http.NewRequest(http.MethodGet, "http://"+parsed.Host+"/api/state", nil)
	if err != nil {
		return false
	}
	request.Header.Set("X-Lan-Token", parsed.Fragment)
	response, err := client.Do(request)
	if err != nil {
		return false
	}
	response.Body.Close()
	return response.StatusCode == http.StatusOK && (!open || openExistingWindow(address))
}
