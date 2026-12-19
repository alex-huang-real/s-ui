package service

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/alireza0/s-ui/database/model"
	"gorm.io/gorm"
)

type routeChoice struct{ ServerKey, Protocol string }

// Resolve one server/protocol pair at a time. Ambiguous matches require
// the caller to supply exact route keys instead.
func (g accessGraph) resolve(choices []routeChoice) ([]string, error) {
	keys := []string{}
	for _, choice := range choices {
		key := ""
		for _, r := range g.routes {
			if r.ServerKey != choice.ServerKey || r.Protocol != choice.Protocol {
				continue
			}
			if key != "" {
				return nil, errors.New("multiple matching inbounds; select exact route keys")
			}
			key = r.Key
		}
		if key == "" {
			return nil, errors.New("no inbound for requested server and protocol")
		}
		keys = append(keys, key)
	}
	return keys, nil
}

type accessEdit struct {
	GrantChoices *[]routeChoice
	ID           uint
	Name         string
	GrantKeys    *[]string
	GrantVersion uint64
	ResetUsage   bool
	RemoteAccess []clientGrant
	RemoteOnly   bool
}

// Exact edits replace only the named users' sets. Keep the original client
// serializer for links, subscription identity, accounting and timestamps.
func (s *ClientService) Save(tx *gorm.DB, act string, data json.RawMessage, host string) (ids []uint, err error) {
	if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
		err = tx.Transaction(func(inner *gorm.DB) error {
			var e error
			ids, e = s.Save(inner, act, data, host)
			return e
		})
		return
	}
	err = AccessMutation(tx, "clients."+act, func() error {
		st, e := AccessState(tx)
		if e != nil {
			return e
		}
		var rows []json.RawMessage
		bulk := act == "addbulk" || act == "editbulk"
		if bulk {
			if e = json.Unmarshal(data, &rows); e != nil {
				return e
			}
		} else if act == "edit" || act == "new" {
			rows = []json.RawMessage{data}
		}
		var edits []accessEdit
		var before accessGraph
		if st.Mode == "write" {
			before, e = storedGraph(tx)
			if e != nil {
				return e
			}
		}
		seen := map[uint]bool{}
		for i, raw := range rows {
			var edit accessEdit
			if e = json.Unmarshal(raw, &edit); e != nil {
				return e
			}
			if edit.GrantChoices != nil {
				if edit.GrantKeys != nil || st.Mode != "write" {
					return errors.New("invalid access selection mode")
				}
				keys, e := before.resolve(*edit.GrantChoices)
				if e != nil {
					return e
				}
				edit.GrantKeys = &keys
			}
			if edit.GrantKeys == nil {
				if bulk && (len(edit.RemoteAccess) > 0 || edit.RemoteOnly) {
					return errors.New("use grantKeys for bulk remote edits")
				}
				if edit.GrantVersion != 0 {
					return errors.New("missing grantKeys")
				}
				continue
			}
			if st.Mode != "write" || edit.GrantVersion != st.ID {
				return errors.New("access changed; reload the editor")
			}
			if edit.RemoteOnly || len(edit.RemoteAccess) > 0 {
				return errors.New("conflicting grant formats")
			}
			if act == "edit" || act == "editbulk" {
				if edit.ID == 0 || seen[edit.ID] {
					return errors.New("invalid or duplicate client")
				}
				seen[edit.ID] = true
			} else if edit.ID != 0 {
				return errors.New("new clients cannot supply an ID")
			}
			local := []uint{}
			unique := map[string]bool{}
			for _, key := range *edit.GrantKeys {
				r, ok := before.routes[key]
				if !ok || unique[key] {
					return errors.New("unknown or duplicate route")
				}
				unique[key] = true
				if r.LocalID != 0 {
					local = append(local, r.LocalID)
				}
			}
			var fields map[string]json.RawMessage
			if e = json.Unmarshal(raw, &fields); e != nil {
				return e
			}
			// Legacy forms signal a manual reset with two zero counters. An
			// exact access edit may omit both fields or have opened before
			// the first sample. Only an explicit reset may drain the period.
			if edit.ID != 0 {
				var counters model.Client
				if !edit.ResetUsage {
					if e = tx.Select("up,down").First(&counters, edit.ID).Error; e != nil {
						return e
					}
				}
				fields["up"], _ = json.Marshal(counters.Up)
				fields["down"], _ = json.Marshal(counters.Down)
			}
			fields["inbounds"], _ = json.Marshal(local)
			rows[i], _ = json.Marshal(fields)
			edits = append(edits, edit)
		}
		if len(edits) > 0 {
			if len(edits) != len(rows) {
				return errors.New("mixed access formats")
			}
			if bulk {
				data, _ = json.Marshal(rows)
			} else {
				data = rows[0]
			}
		}
		ids, e = s.saveClientRows(tx, act, data, host)
		if e != nil {
			return e
		}
		if len(edits) == 0 {
			return nil
		}
		next, e := storedGraph(tx)
		if e != nil {
			return e
		}
		for _, edit := range edits {
			id := edit.ID
			if id == 0 {
				var c model.Client
				if e = tx.Select("id").Where("name=?", strings.TrimSpace(edit.Name)).First(&c).Error; e != nil {
					return e
				}
				id = c.Id
			}
			for p := range next.grants {
				if p.client == id {
					delete(next.grants, p)
				}
			}
			pos := 0
			for _, key := range *edit.GrantKeys {
				g := model.AccessGrant{ClientID: id, RouteKey: key}
				if next.routes[key].LocalID != 0 {
					g.Position = pos
					pos++
				}
				next.grants[accessPair{id, key}] = g
			}
		}
		if e = next.persist(tx, before, st.ID+1, "exact"); e != nil {
			return e
		}
		// Project each affected remote node once even when editing many users.
		var nodes []model.RemoteNode
		if e = tx.Find(&nodes).Error; e != nil {
			return e
		}
		for _, n := range nodes {
			var spec NodeSpec
			if e = json.Unmarshal([]byte(n.Spec), &spec); e != nil {
				return e
			}
			changed := false
			for proto, list := range map[string]*[]uint{"reality": &spec.RealityClients, "hysteria2": &spec.HYClients} {
				key := remoteKey(n.ID) + ":" + proto
				for p := range before.grants {
					if p.route == key && next.grants[p].ClientID == 0 {
						off := false
						*list = setMember(*list, p.client, &off)
						changed = true
					}
				}
				var added []uint
				for p := range next.grants {
					if p.route == key && before.grants[p].ClientID == 0 {
						added = append(added, p.client)
					}
				}
				slices.Sort(added)
				if len(added) > 0 {
					*list = append(*list, added...)
					changed = true
				}
			}
			if changed {
				if e = saveAssignments(tx, n, spec); e != nil {
					return e
				}
			}
		}
		// A compatibility projection is never allowed to change the submitted set.
		actual, err := legacyGraph(tx)
		if err != nil {
			return err
		}
		next.servers = actual.servers // node generations advanced with their projection
		return next.compare(actual)
	})
	return
}
