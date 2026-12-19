package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"reflect"
	"slices"
	"time"

	"github.com/alireza0/s-ui/database/model"
	"github.com/alireza0/s-ui/logger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type accessPair struct {
	client uint
	route  string
}
type accessGraph struct {
	servers map[string]model.AccessServer
	routes  map[string]model.AccessRoute
	grants  map[accessPair]model.AccessGrant
}

func graph() accessGraph {
	return accessGraph{map[string]model.AccessServer{}, map[string]model.AccessRoute{}, map[accessPair]model.AccessGrant{}}
}
func localKey(id uint) string  { return fmt.Sprintf("local:%d", id) }
func remoteKey(id uint) string { return fmt.Sprintf("remote:%d", id) }
func AccessState(tx *gorm.DB) (model.AccessEvent, error) {
	var state model.AccessEvent
	var n int
	if err := tx.Raw("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='access_events'").Scan(&n).Error; err != nil || n == 0 {
		return state, err
	}
	err := tx.Order("id DESC").Limit(1).Find(&state).Error
	if err == nil && state.ID > 0 && state.Mode != "shadow" && state.Mode != "legacy" && !unified(state.Mode) {
		return state, errors.New("unsupported grant migration stage")
	}
	return state, err
}
func unified(mode string) bool { return mode == "read" || mode == "write" }
func accessEvent(tx *gorm.DB, mode, action string) error {
	return tx.Create(&model.AccessEvent{Mode: mode, Action: action, At: time.Now().Unix()}).Error
}

func storedGraph(tx *gorm.DB) (accessGraph, error) {
	g := graph()
	var servers []model.AccessServer
	var routes []model.AccessRoute
	var grants []model.AccessGrant
	if err := tx.Find(&servers).Error; err != nil {
		return g, err
	}
	if err := tx.Find(&routes).Error; err != nil {
		return g, err
	}
	if err := tx.Find(&grants).Error; err != nil {
		return g, err
	}
	for _, v := range servers {
		g.servers[v.Key] = v
	}
	for _, v := range routes {
		g.routes[v.Key] = v
	}
	for _, v := range grants {
		g.grants[accessPair{v.ClientID, v.RouteKey}] = v
	}
	return g, nil
}

// Never infer a remote permission from another route, including for disabled
// clients. Credentials are referenced, not re-encoded (remote derivation uses raw JSON).
func legacyGraph(tx *gorm.DB) (accessGraph, error) {
	return buildLegacyGraph(tx, false)
}

