package service

import (
	"encoding/json"
	"errors"
	"slices"

	"github.com/alireza0/s-ui/database/model"
	"gorm.io/gorm"
)

// Only changed nodes are sent. An omitted protocol keeps its current value.
type clientGrant struct {
	ID         uint
	Generation uint64
	Reality    *bool
	HY2        *bool
}

func setMember(ids []uint, id uint, enabled *bool) []uint {
	if enabled == nil || slices.Contains(ids, id) == *enabled {
		return ids
	}
	if *enabled {
		return append(ids, id)
	}
	return slices.DeleteFunc(ids, func(v uint) bool { return v == id })
}

func saveAssignments(tx *gorm.DB, n model.RemoteNode, s NodeSpec) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	result := tx.Model(&model.RemoteNode{}).Where("id = ? AND generation = ?", n.ID, n.Generation).Updates(map[string]any{"spec": string(data), "generation": n.Generation + 1})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("remote node changed; reopen the client editor")
	}
	return nil
}

func saveClientGrants(tx *gorm.DB, id uint, changes []clientGrant) error {
	for _, change := range changes {
		if change.ID == 0 || (change.Reality == nil && change.HY2 == nil) {
			return errors.New("invalid remote assignment")
		}
		var n model.RemoteNode
		if err := tx.First(&n, change.ID).Error; err != nil {
			return err
		}
		if n.Generation != change.Generation {
			return errors.New("remote node changed; reopen the client editor")
		}
		var s NodeSpec
		if err := json.Unmarshal([]byte(n.Spec), &s); err != nil {
			return err
		}
		s.RealityClients = setMember(s.RealityClients, id, change.Reality)
		s.HYClients = setMember(s.HYClients, id, change.HY2)
		if err := saveAssignments(tx, n, s); err != nil {
			return err
		}
	}
	return nil
}

func removeClientGrants(tx *gorm.DB, ids []uint) error {
	var nodes []model.RemoteNode
	if err := tx.Find(&nodes).Error; err != nil {
		return err
	}
	removed := map[uint]bool{}
	for _, id := range ids {
		removed[id] = true
	}
	drop := func(id uint) bool { return removed[id] }
	for _, n := range nodes {
		var s NodeSpec
		if err := json.Unmarshal([]byte(n.Spec), &s); err != nil {
			return err
		}
		before := len(s.RealityClients) + len(s.HYClients)
		s.RealityClients = slices.DeleteFunc(s.RealityClients, drop)
		s.HYClients = slices.DeleteFunc(s.HYClients, drop)
		if len(s.RealityClients)+len(s.HYClients) != before {
			if err := saveAssignments(tx, n, s); err != nil {
				return err
			}
		}
	}
	return nil
}
