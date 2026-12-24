package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	lanTCPPort      = 47321
	lanUDPPort      = 47322
	protocolVersion = 1
	maxTextBytes    = 64 * 1024
)

type Identity struct {
	ID       string `json:"id"`
	Hostname string `json:"hostname"`
}

type discoveryPacket struct {
	Identity
	Version int  `json:"version"`
	Reply   bool `json:"reply,omitempty"`
}

type device struct {
	Identity
	IP   string    `json:"ip"`
	Seen time.Time `json:"seen"`
}

type LAN struct {
	identity Identity
	cert     tls.Certificate
	store    *Store
	mu       sync.Mutex
	devices  map[string]device
	notify   func(peerID, title, body string)
	udp      *net.UDPConn
	server   *http.Server
	stop     chan struct{}
}

func certificateID(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return hex.EncodeToString(sum[:])
}

func loadIdentity(dir string) (tls.Certificate, Identity, error) {
	path := filepath.Join(dir, "identity.pem")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		pub, priv, genErr := ed25519.GenerateKey(rand.Reader)
		if genErr != nil {
			return tls.Certificate{}, Identity{}, genErr
		}
		serial, genErr := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
		if genErr != nil {
			return tls.Certificate{}, Identity{}, genErr
		}
		template := &x509.Certificate{
			SerialNumber: serial, Subject: pkix.Name{CommonName: "LanMessenger"},
			NotBefore: time.Now().Add(-24 * time.Hour), NotAfter: time.Now().AddDate(50, 0, 0),
			KeyUsage:    x509.KeyUsageDigitalSignature,
			ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		}
		der, genErr := x509.CreateCertificate(rand.Reader, template, template, pub, priv)
		if genErr != nil {
			return tls.Certificate{}, Identity{}, genErr
		}
		key, genErr := x509.MarshalPKCS8PrivateKey(priv)
		if genErr != nil {
			return tls.Certificate{}, Identity{}, genErr
		}
		data = append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})...)
		err = atomicWrite(path, data)
	}
	if err != nil {
		return tls.Certificate{}, Identity{}, err
	}
	cert, err := tls.X509KeyPair(data, data)
	if err != nil {
		return tls.Certificate{}, Identity{}, err
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return tls.Certificate{}, Identity{}, err
	}
	hostname, err := os.Hostname()
	if err != nil || !validHostname(hostname) {
		hostname = "LanMessenger"
	}
	return cert, Identity{ID: certificateID(leaf), Hostname: hostname}, nil
}

func validHostname(name string) bool {
	if name == "" || len(name) > 255 || !utf8.ValidString(name) {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) || unicode.IsSpace(r) || r == '/' || r == '\\' {
			return false
		}
	}
	return true
}

func validateCertificate(state tls.ConnectionState, expected string) error {
	if len(state.PeerCertificates) != 1 {
		return errors.New("device must present one identity certificate")
	}
	cert := state.PeerCertificates[0]
	if _, ok := cert.PublicKey.(ed25519.PublicKey); !ok {
		return errors.New("unsupported device key")
	}
	now := time.Now()
	if now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
		return errors.New("expired device certificate")
	}
	if err := cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature); err != nil {
		return err
	}
	if expected != "" && certificateID(cert) != expected {
		return errors.New("device identity has changed")
	}
	return nil
}

type localNetwork struct {
	IP     net.IP
	Subnet *net.IPNet
	// Android binds outgoing traffic to this specific Wi-Fi or Ethernet network.
	control func(string, string, syscall.RawConn) error
}

func privateIPv4(ip net.IP) bool {
	return ip.To4() != nil && (ip.IsPrivate() || ip.IsLinkLocalUnicast())
}

func broadcastAddress(subnet *net.IPNet) net.IP {
	ip := make(net.IP, 4)
	for i := range ip {
		ip[i] = subnet.IP[i] | ^subnet.Mask[i]
	}
	return ip
}

