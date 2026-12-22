package roster_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/roster"
	"github.com/stretchr/testify/require"
)

type fakeDirectory struct {
	org             roster.OrganizationDirectory
	organizationErr error
	calls           int
}

func (f *fakeDirectory) ReadOrganization(context.Context) (roster.OrganizationDirectory, error) {
	f.calls++
	return f.org, f.organizationErr
}

func TestDirectorySyncManualDailyIsolationAndSenderLookup(t *testing.T) {
	db, r := api(t)
	call(t, r, 1, "PUT", "/roster", body, 200)
	call(t, r, 2, "GET", "/directory?channel_id=c", "", 404)
	call(t, r, 1, "POST", "/directory/sync?channel_id=ordinary", "", 404)
	read := func() roster.DirectoryState {
		var state roster.DirectoryState
		require.NoError(t, json.Unmarshal([]byte(call(t, r, 1, "GET", "/directory?channel_id=c", "", 200)), &state))
		return state
	}
	require.Equal(t, "queued", read().State)
	reader := &fakeDirectory{org: roster.OrganizationDirectory{FullScope: true, People: []roster.DirectoryPerson{{StaffID: "a", Name: "甲", Departments: []string{"研发部"}}, {StaffID: "b", Name: "乙"}}}}
	now := time.Now()
	sync := func(at time.Time, epoch int64) bool {
		did, err := roster.SyncDirectoryOnce(t.Context(), db, 1, "c", "dingtalk:bot", 1, epoch, reader, at)
		require.NoError(t, err)
		return did
	}
	require.False(t, sync(now, 2))
	require.True(t, sync(now, 1))
	state := read()
	require.Equal(t, "idle", state.State)
	require.Equal(t, "ready", state.Organization.Status)
	require.Len(t, state.Organization.People, 2)
	people, err := roster.DirectoryPeopleByIdentity(db, 1, "c", "dingtalk:bot", "corp")
	require.NoError(t, err)
	require.Equal(t, "甲", people[ingress.UserIdentity("corp", "a")].Name)
	require.Equal(t, []string{"研发部"}, people[ingress.UserIdentity("corp", "a")].Departments)
	require.NotContains(t, people, ingress.UserIdentity("another-corp", "a"))
	require.False(t, sync(now.Add(time.Hour), 1))
	require.Equal(t, 1, reader.calls)
	_, err = roster.Resolve(db, 1, "c", "room", "corp", "aisg", "2026-12-17")
	require.NoError(t, err)
	require.NoError(t, roster.CheckMembers(db, 1, "c", "room", []string{"a", "b", "c"}))
	// A manual refresh is independent of the ordinary list revisions, and a
	// permission failure keeps the last complete organization snapshot.
	call(t, r, 1, "POST", "/directory/sync?channel_id=c", "", 200)
	reader.organizationErr = roster.DirectoryError("permission_denied")
	second := time.Now().Add(5 * time.Millisecond)
	require.True(t, sync(second, 1))
	failed := read()
	require.Equal(t, "permission_denied", failed.Organization.Status)
	require.Equal(t, state.Organization.People, failed.Organization.People)
	require.Equal(t, state.Organization.SyncedMS, failed.Organization.SyncedMS)
	require.NoError(t, roster.CheckMembers(db, 1, "c", "room", []string{"a", "b", "c"}))
	reader.organizationErr = nil
	reader.org.People = []roster.DirectoryPerson{{StaffID: "a", Name: "甲的新姓名"}}
	require.True(t, sync(second.Add(25*time.Hour), 1))
	require.NoError(t, roster.CheckMembers(db, 1, "c", "room", []string{"a", "b", "c"}))
	people, err = roster.DirectoryPeopleByIdentity(db, 1, "c", "dingtalk:bot", "corp")
	require.NoError(t, err)
	require.Equal(t, "甲的新姓名", people[ingress.UserIdentity("corp", "a")].Name)
	var current roster.Calendar
	require.NoError(t, json.Unmarshal([]byte(call(t, r, 1, "GET", "/roster?channel_id=c", "", 200)), &current))
	require.EqualValues(t, 1, current.Revision)
	require.Len(t, current.Staff, 4)
	require.Len(t, current.Shifts, 4)
}
