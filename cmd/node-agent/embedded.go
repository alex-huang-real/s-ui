package main

import (
	"context"
	"errors"
	"os"
	goruntime "runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/alireza0/s-ui/core/sessiontracker"
	"github.com/alireza0/s-ui/internal/fleet"
	box "github.com/sagernet/sing-box"
	"github.com/sagernet/sing-box/include"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing/common/json"
)

func (p *process) sample(ctx context.Context, m *monitor, dir string) error {
	return m.collect(ctx, dir, p.generation, statsAddr)
}

type embedded struct {
	instance   *box.Box
	stats      *sessiontracker.Tracker
	generation int
	cancel     context.CancelFunc
	startedAt  time.Time
}

func (e *embedded) healthy() bool { return e.instance != nil }

func (e *embedded) telemetry(mode string) fleet.SingBoxTelemetry {
	var rtm goruntime.MemStats
	goruntime.ReadMemStats(&rtm)
	running := e.healthy()
	var uptime uint32
	if running && !e.startedAt.IsZero() {
		if up := time.Since(e.startedAt).Seconds(); up > 0 {
			uptime = uint32(up)
		}
	}
	return fleet.SingBoxTelemetry{
		Running: running,
		Mode:    mode,
		Stats: &fleet.SingBoxStats{
			NumGoroutine: uint32(goruntime.NumGoroutine()),
			Alloc:        rtm.Alloc,
			Uptime:       uptime,
		},
	}
}

func loadEmbedded(ctx context.Context, path string) (*box.Box, *sessiontracker.Tracker, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	inbounds := include.InboundRegistry()
	// Use the same graceful QUIC close as Legacy when replacing a live kernel.
	registerAgentQUIC(inbounds)
	ctx = box.Context(ctx, inbounds, include.OutboundRegistry(), include.EndpointRegistry(), include.DNSTransportRegistry(), include.ServiceRegistry(), include.CertificateProviderRegistry())
	opts, err := json.UnmarshalExtendedContext[option.Options](ctx, data)
	if err != nil {
		return nil, nil, err
	}
	// Library mode can default to trace, including sensitive Reality diagnostics.
	// Never inherit trace/debug logging from a historical handoff template.
	if opts.Log == nil {
		opts.Log = &option.LogOptions{}
	}
	switch opts.Log.Level {
	case "warn", "error", "fatal", "panic":
	default:
		opts.Log.Level = "warn"
	}
	// Preserve the external config on disk for fallback. Only the in-memory copy
	// drops the v2ray_api listener and attaches the shared SessionTracker.
	if opts.Experimental != nil {
		opts.Experimental.V2RayAPI = nil
	}
	tracker := sessiontracker.New()
	b, err := box.New(box.Options{Context: ctx, Options: opts})
	if err != nil {
		return nil, nil, err
	}
	b.Router().AppendTracker(tracker)
	return b, tracker, nil
}

func (e *embedded) check(path string) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b, _, err := loadEmbedded(ctx, path)
	if err != nil {
		return err
	}
	return b.Close()
}

func (e *embedded) start(path string) error {
	if e.healthy() {
		return errors.New("embedded kernel already running")
	}
	ctx, cancel := context.WithCancel(context.Background())
	b, stats, err := loadEmbedded(ctx, path)
	if err != nil {
		cancel()
		return err
	}
	if err = b.Start(); err != nil {
		cancel()
		return err
	}
	e.instance, e.stats, e.cancel = b, stats, cancel
	e.startedAt = time.Now()
	e.generation++
	return nil
}

func (e *embedded) stop() error {
	if !e.healthy() {
		return nil
	}
	defer e.cancel()
	b := e.instance
	e.instance, e.stats = nil, nil
	return b.Close()
}

func (e *embedded) sample(ctx context.Context, m *monitor, dir string) error {
	if e.stats == nil {
		return errors.New("statistics unavailable")
	}
	return m.recordSnapshot(dir, e.generation, e.stats.Snapshot())
}

func (m *monitor) recordSnapshot(dir string, generation int, snap sessiontracker.Snapshot) error {
	sample := fleet.Usage{}
	for name, bytes := range snap.Users {
		if bytes.Up < 0 || bytes.Down < 0 {
			return errors.New("unmapped local counter")
		}
		var id uint
		if m.identities != nil {
			id = m.identities[name]
			if id == 0 {
				return errors.New("unmapped local counter")
			}
		} else {
			num, ok := strings.CutPrefix(name, "client-")
			if !ok {
				continue
			}
			parsed, err := strconv.ParseUint(num, 10, 64)
			if err != nil || parsed == 0 || name != "client-"+strconv.FormatUint(parsed, 10) {
				continue
			}
			id = uint(parsed)
		}
		v := sample[id]
		v.Up += bytes.Up
		v.Down += bytes.Down
		sample[id] = v
	}
	return m.accumulate(dir, generation, sample)
}

func embeddedCapabilities(cert bool) *fleet.Capabilities {
	c := capabilities("", cert)
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range info.Deps {
			if dep.Path == "github.com/sagernet/sing-box" {
				c.Kernel = strings.TrimPrefix(dep.Version, "v")
			}
		}
		for _, s := range info.Settings {
			if s.Key == "-tags" {
				c.BuildTags = capabilities("Tags: "+s.Value, cert).BuildTags
			}
		}
	}
	return c
}