func matchingNetwork(remote, local net.IP, networks []localNetwork) (localNetwork, bool) {
	if !privateIPv4(remote) {
		return localNetwork{}, false
	}
	for _, network := range networks {
		if local != nil && !network.IP.Equal(local) {
			continue
		}
		if network.Subnet.Contains(remote) && !remote.Equal(network.IP) {
			ones, _ := network.Subnet.Mask.Size()
			if ones < 31 && (remote.Equal(network.Subnet.IP) || remote.Equal(broadcastAddress(network.Subnet))) {
				continue
			}
			return network, true
		}
	}
	return localNetwork{}, false
}

type lanListener struct{ net.Listener }

func (l lanListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		remote := conn.RemoteAddr().(*net.TCPAddr).IP
		local := conn.LocalAddr().(*net.TCPAddr).IP
		if _, ok := matchingNetwork(remote, local, localNetworks()); ok {
			return conn, nil
		}
		conn.Close()
	}
}

func newLAN(store *Store, cert tls.Certificate, identity Identity) *LAN {
	return &LAN{store: store, cert: cert, identity: identity, devices: make(map[string]device), stop: make(chan struct{})}
}

func (l *LAN) start(listener net.Listener) error {
	var err error
	l.udp, err = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: lanUDPPort})
	if err != nil {
		listener.Close()
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/identity", l.handleIdentity)
	mux.HandleFunc("/hello", l.handleHello)
	mux.HandleFunc("/status", l.handleStatus)
	mux.HandleFunc("/message", l.handleMessage)
	mux.HandleFunc("/file", l.handleFile)
	l.server = &http.Server{
		Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Minute,
		WriteTimeout: 15 * time.Minute, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 16 * 1024,
		TLSConfig: &tls.Config{
			Certificates: []tls.Certificate{l.cert}, MinVersion: tls.VersionTLS13,
			ClientAuth: tls.RequireAnyClientCert, NextProtos: []string{"http/1.1"},
			VerifyConnection: func(s tls.ConnectionState) error { return validateCertificate(s, "") },
		},
	}
	go l.server.ServeTLS(lanListener{listener}, "", "")
	go l.listenDiscovery()
	go l.announceLoop()
	go l.refreshLoop()
	return nil
}

func (l *LAN) close() {
	close(l.stop)
	l.udp.Close()
	l.server.Close()
}

// Some Wi-Fi access points deliver broadcasts in only one direction. Reply
// directly to the packet source on the fixed discovery port, never to a reply.
type discoveryReplies map[string]time.Time

func (recent discoveryReplies) allow(ip string, reply bool, now time.Time) bool {
	if reply || now.Before(recent[ip]) {
		return false
	}
	if len(recent) >= 512 {
		for address, until := range recent {
			if !now.Before(until) {
				delete(recent, address)
			}
		}
		if len(recent) >= 512 {
			return false
		}
	}
	recent[ip] = now.Add(15 * time.Second)
	return true
}

func (l *LAN) listenDiscovery() {
	buffer := make([]byte, 2048)
	recent := make(discoveryReplies)
	response, _ := json.Marshal(discoveryPacket{Identity: l.identity, Version: protocolVersion, Reply: true})
	for {
		n, addr, err := l.udp.ReadFromUDP(buffer)
		if err != nil {
			return
		}
		network, ok := matchingNetwork(addr.IP, nil, localNetworks())
		if !ok {
			continue
		}
		var packet discoveryPacket
		if json.Unmarshal(buffer[:n], &packet) != nil || packet.Version != protocolVersion ||
			!validID(packet.ID, 32) || !validHostname(packet.Hostname) || packet.ID == l.identity.ID {
			continue
		}
		now := time.Now()
		l.remember(device{Identity: packet.Identity, IP: addr.IP.String(), Seen: now})
		if recent.allow(addr.IP.String(), packet.Reply, now) {
			sendDiscovery(network, addr.IP, response)
		}
	}
}

func (l *LAN) remember(d device) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.devices) >= 512 {
		for id, existing := range l.devices {
			if time.Since(existing.Seen) > time.Minute {
				delete(l.devices, id)
			}
		}
	}
	if _, exists := l.devices[d.ID]; !exists && len(l.devices) >= 512 {
		return
	}
	l.devices[d.ID] = d
}

func (l *LAN) activeDevices() map[string]device {
	l.mu.Lock()
	defer l.mu.Unlock()
	devices := make(map[string]device)
	for id, d := range l.devices {
		if time.Since(d.Seen) <= 25*time.Second {
			devices[id] = d
		}
	}
	return devices
}

