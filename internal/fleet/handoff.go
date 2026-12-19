package fleet

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// LocalBundle stays on the host. The sync endpoint can change only the
// typed users of existing inbounds, never TLS paths, routes or listeners.
type LocalBundle struct {
	Epoch, Token, Lock string
	Template           json.RawMessage
}
type Grant struct {
	ID       uint
	Name     string `json:"name"`
	UUID     string `json:"uuid,omitempty"`
	Password string `json:"password,omitempty"`
	Flow     string `json:"flow,omitempty"`
}
type Grants map[string][]Grant

type Ledger struct {
	Epoch  string
	Totals Usage
}

func (l Ledger) Receipt() string { b, _ := json.Marshal(l); return Hash(b) }
func (g Grants) Revision(epoch string) string {
	b, _ := json.Marshal(g)
	return Hash(append([]byte(epoch), b...))
}

type obj = map[string]any

func decode(raw []byte) (obj, error) {
	var root obj
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if !json.Valid(raw) || d.Decode(&root) != nil || root == nil {
		return nil, errors.New("invalid local configuration")
	}
	return root, nil
}

// SplitLocal preserves even settings that the remote v1 renderer cannot
// represent. Refuse unknown user fields instead of silently stripping them.
func SplitLocal(raw []byte, ids map[string]uint) (json.RawMessage, Grants, error) {
	root, err := decode(raw)
	if err != nil {
		return nil, nil, err
	}
	if ex, ok := root["experimental"].(obj); ok && ex["v2ray_api"] != nil {
		return nil, nil, errors.New("existing statistics endpoint conflicts with handoff")
	}
	ins, _ := root["inbounds"].([]any)
	if len(ins) == 0 {
		return nil, nil, errors.New("no local inbounds")
	}
	grants := Grants{}
	for _, entry := range ins {
		in, _ := entry.(obj)
		tag, _ := in["tag"].(string)
		if _, dup := grants[tag]; tag == "" || dup || (in["type"] != "vless" && in["type"] != "hysteria2") {
			return nil, nil, errors.New("unsupported or ambiguous local inbound")
		}
		grants[tag] = []Grant{}
		users, ok := in["users"].([]any)
		if !ok && in["users"] != nil {
			return nil, nil, errors.New("invalid users")
		}
		seen := map[uint]bool{}
		for _, user := range users {
			b, _ := json.Marshal(user)
			var g Grant
			d := json.NewDecoder(bytes.NewReader(b))
			d.DisallowUnknownFields()
			if d.Decode(&g) != nil || g.ID != 0 || g.Name == "" || strings.Contains(g.Name, ">>>") {
				return nil, nil, errors.New("unsupported historical user fields")
			}
			id, ok := ids[g.Name]
			if !ok || (id != 0 && seen[id]) {
				return nil, nil, errors.New("unmapped or duplicate historical identity")
			}
			seen[id] = true
			if id == 0 {
				continue
			} // disabled, expired or depleted
			g.ID = id
			if !g.valid(in["type"]) {
				return nil, nil, errors.New("missing or incompatible historical credential")
			}
			grants[tag] = append(grants[tag], g)
		}
		slices.SortFunc(grants[tag], func(a, b Grant) int { return strings.Compare(a.Name, b.Name) })
		delete(in, "users")
	}
	b, err := json.Marshal(root)
	return b, grants, err
}
func (g Grant) valid(kind any) bool {
	return g.ID > 0 && g.Name != "" && !strings.Contains(g.Name, ">>>") && ((kind == "vless" && g.UUID != "" && g.Password == "") || (kind == "hysteria2" && g.Password != "" && g.UUID == "" && g.Flow == ""))
}
func (g Grants) RenderLocal(template []byte, stats string) ([]byte, map[string]uint, error) {
	root, err := decode(template)
	if err != nil {
		return nil, nil, err
	}
	ins, _ := root["inbounds"].([]any)
	if len(ins) == 0 || len(g) != len(ins) {
		return nil, nil, errors.New("inbound set mismatch")
	}
	ids := map[string]uint{}
	names := []string{}
	for _, item := range ins {
		in, _ := item.(obj)
		tag, _ := in["tag"].(string)
		grants, ok := g[tag]
		if !ok {
			return nil, nil, errors.New("unknown inbound")
		}
		users := []obj{}
		for _, u := range grants {
			if !u.valid(in["type"]) || (ids[u.Name] != 0 && ids[u.Name] != u.ID) {
				return nil, nil, errors.New("invalid grant")
			}
			if ids[u.Name] == 0 {
				names = append(names, u.Name)
			}
			ids[u.Name] = u.ID
			user := obj{"name": u.Name}
			if u.UUID != "" {
				user["uuid"] = u.UUID
				if u.Flow != "" {
					user["flow"] = u.Flow
				}
			} else {
				user["password"] = u.Password
			}
			users = append(users, user)
		}
		in["users"] = users
	}
	ex, _ := root["experimental"].(obj)
	if ex == nil {
		ex = obj{}
		root["experimental"] = ex
	}
	ex["v2ray_api"] = obj{"listen": stats, "stats": obj{"enabled": true, "users": names}}
	b, err := json.MarshalIndent(root, "", "  ")
	return b, ids, err
}

func WriteState(dir, name string, value any) error {
	f, err := os.CreateTemp(dir, ".handoff-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(value)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}
func ReadState(dir, name string, dst any) error {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	if json.Unmarshal(b, dst) != nil {
		return fmt.Errorf("invalid %s", name)
	}
	return nil
}
