package main

import "testing"

func TestCapabilities(t *testing.T) {
	v := capabilities("sing-box version 1.14.7\nTags: with_quic,with_utls,with_v2ray_api\n", true)
	if v.Kernel != "1.14.7" || len(v.BuildTags) != 3 || !v.LocalRenewal || v.Tasks || !v.ManagedCertificates {
		t.Fatal(v)
	}
	if v := capabilities("", false); v.Kernel != "" || v.LocalRenewal {
		t.Fatal(v)
	}
}