// Only legacy restore can retain remote credentials derived without a local protocol entry.
func buildLegacyGraph(tx *gorm.DB, restoring bool) (accessGraph, error) {
	warned := false
	g := graph()
	var clients []model.Client
	var ins []model.Inbound
	var nodes []model.RemoteNode
	if err := tx.Select("id,name,config,inbounds").Find(&clients).Error; err != nil {
		return g, err
	}
	if err := tx.Preload("Tls").Find(&ins).Error; err != nil {
		return g, err
	}
	if err := tx.Find(&nodes).Error; err != nil {
		return g, err
	}
	g.servers["local"] = model.AccessServer{Key: "local", Name: "GTT", Enabled: true}
	tags := map[string]bool{}
	for _, in := range ins {
		if in.Tag == "" || tags[in.Tag] || in.Id == 0 || in.Type == "" || in.TlsId != 0 && in.Tls == nil {
			return g, fmt.Errorf("invalid local inbound %d", in.Id)
		}
		tags[in.Tag] = true
		key := localKey(in.Id)
		protocol := in.Type
		if in.Type == "vless" && in.Tls != nil {
			var tls struct{ Reality struct{ Enabled bool } }
			if json.Unmarshal(in.Tls.Server, &tls) != nil {
				return g, fmt.Errorf("invalid TLS on %s", key)
			}
			if tls.Reality.Enabled {
				protocol = "reality"
			}
		}
		g.routes[key] = model.AccessRoute{Key: key, ServerKey: "local", Tag: in.Tag, LocalID: in.Id, Enabled: in.Enable, Protocol: protocol, Binding: "local:" + in.Type}
	}
	byID := map[uint]model.Client{}
	add := func(id uint, key string, pos int) error {
		c, ok := byID[id]
		r, exists := g.routes[key]
		p := accessPair{id, key}
		if !ok || !exists || g.grants[p].ClientID != 0 {
			return fmt.Errorf("orphan or duplicate grant %d/%s", id, key)
		}
		proto := r.Protocol
		if proto == "reality" {
			proto = "vless"
		}
		var cfg map[string]json.RawMessage
		if json.Unmarshal(c.Config, &cfg) != nil {
			return fmt.Errorf("invalid client config %d", id)
		}
		if proto == "vless" || proto == "hysteria2" {
			var u struct{ Name, UUID, Password string }
			decodeErr := json.Unmarshal(cfg[proto], &u)
			if decodeErr != nil || proto == "vless" && u.UUID == "" || proto == "hysteria2" && u.Password == "" || r.LocalID != 0 && u.Name != c.Name {
				if !restoring || r.LocalID != 0 || (len(cfg[proto]) != 0 && decodeErr != nil) {
					return fmt.Errorf("missing or mismatched credential %d/%s", id, key)
				}
				if !warned {
					const warning = "Legacy remote credentials require review before access migration"
					if logger.GetLogger() != nil {
						logger.Warning(warning)
					} else {
						log.Print(warning)
					}
					warned = true
				}
			}
		}
		g.grants[p] = model.AccessGrant{ClientID: id, RouteKey: key, Position: pos}
		return nil
	}
	for _, c := range clients {
		byID[c.Id] = c
		var ids []uint
		if json.Unmarshal(c.Inbounds, &ids) != nil {
			return g, fmt.Errorf("invalid local assignments %d", c.Id)
		}
		for i, id := range ids {
			if err := add(c.Id, localKey(id), i); err != nil {
				return g, err
			}
		}
	}
	for _, n := range nodes {
		var spec NodeSpec
		if json.Unmarshal([]byte(n.Spec), &spec) != nil || !spec.Valid() || n.Seed == "" || n.TokenHash == "" {
			return g, fmt.Errorf("invalid remote node %d", n.ID)
		}
		owner := remoteKey(n.ID)
		g.servers[owner] = model.AccessServer{Key: owner, Name: spec.Name, RemoteID: n.ID, Enabled: spec.Enabled, Generation: n.Generation}
		for protocol, ids := range map[string][]uint{"reality": spec.RealityClients, "hysteria2": spec.HYClients} {
			key := owner + ":" + protocol
			g.routes[key] = model.AccessRoute{Key: key, ServerKey: owner, Tag: protocol, Protocol: protocol, Enabled: true, Binding: "remote-v1:" + protocol}
			for _, id := range ids {
				if err := add(id, key, 0); err != nil {
					return g, err
				}
			}
		}
	}
	return g, nil
}

