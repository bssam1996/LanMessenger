//go:build !windows && !android

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
)

const platformWindows = false

func localConfigDir() (string, error) { return os.UserConfigDir() }

func platformError(message string)      { fmt.Fprintln(os.Stderr, message) }
func platformNotify(title, body string) {}

func openTarget(target string) error {
	command := "xdg-open"
	if runtime.GOOS == "darwin" {
		command = "open"
	}
	cmd := exec.Command(command, target)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

func validateMediaDir(dir string) error {
	if !filepath.IsAbs(dir) {
		return errors.New("choose an absolute local folder path")
	}
	return nil
}

func setStartup(bool, string) error { return errors.New("Windows startup is available on Windows") }
func addFirewall() error {
	return errors.New("automatic Windows firewall configuration is available on Windows")
}
func installFirewallRules() error { return addFirewall() }

func openExistingWindow(address string) bool { return openTarget(address) == nil }

func platformThemeChanged() {}

func runTray(address, _ string, background bool, _ *Store) error {
	fmt.Println("LanMessenger:", address)
	if !background {
		openTarget(address)
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	<-signals
	return nil
}
