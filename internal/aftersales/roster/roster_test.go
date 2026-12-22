package roster_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/center"
	"github.com/firesidefox/asfar/internal/aftersales/duty"
	"github.com/firesidefox/asfar/internal/aftersales/roster"
	"github.com/firesidefox/asfar/internal/database"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const body = `{"channel_id":"c","revision":0,
 "groups":[{"chat_id":"room","name":"综合服务群","enabled":true,"default_products":[],"staff_ids":["a","b","c","d"]}],
 "shifts":[{"product_id":"nsag","date":"2026-12-17","staff_id":"a"},{"product_id":"nsag","date":"2026-12-17","staff_id":"b"},
 {"product_id":"nsag","date":"2026-12-17","staff_id":"c"},{"product_id":"nsag","date":"2026-12-17","staff_id":"b"},
 {"product_id":"aisg","date":"2026-12-17","staff_id":"d"}]}`

func api(t *testing.T) (*gorm.DB, *gin.Engine) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "tmp-20261217-roster.db")
	require.NoError(t, database.RunMigrationsWithOptions("sqlite3://unused", database.MigrationOptions{SQLiteDBPath: file}))
	db, err := gorm.Open(sqlite.Open(file+"?_busy_timeout=5000&_txlock=immediate&_foreign_keys=on"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.Exec(`INSERT INTO im_channels(id,tenant_id,platform,agent_id,bot_identity,scenario)
 VALUES ('c',1,'dingtalk','agent','dingtalk:bot','after_sales'),
 ('ordinary',1,'dingtalk','agent','dingtalk:ordinary',''),
 ('other',2,'dingtalk','agent','dingtalk:other','after_sales')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO support_directory_sync(tenant_id,channel_id,bot_identity,snapshot_json)
 VALUES(1,'c','dingtalk:bot',?)`, `{"organization":{"status":"ready","synced_ms":1,"people":[
 {"staff_id":"a","name":"甲"},{"staff_id":"b","name":"乙"},{"staff_id":"c","name":"丙"},{"staff_id":"d","name":"丁"},
 {"staff_id":"unused","name":"未排班"}]}}`).Error)
	r := gin.New()
	center.Register(r.Group("/products"), db)
	roster.Register(r.Group(""), db)
	call(t, r, 1, "POST", "/products", `{"code":"nsag","name":"网关","enabled":true}`, 200)
	call(t, r, 1, "POST", "/products", `{"code":"aisg","name":"服务网关","enabled":true}`, 200)
	return db, r
}

func request(r *gin.Engine, tenant uint64, method, path, input string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(input))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(context.WithValue(req.Context(), types.TenantIDContextKey, tenant))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func call(t *testing.T, r *gin.Engine, tenant uint64, method, path, input string, want int) string {
	t.Helper()
	w := request(r, tenant, method, path, input)
	require.Equal(t, want, w.Code, w.Body.String())
	var resp struct {
		Success bool
		Data    json.RawMessage
		Message string
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, want == 200, resp.Success)
	if !resp.Success {
		require.NotEmpty(t, resp.Message)
	}
	return string(resp.Data)
}

func TestT09DirectoryAndCompleteRoster(t *testing.T) {
	db, r := api(t)
	first := call(t, r, 1, "GET", "/roster", "", 200)
	require.Contains(t, first, `"revision":0`)
	require.Contains(t, first, "dingtalk:bot")
	require.NotContains(t, first, "credentials")
	require.NotContains(t, first, "ordinary")
	require.NotContains(t, first, "other")
	saved := call(t, r, 1, "PUT", "/roster", body, 200)
	require.Equal(t, 4, strings.Count(saved, `"date"`))
	require.Contains(t, saved, `"name":"甲"`)
	require.NotContains(t, saved, "unused")
	require.JSONEq(t, saved, call(t, r, 1, "GET", "/roster?channel_id=c", "", 200))
	group, err := roster.GroupFor(db, 1, "c", "room")
	require.NoError(t, err)
	require.Empty(t, group.DefaultProducts)
	list, err := roster.Resolve(db, 1, "c", "room", "corp", "nsag", "2026-12-17")
	require.NoError(t, err)
	require.Len(t, list, 3)
	for i, id := range []string{"a", "b", "c"} {
		require.Equal(t, id, list[i].StaffID)
		require.Equal(t, "corp", list[i].CorpID)
		require.True(t, list[i].Enabled)
	}
	require.NoError(t, roster.CheckMembers(db, 1, "c", "room", []string{"c", "b", "a"}))
}

