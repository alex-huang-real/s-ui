//go:build with_quic && with_utls

package core

import (
	"context"
	"encoding/base64"
	"testing"

	"github.com/alireza0/s-ui/internal/fleet"
	"github.com/sagernet/sing-box/option"
)

func TestRemoteNodeConfig(t *testing.T) {
	cert, key := writeTestCert(t)
	cfg := fleet.Config{
		SNI: "www.example.org", RealityPort: 47867, HYPort: 443,
		PrivateKey: base64.RawURLEncoding.EncodeToString([]byte("12345678901234567890123456789012")), ShortID: "1234567890abcdef",
		VLESS: []fleet.User{{Name: "test", Password: "00112233-4455-4677-8899-aabbccddeeff"}},
		HY2:   []fleet.User{{Name: "test", Password: "test-password"}},
	}
	data, err := cfg.Render(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	ctx := Context(context.Background(), InboundRegistry(), OutboundRegistry(), EndpointRegistry(), DNSTransportRegistry(), ServiceRegistry(), CertificateProviderRegistry())
	var opts option.Options
	if err = opts.UnmarshalJSONContext(ctx, data); err != nil {
		t.Fatal(err)
	}
	instance, err := NewBox(Options{Context: ctx, Options: opts})
	if err != nil {
		t.Fatal(err)
	}
	instance.Close()
}
