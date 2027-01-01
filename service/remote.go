package service

import (
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/alireza0/s-ui/database"
	"github.com/alireza0/s-ui/database/model"
	"github.com/alireza0/s-ui/internal/fleet"
	"github.com/alireza0/s-ui/logger"
	"gorm.io/gorm"
)

type NodeSpec struct {
	Name                 string
	Host                 string
	SNI                  string
	RealityPort          int
	HYPort               int
	Enabled              bool
	RealityClients       []uint
	HYClients            []uint
	Listen               string `json:",omitempty"`
	RealityHandshakePort int    `json:",omitempty"`
	HYSNI                string `json:",omitempty"`
	HYMasquerade         string `json:",omitempty"`
	HYObfsPassword       string `json:",omitempty"`
	HYUpMbps             int    `json:",omitempty"`
	HYDownMbps           int    `json:",omitempty"`
}

var validName = regexp.MustCompile("^[a-zA-Z0-9_-]{1,48}$")

func (s NodeSpec) Valid() bool {
	return validName.MatchString(s.Name) && fleet.Domain(s.SNI) && (fleet.Domain(s.Host) || net.ParseIP(s.Host).To4() != nil) &&
		s.RealityPort > 0 && s.RealityPort <= 65535 && s.HYPort > 0 && s.HYPort <= 65535 &&
		(s.Listen == "" || net.ParseIP(s.Listen) != nil) &&
		s.RealityHandshakePort >= 0 && s.RealityHandshakePort <= 65535 &&
		(s.HYSNI == "" || fleet.Domain(s.HYSNI)) &&
		fleet.ValidMasquerade(s.HYMasquerade) &&
		s.HYUpMbps >= 0 && s.HYDownMbps >= 0
}

type PublishedLink struct {
	Type   string `json:"type"`
	Remark string `json:"remark"`
	URI    string `json:"uri"`
	Remote bool   `json:"remote,omitempty"`
}
type Publication map[uint][]PublishedLink

func eligible(c model.Client, now int64) bool {
	return c.Enable && (c.Expiry <= 0 || c.Expiry > now) && (c.Volume <= 0 || c.Up+c.Down < c.Volume)
}

// Build a stable per-node identity. Rotating the local protocol credential
// rotates the derived credential without giving the node any local secrets.
func Desired(n model.RemoteNode, clients []model.Client, now int64) (fleet.Config, Publication, error) {
	var s NodeSpec
	if json.Unmarshal([]byte(n.Spec), &s) != nil || !s.Valid() {
		return fleet.Config{}, nil, fmt.Errorf("invalid node %d", n.ID)
	}
	derive := func(label string) []byte {
		m := hmac.New(sha256.New, []byte(n.Seed))
		m.Write([]byte(label))
		return m.Sum(nil)
	}
	enc := base64.RawURLEncoding.EncodeToString
	key, err := ecdh.X25519().NewPrivateKey(derive("reality"))
	if err != nil {
		return fleet.Config{}, nil, err
	}
	cfg := fleet.Config{
		SNI:                  s.SNI,
		RealityPort:          s.RealityPort,
		HYPort:               s.HYPort,
		PrivateKey:           enc(key.Bytes()),
		ShortID:              hex.EncodeToString(derive("sid")[:8]),
		Listen:               s.Listen,
		RealityHandshakePort: s.RealityHandshakePort,
		HYMasquerade:         s.HYMasquerade,
		HYObfsPassword:       s.HYObfsPassword,
		HYUpMbps:             s.HYUpMbps,
		HYDownMbps:           s.HYDownMbps,
	}
	pub := Publication{}
	if !s.Enabled {
		return cfg, pub, nil
	}
	for _, c := range clients {
		if !eligible(c, now) {
			continue
		}
		id := fmt.Sprintf("client-%d", c.Id)
		var creds map[string]json.RawMessage
		if !slices.Contains(s.RealityClients, c.Id) && !slices.Contains(s.HYClients, c.Id) {
			continue
		}
		if len(c.Config) > 0 && json.Unmarshal(c.Config, &creds) != nil {
			return cfg, nil, fmt.Errorf("invalid client %d", c.Id)
		}
		add := func(proto, uri string) {
			tag := fmt.Sprintf("%s-%s", s.Name, proto)
			pub[c.Id] = append(pub[c.Id], PublishedLink{Type: "external", Remark: tag, URI: uri + "#" + tag, Remote: true})
		}
		if slices.Contains(s.RealityClients, c.Id) {
			b := derive("vless/" + id + "/" + string(creds["vless"]))[:16]
			b[6] = b[6]&15 | 64
			b[8] = b[8]&63 | 128
			uuid := fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
			cfg.VLESS = append(cfg.VLESS, fleet.User{Name: id, Password: uuid})
			q := url.Values{"type": {"tcp"}, "security": {"reality"}, "pbk": {enc(key.PublicKey().Bytes())}, "sid": {cfg.ShortID}, "fp": {"chrome"}, "sni": {s.SNI}, "flow": {"xtls-rprx-vision"}}
			add("vless-reality", fmt.Sprintf("vless://%s@%s:%d?%s", uuid, s.Host, s.RealityPort, q.Encode()))
		}
		if slices.Contains(s.HYClients, c.Id) {
			pw := enc(derive("hy2/" + id + "/" + string(creds["hysteria2"])))
			cfg.HY2 = append(cfg.HY2, fleet.User{Name: id, Password: pw})
			hySNI := s.HYSNI
			if hySNI == "" {
				hySNI = s.Host
			}
			uri := fmt.Sprintf("hysteria2://%s@%s:%d?security=tls&sni=%s", pw, s.Host, s.HYPort, hySNI)
			if s.HYObfsPassword != "" || s.HYUpMbps > 0 || s.HYDownMbps > 0 {
				q := url.Values{"security": {"tls"}, "sni": {hySNI}}
				if s.HYObfsPassword != "" {
					q.Set("obfs", "salamander")
					q.Set("obfs-password", s.HYObfsPassword)
				}
				if s.HYUpMbps > 0 {
					q.Set("downmbps", fmt.Sprintf("%d", s.HYUpMbps))
				}
				if s.HYDownMbps > 0 {
					q.Set("upmbps", fmt.Sprintf("%d", s.HYDownMbps))
				}
				uri = fmt.Sprintf("hysteria2://%s@%s:%d?%s", pw, s.Host, s.HYPort, q.Encode())
			}
			add("hysteria2", uri)
		}
	}
	return cfg, pub, nil
}