func TestT10T12ReassignmentAndMissingMember(t *testing.T) {
	db, r := api(t)
	get := func(date string, want ...string) {
		t.Helper()
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			rows, err := roster.Resolve(tx, 1, "c", "room", "corp", "nsag", date)
			if len(want) == 0 {
				require.ErrorIs(t, err, duty.ErrRoster)
				require.Empty(t, rows)
				return nil
			}
			require.NoError(t, err)
			var got []string
			for _, row := range rows {
				got = append(got, row.StaffID)
			}
			require.Equal(t, want, got)
			return nil
		}))
	}
	const date = "2026-12-17"
	saved := call(t, r, 1, "PUT", "/roster", body, 200)
	get(date, "a", "b", "c")
	get("2026-12-18")
	// Swap staff on the day of registration without replacing an earlier
	// attempt's recipient list. A backup can still check those same IDs.
	changed := strings.Replace(saved, `"date":"2026-12-17","staff_id":"a"`, `"date":"2026-12-17","staff_id":"d"`, 1)
	saved = call(t, r, 1, "PUT", "/roster", changed, 200)
	get(date, "b", "c", "d")
	require.NoError(t, roster.CheckMembers(db, 1, "c", "room", []string{"a", "b", "c"}))
	for _, bad := range [][]string{nil, {"a", "a"}, {"missing"}, {"all"}} {
		require.ErrorIs(t, roster.CheckMembers(db, 1, "c", "room", bad), duty.ErrRoster)
	}
	changed = strings.Replace(saved, `"staff_ids":["a","b","c","d"]`, `"staff_ids":["a","c","d"]`, 1)
	changed = call(t, r, 1, "PUT", "/roster", changed, 200)
	get(date, "c", "d")
	require.ErrorIs(t, roster.CheckMembers(db, 1, "c", "room", []string{"a", "b", "c"}), duty.ErrRoster)
	// An inactive staff member is skipped even when listed in the group.
	changed = strings.Replace(changed, `"staff_ids":["a","c","d"]`, `"staff_ids":["a","b","c","d"]`, 1)
	changed = call(t, r, 1, "PUT", "/roster", changed, 200)
	require.NoError(t, db.Exec("UPDATE support_developers SET enabled=false WHERE staff_id='c'").Error)
	get(date, "b", "d")
	require.ErrorIs(t, roster.CheckMembers(db, 1, "c", "room", []string{"a", "b", "c"}), duty.ErrRoster)
	changed = strings.Replace(changed, `"name":"综合服务群","enabled":true`, `"name":"综合服务群","enabled":false`, 1)
	call(t, r, 1, "PUT", "/roster", changed, 200)
	_, err := roster.GroupFor(db, 1, "c", "room")
	require.ErrorIs(t, err, roster.ErrGroup)
	require.NotErrorIs(t, err, roster.ErrUnconfigured)
}

func TestGeneralGroupRequiresAnEnabledChannelAndCannotMention(t *testing.T) {
	db, r := api(t)
	_, err := roster.GroupFor(db, 1, "c", "another")
	require.ErrorIs(t, err, roster.ErrUnconfigured)
	call(t, r, 1, "PUT", "/roster", body, 200)
	_, err = roster.GroupFor(db, 1, "c", "another")
	require.ErrorIs(t, err, roster.ErrUnconfigured)
	_, err = roster.Resolve(db, 1, "c", "another", "corp", "nsag", "2026-12-17")
	require.ErrorIs(t, err, duty.ErrRoster)
	require.ErrorIs(t, roster.CheckMembers(db, 1, "c", "another", []string{"a"}), duty.ErrRoster)
	_, err = roster.GroupFor(db, 1, "c", "")
	require.ErrorIs(t, err, roster.ErrGroup)
	require.NotErrorIs(t, err, roster.ErrUnconfigured)
	_, err = roster.GroupFor(db, 2, "c", "another")
	require.ErrorIs(t, err, roster.ErrGroup)
	require.NotErrorIs(t, err, roster.ErrUnconfigured)
	require.NoError(t, db.Exec("UPDATE im_channels SET enabled=false WHERE id='c'").Error)
	_, err = roster.GroupFor(db, 1, "c", "another")
	require.ErrorIs(t, err, roster.ErrGroup)
	require.NotErrorIs(t, err, roster.ErrUnconfigured)
}

func TestTenantAndChannelIsolation(t *testing.T) {
	db, r := api(t)
	call(t, r, 0, "GET", "/roster", "", 401)
	call(t, r, 1, "GET", "/roster?channel_id=ordinary", "", 404)
	call(t, r, 1, "PUT", "/roster", strings.Replace(body, `"channel_id":"c"`, `"channel_id":"ordinary"`, 1), 404)
	call(t, r, 1, "PUT", "/roster", body, 200)
	call(t, r, 2, "GET", "/roster?channel_id=c", "", 404)
	call(t, r, 2, "PUT", "/roster", body, 404)
	require.NotContains(t, call(t, r, 2, "GET", "/roster", "", 200), "综合服务群")
	require.JSONEq(t, `{"channel_id":"","channels":[],"revision":0,"staff":[],"groups":[],"shifts":[]}`, call(t, r, 3, "GET", "/roster", "", 200))
	_, err := roster.GroupFor(db, 2, "c", "room")
	require.ErrorIs(t, err, roster.ErrGroup)
	_, err = roster.GroupFor(db, 1, "c", "another")
	require.ErrorIs(t, err, roster.ErrGroup)
	_, err = roster.Resolve(db, 1, "c", "room", "", "nsag", "2026-12-17")
	require.ErrorIs(t, err, duty.ErrRoster)
	require.NoError(t, db.Exec("UPDATE im_channels SET enabled=false WHERE id='c'").Error)
	_, err = roster.GroupFor(db, 1, "c", "room")
	require.ErrorIs(t, err, roster.ErrGroup)
	// An out-of-band swap must not inherit the original robot's directory.
	require.NoError(t, db.Exec("UPDATE im_channels SET enabled=true,bot_identity='dingtalk:swapped' WHERE id='c'").Error)
	_, err = roster.GroupFor(db, 1, "c", "room")
	require.ErrorIs(t, err, roster.ErrGroup)
	require.NotContains(t, call(t, r, 1, "GET", "/roster", "", 200), "综合服务群")
}

