package issueindex

import (
	"context"
	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestHistoricalSearchRespectsScopeAndReadsGrantedTicket(t *testing.T) {
	idx, err := Open(snapshot(t, `[{"id":12,"role":"support","project":19},{"id":13,"role":"research","project":20}]`))
	require.NoError(t, err)
	path := fakeKWS(t, `case "$2 $3" in
 'issue search') echo '{"ok":true,"data":{"issues":[{"id":12,"subject":"连接失败","project":{"id":19}},{"id":13,"subject":"wrong project","project":{"id":19}},{"id":14,"subject":"out of scope","project":{"id":19}}]}}';;
 'issue get') echo '{"ok":true,"data":{"id":12,"project":{"id":19},"url":"https://dev.koal.com/issues/12","description":"TLS 握手失败","status":{"name":"已关闭"}}}';;
 *) exit 2;; esac`)
	read, err := idx.WithEvidenceKWS(path)
	require.NoError(t, err)
	q := a.IssueQuery{ProductID: "nsag", Project: Project, Query: "连接失败", HistorySearch: true}
	items, err := read(context.Background(), q)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, "12", items[0].ID)
	q.Query = ""
	q.ID = "12"
	q.HistorySearch = false
	q.Historical = true
	q.ReadBody = true
	items, err = read(context.Background(), q)
	require.NoError(t, err)
	require.Equal(t, "read", items[0].BodyState)
	require.Contains(t, items[0].Details, "TLS 握手失败")
}
