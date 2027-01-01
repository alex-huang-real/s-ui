package service

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/alireza0/s-ui/database/model"
	"github.com/alireza0/s-ui/internal/fleet"
	"gorm.io/gorm"
)

// Single embedded owner per panel. Older generations cannot advance a new cursor.
type LocalHandoff struct {
	ID                             uint `gorm:"primaryKey"`
	Epoch, TokenHash, TemplateHash string
	Cursor, Issued                 string
	Applied, Failure               string
	Seen                           int64
	Closed                         bool
}

func isRemoteInboundSave(tx *gorm.DB, act string, data json.RawMessage) bool {
	switch act {
	case "new":
		var payload struct {
			NodeId uint `json:"node_id"`
		}
		return json.Unmarshal(data, &payload) == nil && payload.NodeId > 0
	case "edit":
		var payload struct {
			Id     uint `json:"id"`
			NodeId uint `json:"node_id"`
		}
		if json.Unmarshal(data, &payload) != nil || payload.Id == 0 || payload.NodeId == 0 {
			return false
		}
		var existing model.Inbound
		if tx.Select("node_id").First(&existing, payload.Id).Error != nil {
			return false
		}
		return existing.NodeId > 0
	case "del":
		var tag string
		if json.Unmarshal(data, &tag) != nil || tag == "" {
			return false
		}
		var existing model.Inbound
		if tx.Select("node_id").Where("tag = ?", tag).First(&existing).Error != nil {
			return false
		}
		return existing.NodeId > 0
	default:
		return false
	}
}

func HandoffOpen(db *gorm.DB) (bool, error) {
	// HasTable discards SQL errors. A failed lookup must not grant ownership.
	var n int64
	if err := db.Raw("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='local_handoffs'").Scan(&n).Error; err != nil || n == 0 {
		return false, err
	}
	err := db.Model(&LocalHandoff{}).Where("closed = ?", false).Count(&n).Error
	return n > 0, err
}

// LocalInboundSummary is the non-sensitive local inbound view returned to the
// nodes dashboard alongside remote nodes.
type LocalInboundSummary struct {
	ID     uint   `json:"id"`
	Tag    string `json:"tag"`
	Type   string `json:"type"`
	Enable bool   `json:"enable"`
}

const LocalNodeNameKey = "localNodeName"

// LocalStatus summarizes the local runtime (embedded or same-host handoff
// agent) without exposing credentials, tokens, or raw templates.
type LocalStatus struct {
	Name     string                `json:"name,omitempty"`
	Mode     string                `json:"mode"`
	Handoff  bool                  `json:"handoff"`
	Running  bool                  `json:"running"`
	Ready    bool                  `json:"ready"`
	Epoch    string                `json:"epoch,omitempty"`
	Applied  string                `json:"applied,omitempty"`
	Desired  string                `json:"desired,omitempty"`
	Failure  string                `json:"failure,omitempty"`
	Seen     int64                 `json:"seen,omitempty"`
	Up       int64                 `json:"up"`
	Down     int64                 `json:"down"`
	Inbounds []LocalInboundSummary `json:"inbounds"`
}

func SaveLocalNodeName(db *gorm.DB, name string) error {
	name = strings.TrimSpace(name)
	if len([]rune(name)) > 48 || strings.ContainsAny(name, "\r\n\t") {
		return errors.New("invalid local node name")
	}
	var setting model.Setting
	err := db.Where("key = ?", LocalNodeNameKey).First(&setting).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return db.Create(&model.Setting{Key: LocalNodeNameKey, Value: name}).Error
	}
	if err != nil {
		return err
	}
	return db.Model(&setting).Update("value", name).Error
}

