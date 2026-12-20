package fleet

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ProtocolVersionV2 carries inbound-centric node configurations with optional
// panel-managed TLS certificates while leaving v1 Config hashes untouched.
const ProtocolVersionV2 = 2

type ManagedCert struct {
	Certificate string `json:"certificate"`
	Key         string `json:"key"`
}

type InboundSpec struct {
	Tag     string          `json:"tag"`
	Type    string          `json:"type"`
	Listen  string          `json:"listen,omitempty"`
	Port    int             `json:"port"`
	Options json.RawMessage `json:"options,omitempty"`
	Cert    *ManagedCert    `json:"cert,omitempty"`
	Users   []Grant         `json:"users,omitempty"`
}

type BundleV2 struct {
	Inbounds []InboundSpec `json:"inbounds"`
}

func (b BundleV2) Revision() string {
	raw, _ := json.Marshal(b)
	return Hash(raw)
}

func (b BundleV2) Empty() bool {
	for _, in := range b.Inbounds {
		if len(in.Users) > 0 {
			return false
		}
	}
	return true
}

func (b BundleV2) Supported() bool {
	for _, in := range b.Inbounds {
		if in.Type != "vless" && in.Type != "hysteria2" {
			return false
		}
	}
	return true
}

func ValidateManagedCert(certPEM, keyPEM, expectedSNI string, roots *x509.CertPool) (int64, error) {
	if strings.TrimSpace(certPEM) == "" || strings.TrimSpace(keyPEM) == "" {
		return 0, errors.New("empty certificate or key")
	}
	pair, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		return 0, err
	}
	if len(pair.Certificate) == 0 {
		return 0, errors.New("missing leaf certificate")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return 0, err
	}
	chain := x509.NewCertPool()
	for _, der := range pair.Certificate[1:] {
		ca, parseErr := x509.ParseCertificate(der)
		if parseErr != nil {
			return 0, parseErr
		}
		chain.AddCert(ca)
	}
	opts := x509.VerifyOptions{
		Roots:         roots,
		Intermediates: chain,
	}
	if expectedSNI != "" {
		opts.DNSName = expectedSNI
	}
	if _, err := leaf.Verify(opts); err != nil {
		return 0, err
	}
	return leaf.NotAfter.Unix(), nil
}

func resolveLocalCertPaths(serverName, certPath, keyPath, certDir string) (string, string) {
	if certDir != "" && serverName != "" && Domain(serverName) {
		candCert := filepath.Join(certDir, serverName, "fullchain.pem")
		candKey := filepath.Join(certDir, serverName, "privkey.pem")
		if _, err := os.Stat(candCert); err == nil {
			if _, err2 := os.Stat(candKey); err2 == nil {
				return candCert, candKey
			}
		}
	}
	return certPath, keyPath
}

