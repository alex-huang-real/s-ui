package api

import (
	"encoding/json"
	"errors"

	"github.com/alireza0/s-ui/database/model"
	"github.com/alireza0/s-ui/internal/fleet"
	"github.com/alireza0/s-ui/service"
	"gorm.io/gorm"
)

func healthOf(n model.RemoteNode) *fleet.Health {
	var h fleet.Health
	if json.Unmarshal([]byte(n.Health), &h) != nil {
		return nil
	}
	return &h
}
func usageOf(n model.RemoteNode) fleet.Usage {
	u := fleet.Usage{}
	if n.Usage != "" {
		_ = json.Unmarshal([]byte(n.Usage), &u)
	}
	return u
}

// Node lifetime counters survive lost replies and client quota resets.
// Advance the cursor and charge clients in the same transaction.
func recordUsage(db *gorm.DB, n *model.RemoteNode, sample fleet.Usage) error {
	if len(sample) == 0 {
		return nil
	}
	var spec service.NodeSpec
	var pub service.Publication
	if err := json.Unmarshal([]byte(n.Spec), &spec); err != nil {
		return err
	}
	if n.Published != "" {
		if err := json.Unmarshal([]byte(n.Published), &pub); err != nil {
			return err
		}
	}
	allowed := map[uint]bool{}
	for _, id := range append(spec.RealityClients, spec.HYClients...) {
		allowed[id] = true
	}
	totals := fleet.Usage{}
	if n.Usage != "" {
		if err := json.Unmarshal([]byte(n.Usage), &totals); err != nil {
			return err
		}
	}
	changed := false
	for id, v := range sample {
		if !allowed[id] && len(pub[id]) == 0 {
			continue
		}
		prev := totals[id]
		if v.Up < prev.Up || v.Down < prev.Down {
			continue
		}
		if v == prev {
			continue
		}
		if v.Up > 1<<58 || v.Down > 1<<58 {
			return errors.New("invalid usage")
		}
		err := db.Model(&model.Client{}).Where("id = ?", id).UpdateColumns(map[string]any{
			"up":   gorm.Expr("COALESCE(up,0) + ?", v.Up-prev.Up),
			"down": gorm.Expr("COALESCE(down,0) + ?", v.Down-prev.Down),
		}).Error
		if err != nil {
			return err
		}
		totals[id] = v
		changed = true
	}
	if !changed {
		return nil
	}
	b, err := json.Marshal(totals)
	if err != nil {
		return err
	}
	return db.Model(n).UpdateColumn("usage", string(b)).Error
}