func (g accessGraph) compare(other accessGraph) error {
	if len(g.servers) != len(other.servers) || len(g.routes) != len(other.routes) || len(g.grants) != len(other.grants) {
		return errors.New("access projection cardinality mismatch")
	}
	for k, v := range g.servers {
		if v != other.servers[k] {
			return fmt.Errorf("server mismatch %s", k)
		}
	}
	for k, v := range g.routes {
		if v != other.routes[k] {
			return fmt.Errorf("route mismatch %s", k)
		}
	}
	for k, v := range g.grants {
		if w, ok := other.grants[k]; !ok || w.Position != v.Position {
			return fmt.Errorf("grant mismatch %d/%s", k.client, k.route)
		}
	}
	return nil
}
func putRows[T any](tx *gorm.DB, rows []T) error {
	if len(rows) == 0 {
		return nil
	}
	return tx.Clauses(clause.OnConflict{UpdateAll: true}).CreateInBatches(rows, 100).Error
}
func (g accessGraph) persist(tx *gorm.DB, old accessGraph, version uint64, source string) error {
	for k := range old.grants {
		if _, ok := g.grants[k]; !ok {
			if err := tx.Where("client_id=? AND route_key=?", k.client, k.route).Delete(&model.AccessGrant{}).Error; err != nil {
				return err
			}
		}
	}
	for k := range old.routes {
		if _, ok := g.routes[k]; !ok {
			if err := tx.Where("key=?", k).Delete(&model.AccessRoute{}).Error; err != nil {
				return err
			}
		}
	}
	for k := range old.servers {
		if _, ok := g.servers[k]; !ok {
			if err := tx.Where("key=?", k).Delete(&model.AccessServer{}).Error; err != nil {
				return err
			}
		}
	}
	var servers []model.AccessServer
	var routes []model.AccessRoute
	var grants []model.AccessGrant
	for k, v := range g.servers {
		if old.servers[k] != v {
			servers = append(servers, v)
		}
	}
	for k, v := range g.routes {
		if old.routes[k] != v {
			routes = append(routes, v)
		}
	}
	for k, v := range g.grants {
		if w, ok := old.grants[k]; !ok || w.Position != v.Position {
			v.Version = version
			v.Source = source
			v.Confirmed = w.Confirmed
			grants = append(grants, v)
		}
	}
	if err := putRows(tx, servers); err != nil {
		return err
	}
	if err := putRows(tx, routes); err != nil {
		return err
	}
	return putRows(tx, grants)
}
func verifyGraph(tx *gorm.DB) error {
	want, err := legacyGraph(tx)
	if err != nil {
		return err
	}
	have, err := storedGraph(tx)
	if err != nil {
		return err
	}
	return want.compare(have)
}

// The CLI holds SQLite's immediate transaction for each boundary. A failed
// check must never repair drift implicitly or advance the migration state.
func SwitchAccess(db *gorm.DB, action string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		st, err := AccessState(tx)
		if err != nil {
			return err
		}
		if action == "shadow" && (st.Mode == "" || st.Mode == "legacy") {
			if err := tx.AutoMigrate(&model.AccessServer{}, &model.AccessRoute{}, &model.AccessGrant{}, &model.AccessEvent{}); err != nil {
				return err
			}
			want, err := legacyGraph(tx)
			if err != nil {
				return err
			}
			have, err := storedGraph(tx)
			if err != nil {
				return err
			}
			if err = want.persist(tx, have, st.ID+1, "backfill"); err != nil {
				return err
			}
		} else if st.Mode == "" || st.Mode == "legacy" {
			return errors.New("run shadow first")
		}
		if err := verifyGraph(tx); err != nil {
			return err
		}
		if err = verifyOutput(tx); err != nil {
			return err
		}
		if action == "check" || action == st.Mode {
			return nil
		}
		switch action {
		case "shadow":
			if unified(st.Mode) {
				return errors.New("rollback before backfill")
			}
		case "read":
			open, e := HandoffOpen(tx)
			if e != nil {
				return e
			}
			if open {
				var h LocalHandoff
				if e = tx.First(&h).Error; e != nil {
					return e
				}
				_, grants, e := h.checkedSnapshot(tx)
				if e != nil {
					return e
				}
				if h.Failure != "" || h.Applied != grants.Revision(h.Epoch) {
					return errors.New("wait for local confirmation")
				}
				if e = confirmLocal(tx, grants); e != nil {
					return e
				}
			}
			if st.Mode != "shadow" {
				return errors.New("shadow required")
			}
		case "write":
			if st.Mode != "read" {
				return errors.New("read required")
			}
		case "rollback":
			action = "legacy"
		default:
			return errors.New("unknown access migration step")
		}
		return accessEvent(tx, action, "switch")
	})
}