// Keep links transient. Saving them in clients.links would leak them across
// assignment changes and could turn a subscription read into a persistent edit.
func WithRemoteLinks(c *model.Client) error {
	db := database.GetDB()
	st, err := AccessState(db)
	if err != nil {
		return err
	}
	if !unified(st.Mode) {
		return appendPublished(db, c, false)
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var current model.Client
		if err := tx.First(&current, c.Id).Error; err != nil {
			return err
		}
		if current.Name != c.Name || current.SubToken != c.SubToken || !current.Enable {
			return fmt.Errorf("subscription changed")
		}
		if err := filterLocal(tx, &current); err != nil {
			return err
		}
		if err := appendPublished(tx, &current, true); err != nil {
			return err
		}
		*c = current
		return nil
	})
}
func appendPublished(db *gorm.DB, c *model.Client, strict bool) error {
	if !eligible(*c, time.Now().Unix()) {
		return nil
	}
	var nodes []model.RemoteNode
	if err := db.Where("published <> ''").Order("id").Find(&nodes).Error; err != nil {
		if !strict {
			if logger.GetLogger() != nil {
				logger.Warning("Remote publications unavailable, serving legacy links only")
			}
			return nil
		}
		return err
	}
	var extra []PublishedLink
	for _, n := range nodes {
		var v2Count int64
		if err := db.Model(&model.Inbound{}).Where("node_id = ?", n.ID).Count(&v2Count).Error; err != nil {
			if !strict {
				continue
			}
			return err
		}
		// Nodes projected into v2 inbounds serve raw client credentials from the
		// inbounds table; skip stale v1 HMAC-derived links in n.Published.
		if v2Count > 0 {
			continue
		}
		var published Publication
		var s NodeSpec
		if json.Unmarshal([]byte(n.Spec), &s) != nil || !s.Enabled || json.Unmarshal([]byte(n.Published), &published) != nil {
			continue
		}
		var expected Publication
		if strict {
			if err := ProjectRemote(db, &n); err != nil {
				return err
			}
			_, pub, err := Desired(n, []model.Client{*c}, time.Now().Unix())
			if err != nil {
				return err
			}
			expected = pub
		}
		for _, link := range published[c.Id] {
			if strict && !slices.Contains(expected[c.Id], link) {
				continue
			}
			if (strings.HasPrefix(link.URI, "vless://") && slices.Contains(s.RealityClients, c.Id)) ||
				(strings.HasPrefix(link.URI, "hysteria2://") && slices.Contains(s.HYClients, c.Id)) {
				extra = append(extra, link)
			}
		}
	}
	if len(extra) == 0 {
		return nil
	}
	var links []json.RawMessage
	if len(c.Links) > 0 {
		if err := json.Unmarshal(c.Links, &links); err != nil {
			return err
		}
	}
	for _, l := range extra {
		b, _ := json.Marshal(l)
		links = append(links, b)
	}
	c.Links, _ = json.Marshal(links)
	return nil
}