func LocalNodeStatus(db *gorm.DB) (LocalStatus, error) {
	status := LocalStatus{
		Mode:     RuntimeMode(),
		Inbounds: []LocalInboundSummary{},
	}
	var nameSetting model.Setting
	if err := db.Where("key = ?", LocalNodeNameKey).First(&nameSetting).Error; err == nil {
		status.Name = nameSetting.Value
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return status, err
	}
	var ins []model.Inbound
	if err := db.Select("id,tag,type,enable").Where("node_id = 0").Order("id").Find(&ins).Error; err != nil {
		return status, err
	}
	for _, in := range ins {
		status.Inbounds = append(status.Inbounds, LocalInboundSummary{
			ID:     in.Id,
			Tag:    in.Tag,
			Type:   in.Type,
			Enable: in.Enable,
		})
	}
	var count int64
	if err := db.Raw("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='local_handoffs'").Scan(&count).Error; err != nil {
		return status, err
	}
	if count > 0 {
		var h LocalHandoff
		err := db.Where("closed = ?", false).First(&h).Error
		if err == nil {
			status.Handoff = true
			status.Epoch = h.Epoch
			status.Applied = h.Applied
			status.Failure = h.Failure
			status.Seen = h.Seen
			var cursor fleet.Usage
			if json.Unmarshal([]byte(h.Cursor), &cursor) == nil {
				for _, v := range cursor {
					status.Up += v.Up
					status.Down += v.Down
				}
			}
			if _, g, snapErr := h.checkedSnapshot(db); snapErr == nil {
				status.Desired = g.Revision(h.Epoch)
			} else if status.Failure == "" {
				status.Failure = snapErr.Error()
			}
			status.Running = status.Seen > 0 && time.Now().Unix()-status.Seen <= 90
			status.Ready = status.Desired != "" && status.Applied == status.Desired && status.Failure == ""
			return status, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return status, err
		}
	}
	status.Running = localRunning()
	status.Ready = status.Running
	return status, nil
}

func localSnapshot(tx *gorm.DB) (json.RawMessage, fleet.Grants, error) {
	var setting model.Setting
	if err := tx.Where("key = ?", "config").First(&setting).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		setting.Value = defaultConfig
	} else if err != nil {
		return nil, nil, err
	}
	raw, err := new(ConfigService).configIn(tx, setting.Value)
	if err != nil {
		return nil, nil, err
	}
	var clients []model.Client
	if err = tx.Select("id,name,enable,expiry,volume,up,down,config").Find(&clients).Error; err != nil {
		return nil, nil, err
	}
	ids := map[string]uint{}
	now := time.Now().Unix()
	for _, c := range clients {
		if _, ok := ids[c.Name]; ok {
			return nil, nil, errors.New("ambiguous user name")
		}
		// Do not let a malformed row attribute one user's traffic to another.
		if c.Enable && len(c.Config) > 0 {
			var auth struct{ VLESS, Hysteria2 *struct{ Name string } }
			if json.Unmarshal(c.Config, &auth) != nil || (auth.VLESS != nil && auth.VLESS.Name != c.Name) || (auth.Hysteria2 != nil && auth.Hysteria2.Name != c.Name) {
				return nil, nil, errors.New("historical credential name mismatch")
			}
		}
		ids[c.Name] = 0
		if eligible(c, now) {
			ids[c.Name] = c.Id
		}
	}
	return fleet.SplitLocal(*raw, ids)
}

func (h LocalHandoff) checkedSnapshot(tx *gorm.DB) (json.RawMessage, fleet.Grants, error) {
	template, g, err := localSnapshot(tx)
	if err == nil && fleet.Hash(template) != h.TemplateHash {
		err = errors.New("local template changed")
	}
	return template, g, err
}

// CheckHandoff verifies the supported subset without creating a table or
// opening a generation. Repeat the snapshot at shutdown after draining.
func CheckHandoff(db *gorm.DB, dir string) error {
	if !filepath.IsAbs(dir) {
		return errors.New("absolute handoff directory required")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		return errors.New("handoff requires a fresh directory")
	}
	return db.Transaction(func(tx *gorm.DB) error {
		_, _, err := localSnapshot(tx)
		return err
	})
}

// BeginHandoff runs under the host ownership lock after final accounting
// and shutdown. A fresh directory prevents inheriting an unrelated ledger.
func BeginHandoff(db *gorm.DB, dir, lock string) error {
	if !filepath.IsAbs(dir) || !filepath.IsAbs(lock) {
		return errors.New("absolute handoff directory and ownership lock required")
	}
	if err := db.AutoMigrate(&LocalHandoff{}); err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var n int64
		if err := tx.Model(&LocalHandoff{}).Where("closed = ?", false).Count(&n).Error; err != nil {
			return err
		}
		if n != 0 {
			return errors.New("handoff already open")
		}
		template, _, err := localSnapshot(tx)
		if err != nil {
			return err
		}
		if err := os.Mkdir(dir, 0700); err != nil {
			return err
		}
		var secret [32]byte
		rand.Read(secret[:])
		token := base64.RawURLEncoding.EncodeToString(secret[:])
		h := LocalHandoff{ID: 1, Epoch: rand.Text(), TokenHash: fleet.Hash([]byte(token)), TemplateHash: fleet.Hash(template), Cursor: "{}", Issued: "{}"}
		if err = tx.Save(&h).Error; err != nil {
			return err
		}
		if err = fleet.WriteState(dir, "usage.json", fleet.Usage{}); err != nil {
			return err
		}
		return fleet.WriteState(dir, "bundle.json", fleet.LocalBundle{Epoch: h.Epoch, Token: token, Lock: lock, Template: template})
	})
}