// Management changes share the caller's transaction. Old clients can still
// submit legacy shapes, but cannot overwrite an already divergent projection.
func AccessMutation(tx *gorm.DB, action string, fn func() error) error {
	st, err := AccessState(tx)
	if err != nil {
		return err
	}
	if st.Mode == "" || st.Mode == "legacy" {
		return fn()
	}
	if err = verifyGraph(tx); err != nil {
		return err
	}
	if err = fn(); err != nil {
		return err
	}
	want, err := legacyGraph(tx)
	if err != nil {
		return err
	}
	have, err := storedGraph(tx)
	if err != nil {
		return err
	}
	if err = want.persist(tx, have, st.ID+1, action); err != nil {
		return err
	}
	if err = verifyGraph(tx); err != nil {
		return err
	}
	return accessEvent(tx, st.Mode, action)
}

type Catalog struct {
	Version  uint64
	Routes   []model.AccessRoute
	Servers  []model.AccessServer
	Selected map[uint][]string
}

func AccessCatalog(tx *gorm.DB) (*Catalog, error) {
	st, err := AccessState(tx)
	if err != nil || st.Mode != "write" {
		return nil, err
	}
	c := &Catalog{Version: st.ID, Routes: []model.AccessRoute{}, Selected: map[uint][]string{}}
	if err = tx.Order("key").Find(&c.Servers).Error; err != nil {
		return nil, err
	}
	if err = tx.Order("key").Find(&c.Routes).Error; err != nil {
		return nil, err
	}
	var grants []model.AccessGrant
	if err = tx.Order("position,route_key").Find(&grants).Error; err != nil {
		return nil, err
	}
	for _, g := range grants {
		c.Selected[g.ClientID] = append(c.Selected[g.ClientID], g.RouteKey)
	}
	return c, nil
}
func ProjectRemote(tx *gorm.DB, n *model.RemoteNode) error {
	st, err := AccessState(tx)
	if err != nil || !unified(st.Mode) {
		return err
	}
	return projectAssignments(tx, n)
}
func projectAssignments(tx *gorm.DB, n *model.RemoteNode) error {
	var s NodeSpec
	if err := json.Unmarshal([]byte(n.Spec), &s); err != nil {
		return err
	}
	for proto, dst := range map[string]*[]uint{"reality": &s.RealityClients, "hysteria2": &s.HYClients} {
		var ids []uint
		if err := tx.Model(&model.AccessGrant{}).Where("route_key=?", remoteKey(n.ID)+":"+proto).Order("client_id").Pluck("client_id", &ids).Error; err != nil {
			return err
		}
		legacy := slices.Clone(*dst)
		slices.Sort(legacy)
		if !slices.Equal(legacy, ids) {
			return errors.New("remote grant drift")
		}
		*dst = ids
	}
	b, err := json.Marshal(s)
	n.Spec = string(b)
	return err
}

// Compare the actual renderer inputs at a single clock boundary. This catches
// changes in identity derivation, tags or ordering that counts cannot detect.
func verifyOutput(tx *gorm.DB) error {
	var clients []model.Client
	var nodes []model.RemoteNode
	if err := tx.Order("id").Find(&clients).Error; err != nil {
		return err
	}
	if err := tx.Find(&nodes).Error; err != nil {
		return err
	}
	now := time.Now().Unix()
	for _, n := range nodes {
		prev, links, err := Desired(n, clients, now)
		if err != nil {
			return err
		}
		if err = projectAssignments(tx, &n); err != nil {
			return err
		}
		next, projected, err := Desired(n, clients, now)
		if err != nil {
			return err
		}
		if prev.Revision() != next.Revision() || !reflect.DeepEqual(links, projected) {
			return fmt.Errorf("output mismatch on server %d", n.ID)
		}
	}
	return nil
}
