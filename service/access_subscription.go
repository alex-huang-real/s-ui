package service

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/alireza0/s-ui/database/model"
	"github.com/alireza0/s-ui/internal/fleet"
	"gorm.io/gorm"
)

func bindingDigest(c model.Client, r model.AccessRoute) string {
	var config map[string]json.RawMessage
	if json.Unmarshal(c.Config, &config) != nil {
		return ""
	}
	kind := r.Protocol
	if kind == "reality" {
		kind = "vless"
	}
	if len(config[kind]) == 0 {
		return ""
	}
	return fleet.Hash(config[kind])
}

// Confirm only users actually present in the applied revision. An unrelated
// pending change must not hide other users' previously confirmed routes.
func confirmLocal(tx *gorm.DB, g fleet.Grants) error {
	var rows []model.AccessRoute
	if err := tx.Where("server_key=?", "local").Find(&rows).Error; err != nil {
		return err
	}
	var clients []model.Client
	if err := tx.Select("id,config").Find(&clients).Error; err != nil {
		return err
	}
	byID := map[uint]model.Client{}
	for _, c := range clients {
		byID[c.Id] = c
	}
	if err := tx.Model(&model.AccessGrant{}).Where("route_key LIKE 'local:%'").Update("confirmed", "").Error; err != nil {
		return err
	}
	for _, r := range rows {
		for _, u := range g[r.Tag] {
			digest := bindingDigest(byID[u.ID], r)
			if digest == "" {
				return errors.New("missing applied credential")
			}
			if err := tx.Model(&model.AccessGrant{}).Where("client_id=? AND route_key=?", u.ID, r.Key).Update("confirmed", digest).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func filterLocal(tx *gorm.DB, c *model.Client) error {
	open, err := HandoffOpen(tx)
	if err != nil {
		return err
	}
	var routes []struct {
		model.AccessRoute
		Confirmed string
	}
	err = tx.Table("access_routes").Select("access_routes.*, access_grants.confirmed").
		Joins("JOIN access_grants ON access_grants.route_key=access_routes.key").
		Where("access_grants.client_id=? AND server_key=? AND enabled=1", c.Id, "local").
		Order("access_grants.position").Scan(&routes).Error
	if err != nil {
		return err
	}
	ids := []uint{}
	tags := map[string]bool{}
	if eligible(*c, time.Now().Unix()) {
		for _, r := range routes {
			if open && (r.Confirmed == "" || r.Confirmed != bindingDigest(*c, r.AccessRoute)) {
				continue
			}
			ids = append(ids, r.LocalID)
			tags[r.Tag] = true
		}
	}
	c.Inbounds, _ = json.Marshal(ids)
	var links []json.RawMessage
	if len(c.Links) > 0 {
		if err = json.Unmarshal(c.Links, &links); err != nil {
			return err
		}
	}
	kept := []json.RawMessage{}
	for _, raw := range links {
		var l PublishedLink
		if err = json.Unmarshal(raw, &l); err != nil {
			return err
		}
		if l.Type != "local" || tags[l.Remark] {
			kept = append(kept, raw)
		}
	}
	c.Links, _ = json.Marshal(kept)
	return nil
}
