package main

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/alireza0/s-ui/internal/fleet"
)

type localOwner struct {
	bundle fleet.LocalBundle
	proc   *process
	grants fleet.Grants
}

// The persisted grants are the last confirmed local candidate. Rebuilding
// from them preserves the identity map even when the panel is offline.
func (a *agent) applyLocal(g fleet.Grants) error {
	l := a.local
	data, ids, err := g.RenderLocal(l.bundle.Template, statsAddr)
	if err != nil {
		return err
	}
	old := l.proc.cmd
	if err = a.activate(data, len(ids) == 0); err != nil {
		return err
	}
	a.mon.identities = ids
	if old != l.proc.cmd {
		a.mon.pid = 0
	}
	l.grants = g
	if err = fleet.WriteState(a.dir, "grants.json", g); err != nil {
		return err
	}
	a.report.Applied = g.Revision(l.bundle.Epoch)
	a.report.Failure = ""
	return nil
}

func (a *agent) sampleLocal() error {
	return a.mon.collect(context.Background(), a.dir, a.local.proc.cmd.Process.Pid, statsAddr)
}

func (a *agent) acceptLocal(reply fleet.Response) error {
	l := a.local
	if reply.Protocol != fleet.ProtocolVersion || reply.Epoch != l.bundle.Epoch || reply.Config != nil ||
		reply.Receipt != (fleet.Ledger{Epoch: l.bundle.Epoch, Totals: a.report.Usage}).Receipt() {
		return errors.New("invalid handoff receipt")
	}
	if reply.Local == nil {
		if reply.Revision != a.report.Applied || reply.Revision == "" {
			return errors.New("invalid local confirmation")
		}
		return nil
	}
	if reply.Local.Revision(reply.Epoch) != reply.Revision {
		return errors.New("invalid local revision")
	}
	if err := a.applyLocal(reply.Local); err != nil {
		a.report.Failure = "apply"
		return err
	}
	log.Print("applied local revision ", reply.Revision[:12])
	return nil
}

func (a *agent) runLocal(ctx context.Context) error {
	l := a.local
	defer l.proc.stop()
	var g fleet.Grants
	err := fleet.ReadState(a.dir, "grants.json", &g)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	a.report.Epoch = l.bundle.Epoch
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var next time.Time
	for {
		_, statErr := os.Stat(filepath.Join(a.dir, "seal.request"))
		if statErr == nil || ctx.Err() != nil {
			if l.proc.healthy() {
				if err := a.sampleLocal(); err != nil {
					if ctx.Err() != nil {
						return err
					}
					log.Print("seal pending: final statistics unavailable")
					<-ticker.C
					continue
				}
			}
			if err := l.proc.stop(); err != nil {
				return err
			}
			if statErr == nil {
				return fleet.WriteState(a.dir, "sealed.json", fleet.Ledger{Epoch: l.bundle.Epoch, Totals: a.mon.totals})
			}
			return nil
		}
		if !os.IsNotExist(statErr) {
			return statErr
		}
		if time.Now().After(next) {
			if g != nil && l.grants == nil {
				// Never resurrect stale grants after an interrupted activation.
				data, ids, renderErr := g.RenderLocal(l.bundle.Template, statsAddr)
				active, readErr := os.ReadFile(a.active())
				if renderErr == nil && ((len(ids) == 0 && os.IsNotExist(readErr)) || (readErr == nil && bytes.Equal(data, active))) {
					if err := a.applyLocal(g); err != nil {
						log.Print("local recovery failed: ", err)
					}
				} else {
					log.Print("interrupted activation; waiting for controller")
				}
				g = nil
			}
			if !l.proc.healthy() && len(a.mon.identities) > 0 {
				a.report.Applied = ""
				if err := a.applyLocal(l.grants); err != nil {
					a.report.Failure = "apply"
				}
			}
			health := &a.mon.health
			health.Running = l.proc.healthy()
			health.StatsOK = health.Running && a.sampleLocal() == nil
			a.report.Health = health
			a.report.Usage = a.mon.totals
			prev := a.report.Applied
			err := a.sync(ctx)
			wait := 20 * time.Second
			if err != nil {
				log.Print("handoff sync: ", err)
			} else if prev != a.report.Applied {
				wait = time.Second
			}
			next = time.Now().Add(wait)
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}
