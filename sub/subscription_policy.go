package sub

import (
	"strings"

	"github.com/alireza0/s-ui/service"
)

func uniqueTags(outbounds []map[string]any, tags []string, taken map[string]bool) {
	for i, tag := range tags {
		name := uniqueOutboundTag(tag, taken)
		taken[name] = true
		tags[i] = name
		outbounds[i]["tag"] = name
	}
}

// Use only the current subscription's generated candidates. Template proxies
// stay available for manual selection but never silently become failover exits.
func applyFailover(output map[string]any, tags []string, p service.SubscriptionPolicy, remoteFlags ...[]bool) {
	var flags []bool
	if len(remoteFlags) > 0 && len(remoteFlags[0]) == len(tags) {
		flags = remoteFlags[0]
	}
	var primary, backup []string
	for i, tag := range tags {
		isRemote := strings.HasPrefix(tag, "remote-")
		if flags != nil {
			isRemote = flags[i]
		}
		if isRemote == p.RemoteFirst {
			primary = append(primary, tag)
		} else {
			backup = append(backup, tag)
		}
	}
	ordered := appendProxyNames(primary, backup)
	groups := proxyGroupList(output["proxy-groups"])
	manual := appendProxyNames([]string{"Failover", "Auto"}, ordered)
	var other []map[string]any
	for _, g := range groups {
		switch g["name"] {
		case "Proxy":
			manual = appendProxyNames(manual, proxyNames(g["proxies"]))
		case "Auto", "Failover":
		default:
			other = append(other, g)
		}
	}
	managed := []map[string]any{
		{"name": "Proxy", "type": "select", "proxies": manual},
		{"name": "Failover", "type": "fallback", "proxies": ordered, "url": p.URL, "interval": p.Interval, "lazy": false},
		{"name": "Auto", "type": "url-test", "proxies": ordered, "url": p.URL, "interval": p.Interval, "tolerance": p.Tolerance, "lazy": true},
	}
	output["proxy-groups"] = append(managed, other...)
}