func (b BundleV2) Render(certPath, keyPath, certDir string) ([]byte, map[string]uint, error) {
	ins := []obj{}
	seenTags := map[string]bool{}
	ids := map[string]uint{}
	forbiddenTop := []string{"users", "type", "tag", "listen", "listen_port", "certificate_path", "key_path"}
	for _, spec := range b.Inbounds {
		if spec.Tag == "" || strings.Contains(spec.Tag, ">>>") || seenTags[spec.Tag] {
			return nil, nil, fmt.Errorf("invalid or duplicate inbound tag %q", spec.Tag)
		}
		seenTags[spec.Tag] = true
		if spec.Type != "vless" && spec.Type != "hysteria2" {
			return nil, nil, fmt.Errorf("unsupported inbound type %q", spec.Type)
		}
		if spec.Port < 1 || spec.Port > 65535 {
			return nil, nil, fmt.Errorf("invalid port %d on inbound %q", spec.Port, spec.Tag)
		}
		if spec.Listen != "" && net.ParseIP(spec.Listen) == nil {
			return nil, nil, fmt.Errorf("invalid listen address on inbound %q", spec.Tag)
		}
		if len(spec.Users) == 0 {
			continue
		}
		in := obj{}
		if len(spec.Options) > 0 {
			var err error
			in, err = decode(spec.Options)
			if err != nil {
				return nil, nil, fmt.Errorf("invalid options on inbound %q", spec.Tag)
			}
			for _, k := range forbiddenTop {
				if _, exists := in[k]; exists {
					return nil, nil, fmt.Errorf("forbidden field %q on inbound %q", k, spec.Tag)
				}
			}
		}
		listen := spec.Listen
		if listen == "" {
			listen = "0.0.0.0"
		}
		in["type"] = spec.Type
		in["tag"] = spec.Tag
		in["listen"] = listen
		in["listen_port"] = spec.Port

		// Inject TLS certificates safely (managed inline or local path).
		tlsObj, hasTLS := in["tls"].(obj)
		if hasTLS {
			if _, ok := tlsObj["certificate_path"]; ok {
				return nil, nil, fmt.Errorf("forbidden certificate_path on inbound %q", spec.Tag)
			}
			if _, ok := tlsObj["key_path"]; ok {
				return nil, nil, fmt.Errorf("forbidden key_path on inbound %q", spec.Tag)
			}
			delete(tlsObj, "certificate")
			delete(tlsObj, "key")
		}
		_, hasReality := obj(nil), false
		if hasTLS {
			if r, ok := tlsObj["reality"].(obj); ok {
				if en, _ := r["enabled"].(bool); en {
					hasReality = true
				}
			}
		}
		needsCert := spec.Type == "hysteria2"
		if !needsCert && hasTLS && !hasReality {
			if en, _ := tlsObj["enabled"].(bool); en {
				needsCert = true
			}
		}
		if needsCert {
			if !hasTLS {
				tlsObj = obj{"enabled": true}
				in["tls"] = tlsObj
			}
			if spec.Cert != nil {
				if strings.TrimSpace(spec.Cert.Certificate) == "" || strings.TrimSpace(spec.Cert.Key) == "" {
					return nil, nil, fmt.Errorf("incomplete managed certificate on inbound %q", spec.Tag)
				}
				tlsObj["certificate"] = strings.TrimSpace(spec.Cert.Certificate)
				tlsObj["key"] = strings.TrimSpace(spec.Cert.Key)
			} else {
				serverName, _ := tlsObj["server_name"].(string)
				cp, kp := resolveLocalCertPaths(serverName, certPath, keyPath, certDir)
				if cp == "" || kp == "" {
					return nil, nil, fmt.Errorf("missing certificate for inbound %q", spec.Tag)
				}
				tlsObj["certificate_path"] = cp
				tlsObj["key_path"] = kp
			}
		}

		users := []obj{}
		sorted := slices.Clone(spec.Users)
		slices.SortFunc(sorted, func(a, b Grant) int { return strings.Compare(a.Name, b.Name) })
		for _, u := range sorted {
			if !u.valid(spec.Type) {
				return nil, nil, fmt.Errorf("invalid user grant on inbound %q", spec.Tag)
			}
			if prev, exists := ids[u.Name]; exists && prev != u.ID {
				return nil, nil, fmt.Errorf("conflicting identity %q", u.Name)
			}
			ids[u.Name] = u.ID
			user := obj{"name": u.Name}
			if u.UUID != "" {
				user["uuid"] = u.UUID
				if u.Flow != "" {
					user["flow"] = u.Flow
				}
			} else {
				user["password"] = u.Password
			}
			users = append(users, user)
		}
		in["users"] = users
		ins = append(ins, in)
	}
	raw, err := json.MarshalIndent(obj{
		"inbounds":  ins,
		"outbounds": []obj{{"type": "direct", "tag": "direct"}},
		"route":     obj{"rules": []obj{{"action": "sniff"}, {"protocol": "dns", "action": "hijack-dns"}}},
	}, "", "  ")
	return raw, ids, err
}
