package aftersales

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestKnowledgeGapDeduplicatesAndReopens(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&KnowledgeGap{}))
	row := KnowledgeGap{TenantID: 7, ProductID: "nsag", Version: "7.0.29.2", Question: "该版本是否支持未知字段？", Reason: "knowledge_gap", Publication: "p1", LastTurnID: "t1"}
	require.NoError(t, recordKnowledgeGap(db, row))
	require.NoError(t, recordKnowledgeGap(db, row))
	var actual KnowledgeGap
	require.NoError(t, db.Take(&actual).Error)
	require.Equal(t, 1, actual.Occurrences)
	require.Error(t, ResolveKnowledgeGap(t.Context(), db, 7, actual.ID, "", "case"))
	require.NoError(t, db.Model(&actual).Updates(map[string]any{"status": "resolved", "evaluation_ref": "previous"}).Error)
	row.LastTurnID, row.Publication = "t2", "p2"
	require.NoError(t, recordKnowledgeGap(db, row))
	require.NoError(t, db.Take(&actual).Error)
	require.Equal(t, 2, actual.Occurrences)
	require.Equal(t, "open", actual.Status)
	require.Equal(t, "p2", actual.Publication)
	require.Empty(t, actual.EvaluationRef)
}