func sendDiscovery(network localNetwork, address net.IP, packet []byte) {
	dialer := net.Dialer{LocalAddr: &net.UDPAddr{IP: network.IP}, Control: network.control}
	dst := net.UDPAddr{IP: address, Port: lanUDPPort}
	conn, err := dialer.Dial("udp4", dst.String())
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetWriteDeadline(time.Now().Add(time.Second))
	conn.Write(packet)
}

func (l *LAN) announceLoop() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		packet, _ := json.Marshal(discoveryPacket{Identity: l.identity, Version: protocolVersion})
		for _, network := range localNetworks() {
			ones, _ := network.Subnet.Mask.Size()
			if ones >= 31 {
				continue
			}
			sendDiscovery(network, broadcastAddress(network.Subnet), packet)
		}
		select {
		case <-l.stop:
			return
		case <-ticker.C:
		}
	}
}

func (l *LAN) client(ip, expected string, timeout time.Duration) (*http.Client, error) {
	address := net.ParseIP(ip)
	network, ok := matchingNetwork(address, nil, localNetworks())
	if !ok {
		return nil, errors.New("address must belong to a directly connected private IPv4 subnet")
	}
	dialer := &net.Dialer{Timeout: 4 * time.Second, LocalAddr: &net.TCPAddr{IP: network.IP}, Control: network.control}
	transport := &http.Transport{
		DisableKeepAlives: true, TLSHandshakeTimeout: 5 * time.Second,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			// Only dial the explicitly validated numeric IP. DNS and proxies are never used.
			if _, allowed := matchingNetwork(address, network.IP, localNetworks()); !allowed {
				return nil, errors.New("LAN address is no longer available")
			}
			return dialer.DialContext(ctx, "tcp4", net.JoinHostPort(address.String(), fmt.Sprint(lanTCPPort)))
		},
		TLSClientConfig: &tls.Config{
			Certificates: []tls.Certificate{l.cert}, MinVersion: tls.VersionTLS13,
			InsecureSkipVerify: true, // Device public-key verification replaces CA and DNS verification.
			VerifyConnection:   func(s tls.ConnectionState) error { return validateCertificate(s, expected) },
		},
	}
	return &http.Client{
		Transport: transport, Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

func remoteURL(ip, path string) string {
	return "https://" + net.JoinHostPort(ip, fmt.Sprint(lanTCPPort)) + path
}

func (l *LAN) lookup(ip, expected string) (device, error) {
	client, err := l.client(ip, expected, 8*time.Second)
	if err != nil {
		return device{}, err
	}
	resp, err := client.Get(remoteURL(ip, "/identity"))
	if err != nil {
		return device{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return device{}, errors.New("device identity unavailable")
	}
	var identity Identity
	if err = json.NewDecoder(io.LimitReader(resp.Body, 2048)).Decode(&identity); err != nil {
		return device{}, err
	}
	if !validHostname(identity.Hostname) || identity.ID != certificateID(resp.TLS.PeerCertificates[0]) || identity.ID == l.identity.ID {
		return device{}, errors.New("invalid device identity")
	}
	d := device{Identity: identity, IP: ip, Seen: time.Now()}
	l.remember(d)
	return d, nil
}

func remoteID(r *http.Request) string {
	return certificateID(r.TLS.PeerCertificates[0])
}

func requestIP(r *http.Request) string {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}

func (l *LAN) handleIdentity(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	writeJSON(w, l.identity)
}

func (l *LAN) handleHello(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	id := remoteID(r)
	var identity Identity
	if decodeJSON(w, r, &identity, 2048) != nil || identity.ID != id || id == l.identity.ID || !validHostname(identity.Hostname) {
		http.Error(w, "invalid identity", 400)
		return
	}
	var peer Peer
	newRequest := false
	err := l.store.update(func(state *State) error {
		peer = state.Peers[id]
		if peer.Status == "" {
			if peer.ID == "" && len(state.Peers) >= 1024 {
				return errors.New("device limit reached")
			}
			peer.ID, peer.Status = id, "pending"
			newRequest = true
		}
		peer.Hostname = identity.Hostname
		peer.IP = requestIP(r)
		state.Peers[id] = peer
		return nil
	})
	if err != nil {
		http.Error(w, "unable to save connection request", 500)
		return
	}
	l.remember(device{Identity: identity, IP: peer.IP, Seen: time.Now()})
	if newRequest {
		l.alert(peer.ID, "Connection request", peer.displayName()+" wants to connect")
	}
	writeJSON(w, map[string]string{"status": peer.Status})
}

func (l *LAN) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	status := l.store.peer(remoteID(r)).Status
	if status == "" {
		status = "unknown"
	}
	writeJSON(w, map[string]string{"status": status})
}

func (l *LAN) addressFor(id string) string {
	if d, ok := l.activeDevices()[id]; ok {
		return d.IP
	}
	return l.store.peer(id).IP
}

func (l *LAN) connect(id, ip string) (Peer, error) {
	if ip == "" {
		ip = l.addressFor(id)
	}
	d, err := l.lookup(ip, id)
	if err != nil {
		return Peer{}, err
	}
	if l.store.peer(d.ID).Status == "blocked" {
		return Peer{}, errors.New("unblock this device first")
	}
	// The local user initiated the request and explicitly allows replies.
	err = l.store.update(func(state *State) error {
		p := state.Peers[d.ID]
		if p.Status == "blocked" {
			return errors.New("unblock this device first")
		}
		p.ID, p.Hostname, p.IP, p.Status = d.ID, d.Hostname, d.IP, "trusted"
		p.RemoteStatus = "unknown"
		state.Peers[d.ID] = p
		return nil
	})
	if err != nil {
		return Peer{}, err
	}
	client, err := l.client(d.IP, d.ID, 8*time.Second)
	if err != nil {
		return Peer{}, err
	}
	body, _ := json.Marshal(l.identity)
	resp, err := client.Post(remoteURL(d.IP, "/hello"), "application/json", bytes.NewReader(body))
	if err != nil {
		return Peer{}, err
	}
	defer resp.Body.Close()
	status, err := readStatus(resp)
	if err != nil {
		return Peer{}, err
	}
	err = l.saveRemoteStatus(d.ID, status)
	return l.store.peer(d.ID), err
}

func readStatus(resp *http.Response) (string, error) {
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("device returned HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2048)).Decode(&payload); err != nil {
		return "", err
	}
	switch payload.Status {
	case "", "unknown", "trusted", "pending", "blocked":
		return payload.Status, nil
	default:
		return "", errors.New("invalid device response")
	}
}

func (l *LAN) saveRemoteStatus(id, status string) error {
	if l.store.peer(id).RemoteStatus == status {
		return nil
	}
	return l.store.update(func(state *State) error {
		peer, ok := state.Peers[id]
		if ok {
			peer.RemoteStatus = status
			state.Peers[id] = peer
		}
		return nil
	})
}

func (l *LAN) refreshLoop() {
	ticker := time.NewTicker(6 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-l.stop:
			return
		case <-ticker.C:
			active := l.activeDevices()
			for id, p := range l.store.snapshot().Peers {
				if p.Status != "trusted" || active[id].IP == "" {
					continue
				}
				select {
				case <-l.stop:
					return
				default:
				}
				client, err := l.client(active[id].IP, id, 4*time.Second)
				if err != nil {
					continue
				}
				resp, err := client.Get(remoteURL(active[id].IP, "/status"))
				if err != nil {
					continue
				}
				status, err := readStatus(resp)
				resp.Body.Close()
				if err == nil {
					l.saveRemoteStatus(id, status)
				}
			}
		}
	}
}

