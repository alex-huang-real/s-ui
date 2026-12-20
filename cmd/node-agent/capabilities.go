package main

import (
	"context"
	"os/exec"
	"strings"
	"time"

	"github.com/alireza0/s-ui/config"
	"github.com/alireza0/s-ui/internal/fleet"
)

// Report advertised renderer support separately from actual kernel build tags.
// Version discovery must not prevent restoring the last working config.
func inspectKernel(bin string, localCert bool) *fleet.Capabilities {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	data, _ := exec.CommandContext(ctx, bin, "version").Output()
	return capabilities(string(data), localCert)
}

func capabilities(output string, localCert bool) *fleet.Capabilities {
	version := config.GetReleaseTag()
	if version == "" {
		version = config.GetVersion()
	}
	c := &fleet.Capabilities{
		Agent:               version,
		Protocols:           []string{"vless-reality", "hysteria2"},
		LocalRenewal:        localCert,
		ManagedCertificates: true,
	}
	for _, line := range strings.Split(output, "\n") {
		if v, ok := strings.CutPrefix(line, "sing-box version "); ok {
			if fields := strings.Fields(v); len(fields) > 0 {
				c.Kernel = fields[0]
			}
		}
		if v, ok := strings.CutPrefix(line, "Tags:"); ok {
			for _, tag := range strings.Split(v, ",") {
				if t := strings.TrimSpace(tag); strings.HasPrefix(t, "with_") {
					c.BuildTags = append(c.BuildTags, t)
				}
			}
		}
	}
	return c
}
