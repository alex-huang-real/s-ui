package sub

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/alireza0/s-ui/logger"
	"github.com/alireza0/s-ui/util"
)

type Link struct {
	Type   string `json:"type"`
	Remark string `json:"remark"`
	Uri    string `json:"uri"`
	Remote bool   `json:"remote,omitempty"`
}

type LinkService struct {
}

func (s *LinkService) GetLinks(linkJson *json.RawMessage, types string, clientInfo string) []string {
	links := []Link{}
	var result []string
	err := json.Unmarshal(*linkJson, &links)
	if err != nil {
		return nil
	}
	for _, link := range links {
		switch link.Type {
		case "external":
			result = append(result, link.Uri)
		case "sub":
			subLinks := util.GetExternalLink(link.Uri)
			result = append(result, strings.Split(subLinks, "\n")...)
		case "local":
			if types == "all" {
				result = append(result, s.addClientInfo(link.Uri, clientInfo))
			}
		}
	}
	return result
}

func (s *LinkService) GetExternalOutbounds(linkJson *json.RawMessage) ([]map[string]interface{}, []string) {
	outbounds, tags, _ := s.getExternalOutboundsWithSource(linkJson, false, "")
	return outbounds, tags
}

func (s *LinkService) GetExternalOutboundsForClash(linkJson *json.RawMessage) ([]map[string]interface{}, []string) {
	outbounds, tags, _ := s.getExternalOutboundsWithSource(linkJson, true, "")
	return outbounds, tags
}

func (s *LinkService) getExternalOutbounds(linkJson *json.RawMessage, forClash bool) ([]map[string]interface{}, []string) {
	outbounds, tags, _ := s.getExternalOutboundsWithSource(linkJson, forClash, "")
	return outbounds, tags
}

func (s *LinkService) getExternalOutboundsWithSource(linkJson *json.RawMessage, forClash bool, remotePrefix string) ([]map[string]interface{}, []string, []bool) {
	links := []Link{}
	err := json.Unmarshal(*linkJson, &links)
	if err != nil {
		return nil, nil, nil
	}

	var outbounds []map[string]interface{}
	var tags []string
	var remoteFlags []bool
	parseOutbound := util.GetOutbound
	parseSub := util.GetExternalSub
	if forClash {
		parseOutbound = util.GetOutboundForClash
		parseSub = util.GetExternalSubForClash
	}

	for _, link := range links {
		switch link.Type {
		case "external":
			outbound, tag, err := parseOutbound(link.Uri, 0)
			if err == nil && outbound != nil && len(tag) > 0 {
				isRemote := link.Remote || strings.HasPrefix(tag, "remote-")
				if isRemote && remotePrefix != "" {
					tag = remotePrefix + "-" + tag
					(*outbound)["tag"] = tag
				}
				outbounds = append(outbounds, *outbound)
				tags = append(tags, tag)
				remoteFlags = append(remoteFlags, isRemote)
			}
		case "sub":
			subOutbounds, err := parseSub(link.Uri)
			if err != nil {
				logger.Warning("sub: Error getting external sub:", err)
				continue
			}
			for _, outbound := range subOutbounds {
				if tag, _ := outbound["tag"].(string); len(tag) > 0 {
					outbounds = append(outbounds, outbound)
					tags = append(tags, tag)
					remoteFlags = append(remoteFlags, false)
				}
			}
		}
	}

	// Make tags unique; sing-box and clash reject duplicate tags/names.
	seen := make(map[string]int)
	for i, tag := range tags {
		if n := seen[tag]; n > 0 {
			newTag := fmt.Sprintf("%s-%d", tag, n)
			seen[tag] = n + 1
			tags[i] = newTag
			outbounds[i]["tag"] = newTag
		} else {
			seen[tag] = 1
		}
	}

	return outbounds, tags, remoteFlags
}

func (s *LinkService) addClientInfo(uri string, clientInfo string) string {
	if len(clientInfo) == 0 {
		return uri
	}
	protocol := strings.Split(uri, "://")
	if len(protocol) < 2 {
		return uri
	}
	switch protocol[0] {
	case "vmess":
		var vmessJson map[string]interface{}
		config, err := util.B64StrToByte(protocol[1])
		if err != nil {
			logger.Warning("sub: Error decoding vmess content:", err)
			return uri
		}
		err = json.Unmarshal(config, &vmessJson)
		if err != nil {
			logger.Warning("sub: Error decoding vmess content:", err)
			return uri
		}
		// A vmess link with no "ps", or one whose "ps" is not a string, used
		// to panic here and take down the whole subscription response.
		ps, _ := vmessJson["ps"].(string)
		vmessJson["ps"] = ps + clientInfo
		result, err := json.MarshalIndent(vmessJson, "", "  ")
		if err != nil {
			logger.Warning("sub: Error decoding vmess + clientInfo content:", err)
			return uri
		}
		return "vmess://" + util.ByteToB64Str(result)
	default:
		return uri + clientInfo
	}
}