func (l *LAN) alert(peerID, title, body string) {
	if l.notify != nil && l.store.settings().Notifications {
		l.notify(peerID, title, body)
	}
}

type wireMessage struct {
	ID       string `json:"id"`
	Text     string `json:"text,omitempty"`
	Filename string `json:"filename,omitempty"`
	Size     int64  `json:"size,omitempty"`
}

func (l *LAN) authorize(w http.ResponseWriter, r *http.Request) (Peer, bool) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return Peer{}, false
	}
	peer := l.store.peer(remoteID(r))
	if peer.Status != "trusted" {
		http.Error(w, "connection approval required", 403)
		return Peer{}, false
	}
	return peer, true
}

func (l *LAN) handleMessage(w http.ResponseWriter, r *http.Request) {
	peer, ok := l.authorize(w, r)
	if !ok {
		return
	}
	var msg wireMessage
	if decodeJSON(w, r, &msg, maxTextBytes*6+1024) != nil || !validID(msg.ID, 16) || !validText(msg.Text) {
		http.Error(w, "invalid message", 400)
		return
	}
	m := storedMessage{Message: Message{ID: msg.ID, PeerID: peer.ID, Incoming: true, At: time.Now(), Text: msg.Text}}
	added, err := l.store.record(m)
	if err != nil {
		http.Error(w, "unable to save message", 500)
		return
	}
	if added {
		l.alert(peer.ID, peer.displayName(), msg.Text)
	}
	writeJSON(w, map[string]bool{"received": true})
}

