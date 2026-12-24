package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Settings struct {
	Android       *AndroidSettings `json:"android,omitempty"`
	MediaDir      string           `json:"mediaDir"`
	RetentionDays int              `json:"retentionDays"`
	MaxFileMB     int              `json:"maxFileMB"`
	Startup       bool             `json:"startup"`
	Notifications bool             `json:"notifications"`
	Theme         string           `json:"theme"`
}

type AndroidSettings struct {
	Tree       string `json:"tree,omitempty"`
	Background bool   `json:"background"`
	AutoSave   bool   `json:"autoSave"`
	Folder     string `json:"folder"`
}

type Peer struct {
	ID           string `json:"id"`
	Hostname     string `json:"hostname"`
	Nickname     string `json:"nickname,omitempty"` // local only, never part of Identity
	Status       string `json:"status"`             // empty for a named discovery, pending, trusted, blocked
	IP           string `json:"ip,omitempty"`
	RemoteStatus string `json:"remoteStatus,omitempty"`
}

func (p Peer) displayName() string {
	if p.Nickname != "" {
		return p.Nickname
	}
	return p.Hostname
}

type Message struct {
	ID       string    `json:"id"`
	PeerID   string    `json:"peerId"`
	Incoming bool      `json:"incoming"`
	At       time.Time `json:"at"`
	Text     string    `json:"text,omitempty"`
	Filename string    `json:"filename,omitempty"`
	Size     int64     `json:"size,omitempty"`
	MIME     string    `json:"mime,omitempty"`
}

// Paths are kept in the on-disk representation and excluded from API responses.
type storedMessage struct {
	Message
	FilePath string `json:"filePath,omitempty"`
}

type State struct {
	Settings  Settings        `json:"settings"`
	Peers     map[string]Peer `json:"peers"`
	Favorites []string        `json:"favorites"`
	Messages  []storedMessage `json:"messages"`
}

type Store struct {
	onFile func(storedMessage)
	mu     sync.Mutex
	path   string
	state  State
}

func newStore(dir string) (*Store, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return openStore(dir, filepath.Join(home, "Downloads", "LanMessenger"), nil)
}

func openStore(dir, media string, android *AndroidSettings) (*Store, error) {
	s := &Store{path: filepath.Join(dir, "state.json")}
	s.state = State{
		Settings: Settings{
			MediaDir: media, Android: android,
			MaxFileMB: 100, Startup: true, Notifications: true, Theme: "system",
		},
		Peers: make(map[string]Peer), Favorites: []string{}, Messages: []storedMessage{},
	}
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, s.saveLocked()
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, &s.state); err != nil {
		return nil, err
	}
	if s.state.Peers == nil {
		s.state.Peers = make(map[string]Peer)
	}
	if !validTheme(s.state.Settings.Theme) {
		s.state.Settings.Theme = "system"
	}
	return s, nil
}

func validTheme(theme string) bool {
	return theme == "system" || theme == "light" || theme == "dark"
}

func randomID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func validID(id string, length int) bool {
	b, err := hex.DecodeString(id)
	return err == nil && len(b) == length && id == strings.ToLower(id)
}

func atomicWrite(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (s *Store) saveLocked() error {
	data, err := json.Marshal(s.state)
	if err != nil {
		return err
	}
	return atomicWrite(s.path, data)
}

func (s *Store) update(fn func(*State) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	before, err := json.Marshal(s.state)
	if err != nil {
		return err
	}
	if err = fn(&s.state); err == nil {
		err = s.saveLocked()
	}
	if err != nil {
		// Restore the in-memory view if the change could not be committed.
		var restored State
		if json.Unmarshal(before, &restored) == nil {
			s.state = restored
		}
	}
	return err
}

func (s *Store) snapshot() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.state
	state.Peers = make(map[string]Peer, len(s.state.Peers))
	for id, peer := range s.state.Peers {
		state.Peers[id] = peer
	}
	state.Messages = append([]storedMessage{}, s.state.Messages...)
	state.Favorites = append([]string{}, s.state.Favorites...)
	return state
}

func (s *Store) peer(id string) Peer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.Peers[id]
}

func (s *Store) settings() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.Settings
}

func (s *Store) record(m storedMessage) (bool, error) {
	added := false
	err := s.update(func(state *State) error {
		if m.Incoming && state.Peers[m.PeerID].Status != "trusted" {
			return errors.New("device is no longer trusted")
		}
		for _, existing := range state.Messages {
			if existing.ID == m.ID && existing.PeerID == m.PeerID && existing.Incoming == m.Incoming {
				return nil
			}
		}
		state.Messages = append(state.Messages, m)
		added = true
		return nil
	})
	if added && err == nil && m.FilePath != "" && s.onFile != nil {
		s.onFile(m)
	}
	return added && err == nil, err
}

func (s *Store) prune() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Settings.RetentionDays <= 0 {
		return nil
	}
	cutoff := time.Now().AddDate(0, 0, -s.state.Settings.RetentionDays)
	kept := make([]storedMessage, 0, len(s.state.Messages))
	for _, m := range s.state.Messages {
		if !m.At.Before(cutoff) {
			kept = append(kept, m)
		}
	}
	if len(kept) == len(s.state.Messages) {
		return nil
	}
	old := s.state.Messages
	s.state.Messages = kept
	if err := s.saveLocked(); err != nil {
		s.state.Messages = old
		return err
	}
	return nil
}
