package guard

import (
	"context"
	"testing"

	"github.com/gotd/td/tg"
	"tg_block/internal/telegram"
)

func TestSyncNames(t *testing.T) {
	g, _ := fixture(t)
	ctx := context.Background()
	g.exec("INSERT INTO people(id,name) VALUES(10,''),(11,'old'),(12,'keep'); INSERT INTO members(gid,uid,state) VALUES(-100,10,'trusted'),(-100,11,'blocked'),(-100,12,'pending')")
	ids := map[int64]telegram.User{}
	page := &tg.ChannelsChannelParticipants{}
	for _, id := range []int64{10, 11, 12, 13} {
		page.Participants = append(page.Participants, &tg.ChannelParticipant{UserID: id})
	}
	page.Users = []tg.UserClass{&tg.User{ID: 99, FirstName: "other"}, &tg.User{ID: 13, FirstName: "New"}, &tg.User{ID: 10, FirstName: "Ivan", LastName: "Ivanov", Username: "ivan"}, &tg.User{ID: 11, FirstName: "Updated"}}
	collectPage(ids, page)
	if len(ids) != 4 {
		t.Fatal(ids)
	}
	must(t, g.stageMembers(ctx, ids))
	var nonce int64
	must(t, g.db.QueryRow("SELECT nonce FROM candidates WHERE id=13").Scan(&nonce))
	must(t, g.confirm(ctx, nonce))
	check := func(id int, want string) {
		t.Helper()
		var got string
		must(t, g.db.QueryRow("SELECT state||':'||name FROM people JOIN members ON uid=id WHERE id=?", id).Scan(&got))
		if got != want {
			t.Fatal(got, want)
		}
	}
	check(10, "trusted:Ivan Ivanov @ivan")
	check(11, "blocked:Updated")
	check(12, "pending:keep")
	check(13, "trusted:New")
	must(t, g.group(ctx, telegram.User{ID: 10, FirstName: "Renamed"}, nil))
	check(10, "trusted:Renamed")
}
