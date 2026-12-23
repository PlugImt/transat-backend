package polls_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/plugimt/transat-backend/handlers/campus/campustest"
	"github.com/plugimt/transat-backend/handlers/polls"
)

type m = campustest.M

func TestPoll(t *testing.T) {
	f := campustest.New(t, "member", "other")
	h := polls.NewHandler(f.DB, f.Push)
	f.App.Get("/polls", h.List)
	f.App.Post("/polls", h.Create)
	f.App.Get("/polls/:id", h.Get)
	f.App.Put("/polls/:id/vote", h.Vote)
	f.App.Post("/polls/:id/close", h.Close)
	f.App.Delete("/polls/:id", h.Delete)
	f.Exec(`INSERT INTO clubs_members (email, id_clubs) VALUES ('member@example.org', $1)`, campustest.Club)
	body := m{"club_id": campustest.Club, "question": "Quel thème ; le meilleur ?", "options": []string{"Années 80", "Plage"}, "anonymous": false, "members_only": true, "closes_at": time.Now().Add(time.Hour)}
	f.Call(403, "member", "POST", "/polls", body)
	f.Call(400, "respo", "POST", "/polls", m{"club_id": campustest.Club, "question": "?", "options": []string{"a", "A "}, "closes_at": time.Now().Add(time.Hour)})
	p := f.Map(201, "respo", "POST", "/polls", body)
	path := fmt.Sprintf("/polls/%v", p["id"])
	if len(f.Push.Sent) != 1 || f.Push.Sent[0].Audience.InterestedClubID != campustest.Club {
		t.Errorf("announcement: %+v", f.Push.Sent)
	}
	option := func(i int) any { return p["options"].([]any)[i].(m)["id"] }

	f.Call(404, "other", "GET", path, nil)
	if n := len(f.Map(200, "other", "GET", "/polls", nil)["polls"].([]any)); n != 0 {
		t.Error("a members-only poll shows to others")
	}
	if _, shown := f.Map(200, "member", "GET", path, nil)["options"].([]any)[0].(m)["votes"]; shown {
		t.Error("results show before voting")
	}
	f.Call(400, "member", "PUT", path+"/vote", m{"options": []any{option(0), option(1)}})
	f.Call(400, "member", "PUT", path+"/vote", m{"options": []any{99999}})
	f.Call(200, "member", "PUT", path+"/vote", m{"options": []any{option(0)}})
	r := f.Map(200, "member", "PUT", path+"/vote", m{"options": []any{option(1)}})
	first, second := r["options"].([]any)[0].(m), r["options"].([]any)[1].(m)
	if first["votes"] != 0.0 || second["votes"] != 1.0 || r["voters"] != 1.0 || second["voters"].([]any)[0].(m)["first_name"] != "member" {
		t.Errorf("after changing the vote: %v", r)
	}
	f.Exec(`UPDATE polls SET anonymous = true`)
	if _, named := f.Map(200, "respo", "GET", path, nil)["options"].([]any)[1].(m)["voters"]; named {
		t.Error("an anonymous poll names voters")
	}
	f.Call(403, "member", "POST", path+"/close", nil)
	f.Call(200, "respo", "POST", path+"/close", nil)
	f.Call(409, "member", "PUT", path+"/vote", m{"options": []any{option(0)}})
	f.Call(204, "admin", "DELETE", path, nil)
}