func validText(s string) bool {
	return utf8.ValidString(s) && len(s) <= maxTextBytes && strings.TrimSpace(s) != ""
}

func (l *LAN) handleFile(w http.ResponseWriter, r *http.Request) {
	peer, ok := l.authorize(w, r)
	if !ok {
		return
	}
	var msg wireMessage
	header, err := base64.RawURLEncoding.DecodeString(r.Header.Get("X-Lan-File"))
	if err != nil || json.Unmarshal(header, &msg) != nil || !validID(msg.ID, 16) ||
		msg.Size < 0 || msg.Size != r.ContentLength || msg.Filename == "" {
		http.Error(w, "invalid file metadata", 400)
		return
	}
	limit := int64(l.store.settings().MaxFileMB) * 1024 * 1024
	if msg.Size > limit {
		http.Error(w, "file exceeds receiver limit", 413)
		return
	}
	m, err := saveAttachment(l.store.settings().MediaDir, msg.Filename, msg.Size, io.LimitReader(r.Body, limit+1))
	if err != nil {
		http.Error(w, "unable to save file", 400)
		return
	}
	m.ID, m.PeerID, m.Incoming, m.At = msg.ID, peer.ID, true, time.Now()
	added, err := l.store.record(m)
	if !added {
		os.Remove(m.FilePath)
	}
	if err != nil {
		http.Error(w, "unable to save file history", 500)
		return
	}
	if added {
		l.alert(peer.ID, l.store.peer(peer.ID).displayName(), "Received "+m.Filename)
	}
	writeJSON(w, map[string]bool{"received": true})
}

func (l *LAN) send(peerID string, m storedMessage) error {
	peer := l.store.peer(peerID)
	if peer.Status != "trusted" {
		return errors.New("connect to this device first")
	}
	ip := l.addressFor(peerID)
	client, err := l.client(ip, peerID, 15*time.Minute)
	if err != nil {
		return err
	}
	wire := wireMessage{ID: m.ID, Text: m.Text, Filename: m.Filename, Size: m.Size}
	payload, _ := json.Marshal(wire)
	var request *http.Request
	if m.FilePath == "" {
		request, err = http.NewRequest(http.MethodPost, remoteURL(ip, "/message"), bytes.NewReader(payload))
		if err == nil {
			request.Header.Set("Content-Type", "application/json")
		}
	} else {
		file, openErr := os.Open(m.FilePath)
		if openErr != nil {
			return openErr
		}
		defer file.Close()
		request, err = http.NewRequest(http.MethodPost, remoteURL(ip, "/file"), file)
		if err == nil {
			request.ContentLength = m.Size
			request.Header.Set("X-Lan-File", base64.RawURLEncoding.EncodeToString(payload))
			request.Header.Set("Content-Type", "application/octet-stream")
			if m.Size == 0 {
				request.Body = http.NoBody
			}
		}
	}
	if err != nil {
		return err
	}
	resp, err := client.Do(request)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 403 {
		l.saveRemoteStatus(peerID, "unknown")
		return errors.New("the other device must approve your connection")
	}
	if resp.StatusCode == 413 {
		return errors.New("file exceeds the other device's attachment limit")
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("delivery failed (HTTP %d)", resp.StatusCode)
	}
	_, err = l.store.record(m)
	return err
}
