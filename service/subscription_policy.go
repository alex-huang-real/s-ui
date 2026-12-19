package service

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
)

const policyKey = "subscriptionPolicy"

type SubscriptionPolicy struct {
	Enabled     bool
	RemoteFirst bool
	URL         string
	Interval    int
	Tolerance   int
	Interrupt   bool
}

func (p SubscriptionPolicy) valid() bool {
	u, err := url.ParseRequestURI(p.URL)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil &&
		!strings.ContainsAny(p.URL, "# \r\n\t") && len(p.URL) <= 512 &&
		p.Interval >= 30 && p.Interval <= 1800 && p.Tolerance >= 1 && p.Tolerance <= 1000
}

func (s *SettingService) SubscriptionPolicy() SubscriptionPolicy {
	fallback := SubscriptionPolicy{URL: "https://www.gstatic.com/generate_204", Interval: 60, Tolerance: 80}
	row, err := s.getSetting(policyKey)
	if err != nil {
		return fallback
	}
	var p SubscriptionPolicy
	if json.Unmarshal([]byte(row.Value), &p) != nil || !p.valid() {
		return fallback
	}
	return p
}

func (s *SettingService) SaveSubscriptionPolicy(p SubscriptionPolicy) error {
	if !p.valid() {
		return errors.New("expected HTTPS URL, 30–1800 seconds, 1–1000 ms")
	}
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return s.saveSetting(policyKey, string(data))
}
