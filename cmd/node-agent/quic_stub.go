//go:build !with_quic

package main

import "github.com/sagernet/sing-box/adapter/inbound"

func registerAgentQUIC(*inbound.Registry) {}