func TestValidationDoesNotConsumeRevision(t *testing.T) {
	_, r := api(t)
	for _, change := range [][2]string{
		{`"revision":0`, `"revision":-1`},
		{`"revision":0`, `"revision":0,"tenant_id":2`},
		{`"chat_id":"room"`, `"chat_id":" two "`},
		{`"staff_id":"a"`, `"staff_id":"all"`},
		{`"staff_id":"a"`, `"staff_id":"unknown"`},
		{`"default_products":[]`, `"default_products":["unknown"]`},
		{`"staff_ids":["a"`, `"staff_ids":["unknown"`},
		{`"date":"2026-12-17"`, `"date":"2026-02-29"`},
		{`"product_id":"nsag"`, `"product_id":"foreign"`},
		{`"name":"综合服务群"`, `"name":"综合服务群","footer":"@all"`},
	} {
		call(t, r, 1, "PUT", "/roster", strings.Replace(body, change[0], change[1], 1), 400)
	}
	call(t, r, 1, "PUT", "/roster", `{"channel_id":"c","revision":0}`, 400)
	saved := call(t, r, 1, "PUT", "/roster", strings.Replace(body, `"default_products":[]`, `"default_products":["aisg","nsag","aisg"]`, 1), 200)
	require.Contains(t, saved, `"revision":1`)
	require.Contains(t, saved, `"default_products":["aisg","nsag"]`)
}

func TestRosterCompareAndSwap(t *testing.T) {
	_, r := api(t)
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 2)
	for _, name := range []string{"服务一", "服务二"} {
		go func() {
			<-start
			results <- request(r, 1, "PUT", "/roster", strings.Replace(body, "综合服务群", name, 1))
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first.Code != 200 {
		first, second = second, first
	}
	require.Equal(t, 200, first.Code, first.Body.String())
	require.Equal(t, 409, second.Code, second.Body.String())
	var response struct{ Data json.RawMessage }
	require.NoError(t, json.Unmarshal(first.Body.Bytes(), &response))
	require.JSONEq(t, string(response.Data), call(t, r, 1, "GET", "/roster", "", 200))
}

func TestRosterUsesDirectoryForBothShiftsAndGroups(t *testing.T) {
	db, r := api(t)
	// An old client may echo staff, but cannot set names or introduce new IDs.
	input := `{"channel_id":"c","revision":0,"staff":[{"staff_id":"a","name":"冒名","enabled":false},{"staff_id":"other","name":"外部","enabled":true}],
	"groups":[{"chat_id":"room","name":"群","enabled":true,"staff_ids":["a"]}],
	"shifts":[{"product_id":"nsag","date":"2026-12-17","staff_id":"b"}]}`
	call(t, r, 1, "PUT", "/roster", strings.Replace(input, `["a"]`, `["other"]`, 1), 400)
	saved := call(t, r, 1, "PUT", "/roster", input, 200)
	require.Contains(t, saved, `"name":"甲","enabled":true`)
	require.Contains(t, saved, `"name":"乙","enabled":true`)
	require.NotContains(t, saved, "other")
	_, err := roster.Resolve(db, 1, "c", "room", "corp", "nsag", "2026-12-17")
	require.ErrorIs(t, err, duty.ErrRoster)

	require.NoError(t, db.Exec(`UPDATE support_directory_sync SET snapshot_json='{}'`).Error)
	// Changing unrelated settings keeps the exact existing references, even with no contacts.
	saved = call(t, r, 1, "PUT", "/roster", strings.Replace(saved, `"name":"群"`, `"name":"试点"`, 1), 200)
	require.Contains(t, saved, `"name":"乙"`)
	call(t, r, 1, "PUT", "/roster", strings.Replace(saved, "2026-12-17", "2026-12-18", 1), 400)
	call(t, r, 1, "PUT", "/roster", strings.Replace(saved, `["a"]`, `["a","b"]`, 1), 400)
	require.NoError(t, db.Exec(`UPDATE support_directory_sync SET snapshot_json=?`,
		`{"organization":{"status":"permission_denied","synced_ms":10,"people":[{"staff_id":"b","name":"乙新"}]}}`).Error)
	saved = call(t, r, 1, "PUT", "/roster", strings.Replace(saved, `["a"]`, `["b"]`, 1), 200)
	require.NotContains(t, saved, "甲")
	rows, err := roster.Resolve(db, 1, "c", "room", "corp", "nsag", "2026-12-17")
	require.NoError(t, err)
	require.Equal(t, "乙新", rows[0].Name)
}