func (h *LocalHandoff) charge(tx *gorm.DB, usage fleet.Usage) (map[uint]bool, error) {
	var prev fleet.Usage
	var allowed map[uint]bool
	if json.Unmarshal([]byte(h.Cursor), &prev) != nil || json.Unmarshal([]byte(h.Issued), &allowed) != nil || allowed == nil || prev == nil {
		return nil, errors.New("invalid cursor")
	}
	for id, old := range prev {
		v, ok := usage[id]
		if !ok || v.Up < old.Up || v.Down < old.Down {
			return nil, errors.New("incomplete or regressed ledger")
		}
	}
	for id, v := range usage {
		old := prev[id]
		if !allowed[id] || v.Up < 0 || v.Down < 0 || v.Up > 1<<58 || v.Down > 1<<58 {
			return nil, errors.New("invalid usage")
		}
		if v == old {
			continue
		}
		result := tx.Model(&model.Client{}).Where("id = ?", id).UpdateColumns(map[string]any{
			"online_at": time.Now().Unix(),
			"up":        gorm.Expr("COALESCE(up,0)+?", v.Up-old.Up), "down": gorm.Expr("COALESCE(down,0)+?", v.Down-old.Down),
		})
		if result.Error != nil {
			return nil, result.Error
		}
		// Retain deleted identities in the cursor so late samples are not retried.
		prev[id] = v
	}
	b, _ := json.Marshal(prev)
	h.Cursor = string(b)
	return allowed, nil
}

func SyncLocal(db *gorm.DB, token string, r fleet.Report) (fleet.Response, error) {
	var reply fleet.Response
	err := db.Transaction(func(tx *gorm.DB) error {
		var h LocalHandoff
		if err := tx.Where("epoch = ? AND token_hash = ? AND closed = ?", r.Epoch, fleet.Hash([]byte(token)), false).First(&h).Error; err != nil {
			return err
		}
		allowed, err := h.charge(tx, r.Usage)
		if err != nil {
			return err
		}
		_, g, err := h.checkedSnapshot(tx)
		if err != nil {
			return err
		}
		running := false
		for _, users := range g {
			for _, u := range users {
				running = true
				allowed[u.ID] = true
			}
		}
		issued, _ := json.Marshal(allowed)
		h.Issued = string(issued)
		if r.Usage == nil {
			r.Usage = fleet.Usage{}
		}
		reply = fleet.Response{Protocol: fleet.ProtocolVersion, Epoch: h.Epoch, Receipt: (fleet.Ledger{Epoch: h.Epoch, Totals: r.Usage}).Receipt(), Revision: g.Revision(h.Epoch)}
		h.Seen = time.Now().Unix()
		h.Failure = ""
		previous := h.Applied
		h.Applied = ""
		if running && r.Applied == reply.Revision && (r.Health == nil || !r.Health.Running || !r.Health.StatsOK) {
			h.Failure = "statistics unavailable"
		}
		if r.Failure != "" {
			h.Failure = "apply failed"
		}
		if r.Applied != reply.Revision || r.Failure != "" {
			reply.Local = g
		} else if h.Failure == "" {
			if previous != r.Applied {
				st, e := AccessState(tx)
				if e != nil {
					return e
				}
				if unified(st.Mode) {
					if e = confirmLocal(tx, g); e != nil {
						return e
					}
				}
			}
			h.Applied = r.Applied
		}
		return tx.Save(&h).Error
	})
	return reply, err
}

// ReturnHandoff is offline: the agent sealed its final ledger under the
// same lock. The final delta and retirement commit together, even if the
// controller was down during the last sample.
func ReturnHandoff(db *gorm.DB, dir, lock string) error {
	var b fleet.LocalBundle
	var final fleet.Ledger
	if err := fleet.ReadState(dir, "bundle.json", &b); err != nil {
		return err
	}
	if b.Lock != lock || lock == "" {
		return errors.New("ownership lock mismatch")
	}
	if err := fleet.ReadState(dir, "sealed.json", &final); err != nil {
		return err
	}
	if final.Epoch != b.Epoch || final.Totals == nil {
		return errors.New("invalid final sample")
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var h LocalHandoff
		if err := tx.Where("epoch = ? AND token_hash = ?", b.Epoch, fleet.Hash([]byte(b.Token))).First(&h).Error; err != nil {
			return err
		}
		if h.Closed {
			return nil
		}
		if _, err := h.charge(tx, final.Totals); err != nil {
			return err
		}
		h.Closed = true
		return tx.Save(&h).Error
	})
}
