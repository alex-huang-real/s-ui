package service

import (
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/alireza0/s-ui/database/model"
	"github.com/alireza0/s-ui/internal/fleet"
	"gorm.io/gorm"
)

func clientHasInbound(c model.Client, inboundID uint) bool {
	if len(c.Inbounds) == 0 {
		return false
	}
	var ids []uint
	if json.Unmarshal(c.Inbounds, &ids) != nil {
		return false
	}
	return slices.Contains(ids, inboundID)
}

func addClientInbound(tx *gorm.DB, clientID uint, inboundID uint) error {
	var c model.Client
	if err := tx.Select("id, inbounds").First(&c, clientID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	var ids []uint
	if len(c.Inbounds) > 0 && json.Unmarshal(c.Inbounds, &ids) != nil {
		return nil
	}
	if slices.Contains(ids, inboundID) {
		return nil
	}
	ids = append(ids, inboundID)
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	return tx.Model(&model.Client{}).Where("id = ?", clientID).Update("inbounds", json.RawMessage(raw)).Error
}

// MigrateRemoteNodes idempotently copies legacy RemoteNode.Spec metadata
// (Host, Enabled, Reality/HY2 inbounds, client assignments) into the unified
// RemoteNode/Inbound schema while leaving Spec intact for v1 agents.
func MigrateRemoteNodes(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var nodes []model.RemoteNode
		if err := tx.Order("id").Find(&nodes).Error; err != nil {
			return err
		}
		for _, n := range nodes {
			if strings.TrimSpace(n.Spec) == "" {
				continue
			}
			var s NodeSpec
			if json.Unmarshal([]byte(n.Spec), &s) != nil || !s.Valid() {
				continue
			}
			if n.Host == "" && s.Host != "" {
				if err := tx.Model(&model.RemoteNode{}).Where("id = ?", n.ID).
					Updates(map[string]any{"host": s.Host, "enabled": s.Enabled}).Error; err != nil {
					return err
				}
			}
			derive := func(label string) []byte {
				m := hmac.New(sha256.New, []byte(n.Seed))
				m.Write([]byte(label))
				return m.Sum(nil)
			}
			if s.RealityPort > 0 {
				tag := fmt.Sprintf("remote-%d-%s-reality", n.ID, s.Name)
				var existing int64
				if err := tx.Model(&model.Inbound{}).Where("tag = ?", tag).Count(&existing).Error; err != nil {
					return err
				}
				if existing == 0 {
					key, err := ecdh.X25519().NewPrivateKey(derive("reality"))
					if err != nil {
						return err
					}
					handshakePort := s.RealityHandshakePort
					if handshakePort == 0 {
						handshakePort = 443
					}
					listen := s.Listen
					if listen == "" {
						listen = "0.0.0.0"
					}
					enc := base64.RawURLEncoding.EncodeToString
					opts, _ := json.Marshal(map[string]any{
						"listen":      listen,
						"listen_port": s.RealityPort,
					})
					tlsServer, _ := json.Marshal(map[string]any{
						"enabled":     true,
						"server_name": s.SNI,
						"reality": map[string]any{
							"enabled":     true,
							"private_key": enc(key.Bytes()),
							"short_id":    []string{hex.EncodeToString(derive("sid")[:8])},
							"handshake":   map[string]any{"server": s.SNI, "server_port": handshakePort},
						},
					})
					tlsRow := model.Tls{
						Name:       tag + "-tls",
						CertSource: "local",
						Server:     tlsServer,
						Client:     json.RawMessage(`{}`),
					}
					if err := tx.Create(&tlsRow).Error; err != nil {
						return err
					}
					in := model.Inbound{
						NodeId:  n.ID,
						Type:    "vless",
						Tag:     tag,
						Enable:  s.Enabled,
						TlsId:   tlsRow.Id,
						Options: opts,
					}
					if err := tx.Create(&in).Error; err != nil {
						return err
					}
					for _, cid := range s.RealityClients {
						if err := addClientInbound(tx, cid, in.Id); err != nil {
							return err
						}
					}
				}
			}
			if s.HYPort > 0 {
				tag := fmt.Sprintf("remote-%d-%s-hy2", n.ID, s.Name)
				var existing int64
				if err := tx.Model(&model.Inbound{}).Where("tag = ?", tag).Count(&existing).Error; err != nil {
					return err
				}
				if existing == 0 {
					listen := s.Listen
					if listen == "" {
						listen = "0.0.0.0"
					}
					hySNI := s.HYSNI
					if hySNI == "" {
						hySNI = s.Host
					}
					optMap := map[string]any{
						"listen":      listen,
						"listen_port": s.HYPort,
					}
					if s.HYMasquerade != "" {
						optMap["masquerade"] = s.HYMasquerade
					}
					if s.HYObfsPassword != "" {
						optMap["obfs"] = map[string]any{"type": "salamander", "password": s.HYObfsPassword}
					}
					if s.HYUpMbps > 0 {
						optMap["up_mbps"] = s.HYUpMbps
					}
					if s.HYDownMbps > 0 {
						optMap["down_mbps"] = s.HYDownMbps
					}
					opts, _ := json.Marshal(optMap)
					tlsServer, _ := json.Marshal(map[string]any{
						"enabled":     true,
						"server_name": hySNI,
					})
					tlsRow := model.Tls{
						Name:       tag + "-tls",
						CertSource: "local",
						Server:     tlsServer,
						Client:     json.RawMessage(`{}`),
					}
					if err := tx.Create(&tlsRow).Error; err != nil {
						return err
					}
					in := model.Inbound{
						NodeId:  n.ID,
						Type:    "hysteria2",
						Tag:     tag,
						Enable:  s.Enabled,
						TlsId:   tlsRow.Id,
						Options: opts,
					}
					if err := tx.Create(&in).Error; err != nil {
						return err
					}
					for _, cid := range s.HYClients {
						if err := addClientInbound(tx, cid, in.Id); err != nil {
							return err
						}
					}
				}
			}
		}
		return nil
	})
}

