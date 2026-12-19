//go:build with_quic

package main

import (
	"github.com/alireza0/s-ui/core/protocol/hysteria2"
	"github.com/sagernet/sing-box/adapter/inbound"
)

func registerAgentQUIC(r *inbound.Registry) { hysteria2.RegisterInbound(r) }
