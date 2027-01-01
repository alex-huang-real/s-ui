package api

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/alireza0/s-ui/database"
	"github.com/alireza0/s-ui/database/model"
	"github.com/alireza0/s-ui/internal/fleet"
	"github.com/alireza0/s-ui/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type nodeRequest struct {
	service.NodeSpec
	ID         uint
	Generation uint64
	Action     string
}

func randomSecret() string {
	key := make([]byte, 32)
	rand.Read(key)
	return base64.RawURLEncoding.EncodeToString(key)
}

func nodeClients(db *gorm.DB) ([]model.Client, error) {
	var clients []model.Client
	err := db.Select("id,name,config,inbounds,enable,expiry,volume,up,down").Order("id").Find(&clients).Error
	return clients, err
}

func listNodes(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	db := database.GetDB()
	var nodes []model.RemoteNode
	clients, err := nodeClients(db)
	if err == nil {
		err = db.Order("id").Find(&nodes).Error
	}
	if err != nil {
		jsonMsg(c, "", err)
		return
	}
	rows := []gin.H{}
	choices := []gin.H{}
	for _, cl := range clients {
		choices = append(choices, gin.H{"id": cl.Id, "name": cl.Name})
	}
	inboundCounts := map[uint]int64{}
	type countRow struct {
		NodeId uint
		Count  int64
	}
	var counts []countRow
	if err := db.Model(&model.Inbound{}).Select("node_id, COUNT(*) as count").Where("node_id > 0").Group("node_id").Scan(&counts).Error; err == nil {
		for _, cr := range counts {
			inboundCounts[cr.NodeId] = cr.Count
		}
	}
	for _, n := range nodes {
		h := healthOf(n)
		var desired string
		if n.Spec == "" || inboundCounts[n.ID] > 0 {
			allowManaged := h != nil && h.Capabilities != nil && h.Capabilities.ManagedCertificates
			bundle, err := service.DesiredV2(db, n, clients, time.Now().Unix(), allowManaged)
			if err != nil {
				jsonMsg(c, "", err)
				return
			}
			desired = bundle.Revision()
		} else {
			cfg, _, err := service.Desired(n, clients, time.Now().Unix())
			if err != nil {
				jsonMsg(c, "", err)
				return
			}
			desired = cfg.Revision()
		}
		var specRaw json.RawMessage
		if n.Spec != "" {
			specRaw = json.RawMessage(n.Spec)
		}
		rows = append(rows, gin.H{
			"Health":       h,
			"Usage":        usageOf(n),
			"ID":           n.ID,
			"Name":         n.Name,
			"Host":         n.Host,
			"Enabled":      n.Enabled,
			"InboundCount": inboundCounts[n.ID],
			"Spec":         specRaw,
			"Generation":   n.Generation,
			"Seen":         n.Seen,
			"Failure":      n.Failure,
			"Ready":        n.Applied == desired && n.Failure == "",
			"Applied":      n.Applied,
			"Desired":      desired,
		})
	}
	catalog, err := service.AccessCatalog(db)
	if err != nil {
		jsonMsg(c, "", err)
		return
	}
	local, err := service.LocalNodeStatus(db)
	if err != nil {
		jsonMsg(c, "", err)
		return
	}
	jsonObj(c, gin.H{"nodes": rows, "clients": choices, "access": catalog, "local": local}, nil)
}

func saveNode(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	var r nodeRequest
	if c.ShouldBindJSON(&r) != nil {
		jsonMsg(c, "", errors.New("invalid node request"))
		return
	}
	if r.Action == "localName" {
		err := database.GetDB().Transaction(func(db *gorm.DB) error {
			return service.SaveLocalNodeName(db, r.Name)
		})
		if err != nil {
			jsonMsg(c, "", err)
			return
		}
		jsonObj(c, gin.H{"token": ""}, nil)
		return
	}
	var token string
	err := database.GetDB().Transaction(func(db *gorm.DB) error {
		return service.AccessMutation(db, "node."+r.Action, func() error {
			var n model.RemoteNode
			if r.ID != 0 {
				if err := db.First(&n, r.ID).Error; err != nil {
					return err
				}
				if n.Generation != r.Generation {
					return errors.New("node changed; refresh first")
				}
			}
			fields := map[string]any{"generation": n.Generation + 1}
			switch r.Action {
			case "delete":
				if n.ID == 0 {
					return errors.New("node not found")
				}
				if n.Spec != "" {
					var s service.NodeSpec
					cfg, _, err := service.Desired(n, nil, 0)
					if err != nil || json.Unmarshal([]byte(n.Spec), &s) != nil || s.Enabled || n.Applied != cfg.Revision() || n.Failure != "" {
						return errors.New("disable node and wait for agent confirmation first")
					}
				} else {
					var bound int64
					if err := db.Model(&model.Inbound{}).Where("node_id = ?", n.ID).Count(&bound).Error; err != nil {
						return err
					}
					if n.Enabled || bound > 0 || n.Failure != "" {
						return errors.New("disable node and remove or reassign its inbounds first")
					}
				}
				return db.Delete(&n).Error
			case "rotate":
				if n.ID == 0 {
					return errors.New("node not found")
				}
				token = randomSecret()
				fields["token_hash"] = fleet.Hash([]byte(token))
				fields["seen"] = 0
			case "save":
				// Inbound-centric save: only Name is required (Host optional).
				// Legacy v1 saves with RealityPort/HYPort still validate and persist Spec.
				if r.RealityPort > 0 || r.HYPort > 0 {
					if !r.Valid() {
						return errors.New("invalid name, host, SNI or port")
					}
					var existing service.NodeSpec
					if n.ID != 0 && n.Spec != "" {
						if err := json.Unmarshal([]byte(n.Spec), &existing); err != nil {
							return err
						}
					}
					r.RealityClients = existing.RealityClients
					r.HYClients = existing.HYClients
					if r.RealityClients == nil {
						r.RealityClients = []uint{}
					}
					if r.HYClients == nil {
						r.HYClients = []uint{}
					}
					b, _ := json.Marshal(r.NodeSpec)
					fields["host"] = r.Host
					fields["enabled"] = r.Enabled
					if n.ID == 0 {
						token = randomSecret()
						n = model.RemoteNode{Name: r.Name, Host: r.Host, Enabled: r.Enabled, Spec: string(b), Seed: randomSecret(), TokenHash: fleet.Hash([]byte(token)), Generation: 1}
						return db.Create(&n).Error
					}
					fields["spec"] = string(b)
					fields["name"] = r.Name
				} else {
					name := strings.TrimSpace(r.Name)
					host := strings.TrimSpace(r.Host)
					if name == "" || len(name) > 48 {
						return errors.New("invalid node name")
					}
					if host != "" && !fleet.Domain(host) && net.ParseIP(host) == nil {
						return errors.New("invalid host domain or IP")
					}
					if n.ID == 0 {
						token = randomSecret()
						n = model.RemoteNode{Name: name, Host: host, Enabled: r.Enabled, Seed: randomSecret(), TokenHash: fleet.Hash([]byte(token)), Generation: 1}
						return db.Create(&n).Error
					}
					fields["name"] = name
					fields["host"] = host
					fields["enabled"] = r.Enabled
				}
			default:
				return errors.New("unknown node action")
			}
			return db.Model(&n).Updates(fields).Error
		})
	})
	if err != nil {
		jsonMsg(c, "", err)
		return
	}
	jsonObj(c, gin.H{"token": token}, nil)
}

