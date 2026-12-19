package sub

import (
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alireza0/s-ui/database"
	"github.com/alireza0/s-ui/database/model"
)

func TestLegacyRemoteOutage(t *testing.T) {
	antiProbingDB(t)
	db := database.GetDB()
	engine, path := antiProbingSubEngine(t)
	c := model.Client{Name: "alice", SubToken: "fixture", Enable: true, Config: json.RawMessage("{}"), Inbounds: json.RawMessage("[]"), Links: json.RawMessage(`[{"type":"local","remark":"line","uri":"original-link"}]`)}
	if err := db.Create(&c).Error; err != nil {
		t.Fatal(err)
	}
	request := func(token string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest("GET", path+"alice?token="+token, nil))
		return w
	}
	before := request("fixture")
	if err := db.Exec("ALTER TABLE remote_nodes RENAME TO offline_nodes").Error; err != nil {
		t.Fatal(err)
	}
	if r := request("wrong"); r.Code != 404 {
		t.Fatal(r.Code)
	}
	t.Run("legacy", func(t *testing.T) {
		r := request("fixture")
		body, _ := base64.StdEncoding.DecodeString(r.Body.String())
		if r.Code != 200 || r.Body.String() != before.Body.String() || !strings.Contains(string(body), "original-link") {
			t.Fatalf("lost original subscription, HTTP %d", r.Code)
		}
	})
	for _, mode := range []string{"read", "write", "unknown"} {
		if err := db.Create(&model.AccessEvent{Mode: mode}).Error; err != nil {
			t.Fatal(err)
		}
		if r := request("fixture"); r.Code != 503 {
			t.Fatalf("mode %s did not fail closed: %d", mode, r.Code)
		}
	}
}