func pemField(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		lines := make([]string, 0, len(t))
		for _, item := range t {
			if s, ok := item.(string); ok {
				lines = append(lines, s)
			}
		}
		return strings.Join(lines, "\n")
	default:
		return ""
	}
}

func extractManagedCert(tlsRow *model.Tls) *fleet.ManagedCert {
	if tlsRow == nil || tlsRow.CertSource != "managed" || len(tlsRow.Server) == 0 {
		return nil
	}
	var srv map[string]any
	if json.Unmarshal(tlsRow.Server, &srv) != nil {
		return nil
	}
	cert := pemField(srv["certificate"])
	key := pemField(srv["key"])
	if cert == "" {
		if p, _ := srv["certificate_path"].(string); p != "" {
			if b, err := os.ReadFile(p); err == nil {
				cert = string(b)
			}
		}
	}
	if key == "" {
		if p, _ := srv["key_path"].(string); p != "" {
			if b, err := os.ReadFile(p); err == nil {
				key = string(b)
			}
		}
	}
	if strings.TrimSpace(cert) == "" || strings.TrimSpace(key) == "" {
		return nil
	}
	return &fleet.ManagedCert{
		Certificate: strings.TrimSpace(cert),
		Key:         strings.TrimSpace(key),
	}
}

func buildUserGrant(inType string, c model.Client) (fleet.Grant, bool) {
	if len(c.Config) == 0 {
		return fleet.Grant{}, false
	}
	var creds map[string]json.RawMessage
	if json.Unmarshal(c.Config, &creds) != nil {
		return fleet.Grant{}, false
	}
	name := fmt.Sprintf("client-%d", c.Id)
	switch inType {
	case "vless":
		var v struct {
			UUID string `json:"uuid"`
			Flow string `json:"flow"`
		}
		if json.Unmarshal(creds["vless"], &v) != nil || v.UUID == "" {
			return fleet.Grant{}, false
		}
		return fleet.Grant{ID: c.Id, Name: name, UUID: v.UUID, Flow: v.Flow}, true
	case "hysteria2":
		var h struct {
			Password string `json:"password"`
		}
		if json.Unmarshal(creds["hysteria2"], &h) != nil || h.Password == "" {
			return fleet.Grant{}, false
		}
		return fleet.Grant{ID: c.Id, Name: name, Password: h.Password}, true
	default:
		return fleet.Grant{}, false
	}
}

// DesiredV2 compiles the inbound-centric BundleV2 for a RemoteNode.
func DesiredV2(db *gorm.DB, n model.RemoteNode, clients []model.Client, now int64, allowManagedCerts bool) (fleet.BundleV2, error) {
	bundle := fleet.BundleV2{Inbounds: []fleet.InboundSpec{}}
	if !n.Enabled {
		return bundle, nil
	}
	var inbounds []model.Inbound
	if err := db.Preload("Tls").Where("node_id = ? AND enable = ?", n.ID, true).Order("id").Find(&inbounds).Error; err != nil {
		return bundle, err
	}
	for _, in := range inbounds {
		if in.Type != "vless" && in.Type != "hysteria2" {
			continue
		}
		opts := map[string]any{}
		if len(in.Options) > 0 {
			if err := json.Unmarshal(in.Options, &opts); err != nil {
				return bundle, fmt.Errorf("invalid inbound options %s: %w", in.Tag, err)
			}
		}
		listen, _ := opts["listen"].(string)
		delete(opts, "listen")
		port := 0
		if pf, ok := opts["listen_port"].(float64); ok {
			port = int(pf)
		}
		delete(opts, "listen_port")
		for _, forbidden := range []string{"users", "type", "tag", "certificate_path", "key_path"} {
			delete(opts, forbidden)
		}
		var cert *fleet.ManagedCert
		if in.Tls != nil && len(in.Tls.Server) > 0 {
			var tlsObj map[string]any
			if json.Unmarshal(in.Tls.Server, &tlsObj) == nil && tlsObj != nil {
				if allowManagedCerts {
					cert = extractManagedCert(in.Tls)
				}
				delete(tlsObj, "certificate_path")
				delete(tlsObj, "key_path")
				delete(tlsObj, "certificate")
				delete(tlsObj, "key")
				opts["tls"] = tlsObj
			}
		}
		users := []fleet.Grant{}
		for _, c := range clients {
			if !eligible(c, now) || !clientHasInbound(c, in.Id) {
				continue
			}
			if g, ok := buildUserGrant(in.Type, c); ok {
				users = append(users, g)
			}
		}
		rawOpts, err := json.Marshal(opts)
		if err != nil {
			return bundle, err
		}
		bundle.Inbounds = append(bundle.Inbounds, fleet.InboundSpec{
			Tag:     in.Tag,
			Type:    in.Type,
			Listen:  listen,
			Port:    port,
			Options: rawOpts,
			Cert:    cert,
			Users:   users,
		})
	}
	return bundle, nil
}
