// Package fleet defines the narrow protocol shared by the panel and node agent.
// The panel cannot send shell commands, arbitrary file names or arbitrary routes.
package fleet

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"regexp"
	"strings"
)

type User struct{ Name, Password string }
type Config struct {
	RealityPort int
	HYPort      int
	SNI         string
	PrivateKey  string
	ShortID     string
	VLESS       []User
	HY2         []User
}
type Bytes struct{ Up, Down int64 }
type Usage map[uint]Bytes

// Wire version zero denotes a pre-negotiation peer. Config must stay
// unchanged: its JSON hash is also the deployed revision on older nodes.
const ProtocolVersion = 1

type Capabilities struct {
	Agent               string
	Kernel              string
	BuildTags           []string
	Protocols           []string
	LocalRenewal        bool
	ManagedCertificates bool
	Tasks               bool
}
type Health struct {
	Capabilities                *Capabilities `json:",omitempty"`
	Running, StatsOK, CertError bool
	Expires                     int64
	// 0 means disabled, -1 means unreachable.
	ProbeMS int64
}
type Report struct {
	Epoch    string  `json:",omitempty"`
	Protocol int     `json:",omitempty"`
	Usage    Usage   `json:",omitempty"`
	Health   *Health `json:",omitempty"`
	Applied  string
	Failure  string
}
type Response struct {
	Epoch    string `json:",omitempty"`
	Receipt  string `json:",omitempty"`
	Local    Grants `json:",omitempty"`
	Protocol int    `json:",omitempty"`
	Revision string
	Config   *Config `json:",omitempty"`
}

func Hash(b []byte) string        { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func (c Config) Revision() string { b, _ := json.Marshal(c); return Hash(b) }

var label = regexp.MustCompile("^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$")

func Domain(s string) bool {
	if len(s) > 253 || !strings.Contains(s, ".") || net.ParseIP(s) != nil {
		return false
	}
	for _, l := range strings.Split(s, ".") {
		if !label.MatchString(l) {
			return false
		}
	}
	return true
}
func (c Config) Empty() bool { return len(c.VLESS)+len(c.HY2) == 0 }
func (c Config) Render(cert, key string) ([]byte, error) {
	if !Domain(c.SNI) || c.RealityPort < 1 || c.HYPort < 1 || c.RealityPort > 65535 || c.HYPort > 65535 {
		return nil, errors.New("invalid node parameters")
	}
	type obj = map[string]any
	ins := []obj{}
	if len(c.VLESS) > 0 {
		users := []obj{}
		for _, u := range c.VLESS {
			users = append(users, obj{"name": u.Name, "uuid": u.Password, "flow": "xtls-rprx-vision"})
		}
		ins = append(ins, obj{"type": "vless", "tag": "reality", "listen": "0.0.0.0", "listen_port": c.RealityPort, "users": users,
			"tls": obj{"enabled": true, "server_name": c.SNI, "reality": obj{"enabled": true, "private_key": c.PrivateKey, "short_id": []string{c.ShortID}, "handshake": obj{"server": c.SNI, "server_port": 443}}}})
	}
	if len(c.HY2) > 0 {
		if cert == "" || key == "" {
			return nil, errors.New("missing HY2 certificate")
		}
		users := []obj{}
		for _, u := range c.HY2 {
			users = append(users, obj{"name": u.Name, "password": u.Password})
		}
		ins = append(ins, obj{"type": "hysteria2", "tag": "hy2", "listen": "0.0.0.0", "listen_port": c.HYPort, "users": users,
			"tls": obj{"enabled": true, "certificate_path": cert, "key_path": key}})
	}
	return json.MarshalIndent(obj{"inbounds": ins, "outbounds": []obj{{"type": "direct", "tag": "direct"}}, "route": obj{"rules": []obj{{"action": "sniff"}, {"protocol": "dns", "action": "hijack-dns"}}}}, "", "  ")
}