// AgentSync is independent of the admin session and cannot call the panel API.
// A stale acknowledgement never publishes a superseded snapshot.
func AgentSync(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	token, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	if !ok || len(token) != 43 {
		c.Status(401)
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	var report fleet.Report
	if c.ShouldBindJSON(&report) != nil || report.Protocol < 0 || report.Protocol > fleet.ProtocolVersionV2 {
		c.Status(400)
		return
	}
	if report.Epoch != "" {
		if service.EmbeddedEnabled() || report.Protocol != fleet.ProtocolVersion {
			c.Status(409)
			return
		}
		reply, err := service.SyncLocal(database.GetDB(), token, report)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.Status(401)
			return
		}
		if err != nil {
			c.Status(409)
			return
		}
		if report.Telemetry != nil {
			service.RecordTelemetry("local", report.Telemetry)
		}
		reply.Telemetry = service.TelemetryDirective("local")
		c.JSON(http.StatusOK, reply)
		return
	}
	reply := fleet.Response{Protocol: report.Protocol}
	var nodeKey string
	err := database.GetDB().Transaction(func(db *gorm.DB) error {
		var n model.RemoteNode
		if err := db.Where("token_hash = ?", fleet.Hash([]byte(token))).First(&n).Error; err != nil {
			return err
		}
		nodeKey = fmt.Sprintf("remote:%d", n.ID)
		if err := recordUsage(db, &n, report.Usage); err != nil {
			return err
		}
		clients, err := nodeClients(db)
		if err != nil {
			return err
		}
		if err := service.ProjectRemote(db, &n); err != nil {
			return err
		}
		now := time.Now().Unix()
		fields := map[string]any{"seen": now, "failure": ""}
		if report.Health != nil {
			b, _ := json.Marshal(report.Health)
			fields["health"] = string(b)
		} else {
			fields["health"] = ""
		}
		if report.Failure != "" {
			fields["failure"] = "apply failed"
			if report.Failure == "rollback" {
				fields["failure"] = "rollback failed"
			}
		}
		if report.Protocol >= fleet.ProtocolVersionV2 {
			allowManaged := report.Health != nil && report.Health.Capabilities != nil && report.Health.Capabilities.ManagedCertificates
			bundle, err := service.DesiredV2(db, n, clients, now, allowManaged)
			if err != nil {
				return err
			}
			reply.Protocol = fleet.ProtocolVersionV2
			reply.Revision = bundle.Revision()
			if report.Applied == reply.Revision && report.Failure == "" {
				if n.Applied != reply.Revision {
					fields["applied"] = reply.Revision
				}
			} else {
				reply.Bundle = &bundle
			}
		} else {
			cfg, pub, err := service.Desired(n, clients, now)
			if err != nil {
				return err
			}
			reply.Revision = cfg.Revision()
			if report.Applied == reply.Revision && report.Failure == "" {
				b, _ := json.Marshal(pub)
				if n.Applied != reply.Revision || n.Published != string(b) {
					fields["applied"] = reply.Revision
					fields["published"] = string(b)
				}
			} else {
				reply.Config = &cfg
			}
		}
		return db.Model(&n).Updates(fields).Error
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.Status(401)
		return
	}
	if err != nil {
		c.Status(503)
		return
	}
	if nodeKey != "" {
		if report.Telemetry != nil {
			service.RecordTelemetry(nodeKey, report.Telemetry)
		}
		reply.Telemetry = service.TelemetryDirective(nodeKey)
	}
	c.JSON(200, reply)
}
